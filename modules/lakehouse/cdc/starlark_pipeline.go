// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// starlark_pipeline.go — the pipeline mutations of the CDC script surface (prepare-source, start, resume,
// stop, repair, the slot remnant) with the module-side guards each one keeps.
package cdc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// dropRemnantAllowed is the module-side guard for cdc_drop_slot_remnant: a slot
// is a remnant when PostgreSQL already reports its WAL lost (it can never
// stream again, whatever is attached), or when nothing attends it: no walsender
// holds it and neither the manager nor the stager runs. A slot a walsender
// holds is refused even with no manager, because a consumer still streams
// through it, and so is any slot whose workflows' state could not be read
// (stateErr): an unanswered Describe is never "nothing runs". A healthy,
// attended slot is never dropped by this path. evict says how an allowed slot
// is dropped: a lost slot whatever holds it (its walsender is terminated
// first) but only while it is still lost (evictAndDropLostSlot), so a slot of
// the same name that a new run created after this reading is kept; an
// unattended one only while it is still inactive (dropSlotIfInactive), so a
// consumer that attaches after this reading keeps its slot.
func dropRemnantAllowed(walStatus string, active, managerRunning, stagerRunning bool, stateErr error) (allowed, evict bool, reason string) {
	switch {
	case walStatus == "lost":
		return true, true, "wal_status is lost"
	case stateErr != nil:
		return false, false, fmt.Sprintf("cannot verify that nothing attends the slot (%v): a slot is not dropped on an unknown workflow state", stateErr)
	case active:
		return false, false, fmt.Sprintf("slot is in use (wal_status=%q): a walsender holds it, so a consumer still streams through it; this is not a remnant", walStatus)
	case managerRunning || stagerRunning:
		return false, false, fmt.Sprintf("slot is attended (wal_status=%q, manager running=%t, stager running=%t); stop the pipeline first", walStatus, managerRunning, stagerRunning)
	default:
		return true, false, "no manager is running, no stager is running and no walsender holds the slot"
	}
}

// The statements of evictAndDropLostSlot. Both match the slot only while its
// wal_status is lost, read in the statement that acts on it.
const (
	terminateLostSlotSQL = "SELECT pg_terminate_backend(active_pid) FROM pg_replication_slots WHERE slot_name=$1 AND active AND wal_status='lost'"
	dropLostSlotSQL      = "SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots WHERE slot_name=$1 AND wal_status='lost'"
)

// evictAndDropLostSlot is evictAndDropSlot for a slot the caller read as lost,
// fenced against a replacement: a slot of the same name that a new run created
// after that reading is not lost, so neither statement matches it, its
// walsender is not terminated and it is not dropped. dropped reports that the
// slot is gone (a missing slot counts, as in evictAndDropSlot); otherwise,
// with no error, after is the row of the slot that replaced the lost one.
func evictAndDropLostSlot(ctx context.Context, pool *pgxpool.Pool, slot string) (dropped bool, after slotObs, err error) {
	_, _ = pool.Exec(ctx, terminateLostSlotSQL, slot)
	var lastErr error
	for i := 0; i < 3; i++ {
		_, lastErr = pool.Exec(ctx, dropLostSlotSQL, slot)
		obs, obsErr := slotObservation(ctx, pool, slot)
		if obsErr == nil {
			if gone, replaced := lostDropOutcome(obs); gone || replaced {
				return gone, obs, nil
			}
		} else if lastErr == nil {
			lastErr = obsErr
		}
		select {
		case <-ctx.Done():
			return false, slotObs{}, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("slot %s still present and lost after drop attempts", slot)
	}
	return false, slotObs{}, lastErr
}

// lostDropOutcome reads the slot's row after evictAndDropLostSlot's drop
// statement. A slot that is gone is dropped. One that is present and not lost
// replaced the lost slot, which ends the attempts with nothing dropped. One
// that is still lost was not dropped yet (its walsender has not exited) and
// is tried again.
func lostDropOutcome(after slotObs) (gone, replaced bool) {
	switch {
	case !after.exists:
		return true, false
	case after.walStatus != "lost":
		return false, true
	default:
		return false, false
	}
}

// cdcWorkflowHandle is what the mutating start functions return: the Temporal
// handle when something was started, or the reason nothing was.
type cdcWorkflowHandle struct {
	Started    bool   `json:"started"`
	WorkflowID string `json:"workflow_id"`
	RunID      string `json:"run_id"`
	Refused    string `json:"refused,omitempty"`
	Message    string `json:"message,omitempty"`
	CDCRunID   string `json:"cdc_run_id,omitempty"` // repair: the stopped run being repaired; resume: the run the manager continues
	Epoch      int    `json:"epoch,omitempty"`      // repair: the epoch the repair writes; resume: the run's current epoch
}

type cdcStopResult struct {
	Cancelled       []string `json:"cancelled"`
	StillRunning    []string `json:"still_running"`
	SlotDropped     bool     `json:"slot_dropped"`
	ManifestRemoved bool     `json:"manifest_removed"`
	Refused         string   `json:"refused,omitempty"`
	Warning         string   `json:"warning,omitempty"`
}

type cdcDropSlotResult struct {
	SlotName           string `json:"slot_name"`
	Present            bool   `json:"present"`
	Active             bool   `json:"active"`
	WalStatus          string `json:"wal_status"`
	ManagerRunning     bool   `json:"manager_running"`
	StagerRunning      bool   `json:"stager_running"`
	WorkflowStateError string `json:"workflow_state_error,omitempty"`
	Allowed            bool   `json:"allowed"`
	Reason             string `json:"reason"`
	Dropped            bool   `json:"dropped"`
}

// runningPipelineWorkflows lists the pipeline workflows (stager, applier,
// manager) that are RUNNING for the caller's tenant, failing closed on any
// Describe error, as requireStoppedPipeline does for the routes.
func (mod *Service) runningPipelineWorkflows(ctx context.Context, tc client.Client) ([]string, error) {
	ids, err := mod.cdcPipelinePhysicalIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("resolve pipeline workflow ids: %w", err)
	}
	var running []string
	for _, id := range ids {
		r, werr := cdcWorkflowRunning(ctx, temporalutil.TemporalRuntimeContext{Client: tc}, id)
		if werr != nil {
			return nil, fmt.Errorf("cannot verify workflow state for %s: %w", id, werr)
		}
		if r {
			running = append(running, id)
		}
	}
	return running, nil
}

