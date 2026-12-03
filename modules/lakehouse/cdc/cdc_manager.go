// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// cdc_manager.go — the eternal CDC reconciler (replaces the separate
// cdc-bootstrap and cdc-watchdog workflows). One loop:
//
//   probe → healthy?  → ensure stager/applier running → watchdog tick → sleep
//         → needs bootstrap (no/lost slot, no manifest)?
//              RO-seed bootstrap:
//                  prepare env → slot + manifest (C = slot ConsistentPoint) →
//                  children (stager drains immediately, early attach) →
//                  wait for the RO replica to replay past C →
//                  seed (chunked reads off the RO at C) → views
//
// Control: POST /cdc/start starts the manager (fixed logical workflow ID that
// the tenant workflow executor scopes per tenant on a multitenant umbrella;
// starting an already-running manager is a no-op). POST /cdc/stop is a FULL teardown done
// OUTSIDE this workflow (cdc_handlers.go): cancel the consumers and the
// manager, wait until all three are stopped, then drop the slot + manifest —
// a stopped pipeline holds NO source-side state. There is deliberately no
// pause/resume: a halted pipeline with a surviving slot retains WAL until the
// watchdog's budget ladder would drop the slot anyway, so pause only defers
// the same teardown + re-seed while endangering the source in the meantime
// (thread 0e722a4e, decision 2026-08-20). If a cheap suspend/resume is ever
// needed, reintroduce it WITH an acknowledged-pause protocol.
//
// Stop-on-slot-loss: once a run has been seeded, a vanished/invalidated slot
// (watchdog breach/lost, or a manual drop) is NOT auto-re-seeded — the manager
// cleans up, cancels the consumers, alerts, and QUITS (the workflow Completes).
// A re-seed is expensive and, after a watchdog breach-drop, would refill the WAL
// the watchdog just shed. An operator re-seeds deliberately with POST /cdc/start
// (a fresh manager). Only the FIRST bootstrap runs unattended.
//
// The RO seed reads a durable standby (cdc_read_only_connection_string), so —
// unlike the old backup-anchored bootstrap — there is no external resource to
// wait hours for and no half-built run to abandon: a failed wait/seed KEEPS the
// slot (the stager holds source retention at ~0) and the outer loop resumes the
// seed, which is idempotent under the dedup views. Dropping the slot would only
// discard the consistent point C and force a needless full re-seed.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

const (
	CDCManagerWorkflowName  = "lakehouse/cdc_manager"
	cdcManagerWorkflowID    = "cdc-manager"
	cdcManagerWatchInterval = 30 * time.Second
	cdcReplicaReplayPoll    = 5 * time.Second
	cdcManagerErrorBackoff  = time.Minute
	cdcManagerMaxIterations = 200 // continue-as-new bound
)

type cdcProbeResult struct {
	ManifestExists bool   `json:"manifest_exists"`
	HasC           bool   `json:"has_c"`
	SeedComplete   bool   `json:"seed_complete"`
	RunID          string `json:"run_id"`
	SlotExists     bool   `json:"slot_exists"`
	SlotLost       bool   `json:"slot_lost"`
	// Epoch is the manifest's repair epoch, zero for a run that was never
	// repaired in place. A result recorded without the field decodes it as
	// zero; only a resume-only manager's first probe reads it.
	Epoch int `json:"epoch,omitempty"`
}

type cdcSlotRecordResult struct {
	RunID    string `json:"run_id"`
	SystemID string `json:"system_id"`
}

