// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// cdc_control.go — the CDC building blocks behind the Temporal workflows
// (cdc_workflows.go / cdc_activities.go):
//
//   prepareEnvironment/createSlotAndRecord — footprint verify, Delta prep, slot,
//                      manifest (written AT slot creation → early attach)
//   bootstrapSeed    — seed every table at C from the RO replica (re-run safe)
//   stagerRun        — attach to the manifest's slot, stream → change-log
//   applierRun       — change-log → Zerobus → Delta, applying commit_lsn >= C
//
// Siblings split out for size: the HTTP control surface lives in
// cdc_handlers.go, the run manifest/store helpers in cdc_manifest.go, and the
// v_bg_* dedup views in cdc_views.go.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pglogrepl"
	"github.com/jackc/pgx/v5/pgxpool"
)

type cdcController struct {
	mc     *ModuleConfig
	pool   *pgxpool.Pool // source query pool (entry points swap in srcQueryPool)
	logger *slog.Logger
	st     cdcStore // lazily built by store(); controllers are single-goroutine
	// stagerRunning is set by the repair's begin activity from Temporal: whether
	// the cdc-stager workflow still runs. The begin step cannot ask "is a manager
	// running" (it runs under the manager's own workflow id), so this is how it
	// tells a slot a live stager holds from an unattended remnant.
	stagerRunning bool
	// stagerStateErr is set instead when that state could not be read. The
	// begin step then refuses the repair where its decision rests on the state:
	// an unanswered read is never "the stager does not run".
	stagerStateErr error
}

func newCDCController(mc *ModuleConfig, pool *pgxpool.Pool, logger *slog.Logger) *cdcController {
	return &cdcController{mc: mc, pool: pool, logger: logger}
}

// srcQueryPool validates the DSN guardrail and opens a normal query pool on
// the replication database (replication= stripped).
func (c *cdcController) srcQueryPool(ctx context.Context) (*pgxpool.Pool, error) {
	if err := validateReplicationDSN(c.mc.CDCReplicationConnString, c.mc.CDCAllowedSourceHosts); err != nil {
		return nil, fmt.Errorf("replication DSN guardrail: %w", err)
	}
	pool, err := pgxpool.New(ctx, queryDSN(c.mc.CDCReplicationConnString))
	if err != nil {
		return nil, fmt.Errorf("source pool: %w", err)
	}
	return pool, nil
}

// prepareEnvironment does the Databricks-side half of a fresh run: per-table
// plans (+RIF on the source), Delta schema/tables, and the raw-table TRUNCATE
// (phantom-row fix — rows deleted while CDC was down must not survive; the
// truncate happens BEFORE the slot exists so every post-C change streams in
// again). It touches nothing destructive on the source side except RIF (idempotent).
func (c *cdcController) prepareEnvironment(ctx context.Context) error {
	srcPool, err := c.srcQueryPool(ctx)
	if err != nil {
		return err
	}
	defer srcPool.Close()
	c.pool = srcPool

	tables, err := c.resolveTableList(ctx)
	if err != nil {
		return err
	}
	// The source footprint (REPLICA IDENTITY + publication) is deployment-
	// scoped and owned by cdc-prepare-source; the manager only VERIFIES it and
	// fails closed before doing any Delta-side work.
	if err = c.verifySourcePrepared(ctx, tables); err != nil {
		return err
	}
	plans, err := c.buildPlans(ctx, tables)
	if err != nil {
		return err
	}
	sm, err := newSchemaManager(c.databricksConfig(), c.mc.DatabricksPAT, c.logger)
	if err != nil {
		return fmt.Errorf("schema manager: %w", err)
	}
	if err = sm.ensureSchemaAndGrants(ctx); err != nil {
		return fmt.Errorf("ensure schema/grants: %w", err)
	}
	created, err := c.ensureAllDeltaTables(ctx, sm, plans)
	if err != nil {
		return err
	}
	truncated := 0
	for _, p := range plans {
		if created[p.deltaTable] {
			continue // just created = empty by construction (review de9ddcde)
		}
		stmt := fmt.Sprintf("TRUNCATE TABLE `%s`.`%s`.`%s`",
			c.mc.DatabricksCatalog, c.deltaSchema(), p.deltaTable)
		if _, err = sm.executeSQL(ctx, stmt); err != nil {
			return fmt.Errorf("truncate %s: %w", p.deltaTable, err)
		}
		truncated++
	}
	c.logger.Info("CDC prepare: environment ready, raw delta tables truncated",
		slog.Int("tables", len(plans)), slog.Int("truncated", truncated), slog.Int("created_fresh", len(created)))
	return nil
}

