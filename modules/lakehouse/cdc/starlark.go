// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// starlark.go — the lakehouse module's Starlark surface for CDC operations.
//
// A script workflow running inside the same process can call the CDC control
// plane directly instead of going through the HTTP routes (which answer per
// the API's RBAC and need a caller that can reach and authenticate to the API).
// Every function here wraps code the handlers and the manager already use;
// nothing in the manager, stager, applier, seed, views, prepare-source or
// repair workflows changes:
//
//	reads     cdc_status, cdc_slot, cdc_publication_diff, cdc_freshness, cdc_parity, cdc_credential_status, cdc_compaction_status
//	mutating  cdc_prepare_source, cdc_start, cdc_resume, cdc_stop, cdc_repair,
//	          cdc_drop_slot_remnant, cdc_ensure_raw_table
//
// The surface exists only when cdc_agentic_workflows_enabled is set beside cdc_enabled;
// otherwise the module exposes nothing to scripts, as before. Each function is
// one activity: the module keeps every credential (replication role, Databricks
// token or service principal, object store), scripts receive results only.
// Mutating functions keep the module-side guards the routes have (a stopped
// pipeline before footprint changes, the stopped-run record before a repair, a
// lost or unattended slot before a drop, a run the manager will continue
// before a resume) regardless of what a policy allowed,
// and return handles (workflow and run ids) so a decision record can point at
// them. On a multi-tenant deployment the functions run inside a tenant workflow, so
// the tenant identity the executor needs travels with the activity context.
package cdc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// AgenticWorkflowsEnabled reports whether the Starlark surface is on: cdc_enabled and
// cdc_agentic_workflows_enabled together. Off by default on every environment.
func (mod *Service) AgenticWorkflowsEnabled() bool {
	return mod.cfg != nil && mod.cfg.CDCEnabled && mod.cfg.CDCAgenticWorkflowsEnabled
}

// cdcScriptNoArgs and cdcScriptTableArgs are the activity inputs: one struct
// in, one struct out, the shapes the dynamic loader supports.
type cdcScriptNoArgs struct{}

type cdcScriptTableArgs struct {
	Table string `json:"table"`
}

// cdcScriptSchemaArgs names a Delta schema other than the module's own: the
// compaction read can look at a schema the compaction job covers when the
// module's own is not among them (a test deployment, for example).
type cdcScriptSchemaArgs struct {
	Schema string `json:"schema"`
}

// cdcCompactionStatus is the history compaction's state for one Delta schema,
// read from the compaction job's own state table (its per-schema row, its
// per-table rows and its lock), never from the raw tables: compacted rows keep
// their original commit LSN, so the raw tables cannot say when they were last
// compacted. The thresholds are the job owner's and day-sized, the job is
// daily. Every pass stamps the per-schema row and every table row it writes
// with the same time, and a table whose statements failed is not written, so
// "a hot table older than the schema row" is the one exact sign that the window
// was not kept; compacted_at ages legitimately (an idle schema, a young one, a
// stopped pipeline) and is shown as information only. One kind of old row says
// nothing: a table the job skips before its statements run is not re-stamped,
// so an old row with such a reason is unknown, not a missed pass (addHotTable).
type cdcCompactionStatus struct {
	StateTable            string             `json:"state_table"`
	Catalog               string             `json:"catalog"`
	Schema                string             `json:"schema"`
	State                 string             `json:"state"` // OK, STALE, RUNNING, WAITING, WINDOW_NOT_KEPT, NOT_COVERED, NOT_CONFIGURED, UNKNOWN
	Reason                string             `json:"reason"`
	SchemaRow             bool               `json:"schema_row"`
	UpdatedAt             string             `json:"updated_at,omitempty"`
	UpdatedAgoHours       int64              `json:"updated_ago_hours"` // -1 when unknown; computed by the warehouse, not from a rendered string
	CutoffLSN             int64              `json:"cutoff_lsn"`
	MaxLSNNow             int64              `json:"max_lsn_now"`
	Observations          int64              `json:"observations"`
	RowsObserved          int64              `json:"rows_observed"`
	LastReason            string             `json:"last_reason,omitempty"`
	TablesVisited         int64              `json:"tables_visited"`
	TablesCompactedLast   int64              `json:"tables_compacted_last_pass"` // last_action is overwritten on every visit: compacted in the latest pass
	RewritesTotal         int64              `json:"rewrites_total"`             // lifetime rewrites over the schema
	LastCompactedAt       string             `json:"last_compacted_at,omitempty"`
	LastCompactedAgoHours int64              `json:"last_compacted_ago_hours"` // information only: compacted_at moves only when a table had enough removable history
	HotTables             []cdcCompactionHot `json:"hot_tables"`
	HotTablesMissedLast   []string           `json:"hot_tables_missed_last_pass"`  // a hot table whose row the last pass did not stamp: its statements failed
	HotTablesUnknownLast  []string           `json:"hot_tables_last_pass_unknown"` // a hot table the last pass did not stamp whose row carries a pre-statement skip reason from an earlier pass: still skipped, or failed since; the row cannot say
	HotTablesAbsent       []string           `json:"hot_tables_absent"`            // a hot table with no row at all: never seen with data on this deployment (a Kubernetes-only deployment has no SLURM rows); never a missed pass
	Running               bool               `json:"running"`
	LockHolder            string             `json:"lock_holder,omitempty"`
	LockExpiresAt         string             `json:"lock_expires_at,omitempty"`
	Error                 string             `json:"error,omitempty"`
}

// cdcCompactionHot is one hot table's row in the state table: what the last
// pass did with it, and whether the pass stamped it at all.
type cdcCompactionHot struct {
	Table          string `json:"table"`
	LastAction     string `json:"last_action"`
	LastReason     string `json:"last_reason"`
	UpdatedAt      string `json:"updated_at"`
	CompactedAt    string `json:"compacted_at,omitempty"`
	MissedLastPass bool   `json:"missed_last_pass"`
	// LastPassUnknown is set instead of MissedLastPass for a row the last pass
	// did not stamp whose last reason is a skip from an earlier pass.
	LastPassUnknown bool `json:"last_pass_unknown"`
}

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

// cdcSourceSchema is the schema of every CDC source table: the table list, the
// publication and the seed address them as public.<table>.
const cdcSourceSchema = "public"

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

// cdcPublicationDiffResult compares the configured table list with the
// publication on the source and with the raw Delta tables: what is not
// published, what has no raw table, which raw tables miss source columns, and
// which raw columns have another type than the source column maps to. The
// first three are healed by DDL the module allows (prepare-source, CREATE
// TABLE, ADD COLUMN); a type mismatch is not: the applier's records for that
// column are refused until a person changes the raw table. Columns the raw
// table has and the source dropped are listed for information only: new rows
// carry NULL there and nothing fails.
type cdcPublicationDiffResult struct {
	Publication       string                             `json:"publication"`
	PublicationExists bool                               `json:"publication_exists"`
	DeltaSchema       string                             `json:"delta_schema"`
	Tables            []string                           `json:"tables"`
	Published         []string                           `json:"published"`
	Unpublished       []string                           `json:"unpublished"`
	MissingRawTables  []string                           `json:"missing_raw_tables"`
	MissingColumns    map[string][]string                `json:"missing_columns"`
	TypeMismatches    map[string][]cdcColumnTypeMismatch `json:"type_mismatches"`
	ExtraColumns      map[string][]string                `json:"extra_columns"`
	Drifted           bool                               `json:"drifted"`
}

// cdcColumnTypeMismatch is one raw column whose Delta type is not the type the
// source column maps to (pgTypeToDeltaType).
type cdcColumnTypeMismatch struct {
	Column     string `json:"column"`
	SourceType string `json:"source_type"` // the source's data_type
	WantType   string `json:"want_type"`   // the Delta type the mapping gives it
	RawType    string `json:"raw_type"`    // the Delta type the raw table has
}

// sameDeltaType compares two Delta type spellings: the mapping writes
// "DECIMAL(38,10)", DESCRIBE prints "decimal(38,10)".
func sameDeltaType(a, b string) bool {
	norm := func(s string) string { return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), " ", "")) }
	return norm(a) == norm(b)
}

