// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// starlark_status.go — the status observations of the CDC script surface: the status snapshot
// (workflows, pending activities, a blocked stream, the manifest and the stopped-run record), a guard's reading of
// one workflow, and the slot's row.
package cdc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
)

// cdcStatusSnapshot is what the status route prints and what cdc_status
// returns: the pipeline's workflow states, the run manifest and the stopped-run
// record (repair bookkeeping), read for the caller's tenant.
type cdcStatusSnapshot struct {
	CDCEnabled              bool                            `json:"cdc_enabled"`
	AllTables               bool                            `json:"all_tables"`
	RepairEnabled           bool                            `json:"repair_enabled"`
	AgenticWorkflowsEnabled bool                            `json:"agentic_workflows_enabled"`
	SlotName                string                          `json:"slot_name"`
	Publication             string                          `json:"publication"`
	Workflows               map[string]string               `json:"workflows"`          // logical label -> Temporal status, NotFound or Unknown(err)
	WorkflowIDs             map[string]string               `json:"workflow_ids"`       // logical label -> physical (tenant-scoped) id
	PendingActivities       map[string][]cdcPendingActivity `json:"pending_activities"` // logical label -> what the workflow waits on: attempts, last failure
	ManagerRunning          bool                            `json:"manager_running"`
	StreamBlocked           *cdcStreamBlocked               `json:"stream_blocked,omitempty"` // a fault no retry passes (a source TRUNCATE), read from the pending activities
	Manifest                *cdcManifestSummary             `json:"manifest,omitempty"`
	StoppedRun              *cdcStoppedRunSummary           `json:"stopped_run,omitempty"`
	StateStoreErr           string                          `json:"state_store_error,omitempty"` // the manifest and record could not be read
}

type cdcManifestSummary struct {
	RunID         string `json:"run_id"`
	ConsistentLSN string `json:"consistent_lsn"`
	SeedComplete  bool   `json:"seed_complete"`
	Epoch         int    `json:"epoch"`
	RepairPending bool   `json:"repair_pending"`
	SavedAt       string `json:"saved_at"`
}

type cdcStoppedRunSummary struct {
	RunID     string `json:"run_id"`
	Epoch     int    `json:"epoch"`
	SlotName  string `json:"slot_name"`
	StoppedAt string `json:"stopped_at"`
}

// cdcPendingActivity is one activity a pipeline workflow is waiting on, as
// Temporal describes it: the attempt it is on, the text of its last failure and
// how long ago it was scheduled, last started and last heard from. A workflow
// reads Running while its activity fails and retries for hours; these fields
// are where that shows (a stager on attempt 14 with "i/o timeout" is a stall,
// not a healthy stream). The *_ago_seconds fields are seconds before now: -1
// when Temporal has no such time (an activity that never started has no
// start or heartbeat), and a negative scheduled age for a retrying activity
// is the backoff — its next attempt is that many seconds in the future. Read
// an entry by its State: Scheduled on attempt > 1 is retrying now; Started
// with a recent heartbeat works now whatever its attempt count, and its
// LastFailure is the previous attempt's text (Temporal keeps it while the
// current attempt runs), so after a fault clears the consumers carry the old
// text until the activity completes. LastFailureTimeout names the kind when
// that failure was one of Temporal's own timeouts: "Heartbeat" is a worker
// that stopped reporting (a restart or a reschedule moves the activity to
// another worker with one such failure), which is not the activity's code
// failing.
type cdcPendingActivity struct {
	Activity                string `json:"activity"`
	State                   string `json:"state"`
	Attempt                 int32  `json:"attempt"`
	MaximumAttempts         int32  `json:"maximum_attempts"`
	LastFailure             string `json:"last_failure,omitempty"`
	LastFailureTimeout      string `json:"last_failure_timeout,omitempty"`
	ScheduledAgoSeconds     int64  `json:"scheduled_ago_seconds"`
	LastStartedAgoSeconds   int64  `json:"last_started_ago_seconds"`
	LastHeartbeatAgoSeconds int64  `json:"last_heartbeat_ago_seconds"`
	LastWorker              string `json:"last_worker,omitempty"`
}

// cdcSourceTruncateMarker opens the stager's error for a TRUNCATE on a published
// table (cdc_decode.go). The slot keeps the TRUNCATE at its confirmed position,
// so every later attempt reads it again and fails the same way: unlike any other
// failure text, this one stays true until the slot is dropped. The status
// snapshot looks for it, so the text is one constant.
const cdcSourceTruncateMarker = "source TRUNCATE reached the slot"

