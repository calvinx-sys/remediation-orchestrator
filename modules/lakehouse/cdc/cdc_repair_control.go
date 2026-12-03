// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// cdc_repair_control.go — the controller's half of the slot repair: the begin
// step the repair workflow runs (stopped-run record → Delta environment →
// seed checkpoints → new slot → new manifest for the SAME run) and its
// cleanup. The repair seed's dispatcher is cdc_repair_dispatch.go, the
// incremental read cdc_repair_seed.go, its replica pinning cdc_repair_pin.go.
// The steps that mirror a fresh bootstrap are COPIES of the cdc_control.go
// originals, each with its one documented difference, rather than flags
// threaded through the originals: the fresh path stays byte-for-byte what it
// was. The decisions they rely on are the pure functions in cdc_repair.go.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pglogrepl"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// --- begin ------------------------------------------------------------------------

// repairBegin is the whole begin step, run by the cdc_repair_begin activity.
// Everything before the slot creation is read-only on the source, so a
// refusal (repairRefused — non-retryable) leaves nothing behind; a crash
// between the slot creation and the manifest write leaves a slot without a
// manifest, which the retry's CreateSlot drops first (as today's bootstrap
// does) — the record stays until the manifest exists. A retry that finds the
// manifest already written by an earlier attempt completes idempotently.
func (c *cdcController) repairBegin(ctx context.Context) (*cdcManifest, error) {
	cs, err := c.store(ctx)
	if err != nil {
		return nil, err
	}
	rec, err := readStoppedRun(ctx, cs)
	if err != nil {
		return nil, fmt.Errorf("read stopped-run record: %w", err)
	}
	m, err := readManifest(ctx, cs)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	if m != nil {
		return c.repairBeginWithManifest(ctx, cs, rec, m)
	}
	return c.repairBeginFromRecord(ctx, cs, rec)
}

// repairBeginFromRecord is the begin step once the run is known to be in the
// "stopped" state (record, no manifest): validate the record, prepare the
// Delta environment, record the tables that need a full read, clear the
// previous epoch's checkpoints, create the slot and the next epoch's manifest.
func (c *cdcController) repairBeginFromRecord(ctx context.Context, cs cdcStore, rec *cdcStoppedRun) (*cdcManifest, error) {
	if rec == nil {
		return nil, repairRefused("no stopped-run record — only a run the manager stopped on slot loss while cdc_repair_enabled was set can be repaired in place; POST /lakehouse/cdc/start bootstraps fresh")
	}
	if rec.RunID == "" || rec.ApplierFloorLSN == "" {
		return nil, repairRefused(fmt.Sprintf("stopped-run record is incomplete (run_id=%q applier_floor=%q) — POST /lakehouse/cdc/start bootstraps fresh", rec.RunID, rec.ApplierFloorLSN))
	}
	if _, perr := pglogrepl.ParseLSN(rec.ApplierFloorLSN); perr != nil {
		return nil, repairRefused(fmt.Sprintf("stopped-run record has an unparseable applier floor %q: %v", rec.ApplierFloorLSN, perr))
	}
	if rec.SlotName != c.mc.CDCSlotName {
		return nil, repairRefused(fmt.Sprintf("stopped run streamed through slot %q but cdc_slot_name is now %q — a renamed slot is a fresh pipeline; POST /lakehouse/cdc/start bootstraps fresh", rec.SlotName, c.mc.CDCSlotName))
	}
	// The run's change-log namespace holds the xid watermark and the staged
	// segments the repair continues from. A fresh bootstrap's superseded-run
	// GC deletes it, which makes the record stale: refuse, and remove the
	// record so the route reports "no record" from now on.
	runs, err := cs.listRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("list run namespaces: %w", err)
	}
	if !slices.Contains(runs, rec.RunID) {
		if rerr := removeStoppedRun(ctx, cs); rerr != nil {
			c.logger.Warn("CDC repair: stale stopped-run record not removed", slog.Any("err", rerr))
		}
		return nil, repairRefused(fmt.Sprintf("stopped run %s is no longer repairable: its change-log namespace (xid watermark, staged segments) is gone — a fresh bootstrap's superseded-run GC removes it; POST /lakehouse/cdc/start bootstraps fresh (stale record removed)", rec.RunID))
	}
	if err = c.reconcileSourceForRepair(ctx, cs, rec); err != nil {
		return nil, err
	}
	plans, err := c.prepareRepairEnvironment(ctx, cs, rec)
	if err != nil {
		return nil, err
	}
	// The repair starts a new seed epoch in the same namespace: the previous
	// epoch's done markers must not make the repair seed skip tables — but
	// before they go they tell which tables that epoch never finished.
	cl, err := c.newChangeLog(ctx, rec.RunID)
	if err != nil {
		return nil, fmt.Errorf("open change-log for repair: %w", err)
	}
	ck := newSeedCheckpointer(cl, c.logger)
	if err = c.recordTablesWithoutPreviousSeed(ctx, cs, ck, plans, rec); err != nil {
		return nil, err
	}
	if err = ck.clear(ctx); err != nil {
		return nil, fmt.Errorf("clear previous epoch's seed checkpoints: %w", err)
	}
	m, err := c.createRepairSlotAndRecord(ctx, cs, rec)
	if err != nil {
		return nil, err
	}
	// From here the manifest is the run's marker and refuses further repairs;
	// the record has done its job. Best-effort: a retry of this step (or a
	// later begin) finds the pending manifest and removes it then.
	if rerr := removeStoppedRun(ctx, cs); rerr != nil {
		c.logger.Warn("CDC repair: stopped-run record not removed after the manifest write (harmless: the manifest refuses further repairs)", slog.Any("err", rerr))
	}
	return m, nil
}