// cdcManagerInput wraps the manager's carry-over state (watchdog memory, seed
// latch). One struct rather than loose params: the multitenant dynamic module
// loader only registers workflows shaped
// func(workflow.Context, InputStruct) (*OutputStruct, error) — loose params
// panic at registration (capturingWorker.RegisterWorkflow), which bricks
// tenant config loading for the whole deployment.
type cdcManagerInput struct {
	State      wdState `json:"state"`
	SeededOnce bool    `json:"seeded_once"`
	// ResumeOnly is set by a start that means to continue an existing run
	// (cdc_resume). A manager that then finds nothing to continue, where it
	// would bootstrap a new run, fails before the first bootstrap command
	// (cdcResumeOnlyError). The flag is carried into continue-as-new, so a
	// successor does not bootstrap either: a seed that never completes hands
	// over with SeededOnce false, and a slot lost after that reads as a first
	// bootstrap to a manager without the flag. An input recorded without the
	// field decodes it as false.
	ResumeOnly bool `json:"resume_only,omitempty"`
	// ResumeRunID and ResumeEpoch are the run and the repair epoch a
	// resume-only start read (cdc_resume). While ResumeRunID is set, the first
	// probe that answers must show that run at that epoch with a slot the
	// manager continues on; otherwise the manager fails before the slot-loss
	// cleanup and before any bootstrap command (cdcResumeTargetError). A probe
	// that matches clears both, so a slot lost later takes the regular stop
	// path; they are carried into continue-as-new only while no probe answered.
	ResumeRunID string `json:"resume_run_id,omitempty"`
	ResumeEpoch int    `json:"resume_epoch,omitempty"`
}

// cdcManagerOutput is empty — the manager never completes normally (it
// continues-as-new forever); the type exists to satisfy the dynamic loader's
// required (*OutputStruct, error) return shape.
type cdcManagerOutput struct{}

// cdcManagerWorkflow is the dynamic-loader-compliant wrapper around the
// eternal reconciler.
func (mod *Service) cdcManagerWorkflow(ctx workflow.Context, in cdcManagerInput) (*cdcManagerOutput, error) {
	return nil, mod.cdcManagerRun(ctx, in.State, in.SeededOnce, in.ResumeOnly, in.ResumeRunID, in.ResumeEpoch)
}

