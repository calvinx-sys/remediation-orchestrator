// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dpurecovery"
)

const (
	dpuRecoveryObserverName        = "nico/dpu-recovery-observer"
	dpuRecoverySampleByteLimit     = 256 * 1024
	dpuRecoveryCheckpointByteLimit = 512 * 1024
	dpuRecoveryArgsByteLimit       = 64 * 1024

	dpuRecoveryReleasePendingErrorType = "DpuRecoveryReleasePending"
)

// Only the read-only child rolls over. The parent remains the claim owner, so
// no database ownership handoff or additional attempt reservation is needed.
type dpuRecoveryCheckpoint struct {
	Args            DpuRecoveryArgs
	Owner           workflow.Execution
	IncidentStarted time.Time
	Started         time.Time
	Deadline        time.Time
	Result          *dpurecovery.Result
	Progress        dpuRecoveryProgress
	Failures        int
	LastReason      string
}

type dpuRecoveryProgress struct {
	Down, Pending                            map[string]bool
	FirstHealthy, LastHealthy, HealthResetAt time.Time
	CoreTimes, ReportTimes                   map[string]time.Time
}

type dpuRecoveryObservation struct {
	Result  *dpurecovery.Result
	Outcome dpuRecoveryOutcome
}

func checkpointProgress(t *dpuRecoveryTracker) dpuRecoveryProgress {
	return dpuRecoveryProgress{
		Down: t.down, Pending: t.pending, FirstHealthy: t.firstHealthy, LastHealthy: t.lastHealthy,
		HealthResetAt: t.healthResetAt, CoreTimes: t.coreTimes, ReportTimes: t.reportTimes,
	}
}

func (p dpuRecoveryProgress) restore() *dpuRecoveryTracker {
	return &dpuRecoveryTracker{
		down: p.Down, pending: p.Pending, firstHealthy: p.FirstHealthy, lastHealthy: p.LastHealthy,
		healthResetAt: p.HealthResetAt, coreTimes: p.CoreTimes, reportTimes: p.ReportTimes,
	}
}

func newDpuRecoveryCheckpoint(ctx workflow.Context, args DpuRecoveryArgs) dpuRecoveryCheckpoint {
	info := workflow.GetInfo(ctx)
	started := workflow.Now(ctx)
	return dpuRecoveryCheckpoint{
		Args: args, Owner: info.WorkflowExecution, Started: started,
		IncidentStarted: info.WorkflowStartTime, Deadline: info.WorkflowStartTime.Add(args.Policy.Timeout),
		LastReason: "no_observation",
		Result: &dpurecovery.Result{
			Action: args.Action, DataHall: args.DataHall, SiteID: args.SiteID,
			HostMachineID: args.HostMachineID, DpuMachineIDs: slices.Clone(args.DpuMachineIDs),
			IncidentKey: args.IncidentKey, WorkflowID: info.WorkflowExecution.ID,
			RunID: info.WorkflowExecution.RunID, StartedAt: started,
		},
	}
}

func (s dpuRecoveryCheckpoint) validateCheckpoint(ctx workflow.Context) error {
	if err := s.Args.validate(); err != nil {
		return err
	}
	parent := workflow.GetInfo(ctx).ParentWorkflowExecution
	if parent == nil || *parent != s.Owner {
		return fmt.Errorf("recovery continuation requires its original parent claim owner")
	}
	if s.Result == nil || s.Result.Recovered || s.Result.WorkflowID != s.Owner.ID || s.Result.RunID != s.Owner.RunID ||
		s.Result.HostMachineID != s.Args.HostMachineID || s.Result.DataHall != s.Args.DataHall || s.Result.SiteID != s.Args.SiteID ||
		s.Result.IncidentKey != s.Args.IncidentKey || s.Result.Action != s.Args.Action ||
		!slices.Equal(s.Result.DpuMachineIDs, s.Args.DpuMachineIDs) || !s.Result.StartedAt.Equal(s.Started) {
		return fmt.Errorf("recovery checkpoint identity mismatch")
	}
	if s.IncidentStarted.IsZero() || s.Started.Before(s.IncidentStarted) ||
		!s.Deadline.Equal(s.IncidentStarted.Add(s.Args.Policy.Timeout)) || s.Failures < 0 || s.Failures >= s.Args.Policy.MaxReadFailures {
		return fmt.Errorf("invalid recovery checkpoint deadline or failure budget")
	}
	if r := s.Args.FirmwareRequest; r != nil && (r.WorkflowID != s.Owner.ID || r.RunID != s.Owner.RunID) {
		return fmt.Errorf("firmware receipt belongs to a different claim owner")
	}
	encoded, err := json.Marshal(s)
	if err != nil || len(encoded) > dpuRecoveryCheckpointByteLimit {
		return fmt.Errorf("recovery checkpoint exceeds its byte budget")
	}
	return nil
}

func (m *Module) dpuRecoveryObserver(ctx workflow.Context, state dpuRecoveryCheckpoint) (*dpuRecoveryObservation, error) {
	if err := state.validateCheckpoint(ctx); err != nil {
		return nil, err
	}
	outcome := dpuRecoveryEscalated
	result, err := m.observeDpuRecovery(ctx, state, true, &outcome)
	if err != nil {
		return nil, err
	}
	return &dpuRecoveryObservation{Result: result, Outcome: outcome}, nil
}
