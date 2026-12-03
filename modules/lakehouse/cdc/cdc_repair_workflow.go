// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// cdc_repair_workflow.go — the manual repair path: POST /lakehouse/cdc/repair
// starts the lakehouse/cdc_repair workflow, which runs ONE begin activity
// (cdc_repair_control.go: record → Delta environment → checkpoints → new
// slot → new manifest for the same run) and then hands the pipeline to the
// ordinary manager, whose first probe finds manifest + C + slot with the seed
// incomplete and takes its existing resume-seed path: children (the stager
// attaches to the new slot and drains it, the applier floors on the run's
// first C), wait for the replica, seed — in repair mode, because the
// manifest says so — then views. Nothing in cdc_manager.go changes.
//
// The hand-off is a continue-as-new INTO the manager's workflow type under
// the manager's own workflow ID (the repair workflow is started with the
// manager's logical ID), not an ABANDON child under a separate ID. Temporal's
// workflow-ID uniqueness is then the lock the repair needs: a POST /start
// while the begin step runs is "already running" instead of a fresh
// bootstrap racing the repair — the fresh bootstrap's TRUNCATE followed by
// the repair's manifest would leave Delta holding only the re-read window
// (silent loss) — and POST /stop, which cancels the manager's ID, reaches the
// repair too and is answered by the cleanup below. /status shows the repair
// as cdc-manager=Running.
//
// Gated end to end by cdc_repair_enabled: without it the route reports the
// feature absent and no hook in the pipeline fires. Manual only — there is no
// unattended mode, rate limit or failure cap; the operator decides.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"go.temporal.io/sdk/activity"

	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

const (
	CDCRepairWorkflowName = "lakehouse/cdc_repair"

	// cdcRepairWorkflowID is the manager's logical ID on purpose (see the
	// file comment): the repair IS the manager's next incarnation, and
	// sharing the ID makes /start a no-op and /stop a cancel while it runs.
	cdcRepairWorkflowID = cdcManagerWorkflowID

	// cdcRepairRefusedErrType marks a begin-step refusal: a precondition
	// failed before anything was created on the source, so the workflow
	// fails without running the cleanup and the activity is not retried.
	cdcRepairRefusedErrType = "cdcRepairRefused"
)

// cdcRepairInput / cdcRepairOutput are the dynamic-loader-compliant payloads
// (func(workflow.Context, InputStruct) (*OutputStruct, error)); both empty —
// the repair reads everything from the state store.
type (
	cdcRepairInput  struct{}
	cdcRepairOutput struct{}
)

// cdcRepairBeginResult reports what the begin step wrote, for the log.
type cdcRepairBeginResult struct {
	RunID         string `json:"run_id"`
	Epoch         int    `json:"epoch"`
	ConsistentLSN string `json:"consistent_lsn"`
}

// repairRefused builds the non-retryable refusal the begin step returns when a
// precondition fails (no record, a manifest exists, a stale record, a
// changed source or slot name).
func repairRefused(msg string) error {
	return temporal.NewNonRetryableApplicationError(msg, cdcRepairRefusedErrType, nil)
}

// cdcRepairRefused reports whether an activity error is a begin-step refusal.
func cdcRepairRefused(err error) bool {
	var app *temporal.ApplicationError
	return errors.As(err, &app) && app.Type() == cdcRepairRefusedErrType
}

// registerCDCRepair registers the repair workflow and its two activities on
// the worker (called from NewService under cdc_enabled, flag or no flag: a
// repair in flight when the flag is switched off must still find its
// workflow type). The begin activity heartbeats and waits for cancellation
// like cdc_create_slot — it mutates the source — and the cleanup like
// cdc_drop_slot.
func (mod *Service) registerCDCRepair(w worker.Worker) {
	mod.cdcRepairBeginFn = temporalutil.RegisterActivity(
		w, "lakehouse", "cdc_repair_begin", mod.cdcRepairBeginActivity,
		temporalutil.Timeout{StartToClose: 30 * time.Minute, HeartbeatTimeout: 2 * time.Minute},
		temporalutil.WithActivityRetryPolicy(cdcBootstrapRetryPolicy),
		cdcWaitForCancellation,
	)
	mod.cdcRepairCleanupFn = temporalutil.RegisterActivity(
		w, "lakehouse", "cdc_repair_cleanup", mod.cdcRepairCleanupActivity,
		temporalutil.Timeout{StartToClose: 5 * time.Minute, HeartbeatTimeout: 2 * time.Minute},
		temporalutil.WithActivityRetryPolicy(cdcBootstrapRetryPolicy),
		cdcWaitForCancellation,
	)
	w.RegisterWorkflow(CDCRepairWorkflowName, mod.cdcRepairWorkflow)
}