// recordTablesWithoutPreviousSeed records, BEFORE the previous epoch's
// checkpoints are cleared, every planned table that epoch never marked done:
// a keyed table whose raw Delta table exists but was never seeded in this run
// (the scope grew while the run was stopped, an earlier prepare created the
// table) holds no complete previous seed, so an incremental read would never
// deliver its rows from before the watermark. Fail-open: with no markers at
// all every table is read in full (correct, slow), each one logged, so a slow
// repair is explained rather than silent. Runs once per repair: the record
// remembers the check, because the markers are gone on a retry.
func (c *cdcController) recordTablesWithoutPreviousSeed(ctx context.Context, cs cdcStore, ck *seedCheckpointer, plans []*tablePlan, rec *cdcStoppedRun) error {
	if rec.PreviousSeedChecked {
		return nil
	}
	done := ck.doneTables(ctx)
	added := 0
	for _, p := range plans {
		if done[p.srcTable] || slices.Contains(rec.FullTables, p.srcTable) {
			continue
		}
		rec.FullTables = append(rec.FullTables, p.srcTable)
		added++
		c.logger.Warn("CDC repair: no completed-seed marker from the previous epoch — the table is read in full (no marker)",
			slog.String("table", p.srcTable))
	}
	slices.Sort(rec.FullTables)
	rec.PreviousSeedChecked = true
	if err := writeStoppedRun(ctx, cs, rec); err != nil {
		return fmt.Errorf("record tables without a previous seed: %w", err)
	}
	if added > 0 {
		c.logger.Warn("CDC repair: tables without a previous-epoch seed marker will be read in full",
			slog.Int("tables", added), slog.Int("of", len(plans)), slog.Int("markers_found", len(done)))
	}
	return nil
}