// columnTypeMismatches lists the source columns whose raw column has another
// Delta type than the mapping gives, sorted by column. A column the raw table
// does not have, or whose type DESCRIBE did not give, is not compared here
// (missingColumns reports the first).
func columnTypeMismatches(srcCols []string, colTypes, rawTypes map[string]string) []cdcColumnTypeMismatch {
	var out []cdcColumnTypeMismatch
	for _, col := range srcCols {
		raw, ok := rawTypes[col]
		if !ok || raw == "" {
			continue
		}
		want := pgTypeToDeltaType(colTypes[col])
		if !sameDeltaType(want, raw) {
			out = append(out, cdcColumnTypeMismatch{Column: col, SourceType: colTypes[col], WantType: want, RawType: raw})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Column < out[j].Column })
	return out
}

// extraColumns lists the raw table's columns the plan no longer has (the
// source dropped them), sorted. planCols holds the source and the metadata
// columns, so neither kind is reported.
func extraColumns(planCols map[string]string, known map[string]bool) []string {
	var extra []string
	for col := range known {
		if _, ok := planCols[col]; !ok {
			extra = append(extra, col)
		}
	}
	sort.Strings(extra)
	return extra
}

// missingColumns lists the plan's columns the raw table does not have, sorted.
func missingColumns(planCols map[string]string, known map[string]bool) []string {
	var missing []string
	for col := range planCols {
		if !known[col] {
			missing = append(missing, col)
		}
	}
	sort.Strings(missing)
	return missing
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

// dropRemnantAllowed is the module-side guard for cdc_drop_slot_remnant: a slot
// is a remnant when PostgreSQL already reports its WAL lost (it can never
// stream again, whatever is attached), or when nothing attends it: no walsender
// holds it and neither the manager nor the stager runs. A slot a walsender
// holds is refused even with no manager, because a consumer still streams
// through it, and so is any slot whose workflows' state could not be read
// (stateErr): an unanswered Describe is never "nothing runs". A healthy,
// attended slot is never dropped by this path. evict says how an allowed slot
// is dropped: a lost slot whatever holds it (its walsender is terminated
// first), an unattended one only while it is still inactive
// (dropSlotIfInactive), so a consumer that attaches after this reading keeps
// its slot.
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

type cdcEnsureRawTableResult struct {
	Table        string   `json:"table"`
	DeltaTable   string   `json:"delta_table"`
	Created      bool     `json:"created"`
	ColumnsAdded []string `json:"columns_added"`
	Refused      string   `json:"refused,omitempty"`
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

// --- activities -------------------------------------------------------------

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

func (mod *Service) cdcScriptPublicationDiffActivity(ctx context.Context, _ cdcScriptNoArgs) (*cdcPublicationDiffResult, error) {
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	srcPool, err := ctrl.srcQueryPool(ctx)
	if err != nil {
		return nil, fmt.Errorf("source pool: %w", err)
	}
	defer srcPool.Close()
	ctrl.pool = srcPool // source reads go to the source, as prepareEnvironment does
	tables, err := ctrl.resolveTableList(ctx)
	if err != nil {
		return nil, err
	}
	res := &cdcPublicationDiffResult{Publication: mod.cfg.CDCPublicationName, DeltaSchema: ctrl.deltaSchema(), Tables: tables, Published: []string{}, Unpublished: []string{}, MissingRawTables: []string{}, MissingColumns: map[string][]string{}, TypeMismatches: map[string][]cdcColumnTypeMismatch{}, ExtraColumns: map[string][]string{}}
	if err = srcPool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_publication WHERE pubname = $1)", mod.cfg.CDCPublicationName).Scan(&res.PublicationExists); err != nil {
		return nil, fmt.Errorf("check publication: %w", err)
	}
	published := map[string]bool{}
	if res.PublicationExists {
		// Membership is by schema and table: a table of the same name the
		// publication holds in another schema does not publish the source table.
		rows, qerr := srcPool.Query(ctx,
			"SELECT tablename FROM pg_publication_tables WHERE pubname = @publication AND schemaname = @schema",
			pgx.NamedArgs{"publication": mod.cfg.CDCPublicationName, "schema": cdcSourceSchema})
		if qerr != nil {
			return nil, fmt.Errorf("list publication tables: %w", qerr)
		}
		for rows.Next() {
			var t string
			if serr := rows.Scan(&t); serr != nil {
				rows.Close()
				return nil, serr
			}
			published[t] = true
		}
		rows.Close()
		if rerr := rows.Err(); rerr != nil {
			return nil, rerr
		}
	}
	for _, t := range tables {
		if published[t] {
			res.Published = append(res.Published, t)
		} else {
			res.Unpublished = append(res.Unpublished, t)
		}
	}
	plans, err := ctrl.buildPlans(ctx, tables)
	if err != nil {
		return nil, err
	}
	sm, err := newSchemaManager(ctrl.databricksConfig(), ctrl.mc.DatabricksPAT, ctrl.logger)
	if err != nil {
		return nil, fmt.Errorf("schema manager: %w", err)
	}
	missing, err := ctrl.missingDeltaTables(ctx, sm, plans)
	if err != nil {
		return nil, err
	}
	res.MissingRawTables = append(res.MissingRawTables, missing...)
	missingSet := map[string]bool{}
	for _, t := range missing {
		missingSet[t] = true
	}
	for _, p := range plans {
		if missingSet[p.deltaTable] {
			continue
		}
		if cols := missingColumns(p.colTypes, sm.knownColumns[p.deltaTable]); len(cols) > 0 {
			res.MissingColumns[p.deltaTable] = cols
		}
		if mm := columnTypeMismatches(p.srcCols, p.colTypes, sm.knownColumnTypes[p.deltaTable]); len(mm) > 0 {
			res.TypeMismatches[p.deltaTable] = mm
		}
		if cols := extraColumns(p.colTypes, sm.knownColumns[p.deltaTable]); len(cols) > 0 {
			res.ExtraColumns[p.deltaTable] = cols
		}
	}
	res.Drifted = len(res.Unpublished) > 0 || len(res.MissingRawTables) > 0 || len(res.MissingColumns) > 0 || len(res.TypeMismatches) > 0
	return res, nil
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

// cdcScriptResumeActivity starts the manager only on a run it will continue
// (resumeRefusal): the manifest and the slot are read here, immediately before
// the start, with the query the manager's own probe uses. The manager is
// started resume-only (cdcManagerInput.ResumeOnly): when the run is gone by
// the time it probes, as after a full stop between this read and the start, it
// fails instead of bootstrapping. Nothing is truncated and no slot is created
// or dropped on this path.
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
	we, err := mod.startTenantWorkflow(ctx, tc, cdcManagerWorkflowID, CDCManagerWorkflowName, cdcManagerInput{ResumeOnly: true})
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
		dropped, derr := evictAndDropSlot(ctx, srcPool, mod.cfg.CDCSlotName)
		res.Dropped = dropped
		if derr != nil && !dropped {
			return nil, fmt.Errorf("drop slot %s: %w", mod.cfg.CDCSlotName, derr)
		}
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

func (mod *Service) cdcScriptEnsureRawTableActivity(ctx context.Context, args cdcScriptTableArgs) (*cdcEnsureRawTableResult, error) {
	res := &cdcEnsureRawTableResult{Table: args.Table, ColumnsAdded: []string{}}
	if args.Table == "" {
		res.Refused = "table is required"
		return res, nil
	}
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	srcPool, err := ctrl.srcQueryPool(ctx)
	if err != nil {
		return nil, fmt.Errorf("source pool: %w", err)
	}
	defer srcPool.Close()
	ctrl.pool = srcPool
	tables, err := ctrl.resolveTableList(ctx)
	if err != nil {
		return nil, err
	}
	known := false
	for _, t := range tables {
		if t == args.Table {
			known = true
			break
		}
	}
	if !known {
		res.Refused = "not a CDC source table of this deployment (cdc_all_tables / cdc_source_tables decide)"
		return res, nil
	}
	plans, err := ctrl.buildPlans(ctx, []string{args.Table})
	if err != nil {
		return nil, err
	}
	p := plans[0]
	res.DeltaTable = p.deltaTable
	sm, err := newSchemaManager(ctrl.databricksConfig(), ctrl.mc.DatabricksPAT, ctrl.logger)
	if err != nil {
		return nil, fmt.Errorf("schema manager: %w", err)
	}
	if _, err = sm.tableExists(ctx, p.deltaTable); err != nil {
		return nil, err
	}
	before := map[string]bool{}
	for col := range sm.knownColumns[p.deltaTable] {
		before[col] = true
	}
	sample := make(map[string]any, len(p.colTypes))
	for k := range p.colTypes {
		sample[k] = nil
	}
	created, err := sm.ensureTableAndColumns(ctx, p.deltaTable, sample, p.colTypes)
	if err != nil {
		return nil, fmt.Errorf("ensure delta table %s: %w", p.deltaTable, err)
	}
	res.Created = created
	if !created {
		for col := range sm.knownColumns[p.deltaTable] {
			if !before[col] {
				res.ColumnsAdded = append(res.ColumnsAdded, col)
			}
		}
		sort.Strings(res.ColumnsAdded)
	}
	mod.logger.Info("cdc raw table ensured (from a script)", "table", args.Table, "created", created, "columns_added", res.ColumnsAdded)
	return res, nil
}

// cdcFreshnessResult is the Delta side of liveness: the highest committed
// source LSN each raw table holds, against the primary's current WAL position,
// read with the module's own Databricks credentials (one probe statement, then
// one aggregate statement over the configured tables, per table on failure).
type cdcFreshnessResult struct {
	ProbeOK         bool                `json:"probe_ok"`
	AuthError       bool                `json:"auth_error"`
	Error           string              `json:"error,omitempty"`
	DeltaSchema     string              `json:"delta_schema"`
	CurrentWalLSN   string              `json:"current_wal_lsn"`
	CurrentWalBytes int64               `json:"current_wal_bytes"`
	Tables          []cdcTableFreshness `json:"tables"`
	TablesChecked   int                 `json:"tables_checked"`
	TablesEmpty     int                 `json:"tables_empty"`
	MaxBytesBehind  int64               `json:"max_bytes_behind"`
	// ChangeLogBytes is what the run's change log holds now: changes the stager
	// staged and the applier has not applied and pruned yet. The stager confirms
	// to the source as soon as a change is staged, so the slot drains while the
	// applier is behind or failing; this number is where that backlog shows.
	// -1 when it could not be read (ChangeLogError says why).
	ChangeLogBytes int64  `json:"change_log_bytes"`
	ChangeLogRunID string `json:"change_log_run_id,omitempty"`
	ChangeLogError string `json:"change_log_error,omitempty"`
	Note           string `json:"note,omitempty"` // how the read was answered when not by the one-statement form
}

// cdcChangeLogSizeBudget bounds the backlog reading: the size is a full listing
// of the run's namespace, which grows with the backlog it measures.
const cdcChangeLogSizeBudget = 45 * time.Second

// changeLogBacklog returns the bytes the current run's change log holds and
// the run it belongs to. No manifest means no run and nothing to measure.
func changeLogBacklog(ctx context.Context, cs cdcStore) (int64, string, error) {
	m, err := readManifest(ctx, cs)
	if err != nil {
		return -1, "", fmt.Errorf("read manifest: %w", err)
	}
	if m == nil {
		return -1, "", errors.New("no run manifest: no change log to measure")
	}
	cl, err := cs.changeLogFor(m.RunID)
	if err != nil {
		return -1, m.RunID, fmt.Errorf("open change log: %w", err)
	}
	n, err := cl.SizeBytes(ctx)
	if err != nil {
		return -1, m.RunID, err
	}
	return n, m.RunID, nil
}

// readChangeLogBacklog fills the freshness result's backlog fields; a failure is
// reported in the result and never fails the reading.
func (mod *Service) readChangeLogBacklog(ctx context.Context, res *cdcFreshnessResult) {
	res.ChangeLogBytes = -1
	cs, err := openStateStore(ctx, mod.cfg)
	if err != nil {
		res.ChangeLogError = "open state store: " + err.Error()
		return
	}
	defer func() { _ = cs.close() }()
	bctx, cancel := context.WithTimeout(ctx, cdcChangeLogSizeBudget)
	defer cancel()
	n, runID, err := changeLogBacklog(bctx, cs)
	res.ChangeLogRunID = runID
	if err != nil {
		res.ChangeLogError = err.Error()
		return
	}
	res.ChangeLogBytes = n
}

type cdcTableFreshness struct {
	Table        string `json:"table"`
	MaxCommitLSN int64  `json:"max_commit_lsn"` // 0 when the raw table has no rows
	BytesBehind  int64  `json:"bytes_behind"`   // current WAL position minus the highest committed LSN seen
	Empty        bool   `json:"empty"`
	Error        string `json:"error,omitempty"`
}

// isAuthError recognises a Databricks credential failure in a statement error.
func isAuthError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{"401", "403", "invalid access token", "permission_denied", "unauthorized", "unauthenticated"} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// runScalarStatement executes one statement and returns its rows.
func runStatementRows(ctx context.Context, sm *schemaManager, statement string) ([][]interface{}, error) {
	resp, err := sm.executeSQL(ctx, statement)
	if err != nil {
		return nil, err
	}
	resp, err = sm.awaitSQLResult(ctx, resp)
	if err != nil {
		return nil, err
	}
	if resp.Status.State != "SUCCEEDED" {
		msg := resp.Status.State
		if resp.Status.Error != nil {
			msg += ": " + resp.Status.Error.Message
		}
		return nil, errors.New(msg)
	}
	if resp.Result == nil {
		return nil, nil
	}
	return resp.Result.DataArray, nil
}

// statementCount runs a statement that returns one count.
func statementCount(ctx context.Context, sm *schemaManager, statement string) (int64, error) {
	rows, err := runStatementRows(ctx, sm, statement)
	if err != nil {
		return 0, err
	}
	return scalarCount(rows)
}

// scalarCount reads the one count a statement returned. A result without a
// usable count cell is an error: it is never read as zero, which would pass
// for an empty table or an empty schema.
func scalarCount(rows [][]interface{}) (int64, error) {
	if len(rows) == 0 || len(rows[0]) == 0 {
		return 0, errors.New("the statement returned no count")
	}
	n, ok := cellInt64(rows[0][0])
	if !ok {
		return 0, fmt.Errorf("the statement returned no usable count (%v)", rows[0][0])
	}
	return n, nil
}

// cellInt64 reads a numeric cell the Statement API returns as a string.
func cellInt64(v interface{}) (int64, bool) {
	switch t := v.(type) {
	case nil:
		return 0, false
	case string:
		if t == "" {
			return 0, false
		}
		n, err := strconv.ParseInt(t, 10, 64)
		return n, err == nil
	case float64:
		return int64(t), true
	case json.Number:
		n, err := t.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}

// cdcCompactionHotTables grow every day on every environment kind; they are the
// scope of the "missed the last pass" check, so a dropped or emptied table's
// lingering old row cannot trip it (empty tables write no row).
var cdcCompactionHotTables = []string{"datacenter_nodes", "slurm_nodes", "slurm_nodes_partitions", "kubernetes_nodes"}

// cdcFreshnessUnionBudget bounds the one-statement form of the freshness read;
// past it the per-table statements answer (see cdcScriptFreshnessActivity).
const cdcFreshnessUnionBudget = 90 * time.Second

var plainIdent = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// cdcScriptCompactionActivity reads the compaction job's state for the schema:
// three sub-second statements over its state table (about 600 rows in all) and
// one over its lock. It never touches the raw tables and never writes.
func (mod *Service) cdcScriptCompactionActivity(ctx context.Context, args cdcScriptSchemaArgs) (*cdcCompactionStatus, error) {
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	res := &cdcCompactionStatus{StateTable: mod.cfg.CDCCompactionStateTable, Catalog: mod.cfg.DatabricksCatalog, Schema: ctrl.deltaSchema(), HotTables: []cdcCompactionHot{}, HotTablesMissedLast: []string{}, HotTablesUnknownLast: []string{}, HotTablesAbsent: []string{}}
	if args.Schema != "" {
		res.Schema = args.Schema
	}
	if res.StateTable == "" {
		res.State, res.Reason = "NOT_CONFIGURED", "cdc_compaction_state_table is not set: the compaction job's state table is where this read looks"
		return res, nil
	}
	if !plainIdent.MatchString(res.Catalog) || !plainIdent.MatchString(res.Schema) {
		return nil, fmt.Errorf("catalog %q or schema %q is not a plain identifier", res.Catalog, res.Schema)
	}
	sm, err := newSchemaManager(ctrl.databricksConfig(), ctrl.mc.DatabricksPAT, ctrl.logger)
	if err != nil {
		// A warehouse client that cannot be built leaves the state unread, as
		// a failed statement does: a script reads this from workflow code,
		// which cannot catch an error.
		return compactionUnreadable(res, "the warehouse client could not be built, so the state table", err), nil
	}
	where := fmt.Sprintf("catalog = '%s' AND schema = '%s'", res.Catalog, res.Schema)
	res.UpdatedAgoHours, res.LastCompactedAgoHours = -1, -1
	// Ages are computed by the warehouse (timestampdiff against its clock), never parsed
	// from a rendered string whose time zone is the session's.
	rows, err := runStatementRows(ctx, sm, fmt.Sprintf(
		"SELECT cutoff_lsn, CAST(updated_at AS STRING), timestampdiff(HOUR, updated_at, current_timestamp()), last_reason, try_element_at(observations, -1).max_lsn, size(observations), rows_observed FROM %s WHERE `table` = '__schema__' AND %s",
		res.StateTable, where))
	if err != nil {
		return compactionUnreadable(res, "the state table", err), nil
	}
	if len(rows) > 0 && len(rows[0]) >= 7 {
		r := rows[0]
		res.SchemaRow = true
		res.CutoffLSN, _ = cellInt64(r[0])
		res.UpdatedAt = cellString(r[1])
		if h, ok := cellInt64(r[2]); ok {
			res.UpdatedAgoHours = h
		}
		res.LastReason = cellString(r[3])
		res.MaxLSNNow, _ = cellInt64(r[4])
		res.Observations, _ = cellInt64(r[5])
		res.RowsObserved, _ = cellInt64(r[6])
	}
	if rows, err = runStatementRows(ctx, sm, fmt.Sprintf(
		"SELECT count(*), sum(CASE WHEN last_action = 'compacted' THEN 1 ELSE 0 END), sum(coalesce(rewrites, 0)), CAST(max(compacted_at) AS STRING), timestampdiff(HOUR, max(compacted_at), current_timestamp()) FROM %s WHERE `table` <> '__schema__' AND %s",
		res.StateTable, where)); err != nil {
		return compactionUnreadable(res, "the state table's per-table rows", err), nil
	}
	if len(rows) > 0 && len(rows[0]) >= 5 {
		res.TablesVisited, _ = cellInt64(rows[0][0])
		res.TablesCompactedLast, _ = cellInt64(rows[0][1])
		res.RewritesTotal, _ = cellInt64(rows[0][2])
		res.LastCompactedAt = cellString(rows[0][3])
		if h, ok := cellInt64(rows[0][4]); ok {
			res.LastCompactedAgoHours = h
		}
	}
	quoted := make([]string, len(cdcCompactionHotTables))
	for i, t := range cdcCompactionHotTables {
		quoted[i] = "'" + t + "'"
	}
	// A hot table's row older than the schema row was not written by the last pass.
	if rows, err = runStatementRows(ctx, sm, fmt.Sprintf(
		"SELECT `table`, last_action, last_reason, CAST(updated_at AS STRING), CAST(compacted_at AS STRING), (updated_at < (SELECT max(updated_at) FROM %s WHERE `table` = '__schema__' AND %s)) FROM %s WHERE %s AND `table` IN (%s)",
		res.StateTable, where, res.StateTable, where, strings.Join(quoted, ", "))); err != nil {
		return compactionUnreadable(res, "the hot tables' rows", err), nil
	}
	for _, r := range rows {
		if len(r) < 6 {
			continue
		}
		res.addHotTable(cdcCompactionHot{Table: cellString(r[0]), LastAction: cellString(r[1]), LastReason: cellString(r[2]), UpdatedAt: cellString(r[3]), CompactedAt: cellString(r[4]), MissedLastPass: cellBool(r[5])})
	}
	seen := map[string]bool{}
	for _, h := range res.HotTables {
		seen[h.Table] = true
	}
	for _, t := range cdcCompactionHotTables {
		if !seen[t] {
			res.HotTablesAbsent = append(res.HotTablesAbsent, t)
		}
	}
	if strings.HasSuffix(res.StateTable, "compaction_state") {
		lockTable := strings.TrimSuffix(res.StateTable, "compaction_state") + "compaction_lock"
		rows, err = runStatementRows(ctx, sm, fmt.Sprintf("SELECT holder, CAST(expires_at AS STRING), (expires_at > current_timestamp()) FROM %s WHERE name = 'compaction'", lockTable))
		switch {
		case err == nil:
			if len(rows) > 0 && len(rows[0]) >= 3 {
				res.LockHolder = cellString(rows[0][0])
				res.LockExpiresAt = cellString(rows[0][1])
				res.Running = res.LockHolder != "" && cellBool(rows[0][2])
			}
		case isMissingObjectError(err):
			// No lock table: nothing holds the lock.
		default:
			return compactionUnreadable(res, "the compaction lock", err), nil
		}
	}
	res.State, res.Reason = classifyCompaction(res)
	return res, nil
}

// compactionUnreadable marks the status unknown after one of the read's
// statements failed. A counter left at zero, a hot-table list left empty or a
// lock left unread would otherwise read as a pass that visited nothing, missed
// nothing and is not running.
func compactionUnreadable(res *cdcCompactionStatus, what string, err error) *cdcCompactionStatus {
	res.State, res.Error = "UNKNOWN", err.Error()
	res.Reason = what + " could not be read"
	return res
}

// addHotTable records one hot table's row. A row the last pass did not stamp
// is a missed pass (its statements failed), unless its last reason is a
// pre-statement skip (hotTableSkippedByDesign). The job does not re-stamp a
// table it skips, so that reason is from an earlier pass: it cannot tell a
// table the job still skips from one that has rows now and failed. Such a row
// is unknown, neither a missed pass nor a kept window.
func (r *cdcCompactionStatus) addHotTable(h cdcCompactionHot) {
	if h.MissedLastPass && hotTableSkippedByDesign(h) {
		h.MissedLastPass, h.LastPassUnknown = false, true
	}
	r.HotTables = append(r.HotTables, h)
	switch {
	case h.MissedLastPass:
		r.HotTablesMissedLast = append(r.HotTablesMissedLast, h.Table)
	case h.LastPassUnknown:
		r.HotTablesUnknownLast = append(r.HotTablesUnknownLast, h.Table)
	}
}

// hotTableSkippedByDesign reports whether the row's last reason is one of the
// compaction job's three pre-statement outcomes: "empty table", "no v_bg view
// (not a keyed pipeline table)" and "singleton table (no key)". The job
// decides them before its statements run and does not re-stamp the row; every
// other outcome re-stamps it each pass. A row with such a reason stays old
// across passes, so its age alone is not evidence of a failed pass.
func hotTableSkippedByDesign(h cdcCompactionHot) bool {
	r := strings.ToLower(h.LastReason)
	for _, p := range []string{"empty table", "no v_bg view", "singleton table"} {
		if strings.HasPrefix(r, p) {
			return true
		}
	}
	return false
}

// classifyCompaction applies the compaction owner's thresholds.
func classifyCompaction(r *cdcCompactionStatus) (string, string) {
	switch {
	case r.Running:
		return "RUNNING", "the compaction job holds its lock: a pass is in progress"
	case !r.SchemaRow:
		return "NOT_COVERED", "no per-schema row in the state table: the job does not cover this schema, or has never run"
	case r.UpdatedAgoHours < 0:
		return "UNKNOWN", "the per-schema row's updated_at could not be read"
	case r.UpdatedAgoHours > 36:
		return "STALE", fmt.Sprintf("the daily job last observed this schema %d hours ago: it failed, was paused or dropped the schema", r.UpdatedAgoHours)
	case r.CutoffLSN == 0 || strings.HasPrefix(r.LastReason, "no table could answer"):
		return "WAITING", "the pass observed the schema but derived no cutoff yet (expected for an idle or a young schema; two days running on a streaming schema is worth a look): " + r.LastReason
	case len(r.HotTablesMissedLast) > 0:
		return "WINDOW_NOT_KEPT", "not processed by the last pass (its statements failed; see the job run's errors): " + strings.Join(r.HotTablesMissedLast, ", ")
	case len(r.HotTablesUnknownLast) > 0:
		return "UNKNOWN", "not stamped by the last pass, with a skip reason (an empty or unkeyed table) from an earlier pass, which cannot tell a table the job still skips from one whose statements failed: " + strings.Join(r.HotTablesUnknownLast, ", ")
	default:
		return "OK", fmt.Sprintf("observed %d h ago, cutoff %d against %d now, %d of %d visited tables compacted in the last pass, %d rewrites in all, last rewrite %d h ago",
			r.UpdatedAgoHours, r.CutoffLSN, r.MaxLSNNow, r.TablesCompactedLast, r.TablesVisited, r.RewritesTotal, r.LastCompactedAgoHours)
	}
}

// cellString reads a text cell of the Statement API.
func cellString(v interface{}) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	default:
		return fmt.Sprint(t)
	}
}