// createSlotAndRecord is the destructive source-side block of a fresh run,
// kept tight: remove any stale manifest (a crash in this window must never be
// mistaken for a resumable run), evict a leftover walsender, create the slot,
// and write the single-phase manifest (C = the slot's ConsistentPoint, set at
// creation — the stager attaches immediately and the applier is released at
// once). The publication is deployment-scoped (cdc-prepare-source) and verified
// in prepareEnvironment.
func (c *cdcController) createSlotAndRecord(ctx context.Context) (*cdcManifest, error) {
	srcPool, err := c.srcQueryPool(ctx)
	if err != nil {
		return nil, err
	}
	defer srcPool.Close()
	c.pool = srcPool

	runID := time.Now().UTC().Format("20060102T150405Z")
	// Fail closed if the stale manifest cannot be removed (review thread
	// fd3dfb89): proceeding would let a later failure pair the OLD C with the
	// NEW slot on retry, silently skipping the (old C, new C] range.
	if err = c.removeManifest(ctx); err != nil {
		return nil, fmt.Errorf("remove stale manifest before slot recreation: %w", err)
	}
	// A previous run's stager may still be attached; the recreate below fails
	// on an active slot, so evict any walsender first (the old stager activity
	// errors out and self-heals onto the new manifest).
	_, _ = srcPool.Exec(ctx,
		"SELECT pg_terminate_backend(active_pid) FROM pg_replication_slots WHERE slot_name=$1 AND active", c.mc.CDCSlotName)
	st := newStager(c.mc.CDCReplicationConnString, c.mc.CDCSlotName, c.mc.CDCPublicationName, nil, 0, false, c.logger)
	slotLSN, err := st.CreateSlot(ctx)
	// The exported snapshot is deliberately unused: the seed reads the RO replica
	// at >=C (dedup views absorb the overlap with the stream).
	st.Close()
	if err != nil {
		return nil, err
	}
	// Record the source cluster identity in the manifest. LOAD-BEARING, not
	// informational: the RO-replay gate (cdcWaitReplicaReplayActivity) and
	// every seed chunk (beginAssertedSeedTx) refuse a replica whose
	// system_identifier differs — a standby of ANOTHER cluster can otherwise
	// satisfy a purely numeric replay-LSN check (review thread 162f2d14).
	var systemID string
	if err = srcPool.QueryRow(ctx, "SELECT system_identifier::text FROM pg_control_system()").Scan(&systemID); err != nil {
		return nil, fmt.Errorf("read system identifier: %w", err)
	}
	// C = the slot's consistent point (SlotLSN) directly — no restore. The seed
	// reads the RO once it has replayed to >= C; the stream starts at the slot;
	// the dedup views absorb the (C, C'] overlap.
	m := &cdcManifest{
		RunID:         runID,
		SlotName:      c.mc.CDCSlotName,
		ConsistentLSN: slotLSN.String(),
		SystemID:      systemID,
		SlotCreatedAt: time.Now().UTC().Format(time.RFC3339),
		SavedAt:       time.Now().UTC().Format(time.RFC3339),
	}
	if err = c.saveManifest(ctx, m); err != nil {
		return nil, fmt.Errorf("write manifest: %w", err)
	}
	// GC superseded runs' namespaces now that the manifest names this run —
	// the only place run GC happens (consumers never GC; see newChangeLog).
	if err = c.gcSupersededRuns(ctx, runID); err != nil {
		// Non-fatal: leftover namespaces only cost storage; the next
		// bootstrap retries the GC under its own fence.
		c.logger.Warn("CDC: superseded-run GC failed (continuing)", slog.Any("err", err))
	}
	c.logger.Info("CDC slot created + run record written",
		slog.String("run_id", runID), slog.String("C", m.ConsistentLSN))
	return m, nil
}