// cdcBlockSourceTruncate is the reason a snapshot gives for that state.
const cdcBlockSourceTruncate = "source_truncate"

// cdcStreamBlocked names a fault that no retry passes, so a consumer can read
// it as a fact instead of interpreting a failure text: which workflow fails,
// on which attempt, and why. A stop and a fresh start (a re-seed, which reads
// the truncated state) is the way out of a source TRUNCATE.
type cdcStreamBlocked struct {
	Reason   string `json:"reason"`
	Workflow string `json:"workflow"`
	Activity string `json:"activity"`
	Attempt  int32  `json:"attempt"`
	Detail   string `json:"detail"`
}

// streamBlockedBy reads the block from the pending activities, in the status
// route's workflow order. Only the TRUNCATE marker counts: any other failure
// text may be the previous attempt's and says nothing about the present one.
func streamBlockedBy(pending map[string][]cdcPendingActivity) *cdcStreamBlocked {
	for _, label := range cdcStatusLabels {
		for _, pa := range pending[label] {
			if strings.Contains(pa.LastFailure, cdcSourceTruncateMarker) {
				return &cdcStreamBlocked{Reason: cdcBlockSourceTruncate, Workflow: label, Activity: pa.Activity, Attempt: pa.Attempt, Detail: pa.LastFailure}
			}
		}
	}
	return nil
}

// openStateStore opens the run's state store; a variable so tests can plant a
// manifest and a record in memory.
var openStateStore = newCDCStore

// cdcStatusLabels are the workflows the status route reports, in its order.
var cdcStatusLabels = []string{cdcManagerWorkflowID, cdcStagerWorkflowID, cdcApplierWorkflowID, cdcPrepareSourceWorkflowID, cdcCleanSourceWorkflowID}

// workflowDescriber is the one Temporal client method the status snapshot and
// the pipeline guards need; client.Client satisfies it and tests fake it.
type workflowDescriber interface {
	DescribeWorkflowExecution(ctx context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error)
}

// workflowRunning is a guard's reading of one workflow: NotFound is
// definitively not running, and any other Describe error (or no client to ask)
// is returned, so a state Temporal could not answer is never read as "not
// running". cdcWorkflowRunning gives the routes the same reading.
func workflowRunning(ctx context.Context, tc workflowDescriber, id string) (bool, error) {
	if tc == nil {
		return false, fmt.Errorf("describe %s: no temporal client", id)
	}
	resp, err := tc.DescribeWorkflowExecution(ctx, id, "")
	var notFound *serviceerror.NotFound
	switch {
	case err == nil:
		return resp.GetWorkflowExecutionInfo().GetStatus() == enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING, nil
	case errors.As(err, &notFound):
		return false, nil
	default:
		return false, fmt.Errorf("describe %s: %w", id, err)
	}
}

// statusNow is the clock the status snapshot measures activity ages against; a
// variable so tests can fix it.
var statusNow = time.Now

// describeWorkflow words one workflow for the status snapshot as the status
// route does: the execution status, NotFound, or Unknown(err) when Temporal
// could not answer, with the pending activities of the same describe call
// (what the workflow waits on, the attempt it is on and its last failure).
// Their ages are measured when the response arrives, so a heartbeat recorded
// while an earlier workflow was described does not read as a negative age.
func describeWorkflow(ctx context.Context, tc workflowDescriber, id string) (status string, running bool, pending []cdcPendingActivity) {
	resp, err := tc.DescribeWorkflowExecution(ctx, id, "")
	var notFound *serviceerror.NotFound
	switch {
	case err == nil:
		st := resp.GetWorkflowExecutionInfo().GetStatus()
		return st.String(), st == enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING, pendingActivitiesOf(resp, statusNow())
	case errors.As(err, &notFound):
		return "NotFound", false, nil
	default:
		return "Unknown(" + err.Error() + ")", false, nil
	}
}