// cellBool reads a boolean cell of the Statement API.
func cellBool(v interface{}) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(t, "true")
	default:
		return false
	}
}

func (mod *Service) cdcScriptFreshnessActivity(ctx context.Context, _ cdcScriptNoArgs) (*cdcFreshnessResult, error) {
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	srcPool, err := ctrl.srcQueryPool(ctx)
	if err != nil {
		return nil, fmt.Errorf("source pool: %w", err)
	}
	defer srcPool.Close()
	ctrl.pool = srcPool
	res := &cdcFreshnessResult{DeltaSchema: ctrl.deltaSchema(), Tables: []cdcTableFreshness{}}
	if err = srcPool.QueryRow(ctx, "SELECT pg_current_wal_lsn()::text, (pg_current_wal_lsn() - '0/0'::pg_lsn)::bigint").Scan(&res.CurrentWalLSN, &res.CurrentWalBytes); err != nil {
		return nil, fmt.Errorf("query current wal lsn: %w", err)
	}
	tables, err := ctrl.resolveTableList(ctx)
	if err != nil {
		return nil, err
	}
	// The backlog is read before the credential probe: it is the reading that
	// still answers when the warehouse does not, and a dead credential is one
	// of the states in which it grows.
	mod.readChangeLogBacklog(ctx, res)
	sm, err := newSchemaManager(ctrl.databricksConfig(), ctrl.mc.DatabricksPAT, ctrl.logger)
	if err != nil {
		return nil, fmt.Errorf("schema manager: %w", err)
	}
	if _, perr := runStatementRows(ctx, sm, "SELECT 1"); perr != nil {
		res.AuthError = isAuthError(perr)
		res.Error = "probe failed: " + perr.Error()
		return res, nil
	}
	res.ProbeOK = true
	perTable := func(t string) cdcTableFreshness {
		row := cdcTableFreshness{Table: t}
		rows, qerr := runStatementRows(ctx, sm, fmt.Sprintf("SELECT max(`%s`) FROM %s", cdcColCommitLSN, sm.fullTableName(t)))
		if qerr != nil {
			row.Error = qerr.Error()
			return row
		}
		if len(rows) == 0 || len(rows[0]) == 0 {
			row.Empty = true
			return row
		}
		if n, ok := cellInt64(rows[0][0]); ok {
			row.MaxCommitLSN = n
			row.BytesBehind = res.CurrentWalBytes - n
		} else {
			row.Empty = true
		}
		return row
	}
	// One aggregate statement first; any failure (a raw table missing, for
	// instance) falls back to one statement per table so the record names it.
	var parts []string
	for _, t := range tables {
		parts = append(parts, fmt.Sprintf("SELECT '%s' AS t, max(`%s`) AS lsn FROM %s", t, cdcColCommitLSN, sm.fullTableName(t)))
	}
	byTable := map[string]cdcTableFreshness{}
	if len(parts) > 0 {
		// The union is one statement whose compile step resolves every table's
		// metadata; while heavy statements hold a shared warehouse that step
		// alone can take minutes, with single-table statements still answering
		// in under a second. So the union gets a budget; past it the statement
		// is cancelled (awaitSQLResult cancels it when the context ends, while
		// it waits and while it polls) and the per-table path answers, one
		// short statement each, and the result says so.
		uctx, ucancel := context.WithTimeout(ctx, cdcFreshnessUnionBudget)
		rows, qerr := runStatementRows(uctx, sm, strings.Join(parts, " UNION ALL "))
		ucancel()
		if qerr != nil && errors.Is(qerr, context.DeadlineExceeded) && ctx.Err() == nil {
			res.Note = fmt.Sprintf("the aggregate freshness statement did not finish within %s (the warehouse was busy: its compile step waits behind heavy statements); the per-table statements answered instead", cdcFreshnessUnionBudget)
			mod.logger.Warn("cdc_freshness: the aggregate statement exceeded its budget; per-table statements instead", slog.Duration("budget", cdcFreshnessUnionBudget), slog.Int("tables", len(parts)))
		}
		if qerr == nil {
			for _, r := range rows {
				if len(r) < 2 {
					continue
				}
				name, _ := r[0].(string)
				row := cdcTableFreshness{Table: name}
				if n, ok := cellInt64(r[1]); ok {
					row.MaxCommitLSN = n
					row.BytesBehind = res.CurrentWalBytes - n
				} else {
					row.Empty = true
				}
				byTable[name] = row
			}
		}
	}
	// When the aggregate failed, one catalog query tells whether the schema has
	// any table at all; before the first seed it has none, and walking every
	// table with a failing statement would only repeat the same answer.
	schemaEmpty := false
	if len(byTable) == 0 && len(tables) > 0 {
		if n, cerr := deltaTableCount(ctx, sm); cerr == nil && n == 0 {
			schemaEmpty = true
		}
	}
	for _, t := range tables {
		row, ok := byTable[t]
		if !ok && schemaEmpty {
			row = cdcTableFreshness{Table: t, Error: "raw table missing: the Delta schema has no tables yet"}
		} else if !ok {
			row = perTable(t)
		}
		res.Tables = append(res.Tables, row)
		res.TablesChecked++
		if row.Empty {
			res.TablesEmpty++
		}
		if row.Error == "" && !row.Empty && row.BytesBehind > res.MaxBytesBehind {
			res.MaxBytesBehind = row.BytesBehind
		}
	}
	return res, nil
}