// cdcManagerRun is the eternal reconciler. wdState carries the watchdog memory
// across continue-as-new. Stopping is external workflow cancellation (POST
// /cdc/stop) — the loop just exits on ctx cancellation.
func (mod *Service) cdcManagerRun(ctx workflow.Context, state wdState, seededOnce, resumeOnly bool, resumeRunID string, resumeEpoch int) error {
	logger := workflow.GetLogger(ctx)

	ensured := false
	// sleep pauses between reconcile steps; it returns early (and the loop's
	// ctx.Err() check exits) when the workflow is cancelled.
	sleep := func(d time.Duration) {
		if d > 0 {
			_ = workflow.Sleep(ctx, d)
		}
	}
	// ensureChildren starts the stager/applier and reports success only when
	// every child is RUNNING (freshly started or already-started). Any other
	// start error must NOT set the ensure gate (review thread ffe52fa3):
	// swallowing it leaves both consumers absent while the manager believes
	// they exist, until the watchdog eventually drops the slot.
	// ensureChildren reports whether BOTH consumers are confirmed running.
	ensureChildren := func() bool {
		children := []struct{ name, id string }{
			{CDCStagerWorkflowName, cdcStagerWorkflowID},
			{CDCApplierWorkflowName, cdcApplierWorkflowID},
		}
		// The cancel func is deliberately discarded: scope cancel propagates
		// cancellation to child workflows started under it (that is how the
		// SDK cancels children — cancelChildren does it explicitly by ID),
		// and these ABANDON children must outlive this function, the
		// iteration, and the manager run. Do NOT defer-cancel this scope.
		dctx, _ := workflow.NewDisconnectedContext(ctx)
		running := 0
		for _, ch := range children {
			future, cerr := mod.cdcStartConsumer(dctx, ch.name, ch.id)
			if cerr != nil {
				logger.Error("cdc manager: child request rejected", "workflow", ch.name, "err", cerr)
				continue
			}
			if serr := future.GetChildWorkflowExecution().Get(ctx, nil); serr != nil {
				var already *temporal.ChildWorkflowExecutionAlreadyStartedError
				if errors.As(serr, &already) {
					logger.Info("cdc manager: child already running", "workflow", ch.name)
					running++
				} else {
					logger.Error("cdc manager: child failed to start", "workflow", ch.name, "err", serr)
				}
			} else {
				logger.Info("cdc manager: child started", "workflow", ch.name)
				running++
			}
		}
		ensured = running == len(children)
		return ensured
	}
	// cancelChildren request-cancels the stager/applier by ID (they are ABANDON
	// children, so a bare manager return would leave them running). Used on the
	// stop-on-slot-loss path; best-effort — the cancel is durable once requested.
	// The IDs are resolved under the manager's own tenant, so the ID it cancels
	// is the ID it started and never another tenant's consumer.
	cancelChildren := func() {
		for _, id := range []string{cdcStagerWorkflowID, cdcApplierWorkflowID} {
			physicalID, rerr := mod.cdcWorkflowIDInWorkflow(ctx, id)
			if rerr != nil {
				logger.Error("cdc manager: cannot resolve consumer workflow id for cancel", "workflow_id", id, "err", rerr)
				continue
			}
			_ = workflow.RequestCancelExternalWorkflow(ctx, physicalID, "").Get(ctx, nil)
		}
	}

	viewsEnsured := false // re-run views once per manager run (idempotent) — a
	// views failure right after a successful seed must not be skipped forever.

	// tickWatchdog runs one watchdog observation (threading the ladder state)
	// and reports whether the manager should keep looping (false = cancelled).
	tickWatchdog := func() bool {
		res, terr := mod.cdcWatchdogTickFn(ctx, cdcWatchdogTickArgs{State: state}).Get(ctx)
		if terr == nil {
			state = res.State
			return true
		}
		if ctx.Err() != nil || temporal.IsCanceledError(terr) {
			return false
		}
		logger.Warn("cdc manager: watchdog tick failed", "err", terr)
		return true
	}

	for iter := 0; iter < cdcManagerMaxIterations; iter++ {
		if ctx.Err() != nil {
			return nil
		}
		// A bootstrap attempt burns far more history than a watch tick; CAN
		// whenever the server suggests it, not just at the iteration bound.
		if workflow.GetInfo(ctx).GetContinueAsNewSuggested() {
			break
		}

		probe, err := mod.cdcProbeFn(ctx, cdcNoArgs{}).Get(ctx)
		if err != nil {
			if ctx.Err() != nil || temporal.IsCanceledError(err) {
				return nil
			}
			logger.Warn("cdc manager: probe failed", "err", err)
			sleep(cdcManagerErrorBackoff)
			continue
		}

		// A resume-only start names the run and the epoch it read. The first
		// probe that answers must still show that run, at that epoch, with a
		// slot the manager continues on; otherwise the manager fails here,
		// before the slot-loss cleanup below and before any bootstrap command.
		// A probe that matches ends the check: a slot lost after it takes the
		// regular stop path.
		if resumeOnly && resumeRunID != "" {
			if !cdcResumeTargetIntact(resumeRunID, resumeEpoch, probe) {
				logger.Error("cdc manager: started resume-only and its first probe does not show the run it was started for with a usable slot — failing without cleanup or bootstrap",
					"resume_run_id", resumeRunID, "resume_epoch", resumeEpoch, "run_id", probe.RunID, "epoch", probe.Epoch,
					"manifest_exists", probe.ManifestExists, "slot_exists", probe.SlotExists, "slot_lost", probe.SlotLost)
				return cdcResumeTargetError(resumeRunID, resumeEpoch, probe)
			}
			resumeRunID, resumeEpoch = "", 0
		}

		// Once a run has been seeded, treat a vanished/invalidated slot as a STOP,
		// not an auto-re-seed (see the stop-on-slot-loss note up top). Clean up,
		// cancel the consumers, alert, and Complete. Only the first bootstrap
		// (never seeded) proceeds unattended below.
		if probe.SeedComplete {
			seededOnce = true
		}
		if cdcSlotLostAfterSeed(seededOnce, probe) {
			logger.Error("cdc manager: slot lost after a healthy run — STOPPING (no auto-re-seed); "+
				"re-seed with POST /lakehouse/cdc/start",
				"run_id", probe.RunID, "slot_exists", probe.SlotExists, "slot_lost", probe.SlotLost)
			if _, derr := mod.cdcDropSlotFn(ctx, cdcNoArgs{}).Get(ctx); derr != nil {
				logger.Warn("cdc manager: cleanup before quit failed (watchdog/L1 GUC are the backstop)", "err", derr)
			}
			cancelChildren()
			return nil
		}

		// Healthy requires a COMPLETE seed: a bootstrap whose seed activity
		// exhausted its retries leaves manifest+slot+C behind, and without this
		// clause the manager would happily "watch" a pipeline whose Delta tables
		// were never seeded.
		healthy := probe.ManifestExists && probe.SlotExists && !probe.SlotLost && probe.SeedComplete
		switch {
		case healthy:
			if !ensured {
				ensureChildren()
			}
			if !viewsEnsured {
				if _, verr := mod.cdcViewsFn(ctx, cdcNoArgs{}).Get(ctx); verr == nil {
					viewsEnsured = true
				} else {
					logger.Error("cdc manager: views ensure failed; will retry", "err", verr)
				}
			}
			if !tickWatchdog() {
				return nil
			}
			sleep(cdcManagerWatchInterval)

		case probe.ManifestExists && probe.HasC && probe.SlotExists && !probe.SlotLost:
			// Bootstrapped through C but the seed/views never finished (e.g. the
			// seed exhausted its retries on a transient outage). The slot+C pair
			// is still valid, so resume the TAIL only — re-seed (idempotent under
			// the dedup views) after re-confirming the RO has replayed past C; no
			// slot churn. Children first (early-attach parity): the stager should
			// be draining while the seed re-runs.
			logger.Info("cdc manager: resuming incomplete seed", "run_id", probe.RunID)
			if !ensureChildren() {
				logger.Error("cdc manager: consumers not confirmed running — not resuming the seed against an undrained slot")
				sleep(cdcManagerErrorBackoff)
				continue
			}
			if _, werr := mod.cdcWaitReplicaReplayFn(ctx, cdcNoArgs{}).Get(ctx); werr != nil {
				if ctx.Err() != nil || temporal.IsCanceledError(werr) {
					return nil
				}
				logger.Error("cdc manager: wait for RO replay (resume) failed; will retry", "err", werr)
				sleep(cdcManagerErrorBackoff)
				continue
			}
			if _, serr := mod.cdcSeedFn(ctx, cdcNoArgs{}).Get(ctx); serr != nil {
				if ctx.Err() != nil || temporal.IsCanceledError(serr) {
					return nil
				}
				logger.Error("cdc manager: seed resume failed; will retry", "err", serr)
				sleep(cdcManagerErrorBackoff)
				continue
			}
			if _, verr := mod.cdcViewsFn(ctx, cdcNoArgs{}).Get(ctx); verr == nil {
				viewsEnsured = true
			} else {
				logger.Error("cdc manager: views failed", "err", verr)
			}
			logger.Info("cdc manager: seed resume complete")

		default:
			// Needs bootstrap (no/lost slot or no manifest).
			if resumeOnly {
				logger.Error("cdc manager: started resume-only and found no run to continue — failing instead of bootstrapping",
					"manifest_exists", probe.ManifestExists, "has_c", probe.HasC, "slot_exists", probe.SlotExists, "slot_lost", probe.SlotLost)
				return cdcResumeOnlyError(probe)
			}
			viewsEnsured = false
			iter += 40 // a bootstrap attempt is worth ~dozens of ticks of history
			if berr := mod.cdcManagerBootstrap(ctx, ensureChildren); berr != nil {
				if ctx.Err() != nil || temporal.IsCanceledError(berr) {
					return nil
				}
				logger.Error("cdc manager: bootstrap attempt failed; will retry", "err", berr)
				sleep(cdcManagerErrorBackoff)
			}
		}
	}
	// A cancellation landing during the final iteration's sleep exits the loop
	// via the bound, not the loop-top ctx check — continuing-as-new here would
	// launch a fresh, UNCANCELLED run and /stop would have to be re-POSTed.
	if ctx.Err() != nil {
		return nil
	}
	return workflow.NewContinueAsNewError(ctx, CDCManagerWorkflowName,
		cdcManagerInput{State: state, SeededOnce: seededOnce, ResumeOnly: resumeOnly, ResumeRunID: resumeRunID, ResumeEpoch: resumeEpoch})
}