// recoverPendingManifestWithoutSlot puts a run back to "stopped" when its
// pending repair manifest has no slot behind it (the slot was lost again
// before the manager ever attached — a failover inside the begin step;
// PostgreSQL 16 logical slots do not fail over): the record is rewritten from
// the manifest at the manifest's epoch (so the next manifest is epoch+1
// again), keeping any database identity the old record had, and the manifest
// is removed. The begin step then starts over from the record. The previous
// attempt already made the previous-seed decision (it is in the manifest's
// full_tables), so the check is not repeated against the cleared markers.
// The record is normally gone by now (the begin step removes it right after
// the manifest write), so the database identity is usually read again from
// the source (srcPool; nil skips it): the manifest was written by a begin
// step that verified the identity against this source, and the begin step
// that follows refuses a record without it — the same best-effort fill the
// cleanup's record rebuild makes.
func recoverPendingManifestWithoutSlot(ctx context.Context, cs cdcStore, srcPool *pgxpool.Pool, rec *cdcStoppedRun, m *cdcManifest, now time.Time, logger *slog.Logger) (*cdcStoppedRun, error) {
	rec2 := stoppedRunFromManifest(m, now)
	rec2.PreviousSeedChecked = true
	if rec != nil {
		rec2.Database, rec2.DatabaseOID = rec.Database, rec.DatabaseOID
		if rec2.SystemID == "" {
			rec2.SystemID = rec.SystemID
		}
	}
	if rec2.Database == "" || rec2.DatabaseOID == 0 {
		fillSourceIdentity(ctx, srcPool, rec2, logger)
	}
	if err := writeStoppedRun(ctx, cs, rec2); err != nil {
		return nil, fmt.Errorf("restore stopped-run record from the pending manifest: %w", err)
	}
	if err := cs.deleteState(ctx, cdcManifestFile); err != nil {
		return nil, fmt.Errorf("remove pending repair manifest without a slot: %w", err)
	}
	return rec2, nil
}

// refuseIfManifestAppeared is the begin step's fence immediately before its
// destructive step (walsender eviction + CreateSlot, which drops a leftover
// slot): an attempt that read "no manifest" minutes ago may be a stale
// heartbeat-timeout zombie whose successor already wrote the manifest and
// whose slot the manager is streaming from, or a /start may have completed
// meanwhile. Any manifest now means the pipeline is someone else's.
func refuseIfManifestAppeared(ctx context.Context, cs cdcStore) error {
	m, err := readManifest(ctx, cs)
	if err != nil {
		return fmt.Errorf("re-read manifest before slot creation: %w", err)
	}
	if m != nil {
		return repairRefused(fmt.Sprintf("a run manifest (run %s, epoch %d) appeared during the begin step — another attempt or a POST /lakehouse/cdc/start completed meanwhile; nothing was changed", m.RunID, m.Epoch))
	}
	return nil
}

// repairBeginWithManifest decides what a begin step finding a manifest does:
// a pending repair manifest of this record's run (or one left by an attempt
// that removed the record and then crashed) with its slot present is an
// earlier attempt's finished work; the same manifest WITHOUT its slot is a
// run to put back to stopped and begin again; anything else is a live or
// re-bootstrapped run that must not be touched.
func (c *cdcController) repairBeginWithManifest(ctx context.Context, cs cdcStore, rec *cdcStoppedRun, m *cdcManifest) (*cdcManifest, error) {
	if repairPendingManifest(m) && (rec == nil || (m.RunID == rec.RunID && m.Epoch == rec.Epoch+1)) {
		// One source pool for the slot check and, when the slot is gone, for
		// the restored record's database identity.
		srcPool, err := c.srcQueryPool(ctx)
		if err != nil {
			return nil, err
		}
		obs, err := slotObservation(ctx, srcPool, c.mc.CDCSlotName)
		if err != nil {
			srcPool.Close()
			return nil, err
		}
		if !pendingManifestSlotUsable(obs) {
			// Nothing below the manifest is live: put the run back to
			// "stopped" and begin again from the record, so this POST still
			// completes the repair (at the next epoch).
			rec2, rerr := recoverPendingManifestWithoutSlot(ctx, cs, srcPool, rec, m, time.Now(), c.logger)
			srcPool.Close()
			if rerr != nil {
				return nil, rerr
			}
			c.logger.Warn("CDC repair: pending repair manifest found without its slot — run put back to stopped (record restored, manifest removed); the begin step starts over at the next epoch",
				slog.String("run_id", m.RunID), slog.Int("manifest_epoch", m.Epoch))
			return c.repairBeginFromRecord(ctx, cs, rec2)
		}
		srcPool.Close()
		if rec != nil {
			if rerr := removeStoppedRun(ctx, cs); rerr != nil {
				c.logger.Warn("CDC repair: stopped-run record not removed (harmless: the manifest refuses further repairs)", slog.Any("err", rerr))
			}
		}
		c.logger.Info("CDC repair: begin step already completed by an earlier attempt — continuing",
			slog.String("run_id", m.RunID), slog.Int("epoch", m.Epoch), slog.String("C", m.ConsistentLSN))
		return m, nil
	}
	return nil, repairRefused(fmt.Sprintf("a run manifest exists (run %s, seed_complete=%v): the pipeline is live, or was re-bootstrapped with POST /lakehouse/cdc/start — whose superseded-run GC removes the stopped run's change-log namespace, so that run is no longer repairable; POST /lakehouse/cdc/stop tears the current run down", m.RunID, m.SeedComplete))
}