// cdcScriptTablesArgs names the tables a verification reads.
type cdcScriptTablesArgs struct {
	Tables []string `json:"tables"`
}

// cdcParityResult compares row counts between each source table and its
// deduplicated Delta view (v_bg_<table>) with the module's own credentials.
// Counts agree when the pipeline is quiescent; a frozen-LSN comparison is the
// next step, not this one.
type cdcParityResult struct {
	Tables  []cdcTableParity `json:"tables"`
	Checked int              `json:"checked"`
	Matched int              `json:"matched"`
	// Unchecked counts the requested tables that could not be compared (a
	// count failed on either side, the deduplicated view does not exist yet,
	// or the table is not one of this deployment's); each is listed in Tables
	// with its error.
	Unchecked int    `json:"unchecked"`
	AllMatch  bool   `json:"all_match"`
	Error     string `json:"error,omitempty"`
}

// parityAllMatch is the summary a caller may act on: every requested table was
// compared and every comparison matched. A table that could not be compared
// makes it false, because a partial comparison is not parity.
func parityAllMatch(checked, matched, unchecked int) bool {
	return checked > 0 && unchecked == 0 && matched == checked
}

// cdcTableParity is one table's comparison. A row with an error was not
// compared: its counts are not readings.
type cdcTableParity struct {
	Table     string `json:"table"`
	PGRows    int64  `json:"pg_rows"`
	DeltaRows int64  `json:"delta_rows"`
	Match     bool   `json:"match"`
	// ViewMissing is set when the deduplicated view does not exist yet: the
	// views pass creates v_bg_<table> on its next tick after a table is seeded
	// for the first time. Such a table is not compared; RawRows carries the raw
	// table's row count for information.
	ViewMissing bool   `json:"view_missing,omitempty"`
	RawRows     *int64 `json:"raw_rows,omitempty"`
	Error       string `json:"error,omitempty"`
}