// cdcRepairWorkflow: begin, then continue as the manager. A refused begin
// (nothing created) fails the workflow as is; any other failure — retries
// exhausted, or cancellation by POST /stop — runs the cleanup on a
// disconnected context so no slot is left retaining WAL and the stopped-run
// record is back for a retry of the route.
func (mod *Service) cdcRepairWorkflow(ctx workflow.Context, _ cdcRepairInput) (*cdcRepairOutput, error) {
	logger := workflow.GetLogger(ctx)
	res, err := mod.cdcRepairBeginFn(ctx, cdcNoArgs{}).Get(ctx)
	if err != nil {
		if cdcRepairRefused(err) {
			logger.Error("cdc repair: refused — nothing was changed", "err", err)
			return nil, fmt.Errorf("cdc repair refused: %w", err)
		}
		dctx, _ := workflow.NewDisconnectedContext(ctx)
		if _, cerr := mod.cdcRepairCleanupFn(dctx, cdcNoArgs{}).Get(dctx); cerr != nil {
			logger.Error("cdc repair: cleanup after a failed begin step FAILED — a replication slot may be retaining WAL; POST /lakehouse/cdc/stop drops it (the source's max_slot_wal_keep_size is the backstop)", "err", cerr)
		}
		if ctx.Err() != nil || temporal.IsCanceledError(err) {
			logger.Info("cdc repair: cancelled; slot dropped, run record kept for a later repair")
			return nil, nil
		}
		return nil, fmt.Errorf("cdc repair begin: %w", err)
	}
	if ctx.Err() != nil {
		// Cancelled (POST /stop) between the begin step's success and the
		// hand-off: a continue-as-new here would launch a manager nobody
		// cancelled. Undo the begin step instead — slot dropped, pending
		// manifest removed, record restored — and finish as cancelled.
		dctx, _ := workflow.NewDisconnectedContext(ctx)
		if _, cerr := mod.cdcRepairCleanupFn(dctx, cdcNoArgs{}).Get(dctx); cerr != nil {
			logger.Error("cdc repair: cleanup after a cancelled hand-off FAILED — a replication slot may be retaining WAL; POST /lakehouse/cdc/stop drops it", "err", cerr)
		}
		logger.Info("cdc repair: cancelled after the begin step; slot dropped, run record restored for a later repair")
		return nil, nil
	}
	logger.Info("cdc repair: slot recreated and run record written — continuing as the manager, which resumes the seed in repair mode",
		"run_id", res.RunID, "epoch", res.Epoch, "C", res.ConsistentLSN)
	// SeededOnce is latched: the manager derives it from probe.SeedComplete,
	// which stays false for the whole repair seed, so without the latch a
	// second slot loss during the seed would read as a first bootstrap
	// (truncate + full seed + superseded-run GC) instead of a self-stop that
	// writes the stopped-run record again.
	return nil, workflow.NewContinueAsNewError(ctx, CDCManagerWorkflowName, cdcManagerInput{SeededOnce: true})
}

// cdcRepairBeginActivity runs the begin step. Heartbeat + WaitForCancellation
// (registerCDCRepair) are both load-bearing, as for cdc_create_slot: the step
// mutates the source (slot + manifest), and /stop's "all workflows stopped"
// gate must not pass while it is still in flight.
func (mod *Service) cdcRepairBeginActivity(ctx context.Context, _ cdcNoArgs) (*cdcRepairBeginResult, error) {
	stop := startActivityHeartbeat(ctx)
	defer stop()
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	// The cdc-stager's state, for the begin step's remnant check: a slot a live
	// stager holds refuses the repair; the begin step cannot read "manager
	// running" itself because it runs under the manager's workflow id. A state
	// that could not be read is carried as an error, never as "not running".
	ctrl.stagerRunning, ctrl.stagerStateErr = mod.repairStagerRunning(ctx, activity.GetClient(ctx))
	m, err := ctrl.repairBegin(ctx)
	if err != nil {
		return nil, err
	}
	return &cdcRepairBeginResult{RunID: m.RunID, Epoch: m.Epoch, ConsistentLSN: m.ConsistentLSN}, nil
}