// dropSlotAndManifest is the manager's teardown path (the stop-on-slot-loss
// branch): drop the slot (zero WAL retention) and remove the manifest. The
// /cdc/stop route uses cleanupCDC directly; the watchdog uses evictAndDropSlot.
func (c *cdcController) dropSlotAndManifest(ctx context.Context) error {
	srcPool, err := c.srcQueryPool(ctx)
	if err != nil {
		return err
	}
	defer srcPool.Close()
	// The manifest may only disappear once the slot is CONFIRMED gone —
	// otherwise an orphaned WAL-retaining slot survives with nothing able to
	// re-attach or watch it (same rule as cleanupCDC).
	if dropped, derr := evictAndDropSlot(ctx, srcPool, c.mc.CDCSlotName); !dropped {
		return derr
	}
	if c.mc.CDCRepairEnabled {
		c.recordStoppedRun(ctx, srcPool) // best-effort: keeps the run repairable by POST /cdc/repair (cdc_repair_record.go)
	}
	if rerr := c.removeManifest(ctx); rerr != nil {
		// Not fatal (the slot — the WAL-retaining half — is confirmed gone) but
		// must be visible: a surviving SeedComplete manifest makes the next
		// /start complete via stop-on-slot-loss instead of bootstrapping.
		c.logger.Error("CDC: slot dropped but manifest removal FAILED — the next /start will need a second POST", slog.Any("err", rerr))
	}
	c.logger.Warn("CDC: slot + run record dropped",
		slog.String("slot", c.mc.CDCSlotName))
	return nil
}

// bootstrapSeed seeds every table at C by reading the RO replica
// (cdc_read_only_connection_string) once it has replayed past C. Safe to re-run
// — duplicates are absorbed by the dedup views — so the manager retries/resumes
// it; the RO is a durable source, so a failed seed keeps the slot and re-runs.
func (c *cdcController) bootstrapSeed(ctx context.Context) error {
	srcPool, err := c.srcQueryPool(ctx)
	if err != nil {
		return err
	}
	defer srcPool.Close()
	c.pool = srcPool

	m, err := c.manifest(ctx)
	if err != nil {
		return err
	}
	if m == nil {
		return fmt.Errorf("no manifest — bootstrap prepare has not completed")
	}
	if m.ConsistentLSN == "" {
		return fmt.Errorf("manifest has no C yet — cannot seed")
	}
	consistent, err := pglogrepl.ParseLSN(m.ConsistentLSN)
	if err != nil {
		return fmt.Errorf("parse manifest consistent_lsn %q: %w", m.ConsistentLSN, err)
	}
	tables, err := c.resolveTableList(ctx)
	if err != nil {
		return err
	}
	plans, err := c.buildPlans(ctx, tables)
	if err != nil {
		return err
	}
	zb, err := newZerobusClient(c.databricksConfig(), c.mc.DatabricksClientSecret, c.logger)
	if err != nil {
		return fmt.Errorf("zerobus client: %w", err)
	}
	defer zb.Close()

	if err = validateReplicationDSN(c.mc.CDCReadOnlyConnString, c.mc.CDCAllowedSourceHosts); err != nil {
		return fmt.Errorf("RO seed DSN guardrail: %w", err)
	}
	seedPool, err := pgxpool.New(ctx, queryDSN(c.mc.CDCReadOnlyConnString))
	if err != nil {
		return fmt.Errorf("RO seed pool: %w", err)
	}
	defer seedPool.Close()
	sd := &seeder{zb: zb, logger: c.logger, maxFlushBytes: c.mc.CDCSeedMaxFlushBytes, maxRecordBytes: c.mc.CDCMaxRecordBytes, systemID: m.SystemID}
	// Seed checkpoints live in THIS RUN's namespace (cdc_seed_ckpt.go): run GC
	// cleans them with everything else and a fresh run starts clean. Fail-open
	// end to end — if the change-log cannot be opened, seed without
	// checkpoints (today's behavior) rather than fail the attempt.
	if cl, clErr := c.newChangeLog(ctx, m.RunID); clErr == nil {
		sd.ckpt = newSeedCheckpointer(cl, c.logger)
	} else {
		c.logger.Warn("CDC seed: change-log unavailable — seeding WITHOUT checkpoints (a restart re-seeds from row 0)", slog.Any("err", clErr))
	}
	// Repair seed (cdc_repair_control.go): activity-side only — the manager's
	// command sequence is unchanged, and this branch needs repair_pending,
	// which no manifest written before this change carries, so in-flight
	// managers replay unchanged. Incremental where possible, never truncating.
	var repairModes map[string]string
	if c.mc.CDCRepairEnabled && m.RepairPending {
		if repairModes, err = c.repairSeed(ctx, sd, seedPool, uint64(consistent), plans, m); err != nil {
			return fmt.Errorf("repair seed: %w", err)
		}
	} else if _, err = sd.runAll(ctx, seedPool, uint64(consistent), plans); err != nil {
		return fmt.Errorf("seed: %w", err)
	}
	// Conditional update (review thread 0e722a4e): m was captured before a
	// possibly long seed. If cleanup or a re-bootstrap removed/replaced the
	// manifest meanwhile, blindly writing m back would RESURRECT a run whose
	// slot is already gone. Re-read and only mark the CURRENT run complete.
	// (The remaining read-modify-write window is milliseconds against the
	// hours-wide one this closes, and a resurrected manifest without a slot
	// is still caught by the probe/watchdog as SlotLost.)
	cur, err := c.manifest(ctx)
	if err != nil {
		return fmt.Errorf("re-read manifest before seed-complete: %w", err)
	}
	if cur == nil || cur.RunID != m.RunID || cur.Epoch != m.Epoch || cur.ConsistentLSN != m.ConsistentLSN {
		return fmt.Errorf("manifest no longer names run %s (cleanup or re-bootstrap during seed) — discarding seed result", m.RunID)
	}
	cur.SeedComplete = true
	finishRepairSeed(cur, repairModes) // cdc_repair.go: closes a pending repair; no-op for every other run
	if err = c.saveManifest(ctx, cur); err != nil {
		return fmt.Errorf("mark seed complete: %w", err)
	}
	c.logger.Info("CDC seed complete", slog.String("run_id", cur.RunID), slog.String("C", cur.ConsistentLSN))
	return nil
}