// markViewMissing records a table whose deduplicated view does not exist yet.
// It is not compared and carries an error, so it counts as unchecked: the raw
// table holds every version of a key, and its row count can equal the source's
// while the deduplicated data differs. The raw count is kept for information
// when it could be read.
func (row *cdcTableParity) markViewMissing(rawRows int64, rawErr error) {
	row.ViewMissing = true
	row.Error = "the deduplicated view does not exist yet: not compared"
	if rawErr != nil {
		row.Error += "; raw count: " + rawErr.Error()
		return
	}
	row.RawRows = &rawRows
}

// isMissingObjectError reports a Databricks "table or view not found" failure.
func isMissingObjectError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "TABLE_OR_VIEW_NOT_FOUND") || strings.Contains(msg, "SQLSTATE: 42P01")
}

func (mod *Service) cdcScriptParityActivity(ctx context.Context, args cdcScriptTablesArgs) (*cdcParityResult, error) {
	res := &cdcParityResult{Tables: []cdcTableParity{}}
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	srcPool, err := ctrl.srcQueryPool(ctx)
	if err != nil {
		return nil, fmt.Errorf("source pool: %w", err)
	}
	defer srcPool.Close()
	ctrl.pool = srcPool
	configured, err := ctrl.resolveTableList(ctx)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for _, t := range configured {
		allowed[t] = true
	}
	tables := args.Tables
	if len(tables) == 0 {
		tables = configured
	}
	sm, err := newSchemaManager(ctrl.databricksConfig(), ctrl.mc.DatabricksPAT, ctrl.logger)
	if err != nil {
		return nil, fmt.Errorf("schema manager: %w", err)
	}
	// One aggregate statement over the views answers the common case in one
	// round trip; a table it did not answer (a view missing, a table outside
	// the configured list) falls back to its own statement below.
	deltaCounts := map[string]int64{}
	if len(tables) > 0 {
		var parts []string
		for _, t := range tables {
			if allowed[t] {
				parts = append(parts, fmt.Sprintf("SELECT '%s' AS t, count(*) AS n FROM %s", t, sm.fullTableName("v_bg_"+t)))
			}
		}
		if len(parts) > 0 {
			if rows, qerr := runStatementRows(ctx, sm, strings.Join(parts, " UNION ALL ")); qerr == nil {
				for _, r := range rows {
					if len(r) < 2 {
						continue
					}
					name, _ := r[0].(string)
					if n, ok := cellInt64(r[1]); ok {
						deltaCounts[name] = n
					}
				}
			}
		}
	}
	for _, t := range tables {
		row := cdcTableParity{Table: t}
		if !allowed[t] {
			row.Error = "not a CDC source table of this deployment"
			res.Tables = append(res.Tables, row)
			continue
		}
		if qerr := srcPool.QueryRow(ctx, "SELECT count(*) FROM "+pgx.Identifier{cdcSourceSchema, t}.Sanitize()).Scan(&row.PGRows); qerr != nil {
			row.Error = "source count: " + qerr.Error()
			res.Tables = append(res.Tables, row)
			continue
		}
		if n, ok := deltaCounts[t]; ok {
			row.DeltaRows = n
			row.Match = row.PGRows == row.DeltaRows
			res.Checked++
			if row.Match {
				res.Matched++
			}
			res.Tables = append(res.Tables, row)
			continue
		}
		n, qerr := statementCount(ctx, sm, "SELECT count(*) FROM "+sm.fullTableName("v_bg_"+t))
		if qerr != nil && isMissingObjectError(qerr) {
			// The dedup view is created by the views pass after the first seed
			// of a table. Until then the table is not compared; the raw table
			// is counted for information only.
			raw, rerr := statementCount(ctx, sm, "SELECT count(*) FROM "+sm.fullTableName(t))
			row.markViewMissing(raw, rerr)
			res.Tables = append(res.Tables, row)
			continue
		}
		if qerr != nil {
			row.Error = "delta count: " + qerr.Error()
			res.Tables = append(res.Tables, row)
			continue
		}
		row.DeltaRows = n
		row.Match = row.PGRows == row.DeltaRows
		res.Checked++
		if row.Match {
			res.Matched++
		}
		res.Tables = append(res.Tables, row)
	}
	res.Unchecked = len(res.Tables) - res.Checked
	res.AllMatch = parityAllMatch(res.Checked, res.Matched, res.Unchecked)
	return res, nil
}