// cdcManagerBootstrap runs one RO-seed bootstrap attempt:
// prepare env → create slot + manifest (C = slot ConsistentPoint) → children
// (early attach) → wait for the RO replica to replay past C → seed → views.
//
// The slot is created before any seed read, so the stager drains + confirms
// from creation onward and source WAL retention stays ~0 throughout. Unlike the
// old backup-anchored bootstrap there is nothing to abandon: on a failed
// wait/seed the slot is KEPT (its C is the durable consistent point) and the
// outer loop resumes the seed — dropping the slot would only discard C and
// force a needless full re-seed. A genuinely lost/breaching slot is the
// watchdog's job; the next probe then STOPS the manager (stop-on-slot-loss)
// rather than auto-re-seeding.
func (mod *Service) cdcManagerBootstrap(ctx workflow.Context, ensureChildren func() bool) error {
	logger := workflow.GetLogger(ctx)

	if _, err := mod.cdcPrepareEnvFn(ctx, cdcNoArgs{}).Get(ctx); err != nil {
		return fmt.Errorf("prepare environment: %w", err)
	}
	if _, err := mod.cdcCreateSlotFn(ctx, cdcNoArgs{}).Get(ctx); err != nil {
		return fmt.Errorf("create slot: %w", err)
	}
	// Early attach: the stager drains + confirms from slot creation onward, so
	// source retention stays ~0 while the RO catches up and we seed. This is
	// a GATE, not best-effort (review 6458222a): proceeding into the replay
	// wait + seed without a confirmed stager leaves the fresh slot undrained
	// for the entire bootstrap — hours at prod scale — with only the L1 GUC
	// watching (the watchdog does not tick during bootstrap). Fail the
	// attempt instead; the outer loop retries with the slot + C kept.
	if !ensureChildren() {
		return fmt.Errorf("stager/applier not confirmed running — refusing to seed against an undrained slot (early-attach gate)")
	}

	// Correctness gate: the seed reads the RO in REPEATABLE READ snapshots that
	// MUST be >= C (= SlotLSN). A snapshot behind C would miss commits in
	// (snapshot, C] that the stream also drops (cFloor = C) — a silent gap.
	if _, err := mod.cdcWaitReplicaReplayFn(ctx, cdcNoArgs{}).Get(ctx); err != nil {
		return fmt.Errorf("wait for RO replica to replay past C: %w", err)
	}
	if _, err := mod.cdcSeedFn(ctx, cdcNoArgs{}).Get(ctx); err != nil {
		return fmt.Errorf("seed from RO replica: %w", err)
	}
	if _, err := mod.cdcViewsFn(ctx, cdcNoArgs{}).Get(ctx); err != nil {
		return fmt.Errorf("views: %w", err)
	}
	logger.Info("cdc manager: bootstrap complete")
	return nil
}