// slotObservation reads the configured slot's row on the source (pool: a
// source query pool the caller owns) into the watchdog's slotObs, filling the
// three fields the begin step decides on: exists, active, walStatus. The
// decisions below are pure functions of it (the package's convention: the query
// stays thin, the decision is testable).
func slotObservation(ctx context.Context, pool *pgxpool.Pool, slot string) (slotObs, error) {
	var obs slotObs
	err := pool.QueryRow(ctx,
		"SELECT coalesce(wal_status,''), active FROM pg_replication_slots WHERE slot_name=$1", slot).Scan(&obs.walStatus, &obs.active)
	switch {
	case err == nil:
		obs.exists = true
		return obs, nil
	case errors.Is(err, pgx.ErrNoRows):
		return obs, nil
	default:
		return obs, fmt.Errorf("check slot: %w", err)
	}
}

// pendingManifestSlotUsable says whether a pending repair manifest's slot can
// still stream: present and not invalidated. A slot PostgreSQL invalidated to
// wal_status=lost (a failover or a node cycle removed its WAL) counts as
// absent: nothing below the manifest is live, so the begin step puts the run
// back to stopped and starts over from the record.
func pendingManifestSlotUsable(obs slotObs) bool {
	return obs.exists && obs.walStatus != "lost"
}

// remnantDecision is the begin step's rule for the slot it finds before it
// writes anything. A lost slot is dropped whatever is attached (it can never
// stream again); a present, inactive slot with no cdc-stager running is the
// stopped run's unattended remnant and is dropped, but only while it stays
// inactive (dropSlotIfInactive); a slot a walsender holds, or one whose stager
// workflow still runs, refuses the repair (a live stager streams through it;
// the begin step never terminates one). "No manager running" is not usable
// here: the repair itself runs under the manager's workflow id, so the begin
// activity passes the stager's state in instead.
func remnantDecision(obs slotObs, stagerRunning bool) (drop bool, refuse bool, kind string) {
	switch {
	case !obs.exists:
		return false, false, ""
	case obs.walStatus == "lost":
		return true, false, "lost"
	case obs.active || stagerRunning:
		return false, true, "attended"
	default:
		return true, false, "unattended"
	}
}

// remnantRestsOnStager says whether remnantDecision's answer for this slot
// depends on the cdc-stager's state: only a present slot that is neither lost
// nor held by a walsender is told from an unattended remnant by it. When that
// state could not be read for such a slot, the begin step refuses the repair
// instead of taking the stager for stopped.
func remnantRestsOnStager(obs slotObs) bool {
	return obs.exists && obs.walStatus != "lost" && !obs.active
}