// cdcCredentialStatus is the reminder half of the credential-lifecycle
// program: how long the module's own credentials have left. The PAT's expiry
// comes from the token API (the nearest expiry over the caller's tokens, since
// the API does not say which token is in use), the SP secret's from the
// deployment's configuration (no workspace API exposes it); nothing is rotated
// here and no credential value leaves the module.
type cdcCredentialStatus struct {
	CheckedAt        string `json:"checked_at"`
	PATTokens        int    `json:"pat_tokens"`
	PATNearestExpiry string `json:"pat_nearest_expiry,omitempty"`
	// The three days-left values are null when the expiry is not known (no
	// expiring token listed, no date configured) and negative when the
	// credential expired that many days ago: a reminder must tell "unknown"
	// from "already past".
	PATDaysLeft           *int64 `json:"pat_days_left"`
	PATSource             string `json:"pat_source"`
	PATError              string `json:"pat_error,omitempty"`
	AuthError             bool   `json:"auth_error"`
	SPClientID            string `json:"sp_client_id,omitempty"`
	SPSecretExpiresAt     string `json:"sp_secret_expires_at,omitempty"`
	SPSecretDaysLeft      *int64 `json:"sp_secret_days_left"`
	SPSecretSource        string `json:"sp_secret_source"`
	NearestExpiryDaysLeft *int64 `json:"nearest_expiry_days_left"`
	NearestCredential     string `json:"nearest_credential"`
}

// parseExpiry accepts RFC 3339 or a plain date. An empty value is "not set":
// the zero time and no error. A value in any other form is an error, which
// the configuration's Validate reports at start with the key's name.
func parseExpiry(v string) (time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is neither an RFC 3339 time nor a YYYY-MM-DD date", v)
}

// daysLeft is the whole days from now to t, rounded down, and nil when t is
// not known: 0 for a credential that expires within a day, -1 for one that
// expired less than a day ago, so an expired credential never reads as valid.
func daysLeft(now, t time.Time) *int64 {
	if t.IsZero() {
		return nil
	}
	d := int64(math.Floor(t.Sub(now).Hours() / 24))
	return &d
}

// nearestExpiry picks, among the credentials whose expiry is known, the one
// with the fewest days left; one that already expired is the nearest of all.
func nearestExpiry(pat, sp *int64) (*int64, string) {
	switch {
	case pat != nil && (sp == nil || *pat <= *sp):
		return pat, "pat"
	case sp != nil:
		return sp, "sp_secret"
	default:
		return nil, ""
	}
}

func (mod *Service) cdcScriptCredentialStatusActivity(ctx context.Context, _ cdcScriptNoArgs) (*cdcCredentialStatus, error) {
	now := time.Now().UTC()
	res := &cdcCredentialStatus{CheckedAt: now.Format(time.RFC3339), PATSource: "token API", SPSecretSource: "configuration", SPClientID: mod.cfg.DatabricksClientID}
	patConfigured, err := parseExpiry(mod.cfg.DatabricksPATExpiresAt)
	if err != nil {
		return nil, fmt.Errorf("databricks_pat_expires_at: %w", err)
	}
	spExpiry, err := parseExpiry(mod.cfg.DatabricksClientSecretExpiresAt)
	if err != nil {
		return nil, fmt.Errorf("databricks_client_secret_expires_at: %w", err)
	}
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	sm, err := newSchemaManager(ctrl.databricksConfig(), ctrl.mc.DatabricksPAT, ctrl.logger)
	if err != nil {
		return nil, fmt.Errorf("schema manager: %w", err)
	}
	tokens, terr := sm.listTokens(ctx)
	if terr != nil {
		res.PATError = terr.Error()
		res.AuthError = isAuthError(terr)
		if !patConfigured.IsZero() {
			res.PATNearestExpiry = patConfigured.Format(time.RFC3339)
			res.PATDaysLeft = daysLeft(now, patConfigured)
			res.PATSource = "configuration (token API not readable)"
		}
	} else {
		res.PATTokens = len(tokens)
		var nearest time.Time
		for _, tk := range tokens {
			if tk.ExpiryTime <= 0 {
				continue
			}
			t := time.UnixMilli(tk.ExpiryTime).UTC()
			if nearest.IsZero() || t.Before(nearest) {
				nearest = t
			}
		}
		if !nearest.IsZero() {
			res.PATNearestExpiry = nearest.Format(time.RFC3339)
			res.PATDaysLeft = daysLeft(now, nearest)
		}
	}
	if !spExpiry.IsZero() {
		res.SPSecretExpiresAt = spExpiry.Format(time.RFC3339)
		res.SPSecretDaysLeft = daysLeft(now, spExpiry)
	} else {
		res.SPSecretSource = "not configured"
	}
	res.NearestExpiryDaysLeft, res.NearestCredential = nearestExpiry(res.PATDaysLeft, res.SPSecretDaysLeft)
	return res, nil
}