// cdcChildWorkflowOptions are the manager's options for its two consumer
// children: ABANDON so they outlive the manager run (and its continue-as-new),
// ALLOW_DUPLICATE so a consumer that exited can be restarted under the same
// ID. The workflow ID itself is owned by the tenant workflow executor.
func cdcChildWorkflowOptions() workflow.ChildWorkflowOptions {
	return workflow.ChildWorkflowOptions{
		ParentClosePolicy:     enumspb.PARENT_CLOSE_POLICY_ABANDON,
		WorkflowIDReusePolicy: enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE,
	}
}

// cdcStartConsumer dispatches one consumer child (stager or applier) under the
// manager's own tenant. The manager runs tenant-scoped, so the tenant workflow
// executor takes the tenant from the workflow context and scopes the child's
// physical ID the same way it scoped the manager's: on a multitenant umbrella
// each tenant's manager owns its own pair of consumers and cannot attach to or
// cancel another tenant's. In single-tenant mode the executor issues the same
// child command as an unscoped dispatch (raw ID; no tenant memo, search
// attributes, or propagated headers), so in-flight single-tenant managers
// replay deterministically across this change — pinned by
// TestCDCStartConsumerSingleTenantMatchesUnscopedDispatch.
func (mod *Service) cdcStartConsumer(ctx workflow.Context, name, logicalID string) (workflow.ChildWorkflowFuture, error) {
	return mod.tenantExecutor.ExecuteChild(ctx, workflowexec.TenantChildRequest{
		ID:      workflowexec.LogicalID(logicalID),
		Options: cdcChildWorkflowOptions(),
	}, name)
}