// stagerRun attaches to the manifest's slot and streams until ctx is
// cancelled. When not attachable yet (no manifest, slot missing/busy) it
// returns an error — the stager activity's retry policy IS the wait loop.
func (c *cdcController) stagerRun(ctx context.Context) error {
	srcPool, err := c.srcQueryPool(ctx)
	if err != nil {
		return err
	}
	defer srcPool.Close()
	c.pool = srcPool

	m, err := c.manifest(ctx)
	if err != nil {
		return err
	}
	if m == nil {
		return fmt.Errorf("cdc not bootstrapped yet (no manifest)")
	}
	if m.SlotName != c.mc.CDCSlotName {
		return fmt.Errorf("manifest slot %q != configured slot %q", m.SlotName, c.mc.CDCSlotName)
	}
	ok, reason, err := c.slotResumable(ctx, m.SlotName)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("slot not attachable: %s", reason)
	}
	cl, err := c.newChangeLog(ctx, m.RunID)
	if err != nil {
		return err
	}
	keys, err := cl.List(ctx, txnKeyPrefix)
	if err != nil {
		return fmt.Errorf("list change-log backlog: %w", err)
	}
	st := newStager(c.mc.CDCReplicationConnString, c.mc.CDCSlotName, c.mc.CDCPublicationName, cl, c.mc.CDCChangeLogMaxBytes, c.mc.coalesceEnabled(), c.logger)
	// Sequence floor = max(surviving backlog, persisted high-water). The hwm
	// object matters after pruning: the applier may hold lastSeq above every
	// surviving key, and a restarted stager numbering BELOW that would have its
	// new txns silently skipped until the applier restarts.
	st.seq = maxChangeLogSeq(keys)
	if data, herr := cl.Read(ctx, "hwm"); herr == nil {
		if hwm, ok := parseSeq(strings.TrimSpace(string(data))); ok && hwm > st.seq {
			st.seq = hwm
		}
	} else if !errors.Is(herr, errChangeLogKeyNotFound) {
		// A transient store failure must not be mistaken for "no hwm yet":
		// losing the floor renumbers new txns below the applier's lastSeq and
		// replication silently stalls. Fail the attempt; the retry re-reads.
		return fmt.Errorf("read hwm floor: %w", herr)
	}
	pruned := pruneOrphanObjects(ctx, cl, keys)
	if err = st.AttachSlot(ctx); err != nil {
		return err
	}
	defer st.Close()
	// Guard against the bootstrap re-run race: this attempt may have loaded an
	// OLD manifest and just attached to a slot the bootstrap has since dropped
	// and recreated at a new C — confirming into a GC'd change-log dir would be
	// silent loss. Re-check after attach; the retry picks up the new manifest.
	if m2, rerr := c.manifest(ctx); rerr != nil || m2 == nil || m2.RunID != m.RunID || m2.Epoch != m.Epoch {
		return fmt.Errorf("manifest changed during attach (bootstrap re-run in progress); retrying")
	}
	c.logger.Info("CDC stager attached — streaming",
		slog.String("run_id", m.RunID),
		slog.String("C", m.ConsistentLSN),
		slog.Bool("coalesce", st.coalesce),
		slog.Uint64("seq_resume", st.seq),
		slog.Int("backlog_objects", len(keys)),
		slog.Int("orphans_pruned", pruned))
	return st.Stream(ctx)
}