// pendingActivitiesOf flattens the describe response's pending activities;
// an absent timestamp reads as -1 seconds.
func pendingActivitiesOf(resp *workflowservice.DescribeWorkflowExecutionResponse, now time.Time) []cdcPendingActivity {
	ago := func(ts interface {
		IsValid() bool
		AsTime() time.Time
	},
	) int64 {
		if ts == nil || !ts.IsValid() {
			return -1
		}
		return int64(now.Sub(ts.AsTime()).Seconds())
	}
	var out []cdcPendingActivity
	for _, pa := range resp.GetPendingActivities() {
		// The timeout kind sits on the failure itself or on a cause below it.
		timeout := ""
		for f := pa.GetLastFailure(); f != nil && timeout == ""; f = f.GetCause() {
			if ti := f.GetTimeoutFailureInfo(); ti != nil {
				timeout = ti.GetTimeoutType().String()
			}
		}
		out = append(out, cdcPendingActivity{
			Activity:                pa.GetActivityType().GetName(),
			State:                   pa.GetState().String(),
			Attempt:                 pa.GetAttempt(),
			MaximumAttempts:         pa.GetMaximumAttempts(),
			LastFailure:             pa.GetLastFailure().GetMessage(),
			LastFailureTimeout:      timeout,
			ScheduledAgoSeconds:     ago(pa.GetScheduledTime()),
			LastStartedAgoSeconds:   ago(pa.GetLastStartedTime()),
			LastHeartbeatAgoSeconds: ago(pa.GetLastHeartbeatTime()),
			LastWorker:              pa.GetLastWorkerIdentity(),
		})
	}
	return out
}

// statusSnapshot builds the status route's view. tc may be nil (no Temporal
// dispatch context), in which case the workflow states are left out, exactly
// as the route behaves. A failure to resolve the tenant-scoped ids is an
// error; a failure to read the state store is reported in the snapshot, since
// the route treats the manifest as best effort.
func (mod *Service) statusSnapshot(ctx context.Context, tc workflowDescriber) (*cdcStatusSnapshot, error) {
	snap := &cdcStatusSnapshot{
		CDCEnabled:              mod.cfg.CDCEnabled,
		AllTables:               mod.cfg.CDCAllTables,
		RepairEnabled:           mod.cfg.CDCRepairEnabled,
		AgenticWorkflowsEnabled: mod.cfg.CDCAgenticWorkflowsEnabled,
		SlotName:                mod.cfg.CDCSlotName,
		Publication:             mod.cfg.CDCPublicationName,
		Workflows:               map[string]string{},
		WorkflowIDs:             map[string]string{},
		PendingActivities:       map[string][]cdcPendingActivity{},
	}
	if tc != nil {
		for _, label := range cdcStatusLabels {
			id, err := mod.cdcWorkflowPhysicalID(ctx, label)
			if err != nil {
				return nil, fmt.Errorf("resolve workflow ids: %w", err)
			}
			status, running, pending := describeWorkflow(ctx, tc, id)
			snap.WorkflowIDs[label] = id
			snap.Workflows[label] = status
			if len(pending) > 0 {
				snap.PendingActivities[label] = pending
			}
			if label == cdcManagerWorkflowID {
				snap.ManagerRunning = running
			}
		}
		snap.StreamBlocked = streamBlockedBy(snap.PendingActivities)
	}
	cs, err := openStateStore(ctx, mod.cfg)
	if err != nil {
		snap.StateStoreErr = err.Error()
		return snap, nil
	}
	defer func() { _ = cs.close() }()
	if m, merr := readManifest(ctx, cs); merr != nil {
		snap.StateStoreErr = merr.Error()
	} else if m != nil {
		snap.Manifest = &cdcManifestSummary{RunID: m.RunID, ConsistentLSN: m.ConsistentLSN, SeedComplete: m.SeedComplete, Epoch: m.Epoch, RepairPending: m.RepairPending, SavedAt: m.SavedAt}
	}
	if rec, rerr := readStoppedRun(ctx, cs); rerr != nil && snap.StateStoreErr == "" {
		snap.StateStoreErr = rerr.Error()
	} else if rec != nil {
		snap.StoppedRun = &cdcStoppedRunSummary{RunID: rec.RunID, Epoch: rec.Epoch, SlotName: rec.SlotName, StoppedAt: rec.StoppedAt}
	}
	return snap, nil
}