// prepareRepairEnvironment — COPIED from prepareEnvironment (cdc_control.go),
// with ONE difference: the raw Delta tables are NOT truncated — Delta stays
// queryable while the run is repaired, at the cost that rows deleted on the
// source while the slot was missing may remain visible — and the tables that
// do not exist yet are recorded for a full seed (in the stopped-run record,
// the run's durable marker until the new manifest exists) BEFORE they are
// created. The source footprint check, the plans, the schema/grants and the
// table creation are the original's. It additionally refuses a source whose
// identity (cluster or database) differs from the stopped run's, and returns
// the plans for the begin step's previous-seed check.
func (c *cdcController) prepareRepairEnvironment(ctx context.Context, cs cdcStore, rec *cdcStoppedRun) ([]*tablePlan, error) {
	srcPool, err := c.srcQueryPool(ctx)
	if err != nil {
		return nil, err
	}
	defer srcPool.Close()
	c.pool = srcPool

	tables, err := c.resolveTableList(ctx)
	if err != nil {
		return nil, err
	}
	if err = c.verifySourcePrepared(ctx, tables); err != nil {
		return nil, err
	}
	id, err := querySourceIdentity(ctx, srcPool)
	if err != nil {
		return nil, err
	}
	if err = checkSourceIdentity(rec, id); err != nil {
		return nil, err
	}
	plans, err := c.buildPlans(ctx, tables)
	if err != nil {
		return nil, err
	}
	sm, err := newSchemaManager(c.databricksConfig(), c.mc.DatabricksPAT, c.logger)
	if err != nil {
		return nil, fmt.Errorf("schema manager: %w", err)
	}
	if err = sm.ensureSchemaAndGrants(ctx); err != nil {
		return nil, fmt.Errorf("ensure schema/grants: %w", err)
	}
	recorded, err := c.recordTablesToSeedInFull(ctx, cs, sm, plans, rec)
	if err != nil {
		return nil, err
	}
	created, err := c.ensureAllDeltaTables(ctx, sm, plans)
	if err != nil {
		return nil, err
	}
	c.logger.Info("CDC prepare (repair): environment ready, raw delta tables kept (not truncated)",
		slog.Int("tables", len(plans)), slog.Int("created_fresh", len(created)), slog.Int("recorded_full", recorded))
	return plans, nil
}

// recordTablesToSeedInFull finds the raw Delta tables that do not exist yet
// and records them in the stopped-run record BEFORE they are created. Such a
// table holds none of the previous seed, so the repair seed must read it in
// full; recording it first makes a crash between the CREATE and the manifest
// write safe — the retry, finding the table present, would otherwise read it
// incrementally and its rows from before the watermark would never reach
// Delta. Returns how many tables were recorded.
func (c *cdcController) recordTablesToSeedInFull(ctx context.Context, cs cdcStore, sm *schemaManager, plans []*tablePlan, rec *cdcStoppedRun) (int, error) {
	missing, err := c.missingDeltaTables(ctx, sm, plans)
	if err != nil || len(missing) == 0 {
		return 0, err
	}
	for _, t := range missing {
		if !slices.Contains(rec.FullTables, t) {
			rec.FullTables = append(rec.FullTables, t)
		}
	}
	slices.Sort(rec.FullTables)
	if err = writeStoppedRun(ctx, cs, rec); err != nil {
		return 0, fmt.Errorf("record tables to seed in full: %w", err)
	}
	return len(missing), nil
}

// missingDeltaTables returns the source tables whose raw Delta table does not
// exist, in plan order; the DESCRIBE answers stay cached for the create.
func (c *cdcController) missingDeltaTables(ctx context.Context, sm *schemaManager, plans []*tablePlan) ([]string, error) {
	var missing []string
	for _, p := range plans {
		exists, err := sm.tableExists(ctx, p.deltaTable)
		if err != nil {
			return nil, fmt.Errorf("probe delta table %s: %w", p.deltaTable, err)
		}
		if !exists {
			missing = append(missing, p.srcTable)
		}
	}
	return missing, nil
}

// tableExists reports whether the raw Delta table exists, through the same
// DESCRIBE (and cache) ensureTableAndColumns uses, so the probe and the
// create agree. A table with no known columns does not exist.
func (sm *schemaManager) tableExists(ctx context.Context, table string) (bool, error) {
	if _, ok := sm.knownColumns[table]; !ok {
		if err := sm.loadExistingColumns(ctx, table); err != nil {
			return false, err
		}
	}
	return len(sm.knownColumns[table]) > 0, nil
}