// applierRun drains the manifest run's change-log into Delta until ctx is
// cancelled. It does not wait for the seed: the cFloor gate + dedup views make
// applying concurrent with the seed correct (early attach).
func (c *cdcController) applierRun(ctx context.Context) error {
	srcPool, err := c.srcQueryPool(ctx)
	if err != nil {
		return err
	}
	defer srcPool.Close()
	c.pool = srcPool

	m, err := c.manifest(ctx)
	if err != nil {
		return err
	}
	if m == nil {
		return fmt.Errorf("cdc not bootstrapped yet (no manifest)")
	}
	if m.ConsistentLSN == "" {
		// Defensive: C is written at slot creation, so a manifest without it is a
		// torn/partial write. The activity retry is the wait.
		return fmt.Errorf("manifest has no C yet — applier waiting")
	}
	consistent, err := pglogrepl.ParseLSN(m.applierFloor()) // cdc_repair.go: the run's first C after a repair, C otherwise
	if err != nil {
		return fmt.Errorf("parse manifest consistent_lsn %q: %w", m.ConsistentLSN, err)
	}
	tables, err := c.resolveTableList(ctx)
	if err != nil {
		return err
	}
	plans, err := c.buildPlans(ctx, tables)
	if err != nil {
		return err
	}
	sm, err := newSchemaManager(c.databricksConfig(), c.mc.DatabricksPAT, c.logger)
	if err != nil {
		return fmt.Errorf("schema manager: %w", err)
	}
	zb, err := newZerobusClient(c.databricksConfig(), c.mc.DatabricksClientSecret, c.logger)
	if err != nil {
		return fmt.Errorf("zerobus client: %w", err)
	}
	defer zb.Close()
	cl, err := c.newChangeLog(ctx, m.RunID)
	if err != nil {
		return err
	}
	planByTable := make(map[string]*tablePlan, len(plans))
	for _, p := range plans {
		planByTable[p.srcTable] = p
	}
	ap := &applier{
		cl: cl, zb: zb, sm: sm, plans: planByTable,
		cFloor:         uint64(consistent),
		pollEvery:      time.Duration(max(c.mc.CDCPollSeconds, 1)) * time.Second,
		logger:         c.logger,
		maxRecordBytes: c.mc.CDCMaxRecordBytes,
	}
	c.logger.Info("CDC applier running", slog.String("run_id", m.RunID), slog.String("C", m.ConsistentLSN))
	return ap.run(ctx)
}