// deltaTableCount counts the objects of the module's Delta schema through the
// catalog's information schema (one statement, whatever the table count).
func deltaTableCount(ctx context.Context, sm *schemaManager) (int64, error) {
	return statementCount(ctx, sm, fmt.Sprintf("SELECT count(*) FROM `%s`.information_schema.tables WHERE table_schema = '%s'", sm.cfg.DatabricksCatalog, sm.cfg.DatabricksSchema))
}

// --- registration and the Starlark dictionary --------------------------------

// cdcScriptFns are the activity handles of the surface, set by registerScriptActivities.
type cdcScriptFns struct {
	status          temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcStatusSnapshot]
	slot            temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcSlotResult]
	publicationDiff temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcPublicationDiffResult]
	freshness       temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcFreshnessResult]
	parity          temporalutil.ExecuteActivityFunc[cdcScriptTablesArgs, cdcParityResult]
	credentials     temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcCredentialStatus]
	compaction      temporalutil.ExecuteActivityFunc[cdcScriptSchemaArgs, cdcCompactionStatus]
	prepareSource   temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcWorkflowHandle]
	start           temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcWorkflowHandle]
	resume          temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcWorkflowHandle]
	stop            temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcStopResult]
	repair          temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcWorkflowHandle]
	dropSlotRemnant temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcDropSlotResult]
	ensureRawTable  temporalutil.ExecuteActivityFunc[cdcScriptTableArgs, cdcEnsureRawTableResult]
}

// cdcScriptOnce is the retry policy of the mutating functions: one attempt, so
// a start or a drop is never repeated by the activity machinery; the agent
// engine's approval binds the single call.
var cdcScriptOnce = &temporal.RetryPolicy{MaximumAttempts: 1}

// cdcScriptReadRetry retries a read once after a short wait.
var cdcScriptReadRetry = &temporal.RetryPolicy{InitialInterval: 5 * time.Second, MaximumAttempts: 2}

func (mod *Service) registerScriptActivities(w worker.Worker) {
	read := temporalutil.Timeout{StartToClose: 3 * time.Minute}
	fns := &cdcScriptFns{}
	fns.status = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_status", mod.cdcScriptStatusActivity, read, temporalutil.WithActivityRetryPolicy(cdcScriptReadRetry))
	fns.slot = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_slot", mod.cdcScriptSlotActivity, read, temporalutil.WithActivityRetryPolicy(cdcScriptReadRetry))
	fns.publicationDiff = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_publication_diff", mod.cdcScriptPublicationDiffActivity, temporalutil.Timeout{StartToClose: 15 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptReadRetry))
	fns.freshness = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_freshness", mod.cdcScriptFreshnessActivity, temporalutil.Timeout{StartToClose: 10 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptReadRetry))
	fns.compaction = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_compaction_status", mod.cdcScriptCompactionActivity, temporalutil.Timeout{StartToClose: 5 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptReadRetry))
	fns.parity = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_parity", mod.cdcScriptParityActivity, temporalutil.Timeout{StartToClose: 15 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptReadRetry))
	fns.credentials = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_credential_status", mod.cdcScriptCredentialStatusActivity, temporalutil.Timeout{StartToClose: 2 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptReadRetry))
	fns.prepareSource = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_prepare_source", mod.cdcScriptPrepareSourceActivity, temporalutil.Timeout{StartToClose: 2 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptOnce))
	fns.start = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_start", mod.cdcScriptStartActivity, temporalutil.Timeout{StartToClose: 2 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptOnce))
	fns.resume = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_resume", mod.cdcScriptResumeActivity, temporalutil.Timeout{StartToClose: 2 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptOnce))
	fns.stop = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_stop", mod.cdcScriptStopActivity, temporalutil.Timeout{StartToClose: cdcStopWaitMax + 3*time.Minute, HeartbeatTimeout: 2 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptOnce))
	fns.repair = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_repair", mod.cdcScriptRepairActivity, temporalutil.Timeout{StartToClose: 2 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptOnce))
	fns.dropSlotRemnant = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_drop_slot_remnant", mod.cdcScriptDropSlotRemnantActivity, temporalutil.Timeout{StartToClose: 2 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptOnce))
	fns.ensureRawTable = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_ensure_raw_table", mod.cdcScriptEnsureRawTableActivity, temporalutil.Timeout{StartToClose: 15 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptOnce))
	mod.script = fns
}

// toDict renders an activity result as a Starlark-friendly dictionary keyed by
// the json names; integral numbers stay integers. It runs in workflow code: the
// encoding of a struct is ordered, and the map walk below mutates values in
// place by key, so the result does not depend on iteration order.
//
//workflowcheck:ignore deterministic: json encoding of a typed result, in-place normalization keyed by name
func toDict(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return normalizeNumbers(out).(map[string]any), nil
}

//workflowcheck:ignore deterministic: values are replaced in place by key, the order of the walk does not matter
func normalizeNumbers(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = normalizeNumbers(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = normalizeNumbers(val)
		}
		return t
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return f
		}
		return t.String()
	default:
		return v
	}
}

func dictResult[R any](ctx workflow.Context, f temporalutil.Future[R]) (map[string]any, error) {
	r, err := f.Get(ctx)
	if err != nil {
		return nil, err
	}
	return toDict(r)
}

// softReadError is what a read returns in place of raising when its caller asked
// for the soft form: the error's text under "error" and nothing else, so a
// caller that tests the key cannot mistake it for a reading.
func softReadError(err error) map[string]any {
	return map[string]any{"error": err.Error()}
}