// createRepairSlotAndRecord — COPIED from createSlotAndRecord
// (cdc_control.go), with ONE difference: the run is KEPT. No manifest is
// removed first (the self-stop removed it; the stopped-run record is the run's
// marker until the manifest below exists), the manifest names the record's
// run id — so the stager resumes its segment numbering and the applier
// drains whatever was staged before the loss — at the next epoch, with the
// repair owed (RepairPending), the applier floor pinned to the run's first C
// and the tables recorded for a full seed; and superseded-run GC is NOT run,
// because nothing may be deleted on behalf of a continued run. The walsender
// eviction, slot creation and identity read are the original's.
func (c *cdcController) createRepairSlotAndRecord(ctx context.Context, cs cdcStore, rec *cdcStoppedRun) (*cdcManifest, error) {
	srcPool, err := c.srcQueryPool(ctx)
	if err != nil {
		return nil, err
	}
	defer srcPool.Close()
	c.pool = srcPool

	// Fence against a stale attempt (refuseIfManifestAppeared): re-read the
	// manifest right before the destructive step below.
	if err = refuseIfManifestAppeared(ctx, cs); err != nil {
		return nil, err
	}
	// A previous run's stager may still be attached; the recreate below fails
	// on an active slot, so evict any walsender first (the old stager activity
	// errors out and self-heals onto the new manifest).
	_, _ = srcPool.Exec(ctx,
		"SELECT pg_terminate_backend(active_pid) FROM pg_replication_slots WHERE slot_name=@slot AND active", pgx.NamedArgs{"slot": c.mc.CDCSlotName})
	st := newStager(c.mc.CDCReplicationConnString, c.mc.CDCSlotName, c.mc.CDCPublicationName, nil, 0, false, c.logger)
	slotLSN, err := st.CreateSlot(ctx)
	// The exported snapshot is deliberately unused: the seed reads the RO replica
	// at >=C (dedup views absorb the overlap with the stream).
	st.Close()
	if err != nil {
		return nil, err
	}
	var systemID string
	if err = srcPool.QueryRow(ctx, "SELECT system_identifier::text FROM pg_control_system()").Scan(&systemID); err != nil {
		return nil, fmt.Errorf("read system identifier: %w", err)
	}
	m := &cdcManifest{
		RunID:           rec.RunID,
		SlotName:        c.mc.CDCSlotName,
		ConsistentLSN:   slotLSN.String(),
		SystemID:        systemID,
		SlotCreatedAt:   time.Now().UTC().Format(time.RFC3339),
		SavedAt:         time.Now().UTC().Format(time.RFC3339),
		ApplierFloorLSN: rec.ApplierFloorLSN,
		Epoch:           rec.Epoch + 1,
		RepairPending:   true,
		FullTables:      rec.FullTables,
	}
	if err = c.saveManifest(ctx, m); err != nil {
		return nil, fmt.Errorf("write manifest: %w", err)
	}
	c.logger.Warn("CDC repair: slot recreated + run record written for the SAME run — the manager resumes the seed in repair mode",
		slog.String("run_id", m.RunID), slog.Int("epoch", m.Epoch), slog.String("C", m.ConsistentLSN),
		slog.String("applier_floor", m.ApplierFloorLSN), slog.Any("full_tables", m.FullTables))
	return m, nil
}

// --- cleanup -------------------------------------------------------------------