// resolveTableList picks the tables to replicate: all public tables, or an
// explicit list — in that order.
func (c *cdcController) resolveTableList(ctx context.Context) ([]string, error) {
	if c.mc.CDCAllTables {
		return discoverTables(ctx, c.pool)
	}
	if len(c.mc.CDCSourceTables) > 0 {
		return c.mc.CDCSourceTables, nil
	}
	return nil, fmt.Errorf("no CDC tables configured (set cdc_all_tables or cdc_source_tables)")
}

// buildPlans resolves per-table column types, dedup key, and column
// classification. Strictly READ-ONLY on the source — the footprint (REPLICA
// IDENTITY, publication) is owned by the cdc-prepare-source workflow.
func (c *cdcController) buildPlans(ctx context.Context, tables []string) ([]*tablePlan, error) {
	plans := make([]*tablePlan, 0, len(tables))
	for _, t := range tables {
		colTypes, err := fetchPGColumnTypes(ctx, c.pool, t)
		if err != nil {
			return nil, fmt.Errorf("fetch column types for %s: %w", t, err)
		}
		for k, v := range cdcMetaColTypes() {
			colTypes[k] = v
		}
		keyCols, kind, needsRIF, err := resolveTableKey(ctx, c.pool, t)
		if err != nil {
			return nil, err
		}
		var nullableKey []string
		if kind == keyUnique {
			if nullableKey, err = keyColumnNullability(ctx, c.pool, t, keyCols); err != nil {
				return nil, err
			}
		}
		plans = append(plans, &tablePlan{
			srcTable: t, deltaTable: t, colTypes: colTypes,
			keyCols: keyCols, keyKind: kind, nullableKeyCols: nullableKey, needsRIF: needsRIF,
			srcCols: sourceColumns(colTypes), toastableCols: toastableStringCols(colTypes),
		})
		c.logger.Info("planned table",
			slog.String("table", t), slog.String("key_kind", string(kind)), slog.Any("key", keyCols))
		if len(nullableKey) > 0 {
			c.logger.Warn("planned table: unique-index key permits NULLs — NULL-keyed rows have no identity in the dedup model and are skipped (warned) by both seed and stream",
				slog.String("table", t), slog.Any("nullable_key_cols", nullableKey))
		}
	}
	return plans, nil
}

// ensureAllDeltaTables creates each raw Delta table (idempotent) from a synthetic
// full-column record, before any stream opens. Returns the set of tables this
// call CREATED — callers skip the phantom-row TRUNCATE for those (review
// de9ddcde): a just-created table is empty by construction, and Databricks can
// reject TRUNCATE on an unpopulated Delta table, which would wedge the first
// bootstrap in a retry loop of the same failure.
func (c *cdcController) ensureAllDeltaTables(ctx context.Context, sm *schemaManager, plans []*tablePlan) (map[string]bool, error) {
	created := make(map[string]bool, len(plans))
	for _, p := range plans {
		sample := make(map[string]any, len(p.colTypes))
		for k := range p.colTypes {
			sample[k] = nil
		}
		newlyCreated, err := sm.ensureTableAndColumns(ctx, p.deltaTable, sample, p.colTypes)
		if err != nil {
			return nil, fmt.Errorf("ensure delta table %s: %w", p.deltaTable, err)
		}
		if newlyCreated {
			created[p.deltaTable] = true
		}
	}
	c.logger.Info("ensured all delta tables", slog.Int("count", len(plans)), slog.Int("created", len(created)))
	return created, nil
}

// deltaSchema is the Delta schema every CDC write targets (raw tables, views,
// TRUNCATE, seed, Zerobus streams — they all flow through databricksConfig()
// or the two quoted-name builders below). Split from the snapshot feature's
// databricks_schema so both features can run concurrently in one catalog
// without sharing tables. Empty knob = share (local dev only).
func (c *cdcController) deltaSchema() string {
	if c.mc.CDCDatabricksSchema != "" {
		return c.mc.CDCDatabricksSchema
	}
	return c.mc.DatabricksSchema
}