// startTenantWorkflow starts a CDC workflow under the caller's tenant. A start
// on a workflow id whose execution already runs is an error
// (WorkflowExecutionAlreadyStarted) instead of a handle to that execution, so
// no caller reports an existing run as one it started.
func (mod *Service) startTenantWorkflow(ctx context.Context, tc client.Client, logicalID, workflowName string, args ...any) (client.WorkflowRun, error) {
	return mod.tenantExecutor.Execute(ctx, tc,
		workflowexec.TenantStartRequest{ID: workflowexec.LogicalID(logicalID), Options: client.StartWorkflowOptions{TaskQueue: activity.GetInfo(ctx).TaskQueue, WorkflowExecutionErrorWhenAlreadyStarted: true}},
		workflowName, args...)
}

// alreadyStartedRunID reports whether a start failed because the workflow id
// already has a running execution, and that execution's run id. The start
// functions answer it with started false and the running execution's ids.
func alreadyStartedRunID(err error) (string, bool) {
	var already *serviceerror.WorkflowExecutionAlreadyStarted
	if !errors.As(err, &already) {
		return "", false
	}
	return already.RunId, true
}

func (mod *Service) cdcScriptPrepareSourceActivity(ctx context.Context, _ cdcScriptNoArgs) (*cdcWorkflowHandle, error) {
	if !mod.cfg.CDCEnabled {
		return &cdcWorkflowHandle{Refused: "cdc is not enabled (set cdc_enabled)"}, nil
	}
	tc := activity.GetClient(ctx)
	running, err := mod.runningPipelineWorkflows(ctx, tc)
	if err != nil {
		return nil, err
	}
	if len(running) > 0 {
		return &cdcWorkflowHandle{Refused: fmt.Sprintf("stop the pipeline first: %v is running", running)}, nil
	}
	// The footprint workflow's own guard (a manifest or a slot means a run
	// exists) is checked here as well, so the caller gets the refusal and its
	// reason at once instead of a workflow that fails after its retries.
	refused, err := mod.footprintGuardRefusal(ctx)
	if err != nil {
		return nil, err
	}
	if refused != "" {
		return &cdcWorkflowHandle{Refused: refused}, nil
	}
	we, err := mod.startTenantWorkflow(ctx, tc, cdcPrepareSourceWorkflowID, CDCPrepareSourceWorkflowName)
	if err != nil {
		if runID, already := alreadyStartedRunID(err); already {
			id, rerr := mod.cdcWorkflowPhysicalID(ctx, cdcPrepareSourceWorkflowID)
			if rerr != nil {
				return nil, fmt.Errorf("resolve prepare-source workflow id: %w", rerr)
			}
			return &cdcWorkflowHandle{WorkflowID: id, RunID: runID, Message: "prepare-source already running: nothing was started; watch cdc_status()"}, nil
		}
		return nil, fmt.Errorf("start %s: %w", cdcPrepareSourceWorkflowID, err)
	}
	return &cdcWorkflowHandle{Started: true, WorkflowID: we.GetID(), RunID: we.GetRunID(), Message: "prepare-source started; watch cdc_status()"}, nil
}