// cdcSlotResult is one row of pg_replication_slots for the configured slot,
// read through the controller's source pool, with the retention budget the
// watchdog applies and whether a manager currently runs. ManagerRunning is
// null when the manager's state could not be read; WorkflowStateError then
// says why.
type cdcSlotResult struct {
	SlotName          string  `json:"slot_name"`
	Present           bool    `json:"present"`
	Active            bool    `json:"active"`
	WalStatus         string  `json:"wal_status"`
	RestartLSN        string  `json:"restart_lsn"`
	ConfirmedFlushLSN string  `json:"confirmed_flush_lsn"`
	CurrentWalLSN     string  `json:"current_wal_lsn"`
	RetainedBytes     int64   `json:"retained_bytes"`
	BudgetBytes       int64   `json:"budget_bytes"`
	BudgetUsedPct     float64 `json:"budget_used_pct"`
	MaxIdleSeconds    int     `json:"max_idle_seconds"`
	ManagerRunning    *bool   `json:"manager_running"`
	// WorkflowStateError says why ManagerRunning is null.
	WorkflowStateError string `json:"workflow_state_error,omitempty"`
}

// setManagerState records the manager's state beside the slot row. A state
// Temporal could not answer leaves manager_running null and carries the
// reason, as the status snapshot carries an unreadable state store: unknown is
// never reported as "not running".
func (r *cdcSlotResult) setManagerState(running bool, stateErr error) {
	if stateErr != nil {
		r.WorkflowStateError = stateErr.Error()
		return
	}
	r.ManagerRunning = &running
}

func (mod *Service) slotRow(ctx context.Context, srcPool *pgxpool.Pool) (*cdcSlotResult, error) {
	res := &cdcSlotResult{SlotName: mod.cfg.CDCSlotName, BudgetBytes: mod.cfg.CDCSlotBudgetBytes, MaxIdleSeconds: mod.cfg.CDCSlotMaxIdleSeconds}
	err := srcPool.QueryRow(ctx,
		`SELECT active, coalesce(wal_status, ''), coalesce(restart_lsn::text, ''), coalesce(confirmed_flush_lsn::text, ''),
		        pg_current_wal_lsn()::text, coalesce(pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn), 0)::bigint
		 FROM pg_replication_slots WHERE slot_name = $1`, mod.cfg.CDCSlotName).
		Scan(&res.Active, &res.WalStatus, &res.RestartLSN, &res.ConfirmedFlushLSN, &res.CurrentWalLSN, &res.RetainedBytes)
	switch {
	case err == nil:
		res.Present = true
	case errors.Is(err, pgx.ErrNoRows):
		if qerr := srcPool.QueryRow(ctx, "SELECT pg_current_wal_lsn()::text").Scan(&res.CurrentWalLSN); qerr != nil {
			return nil, fmt.Errorf("query current wal lsn: %w", qerr)
		}
	default:
		return nil, fmt.Errorf("query pg_replication_slots: %w", err)
	}
	if res.BudgetBytes > 0 {
		res.BudgetUsedPct = float64(res.RetainedBytes) * 100 / float64(res.BudgetBytes)
	}
	return res, nil
}

// slotAttendants says whether the two workflows that can hold the slot's
// stream run: the manager, which owns the run, and the stager, the walsender's
// client, which outlives a terminated manager. The status snapshot words a
// failed Describe as Unknown; this is a guard's reading (workflowRunning) and
// fails closed for either workflow.
func slotAttendants(ctx context.Context, tc workflowDescriber, managerID, stagerID string) (managerRunning, stagerRunning bool, err error) {
	if managerRunning, err = workflowRunning(ctx, tc, managerID); err != nil {
		return false, false, err
	}
	if stagerRunning, err = workflowRunning(ctx, tc, stagerID); err != nil {
		return managerRunning, false, err
	}
	return managerRunning, stagerRunning, nil
}

func (mod *Service) cdcScriptStatusActivity(ctx context.Context, _ cdcScriptNoArgs) (*cdcStatusSnapshot, error) {
	return mod.statusSnapshot(ctx, activity.GetClient(ctx))
}

func (mod *Service) cdcScriptSlotActivity(ctx context.Context, _ cdcScriptNoArgs) (*cdcSlotResult, error) {
	managerID, err := mod.cdcWorkflowPhysicalID(ctx, cdcManagerWorkflowID)
	if err != nil {
		return nil, fmt.Errorf("resolve manager workflow id: %w", err)
	}
	managerRunning, stateErr := workflowRunning(ctx, activity.GetClient(ctx), managerID)
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	srcPool, err := ctrl.srcQueryPool(ctx)
	if err != nil {
		return nil, fmt.Errorf("source pool: %w", err)
	}
	defer srcPool.Close()
	res, err := mod.slotRow(ctx, srcPool)
	if err != nil {
		return nil, err
	}
	res.setManagerState(managerRunning, stateErr)
	return res, nil
}