// repairCleanup undoes a begin step that failed for good or was cancelled:
// it drops the slot (reusing cleanupCDC) so no orphaned WAL-retaining slot
// remains, and if the step got as far as the pending manifest it restores
// the stopped-run record from it and removes the manifest, so the route
// accepts a retry. It never touches a manifest that is not a pending repair
// — that names a run this workflow did not create. Idempotent; the activity
// retry policy covers transient store or source failures.
func (c *cdcController) repairCleanup(ctx context.Context) error {
	cs, err := c.store(ctx)
	if err != nil {
		return err
	}
	m, err := readManifest(ctx, cs)
	if err != nil {
		return fmt.Errorf("read manifest: %w", err)
	}
	if m != nil && !repairPendingManifest(m) {
		c.logger.Warn("CDC repair cleanup: a run manifest exists that is not a pending repair — leaving slot and manifest alone",
			slog.String("run_id", m.RunID), slog.Bool("seed_complete", m.SeedComplete))
		return nil
	}
	srcPool, err := c.srcQueryPool(ctx)
	if err != nil {
		return err
	}
	defer srcPool.Close()
	if dropped, derr := cleanupCDC(ctx, srcPool, c.mc.CDCSlotName, c.logger); !dropped {
		return fmt.Errorf("repair cleanup: slot not dropped: %w", derr)
	}
	if m == nil {
		c.logger.Warn("CDC repair cleanup: slot confirmed gone; no manifest was written — the stopped-run record (if any) allows a retry of POST /lakehouse/cdc/repair")
		return nil
	}
	// The manifest may only disappear once the slot is CONFIRMED gone (same
	// rule as cleanupCDC's callers); the record goes back first so a crash
	// in between leaves the run repairable rather than lost.
	rec, err := readStoppedRun(ctx, cs)
	if err != nil {
		return fmt.Errorf("read stopped-run record: %w", err)
	}
	if rec == nil {
		rec = stoppedRunFromManifest(m, time.Now())
		rec.PreviousSeedChecked = true // the manifest exists only after that check; its full_tables carry the result
		fillSourceIdentity(ctx, srcPool, rec, c.logger)
		if err = writeStoppedRun(ctx, cs, rec); err != nil {
			return fmt.Errorf("restore stopped-run record: %w", err)
		}
	}
	if err = cs.deleteState(ctx, cdcManifestFile); err != nil {
		return fmt.Errorf("remove pending repair manifest: %w", err)
	}
	c.logger.Warn("CDC repair cleanup: slot dropped, pending manifest removed, stopped-run record restored — POST /lakehouse/cdc/repair retries",
		slog.String("run_id", m.RunID), slog.Int("epoch", m.Epoch))
	return nil
}