// footprintGuardRefusal runs the controller's no-active-run guard against the
// source and returns its message when a run exists (a manifest in the state
// store or the slot on the source); an empty string means the footprint may
// change. Errors reading the state are returned as errors, not refusals.
func (mod *Service) footprintGuardRefusal(ctx context.Context) (string, error) {
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	srcPool, err := ctrl.srcQueryPool(ctx)
	if err != nil {
		return "", fmt.Errorf("source pool: %w", err)
	}
	defer srcPool.Close()
	ctrl.pool = srcPool
	if gerr := ctrl.guardNoActiveRun(ctx); gerr != nil {
		if isFootprintRefusal(gerr) {
			return gerr.Error(), nil
		}
		return "", gerr
	}
	return "", nil
}

// isFootprintRefusal tells the guard's refusals (a run exists) from its read
// errors by the teardown instruction every refusal carries.
func isFootprintRefusal(err error) bool {
	return err != nil && strings.Contains(err.Error(), "full teardown")
}

// resumeRefusal is the module-side guard for cdc_resume. It follows the
// manager's own reconcile branches (cdc_manager.go) and returns an empty string
// only when a manager started now continues the run the manifest describes:
// straight into the watch loop when the seed is complete, or by finishing the
// seed from the run's consistent point. Every other state is refused with what
// a start would do there instead, because that is a different decision: a
// seeded run without a usable slot makes the manager stop again, and a missing
// manifest, or one with neither a complete seed nor a consistent point, is
// bootstrapped from a truncate. A pending repair is continued by cdc_repair,
// which owns that state.
func resumeRefusal(m *cdcManifest, slotExists, slotLost bool) string {
	switch {
	case m == nil:
		return "no run manifest: nothing to resume; a start would bootstrap a new run, which truncates the raw tables"
	case repairPendingManifest(m):
		return fmt.Sprintf("a repair is pending on run %s (epoch %d): continue it with cdc_repair()", m.RunID, m.Epoch)
	case !slotExists:
		return fmt.Sprintf("run %s has no slot on the source: nothing to resume; the choices are a repair (with the stopped-run record) or a teardown and a fresh bootstrap", m.RunID)
	case slotLost:
		return fmt.Sprintf("the slot of run %s reports its WAL lost: nothing to resume; the choices are a repair (with the stopped-run record) or a teardown and a fresh bootstrap", m.RunID)
	case !m.SeedComplete && m.ConsistentLSN == "":
		return fmt.Sprintf("run %s has neither a complete seed nor a consistent point: a start would bootstrap it again, which truncates the raw tables", m.RunID)
	}
	return ""
}

// resumeBlockedByManager answers cdc_resume from the manager's own state,
// before the run's state is judged: a manager that already runs is reported
// with started false, and a state Temporal could not answer refuses the start,
// because an unanswered Describe is never "no manager runs". It returns nil
// when no manager runs.
func resumeBlockedByManager(managerID string, running bool, stateErr error, m *cdcManifest) *cdcWorkflowHandle {
	switch {
	case stateErr != nil:
		return &cdcWorkflowHandle{WorkflowID: managerID, Refused: fmt.Sprintf("cannot verify whether the cdc manager runs (%v): the manager is not started on an unknown workflow state", stateErr)}
	case running:
		h := &cdcWorkflowHandle{WorkflowID: managerID, Message: "cdc manager already running: nothing to resume"}
		if m != nil {
			h.CDCRunID, h.Epoch = m.RunID, m.Epoch
		}
		return h
	default:
		return nil
	}
}

// resumeManagerInput is the manager input of a cdc_resume start: resume-only,
// bound to the run and the repair epoch of the manifest the guard judged.
func resumeManagerInput(m *cdcManifest) cdcManagerInput {
	return cdcManagerInput{ResumeOnly: true, ResumeRunID: m.RunID, ResumeEpoch: m.Epoch}
}