// StarDict is the module's Starlark surface. Only called when AgenticWorkflowsEnabled.
func (mod *Service) StarDict() scriptrt.StarDict {
	if mod.script == nil {
		return scriptrt.StarDict{}
	}
	fns := mod.script
	none := []scriptrt.Param{}
	ret := func(doc string) []scriptrt.Return { return []scriptrt.Return{{Name: "result", Doc: doc}} }
	return scriptrt.StarDict{
		"cdc_status": scriptrt.MakeStarFn("CDC pipeline status for the caller's tenant: the manager, stager, applier, prepare-source and clean-source workflow states, the run manifest and the stopped-run record (read-only).", none,
			ret("dict: {cdc_enabled, all_tables, workflows: {label: status}, workflow_ids, pending_activities: {label: [{activity, state, attempt, maximum_attempts, last_failure, last_failure_timeout (the kind when the last failure was a Temporal timeout: Heartbeat is a lost worker), scheduled_ago_seconds, last_started_ago_seconds, last_heartbeat_ago_seconds, last_worker}]} (what a workflow waits on: attempts above 1 with a failure text are a retrying activity, a stall or a churn behind a Running state), manager_running, stream_blocked: {reason, workflow, activity, attempt, detail} when a pending activity failed on a fault no retry passes (reason source_truncate: a TRUNCATE on a published table, which the stager fails closed on at every attempt until a stop and a fresh start), manifest: {run_id, consistent_lsn, seed_complete, epoch, repair_pending, saved_at} or None, stopped_run: {run_id, epoch, slot_name, stopped_at} or None, state_store_error}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.status(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_slot": scriptrt.MakeStarFn("The configured replication slot's row on the source (presence, active, wal_status, LSNs, retained bytes against the watchdog budget) and whether a manager runs (read-only).", none,
			ret("dict: {slot_name, present, active, wal_status, restart_lsn, confirmed_flush_lsn, current_wal_lsn, retained_bytes, budget_bytes, budget_used_pct, max_idle_seconds, manager_running (None when the manager's state could not be read), workflow_state_error (why, in that case)}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.slot(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_publication_diff": scriptrt.MakeStarFn("The configured table list against the source publication and the raw Delta tables: unpublished tables, tables without a raw table, raw tables missing source columns, raw columns whose type is not the one the source column maps to (read-only; one DESCRIBE per table). Columns the raw table has and the source dropped are listed as extra_columns and are not drift. A failed read raises; with soft=True it returns {error} instead, for workflow code that has to go on without the diff (a program cannot catch an error).",
			[]scriptrt.Param{{Name: "soft", Doc: "Return {error: text} instead of raising when the read fails.", Optional: true, Default: false}},
			ret("dict: {publication, publication_exists, delta_schema, tables, published, unpublished, missing_raw_tables, missing_columns: {table: [columns]}, type_mismatches: {table: [{column, source_type, want_type, raw_type}]}, extra_columns: {table: [columns]}, drifted}; with soft=True and a failed read: {error}"),
			func(ctx workflow.Context, soft bool) (map[string]any, error) {
				r, err := dictResult(ctx, fns.publicationDiff(ctx, cdcScriptNoArgs{}))
				if err != nil && soft {
					return softReadError(err), nil
				}
				return r, err
			}),
		"cdc_freshness": scriptrt.MakeStarFn("Delta liveness: the highest committed source LSN in each raw table against the primary's current WAL position, with a credential probe first, and before the probe the bytes the run's change log holds: what is staged and not applied yet, the applier's backlog, which the slot does not show because the stager confirms once a change is staged (read-only; the module's own Databricks credentials).", none,
			ret("dict: {probe_ok, auth_error, error, delta_schema, current_wal_lsn, current_wal_bytes, change_log_bytes (-1 when not read), change_log_run_id, change_log_error, tables: [{table, max_commit_lsn, bytes_behind, empty, error}], tables_checked, tables_empty, max_bytes_behind}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.freshness(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_parity": scriptrt.MakeStarFn("Row-count parity between source tables and their deduplicated Delta views (v_bg_<table>), with the module's own credentials; an empty list means every configured table (read-only; meaningful when the pipeline is quiescent).",
			[]scriptrt.Param{{Name: "tables", Doc: "Source table names to compare; empty for all configured tables.", Optional: true, Default: []string{}}},
			ret("dict: {tables: [{table, pg_rows, delta_rows, match, view_missing, raw_rows, error}], checked, matched, unchecked, all_match}; all_match is true only when every requested table was compared and matched (unchecked counts the tables whose row carries an error); view_missing marks a table whose dedup view does not exist yet: it is not compared and counts as unchecked, and raw_rows is its raw table's row count, for information only"),
			func(ctx workflow.Context, tables []string) (map[string]any, error) {
				return dictResult(ctx, fns.parity(ctx, cdcScriptTablesArgs{Tables: tables}))
			}),
		"cdc_compaction_status": scriptrt.MakeStarFn("The history compaction's state for a Delta schema, from the compaction job's own state table (never the raw tables): OK, STALE (the daily job has not observed the schema for 36 h), WAITING (no cutoff yet), WINDOW_NOT_KEPT (a hot table the last pass did not stamp: its statements failed), RUNNING, NOT_COVERED, NOT_CONFIGURED or UNKNOWN (a statement of the read failed, or a hot table's old row carries a skip reason that cannot tell a skip from a failure), with the numbers behind it (read-only).",
			[]scriptrt.Param{{Name: "schema", Doc: "The Delta schema to look at; empty for the module's own.", Optional: true, Default: ""}},
			ret("dict: {state_table, catalog, schema, state, reason, schema_row, updated_at, updated_ago_hours, cutoff_lsn, max_lsn_now, observations, rows_observed, last_reason, tables_visited, tables_compacted_last_pass, rewrites_total, last_compacted_at, last_compacted_ago_hours, hot_tables: [{table, last_action, last_reason, updated_at, compacted_at, missed_last_pass, last_pass_unknown}], hot_tables_missed_last_pass (a hot table the last pass did not stamp), hot_tables_last_pass_unknown (not stamped either, but the row's last reason is a skip the job decides before its statements run, an empty or unkeyed table, recorded by an earlier pass: still skipped or failed since, the row cannot say), hot_tables_absent (no row at all: never seen with data on this deployment, never a missed pass), running, lock_holder, lock_expires_at, error}"),
			func(ctx workflow.Context, schema string) (map[string]any, error) {
				return dictResult(ctx, fns.compaction(ctx, cdcScriptSchemaArgs{Schema: schema}))
			}),
		"cdc_credential_status": scriptrt.MakeStarFn("Days left on the module's own Databricks credentials, for the credential-lifecycle reminder: the PAT's nearest expiry from the token API (the caller's tokens; the API does not say which is in use) and the SP secret's expiry from the deployment's configuration; nothing is rotated and no credential value is returned (read-only).",
			nil,
			ret("dict: {checked_at, pat_tokens, pat_nearest_expiry, pat_days_left, pat_source, pat_error, auth_error, sp_client_id, sp_secret_expires_at, sp_secret_days_left, sp_secret_source, nearest_expiry_days_left, nearest_credential}; a days_left value is None when the expiry is not known and negative when the credential already expired (-1 within the first day after the expiry)"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.credentials(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_prepare_source": scriptrt.MakeStarFn("Start the prepare-source workflow (publication, replica identity) for the caller's tenant. Mutating: refused while any pipeline workflow runs; a prepare-source that already runs is reported with started false and its ids.", none,
			ret("dict: {started, workflow_id, run_id, refused, message}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.prepareSource(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_start": scriptrt.MakeStarFn("Start the cdc-manager without looking at the state first: with no manifest (or a manifest with neither a complete seed nor a consistent point) it bootstraps, which truncates the raw tables and re-seeds; on an intact manifest and slot it continues that run (cdc_resume starts only in that case); a running manager is reported with started false and its ids, not restarted. Mutating, high tier.", none,
			ret("dict: {started, workflow_id, run_id, refused, message}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.start(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_resume": scriptrt.MakeStarFn("Start the cdc-manager only on a run it will continue: a manifest that is not a pending repair, with its slot present and its WAL not lost, and either a complete seed (the manager restarts the consumers and watches) or a consistent point (it finishes the seed). Any other state is refused with what a start would do there instead, and a manager that already runs is reported with started false, and one whose state could not be read is refused; the manager is started resume-only, so it fails instead of bootstrapping when the run is gone by the time it looks (a full stop in between); nothing is truncated and no slot is created or dropped. Mutating.", none,
			ret("dict: {started, workflow_id, run_id, cdc_run_id, epoch, refused, message}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.resume(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_stop": scriptrt.MakeStarFn("Full teardown: cancel the consumers and the manager, wait until they stopped, drop the slot and remove the manifest. Mutating; idempotent.", none,
			ret("dict: {cancelled, still_running, slot_dropped, manifest_removed, refused, warning}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.stop(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_repair": scriptrt.MakeStarFn("Start the slot-loss repair for the run the manager stopped (needs the stopped-run record and cdc_repair_enabled); refused, with the running execution's ids, while the manager or a repair runs. Mutating.", none,
			ret("dict: {started, workflow_id, run_id, cdc_run_id, epoch, refused, message}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.repair(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_drop_slot_remnant": scriptrt.MakeStarFn("Drop the configured slot only when PostgreSQL reports its WAL lost, or when nothing attends it (no walsender holds it and neither the manager nor the stager runs); an attended slot, or one whose workflows' state could not be read, is refused. A lost slot is dropped whatever holds it; an unattended one only while it is still inactive, so one a walsender attaches to after the check is refused, not dropped. Mutating, high tier.", none,
			ret("dict: {slot_name, present, active, wal_status, manager_running, stager_running, workflow_state_error, allowed, reason, dropped}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.dropSlotRemnant(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_ensure_raw_table": scriptrt.MakeStarFn("Create the raw Delta table for one configured source table, or add the source columns it misses (the applier's own ensure path; DDL on Delta). Mutating.",
			[]scriptrt.Param{{Name: "table", Doc: "The source table name (must be in the deployment's CDC table list)."}},
			ret("dict: {table, delta_table, created, columns_added, refused}"),
			func(ctx workflow.Context, table string) (map[string]any, error) {
				return dictResult(ctx, fns.ensureRawTable(ctx, cdcScriptTableArgs{Table: table}))
			}),
	}
}