// cdcWorkflowIDInWorkflow resolves a CDC workflow's physical ID from inside a
// workflow (the manager addressing its consumers by ID). It is pure computation
// over the tenant identity already in the workflow context — no Temporal
// command — so it is replay-safe; in single-tenant mode it returns the logical
// ID unchanged. It yields the same ID the control surface resolves for the same
// logical ID under the same tenant (cdcWorkflowPhysicalID).
func (mod *Service) cdcWorkflowIDInWorkflow(ctx workflow.Context, logicalID string) (string, error) {
	return mod.tenantExecutor.ResolveIDInWorkflow(ctx, workflowexec.LogicalID(logicalID))
}

// cdcResumeOnlyErrType marks the failure of a resume-only manager that found
// no run to continue.
const cdcResumeOnlyErrType = "cdcResumeOnlyNothingToContinue"

// cdcResumeOnlyError is what a resume-only manager (cdcManagerInput.ResumeOnly)
// fails with where it would bootstrap: the run its caller meant to continue is
// gone, and a bootstrap truncates the raw tables, which that caller did not
// ask for. Non-retryable: a retry would find the same state.
func cdcResumeOnlyError(p *cdcProbeResult) error {
	return temporal.NewNonRetryableApplicationError(fmt.Sprintf(
		"cdc manager was started resume-only and found no run to continue (manifest=%t, consistent point=%t, slot=%t, slot lost=%t): it does not bootstrap a new run; a full start (POST /lakehouse/cdc/start) does",
		p.ManifestExists, p.HasC, p.SlotExists, p.SlotLost), cdcResumeOnlyErrType, nil)
}

// cdcResumeTargetIntact reports whether a probe shows the run a resume-only
// start read in a state the manager continues without cleanup or bootstrap:
// the manifest of that run at that repair epoch, a slot that exists and is
// not lost, and a complete seed or a consistent point to finish it from.
// These are the states the guard of cdc_resume allows (resumeRefusal). A
// manifest of another run, or of the same run after a repair, is a different
// run to continue than the one the start reported to its caller.
func cdcResumeTargetIntact(runID string, epoch int, p *cdcProbeResult) bool {
	return p.ManifestExists && p.RunID == runID && p.Epoch == epoch && p.SlotExists && !p.SlotLost && (p.SeedComplete || p.HasC)
}