// cdcScriptResumeActivity starts the manager only on a run it will continue
// (resumeRefusal): the manifest and the slot are read here, immediately before
// the start, with the query the manager's own probe uses. The manager is
// started resume-only for that run and epoch (resumeManagerInput): when its
// first probe does not show the run, at that epoch, with a usable slot, as
// after a full stop, a replacement of the run or a slot loss between this read
// and the start, it fails before any cleanup or bootstrap, so the manager
// never continues another run than the one this call returns. Nothing is
// truncated and no slot is created or dropped on this path.
func (mod *Service) cdcScriptResumeActivity(ctx context.Context, _ cdcScriptNoArgs) (*cdcWorkflowHandle, error) {
	if !mod.cfg.CDCEnabled {
		return &cdcWorkflowHandle{Refused: "cdc is not enabled (set cdc_enabled)"}, nil
	}
	m, err := mod.cdcManifest(ctx)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	probe, err := mod.cdcProbeActivity(ctx, cdcNoArgs{})
	if err != nil {
		return nil, fmt.Errorf("probe the slot: %w", err)
	}
	tc := activity.GetClient(ctx)
	// The manager's own state comes first, so a running manager is reported as
	// such whatever the run's state is; the start below refuses a running
	// workflow id as well, for a manager that starts between this read and it.
	managerID, err := mod.cdcWorkflowPhysicalID(ctx, cdcManagerWorkflowID)
	if err != nil {
		return nil, fmt.Errorf("resolve manager workflow id: %w", err)
	}
	running, stateErr := workflowRunning(ctx, tc, managerID)
	if h := resumeBlockedByManager(managerID, running, stateErr, m); h != nil {
		return h, nil
	}
	if refused := resumeRefusal(m, probe.SlotExists, probe.SlotLost); refused != "" {
		return &cdcWorkflowHandle{Refused: refused}, nil
	}
	we, err := mod.startTenantWorkflow(ctx, tc, cdcManagerWorkflowID, CDCManagerWorkflowName, resumeManagerInput(m))
	if err != nil {
		if runID, already := alreadyStartedRunID(err); already {
			return &cdcWorkflowHandle{WorkflowID: managerID, RunID: runID, CDCRunID: m.RunID, Epoch: m.Epoch, Message: "cdc manager already running: nothing to resume"}, nil
		}
		return nil, fmt.Errorf("start cdc-manager: %w", err)
	}
	h := &cdcWorkflowHandle{Started: true, WorkflowID: we.GetID(), RunID: we.GetRunID(), CDCRunID: m.RunID, Epoch: m.Epoch}
	if m.SeedComplete {
		h.Message = fmt.Sprintf("cdc manager running: it continues run %s on its slot (seed complete, so it restarts the consumers and watches); nothing is truncated", m.RunID)
	} else {
		h.Message = fmt.Sprintf("cdc manager running: it finishes the seed of run %s from the run's consistent point, then watches; nothing is truncated", m.RunID)
	}
	mod.logger.Info("cdc manager running (resumed from a script)", "workflow_id", we.GetID(), "run_id", we.GetRunID(), "cdc_run_id", m.RunID, "seed_complete", m.SeedComplete)
	return h, nil
}

func (mod *Service) cdcScriptStartActivity(ctx context.Context, _ cdcScriptNoArgs) (*cdcWorkflowHandle, error) {
	if !mod.cfg.CDCEnabled {
		return &cdcWorkflowHandle{Refused: "cdc is not enabled (set cdc_enabled)"}, nil
	}
	tc := activity.GetClient(ctx)
	we, err := mod.startTenantWorkflow(ctx, tc, cdcManagerWorkflowID, CDCManagerWorkflowName, cdcManagerInput{})
	if err != nil {
		if runID, already := alreadyStartedRunID(err); already {
			id, rerr := mod.cdcWorkflowPhysicalID(ctx, cdcManagerWorkflowID)
			if rerr != nil {
				return nil, fmt.Errorf("resolve manager workflow id: %w", rerr)
			}
			return &cdcWorkflowHandle{WorkflowID: id, RunID: runID, Message: "cdc manager already running: nothing was started"}, nil
		}
		return nil, fmt.Errorf("start cdc-manager: %w", err)
	}
	mod.logger.Info("cdc manager running (started from a script)", "workflow_id", we.GetID(), "run_id", we.GetRunID())
	return &cdcWorkflowHandle{Started: true, WorkflowID: we.GetID(), RunID: we.GetRunID(), Message: "cdc manager running; a fresh bootstrap truncates the raw tables and re-seeds"}, nil
}