func (c *cdcController) databricksConfig() databricksConfig {
	return databricksConfig{
		ZerobusEndpoint:       c.mc.ZerobusEndpoint,
		DatabricksWorkspace:   c.mc.DatabricksWorkspace,
		DatabricksWorkspaceID: c.mc.DatabricksWorkspaceID,
		DatabricksCatalog:     c.mc.DatabricksCatalog,
		DatabricksSchema:      c.deltaSchema(),
		DatabricksClientID:    c.mc.DatabricksClientID,
		DatabricksHTTPPath:    c.mc.DatabricksHTTPPath,
	}
}

// newChangeLog opens the change-log namespace for runID on the configured
// store backend (cdc_store.go). A fresh start recreates the slot and
// re-seeds, so a unique per-run namespace prevents a prior run's leftover
// objects from (a) advancing the applier's high-water sequence so new txns
// get skipped, and (b) being replayed. A resumed start reuses the previous
// runID (its namespace survives the GC below) so the unconsumed backlog is
// drained, not orphaned.
func (c *cdcController) newChangeLog(ctx context.Context, runID string) (changeLog, error) {
	cs, err := c.store(ctx)
	if err != nil {
		return nil, err
	}
	// NO garbage collection here (review thread 2ba05272): this constructor
	// runs in the CONSUMER path, where a stale stager/applier attempt that
	// read run A and lost a race to new run B would call newChangeLog(A) and
	// delete B's namespace — including txns B's stager already confirmed to
	// PostgreSQL, i.e. permanent loss. Superseded-run GC is a bootstrap-path
	// concern: gcSupersededRuns, fenced by the manifest.
	c.logger.Info("CDC change-log", slog.String("store", cs.where()), slog.String("run_id", runID))
	return cs.changeLogFor(runID)
}

// gcSupersededRuns deletes every run namespace other than runID, FENCED by the
// manifest: it only acts while the manifest still names runID as the current
// run, so a superseded caller deletes nothing. Called from the bootstrap path
// (createSlotAndRecord, immediately after the new manifest is written), where
// Temporal's workflow-ID uniqueness serializes bootstraps — the fence is
// defense in depth. Without this GC, a bootstrap/restart cycle would leak up
// to one cap's worth of un-pruned objects per run (the per-run SizeBytes cap
// never sees the aggregate). Root state blobs (manifest, prior-state) are not
// runs — listRuns never returns them.
func (c *cdcController) gcSupersededRuns(ctx context.Context, runID string) error {
	cs, err := c.store(ctx)
	if err != nil {
		return err
	}
	m, err := readManifest(ctx, cs)
	if err != nil {
		return fmt.Errorf("gc superseded runs: read manifest: %w", err)
	}
	if m == nil || m.RunID != runID {
		return fmt.Errorf("gc superseded runs: manifest no longer names run %s — superseded, deleting nothing", runID)
	}
	runs, err := cs.listRuns(ctx)
	if err != nil {
		return fmt.Errorf("gc superseded runs: %w", err)
	}
	for _, r := range runs {
		if r != runID {
			if derr := cs.deleteRun(ctx, r); derr != nil {
				return fmt.Errorf("gc superseded run %s: %w", r, derr)
			}
			c.logger.Info("CDC: pruned superseded run namespace", slog.String("run_id", r))
		}
	}
	return nil
}

// --- run manifest: what makes a restart resumable -----------------------------

// queryDSN returns connString with any replication=... flag removed, so a normal
// (non-walsender) query pool can be opened against the same database as the
// replication connection.
func queryDSN(connString string) string {
	// URL-form pgconn strings pass validation too (review 04606908) — strip
	// the replication runtime parameter from the query string there, or every
	// derived query pool gets a walsender connection whose extended-protocol
	// SQL fails with an obscure error.
	if strings.HasPrefix(connString, "postgres://") || strings.HasPrefix(connString, "postgresql://") {
		u, err := url.Parse(connString)
		if err != nil {
			return connString // unparseable: pool open fails visibly with the real error
		}
		q := u.Query()
		q.Del("replication")
		u.RawQuery = q.Encode()
		return u.String()
	}
	fields := strings.Fields(connString)
	kept := fields[:0]
	for _, f := range fields {
		if strings.HasPrefix(f, "replication=") {
			continue
		}
		kept = append(kept, f)
	}
	return strings.Join(kept, " ")
}