// cdcResumeTargetError is what a resume-only manager fails with when its first
// probe does not show the run it was started for (cdcManagerInput.ResumeRunID,
// ResumeEpoch) with a usable slot: the run was torn down, replaced or
// repaired, or its slot was lost, after the start read it. The manager has
// changed nothing before it, so the slot and the manifest are as the probe
// found them. Non-retryable: a retry would find the same state.
func cdcResumeTargetError(runID string, epoch int, p *cdcProbeResult) error {
	return temporal.NewNonRetryableApplicationError(fmt.Sprintf(
		"cdc manager was started resume-only for run %s (epoch %d) and its first probe does not show that run with a usable slot (manifest=%t, run=%q, epoch=%d, seed complete=%t, consistent point=%t, slot=%t, slot lost=%t): it drops nothing and does not bootstrap; read the state again before the next start",
		runID, epoch, p.ManifestExists, p.RunID, p.Epoch, p.SeedComplete, p.HasC, p.SlotExists, p.SlotLost), cdcResumeOnlyErrType, nil)
}

// cdcSlotLostAfterSeed reports whether a previously-seeded run has lost its slot
// (gone, or invalidated to wal_status='lost') and should STOP rather than
// auto-re-seed. Before the first successful seed (seededOnce=false) a missing
// slot is just the initial bootstrap, so it returns false.
func cdcSlotLostAfterSeed(seededOnce bool, p *cdcProbeResult) bool {
	return seededOnce && (!p.SlotExists || p.SlotLost)
}

// --- manager-support activities -----------------------------------------------

// cdcProbeActivity reports the reconcile inputs: manifest + slot state, so the
// workflow code stays deterministic.
func (mod *Service) cdcProbeActivity(ctx context.Context, _ cdcNoArgs) (*cdcProbeResult, error) {
	res := &cdcProbeResult{}
	m, err := mod.cdcManifest(ctx)
	if err != nil {
		return nil, err
	}
	if m != nil {
		res.ManifestExists = true
		res.HasC = m.ConsistentLSN != ""
		res.SeedComplete = m.SeedComplete
		res.RunID = m.RunID
		res.Epoch = m.Epoch
	}
	pool, err := mod.cdcQueryPool(ctx)
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	var walStatus string
	qerr := pool.QueryRow(ctx,
		"SELECT coalesce(wal_status,'') FROM pg_replication_slots WHERE slot_name=$1", mod.cfg.CDCSlotName).
		Scan(&walStatus)
	switch {
	case qerr == nil:
		res.SlotExists = true
		res.SlotLost = walStatus == "lost"
	case errors.Is(qerr, pgx.ErrNoRows):
		// slot absent
	default:
		return nil, qerr
	}
	return res, nil
}

func (mod *Service) cdcPrepareEnvActivity(ctx context.Context, _ cdcNoArgs) (*cdcNoResult, error) {
	stop := startActivityHeartbeat(ctx)
	defer stop()
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	if err := ctrl.prepareEnvironment(ctx); err != nil {
		return nil, err
	}
	return &cdcNoResult{}, nil
}

func (mod *Service) cdcCreateSlotActivity(ctx context.Context, _ cdcNoArgs) (*cdcSlotRecordResult, error) {
	// Heartbeat + WaitForCancellation (service.go) are BOTH load-bearing here:
	// this activity MUTATES the source (slot + manifest). Heartbeat delivers
	// the cancellation to the body (throttled to ~60-90s); WaitForCancellation
	// keeps the manager workflow RUNNING until the body actually exits, so
	// /stop's "all workflows stopped" gate cannot pass while a create is still
	// in flight — otherwise a zombie attempt could re-create the slot and
	// manifest AFTER /stop's teardown dropped them (an unwatched WAL-retaining
	// orphan behind a success reply).
	stop := startActivityHeartbeat(ctx)
	defer stop()
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	m, err := ctrl.createSlotAndRecord(ctx)
	if err != nil {
		return nil, err
	}
	return &cdcSlotRecordResult{RunID: m.RunID, SystemID: m.SystemID}, nil
}