// cdcScriptStopActivity is the route's teardown: cancel the consumers and the
// manager, wait (bounded) until all three are stopped, then drop the slot and
// remove the manifest only once the slot is really gone.
func (mod *Service) cdcScriptStopActivity(ctx context.Context, _ cdcScriptNoArgs) (*cdcStopResult, error) {
	if !mod.cfg.CDCEnabled {
		return &cdcStopResult{Refused: "cdc is not enabled (set cdc_enabled); teardown runs before disabling"}, nil
	}
	tc := activity.GetClient(ctx)
	ids, err := mod.cdcPipelinePhysicalIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("resolve pipeline workflow ids: %w", err)
	}
	res := &cdcStopResult{Cancelled: []string{}, StillRunning: []string{}}
	for _, id := range ids {
		cerr := tc.CancelWorkflow(ctx, id, "")
		if cerr == nil {
			res.Cancelled = append(res.Cancelled, id)
			continue
		}
		var notFound *serviceerror.NotFound
		if !errors.As(cerr, &notFound) {
			mod.logger.Warn("cdc stop (script): cancel request failed", "workflow", id, "err", cerr)
		}
	}
	deadline := time.Now().Add(cdcStopWaitMax)
	for {
		still, werr := mod.runningPipelineWorkflows(ctx, tc)
		if werr != nil {
			return nil, werr
		}
		if len(still) == 0 {
			break
		}
		if time.Now().After(deadline) {
			res.StillRunning = still
			res.Warning = "workflows still stopping; slot not dropped; call cdc_stop() again"
			return res, nil
		}
		activity.RecordHeartbeat(ctx, still)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(cdcStopPollInterval):
		}
	}
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	srcPool, perr := ctrl.srcQueryPool(ctx)
	if perr != nil {
		return nil, fmt.Errorf("source pool: %w", perr)
	}
	defer srcPool.Close()
	dropped, cleanupErr := cleanupCDC(ctx, srcPool, mod.cfg.CDCSlotName, mod.logger)
	res.SlotDropped = dropped
	if dropped {
		if cs, cerr := newCDCStore(ctx, mod.cfg); cerr != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("open state store for manifest removal: %w", cerr))
		} else {
			if derr := cs.deleteState(ctx, cdcManifestFile); derr != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("remove manifest: %w", derr))
			} else {
				res.ManifestRemoved = true
			}
			_ = cs.close()
		}
	}
	if cleanupErr != nil {
		res.Warning = cleanupErr.Error() + "; call cdc_stop() again to retry the teardown"
	}
	return res, nil
}

func (mod *Service) cdcScriptRepairActivity(ctx context.Context, _ cdcScriptNoArgs) (*cdcWorkflowHandle, error) {
	if !mod.cfg.CDCEnabled || !mod.cfg.CDCRepairEnabled {
		return &cdcWorkflowHandle{Refused: "cdc slot repair is not enabled (set cdc_repair_enabled, with cdc_enabled)"}, nil
	}
	cs, err := newCDCStore(ctx, mod.cfg)
	if err != nil {
		return nil, fmt.Errorf("open state store: %w", err)
	}
	defer func() { _ = cs.close() }()
	m, err := readManifest(ctx, cs)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	if m != nil && !repairPendingManifest(m) {
		return &cdcWorkflowHandle{Refused: fmt.Sprintf("a run manifest exists (run %s, seed_complete=%v): the pipeline is live or was re-bootstrapped; decide between repair and start before starting anything after a self-stop", m.RunID, m.SeedComplete)}, nil
	}
	rec, err := readStoppedRun(ctx, cs)
	if err != nil {
		return nil, fmt.Errorf("read stopped-run record: %w", err)
	}
	if rec == nil && m == nil {
		return &cdcWorkflowHandle{Refused: "no stopped-run record: only a run the manager stopped on slot loss while cdc_repair_enabled was set can be repaired in place"}, nil
	}
	we, err := mod.startTenantWorkflow(ctx, activity.GetClient(ctx), cdcRepairWorkflowID, CDCRepairWorkflowName, cdcRepairInput{})
	if err != nil {
		if runID, already := alreadyStartedRunID(err); already {
			id, rerr := mod.cdcWorkflowPhysicalID(ctx, cdcRepairWorkflowID)
			if rerr != nil {
				return nil, fmt.Errorf("resolve repair workflow id: %w", rerr)
			}
			return &cdcWorkflowHandle{WorkflowID: id, RunID: runID, Refused: "the cdc manager (or a repair) is running; a repair needs the pipeline the manager stopped on slot loss"}, nil
		}
		return nil, fmt.Errorf("start cdc repair: %w", err)
	}
	h := &cdcWorkflowHandle{Started: true, WorkflowID: we.GetID(), RunID: we.GetRunID()}
	if rec != nil {
		h.CDCRunID, h.Epoch = rec.RunID, rec.Epoch+1
	} else {
		h.CDCRunID, h.Epoch = m.RunID, m.Epoch
	}
	h.Message = fmt.Sprintf("cdc repair started for run %s (epoch %d): a new slot is created, then the manager resumes the seed in repair mode; rows deleted while the slot was missing are not recovered", h.CDCRunID, h.Epoch)
	mod.logger.Warn("cdc repair started (from a script)", "workflow_id", we.GetID(), "run_id", we.GetRunID(), "cdc_run_id", h.CDCRunID, "epoch", h.Epoch)
	return h, nil
}