// repairStagerRunning reads whether the cdc-stager workflow runs. Every
// failure to answer is an error: the workflow id that could not be resolved, a
// missing client, a Describe that failed. Only an execution Temporal does not
// know is "not running" (workflowRunning).
func (mod *Service) repairStagerRunning(ctx context.Context, tc workflowDescriber) (bool, error) {
	id, err := mod.cdcWorkflowPhysicalID(ctx, cdcStagerWorkflowID)
	if err != nil {
		return false, fmt.Errorf("resolve the cdc-stager workflow id: %w", err)
	}
	return workflowRunning(ctx, tc, id)
}

func (mod *Service) cdcRepairCleanupActivity(ctx context.Context, _ cdcNoArgs) (*cdcNoResult, error) {
	stop := startActivityHeartbeat(ctx)
	defer stop()
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	if err := ctrl.repairCleanup(ctx); err != nil {
		return nil, err
	}
	return &cdcNoResult{}, nil
}

// handleCDCRepair starts the repair of the run the manager stopped on slot
// loss. The checks here give the operator a direct answer; the begin step
// re-validates every one of them under the workflow-ID lock.
func (mod *Service) handleCDCRepair(w http.ResponseWriter, r *http.Request) {
	if !mod.cfg.CDCEnabled || !mod.cfg.CDCRepairEnabled {
		http.Error(w, "cdc slot repair is not enabled (set cdc_repair_enabled, with cdc_enabled)", http.StatusNotFound)
		return
	}
	rt, ok := temporalutil.WorkflowDispatchContextFromContext(r.Context())
	if !ok {
		http.Error(w, "temporal dispatch context missing", http.StatusInternalServerError)
		return
	}
	// Per-request store, closed here — no Service-level sharing (every store's lifetime is owned by exactly one caller).
	cs, err := newCDCStore(r.Context(), mod.cfg)
	if err != nil {
		http.Error(w, "open state store: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer func() { _ = cs.close() }()
	m, err := readManifest(r.Context(), cs)
	if err != nil {
		http.Error(w, "read manifest: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if m != nil && !repairPendingManifest(m) {
		http.Error(w, fmt.Sprintf("a run manifest exists (run %s, seed_complete=%v): the pipeline is live, or was re-bootstrapped with POST /lakehouse/cdc/start — whose superseded-run GC removes the stopped run's change-log namespace (xid watermark, staged segments), so that run is no longer repairable; POST /lakehouse/cdc/stop tears the current run down. Decide between /repair and /start BEFORE starting anything after a self-stop.", m.RunID, m.SeedComplete), http.StatusConflict)
		return
	}
	rec, err := readStoppedRun(r.Context(), cs)
	if err != nil {
		http.Error(w, "read stopped-run record: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if rec == nil && m == nil {
		http.Error(w, "no stopped-run record: only a run the manager stopped on slot loss while cdc_repair_enabled was set can be repaired in place (POST /lakehouse/cdc/stop removes nothing repairable; POST /lakehouse/cdc/start bootstraps fresh)", http.StatusConflict)
		return
	}
	we, err := mod.tenantExecutor.Execute(r.Context(), rt.Client,
		workflowexec.TenantStartRequest{ID: workflowexec.LogicalID(cdcRepairWorkflowID), Options: client.StartWorkflowOptions{TaskQueue: rt.TaskQueue}},
		CDCRepairWorkflowName, cdcRepairInput{})
	if err != nil {
		var already *serviceerror.WorkflowExecutionAlreadyStarted
		if errors.As(err, &already) {
			http.Error(w, "the cdc manager (or a repair) is running — a repair needs the pipeline the manager stopped on slot loss; watch GET /lakehouse/cdc/status", http.StatusConflict)
			return
		}
		http.Error(w, "start cdc repair: "+err.Error(), http.StatusInternalServerError)
		return
	}
	runID, epoch := "", 0
	if rec != nil {
		runID, epoch = rec.RunID, rec.Epoch
	} else {
		runID, epoch = m.RunID, m.Epoch-1 // resuming a begin step that already wrote its manifest
	}
	mod.logger.Warn("cdc repair started", slog.String("workflow_id", we.GetID()), slog.String("run_id", we.GetRunID()),
		slog.String("cdc_run_id", runID), slog.Int("epoch", epoch+1))
	fmt.Fprintf(w, "cdc repair started for run %s (epoch %d → %d): workflow_id=%s run_id=%s — a new slot is created, then the manager resumes the seed in repair mode (inserts and updates since the watermark are recovered; rows deleted while the slot was missing are NOT). Watch GET /lakehouse/cdc/status.\n",
		runID, epoch, epoch+1, we.GetID(), we.GetRunID())
}