// reconcileSourceForRepair brings the source footprint up to date before the
// repair creates its slot. Every refusal comes before the first write: the
// record was validated by the caller, the manifest fence runs here, and the
// source's identity is compared with the record's here too, before the slot or
// the publication is touched (a replication DSN that now points at another
// database, or a record that cannot prove its database, must not have that
// database's publication rebuilt and then be refused). So a refused call
// changes nothing on the source, the begin step's original invariant. Then: a slot the stopped run left behind — invalidated to
// wal_status=lost by a failover or a node cycle, or unattended now that the
// manager stopped — is dropped; a slot a walsender holds, or whose stager still
// runs, refuses the repair (remnantDecision). A lost slot is dropped whatever
// is attached; an unattended one only while it is still inactive, so a
// walsender that attaches after the observation refuses the repair too, and a
// stager state that could not be read refuses the repair instead of passing
// for "no stager runs", as does a slot whose row could not be read
// (slotUnreadRefusal). Then the publication is rebuilt
// by the controller code prepare-source runs (not its workflow, whose guard
// refuses while any pipeline workflow runs, and the repair is one), so tables
// added at the source since the run began are published; having no raw Delta
// table yet, they are recorded for a full read by the environment step that
// follows, which is why this runs before the plans of the new epoch are
// computed. Safe at this point because nothing streams: the manager stopped,
// the remnant is gone, and the slot created next reads the publication as it is
// then. Without this step a repair after a node cycle refused on the
// unpublished tables and the operator had to tear down, prepare-source and
// bootstrap by hand. Idempotent under the activity's retries: an absent slot is
// a no-op, the publication is recreated from the scope list (no ADD TABLE on a
// member), and the record stays until the manifest exists.
func (c *cdcController) reconcileSourceForRepair(ctx context.Context, cs cdcStore, rec *cdcStoppedRun) error {
	if err := refuseIfManifestAppeared(ctx, cs); err != nil {
		return err
	}
	srcPool, err := c.srcQueryPool(ctx)
	if err != nil {
		return err
	}
	defer srcPool.Close()
	// First of all on the source: is it the stopped run's own database? The
	// environment step checks this again after the reconcile; here it guards
	// the reconcile's own writes.
	id, err := querySourceIdentity(ctx, srcPool)
	if err != nil {
		return err
	}
	if err = checkSourceIdentity(rec, id); err != nil {
		return err
	}
	obs, err := slotObservation(ctx, srcPool, c.mc.CDCSlotName)
	if err != nil {
		return slotUnreadRefusal(c.mc.CDCSlotName, err)
	}
	if c.stagerStateErr != nil && remnantRestsOnStager(obs) {
		// A refusal, not a retryable error: retries that run out end in the
		// repair's cleanup, which drops the slot, and this slot may be a live
		// stager's. Nothing was changed, so the repair can be started again.
		return repairRefused(fmt.Sprintf("slot %q is present and inactive, and whether the cdc-stager workflow runs could not be read (%v): the slot is not taken for an unattended remnant and nothing was changed; start the repair again once the workflow state can be read", c.mc.CDCSlotName, c.stagerStateErr))
	}
	drop, refuse, kind := remnantDecision(obs, c.stagerRunning)
	if refuse {
		return repairRefused(fmt.Sprintf("slot %q is held (active walsender, or the cdc-stager workflow still runs): a live stager streams through it, so this is not a stopped run — wait for the manager's stop to finish, or POST /lakehouse/cdc/stop", c.mc.CDCSlotName))
	}
	if drop {
		if kind == "lost" {
			gone, derr := evictAndDropSlot(ctx, srcPool, c.mc.CDCSlotName)
			if !gone {
				return fmt.Errorf("drop the stopped run's %s slot %q before the repair: %w", kind, c.mc.CDCSlotName, derr)
			}
		} else {
			// Unattended when it was observed: no walsender is terminated for
			// it. One that attached since is a consumer streaming through the
			// slot, which refuses the repair like a slot held from the start.
			_, held, derr := dropSlotIfInactive(ctx, srcPool, c.mc.CDCSlotName)
			if derr != nil {
				return fmt.Errorf("drop the stopped run's %s slot %q before the repair: %w", kind, c.mc.CDCSlotName, derr)
			}
			if held {
				return repairRefused(fmt.Sprintf("slot %q became active before it could be dropped: a walsender attached after the check, so a consumer streams through it and nothing was changed — wait for the manager's stop to finish, or POST /lakehouse/cdc/stop", c.mc.CDCSlotName))
			}
		}
		c.logger.Warn("CDC repair: dropped the slot the stopped run left behind",
			slog.String("slot", c.mc.CDCSlotName), slog.String("kind", kind), slog.String("wal_status", obs.walStatus))
	}
	before, err := publishedTables(ctx, srcPool, c.mc.CDCPublicationName)
	if err != nil {
		return err
	}
	if perr := c.prepareSource(ctx); perr != nil {
		return fmt.Errorf("reconcile the publication before the repair: %w", perr)
	}
	after, err := publishedTables(ctx, srcPool, c.mc.CDCPublicationName)
	if err != nil {
		return err
	}
	var added []string
	for _, t := range after {
		if !slices.Contains(before, t) {
			added = append(added, t)
		}
	}
	c.logger.Warn("CDC repair: publication reconciled before the repair",
		slog.String("publication", c.mc.CDCPublicationName), slog.Int("published", len(after)), slog.Any("added", added))
	return nil
}

// slotUnreadRefusal is the begin step's answer when the slot's row could not
// be read before the remnant decision: a refusal, as for a stager state that
// could not be read. An ordinary error is retried, and retries that run out
// end in the repair's cleanup, which terminates the slot's walsender and drops
// the slot without that decision, although a live stager may stream through
// it. The attempt has written nothing when this read fails, so the repair can
// be started again.
func slotUnreadRefusal(slot string, err error) error {
	return repairRefused(fmt.Sprintf("the state of slot %q could not be read (%v): whether it is the stopped run's remnant or a slot a live stager streams through is not known, so the repair stops before a cleanup could drop it; this attempt changed nothing — start the repair again once the source answers", slot, err))
}

// publishedTables lists the tables of a publication, sorted.
func publishedTables(ctx context.Context, pool *pgxpool.Pool, publication string) ([]string, error) {
	rows, err := pool.Query(ctx, "SELECT tablename FROM pg_publication_tables WHERE pubname=$1 ORDER BY tablename", publication)
	if err != nil {
		return nil, fmt.Errorf("list publication tables: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if serr := rows.Scan(&t); serr != nil {
			return nil, serr
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