func (mod *Service) cdcScriptDropSlotRemnantActivity(ctx context.Context, _ cdcScriptNoArgs) (*cdcDropSlotResult, error) {
	managerID, err := mod.cdcWorkflowPhysicalID(ctx, cdcManagerWorkflowID)
	if err != nil {
		return nil, fmt.Errorf("resolve manager workflow id: %w", err)
	}
	stagerID, err := mod.cdcWorkflowPhysicalID(ctx, cdcStagerWorkflowID)
	if err != nil {
		return nil, fmt.Errorf("resolve stager workflow id: %w", err)
	}
	// A guard's reading of the two workflows: a Describe that Temporal could not
	// answer stays an error and refuses the drop below; it is never read as
	// "nothing runs".
	managerRunning, stagerRunning, stateErr := slotAttendants(ctx, activity.GetClient(ctx), managerID, stagerID)
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	srcPool, err := ctrl.srcQueryPool(ctx)
	if err != nil {
		return nil, fmt.Errorf("source pool: %w", err)
	}
	defer srcPool.Close()
	row, err := mod.slotRow(ctx, srcPool)
	if err != nil {
		return nil, err
	}
	res := &cdcDropSlotResult{SlotName: row.SlotName, Present: row.Present, Active: row.Active, WalStatus: row.WalStatus, ManagerRunning: managerRunning, StagerRunning: stagerRunning}
	if stateErr != nil {
		res.WorkflowStateError = stateErr.Error()
	}
	if !row.Present {
		res.Reason = "no slot of that name exists"
		return res, nil
	}
	var evict bool
	res.Allowed, evict, res.Reason = dropRemnantAllowed(row.WalStatus, row.Active, managerRunning, stagerRunning, stateErr)
	if !res.Allowed {
		return res, nil
	}
	if evict {
		// A lost slot: its walsender is terminated and it is dropped, but only
		// while it is still lost. A slot of the same name that is not lost was
		// created after the reading above, so a run may stream through it; it
		// keeps its slot and the call reports a refusal.
		dropped, after, derr := evictAndDropLostSlot(ctx, srcPool, mod.cfg.CDCSlotName)
		if derr != nil {
			return nil, fmt.Errorf("drop slot %s: %w", mod.cfg.CDCSlotName, derr)
		}
		if !dropped {
			res.Allowed, res.Active, res.WalStatus = false, after.active, after.walStatus
			res.Reason = "the lost slot was replaced before it could be dropped: a slot of the same name that is not lost exists now, so a run may stream through it; nothing was dropped"
			return res, nil
		}
		res.Dropped = true
	} else {
		// An unattended slot: no walsender is terminated, and the drop holds
		// only while the slot is still inactive. A consumer that attached after
		// the reading above keeps its slot, and the call reports a refusal.
		dropped, held, derr := dropSlotIfInactive(ctx, srcPool, mod.cfg.CDCSlotName)
		if derr != nil {
			return nil, fmt.Errorf("drop slot %s: %w", mod.cfg.CDCSlotName, derr)
		}
		if held {
			res.Allowed, res.Active = false, true
			res.Reason = "the slot became active before it could be dropped: a walsender attached after the check, so a consumer streams through it; nothing was dropped"
			return res, nil
		}
		res.Dropped = dropped
	}
	mod.logger.Warn("cdc slot remnant dropped (from a script)", "slot", mod.cfg.CDCSlotName, "reason", res.Reason)
	return res, nil
}