// cdcWaitReplicaReplayActivity blocks until the RO replica has replayed WAL past
// the slot's consistent point C (recorded as consistent_lsn). The seed reads the RO in REPEATABLE
// READ snapshots that MUST be >= C: a snapshot behind C would miss commits in
// (snapshot, C] that the stream also drops (cFloor = C), leaving a silent gap.
// pg_last_wal_replay_lsn() is non-NULL only on a standby, so a primary (or a
// mispointed RO DSN) is rejected outright rather than waited on forever.
func (mod *Service) cdcWaitReplicaReplayActivity(ctx context.Context, _ cdcNoArgs) (*cdcNoResult, error) {
	stop := startActivityHeartbeat(ctx)
	defer stop()

	m, err := mod.cdcManifest(ctx)
	if err != nil {
		return nil, fmt.Errorf("load manifest: %w", err)
	}
	if m == nil || m.ConsistentLSN == "" {
		return nil, fmt.Errorf("no consistent point (C) recorded; cannot wait for replica replay")
	}

	if err = validateReplicationDSN(mod.cfg.CDCReadOnlyConnString, mod.cfg.CDCAllowedSourceHosts); err != nil {
		return nil, fmt.Errorf("RO seed DSN guardrail: %w", err)
	}
	pool, err := pgxpool.New(ctx, queryDSN(mod.cfg.CDCReadOnlyConnString))
	if err != nil {
		return nil, fmt.Errorf("RO replica pool: %w", err)
	}
	defer pool.Close()

	for {
		var inRecovery, caughtUp bool
		var sysID string
		if qerr := pool.QueryRow(ctx,
			`SELECT pg_is_in_recovery(),
			        (SELECT system_identifier::text FROM pg_control_system()),
			        coalesce(pg_last_wal_replay_lsn() >= $1::pg_lsn, false)`,
			m.ConsistentLSN).Scan(&inRecovery, &sysID, &caughtUp); qerr != nil {
			return nil, fmt.Errorf("query replica replay position: %w", qerr)
		}
		if !inRecovery {
			return nil, fmt.Errorf("cdc_read_only_connection_string target is not a standby "+
				"(pg_is_in_recovery=false); refusing to seed off a primary at C=%s", m.ConsistentLSN)
		}
		// A standby of ANOTHER cluster can satisfy a purely numeric LSN check
		// (review thread 162f2d14): the identity must match the manifest's.
		// Empty manifest SystemID = legacy run recorded before the identity
		// existed; the per-chunk seed assertion still applies its own checks.
		if m.SystemID != "" && sysID != m.SystemID {
			return nil, fmt.Errorf("RO replica belongs to cluster %s but the manifest records %s — cdc_read_only_connection_string points at a different PostgreSQL cluster; refusing", sysID, m.SystemID)
		}
		if caughtUp {
			mod.logger.Info("cdc: RO replica replayed past C", "C", m.ConsistentLSN)
			return &cdcNoResult{}, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(cdcReplicaReplayPoll):
		}
	}
}

func (mod *Service) cdcDropSlotActivity(ctx context.Context, _ cdcNoArgs) (*cdcNoResult, error) {
	// Heartbeat delivers cancellation; WaitForCancellation (service.go) makes
	// the workflow wait for the body — a zombie drop racing a subsequent
	// /start could otherwise drop the fresh run's slot (see
	// cdcCreateSlotActivity for the full rationale).
	stop := startActivityHeartbeat(ctx)
	defer stop()
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	if err := ctrl.dropSlotAndManifest(ctx); err != nil {
		return nil, err
	}
	return &cdcNoResult{}, nil
}
