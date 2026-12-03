// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

func TestAgenticWorkflowsEnabledNeedsBothFlags(t *testing.T) {
	for _, tc := range []struct{ cdc, agentic, want bool }{
		{false, false, false}, {true, false, false}, {false, true, false}, {true, true, true},
	} {
		mod := &Service{cfg: &ModuleConfig{CDCEnabled: tc.cdc, CDCAgenticWorkflowsEnabled: tc.agentic}}
		if got := mod.AgenticWorkflowsEnabled(); got != tc.want {
			t.Errorf("cdc_enabled=%v cdc_agentic_workflows_enabled=%v: AgenticWorkflowsEnabled = %v, want %v", tc.cdc, tc.agentic, got, tc.want)
		}
	}
	if (&Service{}).AgenticWorkflowsEnabled() {
		t.Error("a Service without config must not enable scripting")
	}
}

func TestStarDictExposesEveryFunctionOnceRegistered(t *testing.T) {
	mod := &Service{cfg: &ModuleConfig{CDCEnabled: true, CDCAgenticWorkflowsEnabled: true}}
	if n := len(mod.StarDict()); n != 0 {
		t.Fatalf("without registered activities the dict must be empty, got %d entries", n)
	}
	mod.script = &cdcScriptFns{}
	d := mod.StarDict()
	want := []string{"cdc_status", "cdc_slot", "cdc_publication_diff", "cdc_freshness", "cdc_parity", "cdc_credential_status", "cdc_compaction_status", "cdc_prepare_source", "cdc_start", "cdc_resume", "cdc_stop", "cdc_repair", "cdc_drop_slot_remnant", "cdc_ensure_raw_table"}
	for _, name := range want {
		if _, ok := d[name]; !ok {
			t.Errorf("missing function %s", name)
		}
	}
	if len(d) != len(want) {
		t.Errorf("dict has %d functions, want %d", len(d), len(want))
	}
}

type fakeDescriber struct {
	statuses map[string]enumspb.WorkflowExecutionStatus
	errs     map[string]error
	pending  map[string][]*workflowpb.PendingActivityInfo
}

func (f fakeDescriber) DescribeWorkflowExecution(_ context.Context, id, _ string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	if err, ok := f.errs[id]; ok {
		return nil, err
	}
	st, ok := f.statuses[id]
	if !ok {
		return nil, serviceerror.NewNotFound("no such workflow")
	}
	return &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{Status: st}, PendingActivities: f.pending[id]}, nil
}

func withMemStore(t *testing.T) *memStore {
	t.Helper()
	ms := newMemStore()
	prev := openStateStore
	openStateStore = func(context.Context, *ModuleConfig) (cdcStore, error) { return ms, nil }
	t.Cleanup(func() { openStateStore = prev })
	return ms
}

func TestStatusSnapshotReportsWorkflowsManifestAndRecord(t *testing.T) {
	ms := withMemStore(t)
	ctx := context.Background()
	if err := writeManifest(ctx, ms, &cdcManifest{RunID: "run-1", ConsistentLSN: "0/10", SeedComplete: true, Epoch: 2}); err != nil {
		t.Fatal(err)
	}
	if err := writeStoppedRun(ctx, ms, &cdcStoppedRun{RunID: "run-0", Epoch: 1, SlotName: "slot", StoppedAt: "t0"}); err != nil {
		t.Fatal(err)
	}
	mod := &Service{cfg: &ModuleConfig{CDCEnabled: true, CDCAllTables: true, CDCRepairEnabled: true, CDCAgenticWorkflowsEnabled: true, CDCSlotName: "slot", CDCPublicationName: "pub"}, tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle), logger: slog.Default()}
	fd := fakeDescriber{
		statuses: map[string]enumspb.WorkflowExecutionStatus{cdcManagerWorkflowID: enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING, cdcApplierWorkflowID: enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED},
		errs:     map[string]error{cdcStagerWorkflowID: errors.New("temporal unavailable")},
	}
	snap, err := mod.statusSnapshot(ctx, fd)
	if err != nil {
		t.Fatalf("statusSnapshot: %v", err)
	}
	want := map[string]string{cdcManagerWorkflowID: "Running", cdcApplierWorkflowID: "Completed", cdcStagerWorkflowID: "Unknown(temporal unavailable)", cdcPrepareSourceWorkflowID: "NotFound", cdcCleanSourceWorkflowID: "NotFound"}
	for label, st := range want {
		if snap.Workflows[label] != st {
			t.Errorf("%s = %q, want %q", label, snap.Workflows[label], st)
		}
		if snap.WorkflowIDs[label] != label {
			t.Errorf("single-tenant id for %s = %q, want the logical id", label, snap.WorkflowIDs[label])
		}
	}
	if !snap.ManagerRunning || !snap.CDCEnabled || !snap.AllTables || !snap.RepairEnabled || !snap.AgenticWorkflowsEnabled || snap.SlotName != "slot" || snap.Publication != "pub" {
		t.Errorf("flags: %+v", snap)
	}
	if snap.Manifest == nil || snap.Manifest.RunID != "run-1" || !snap.Manifest.SeedComplete || snap.Manifest.Epoch != 2 {
		t.Errorf("manifest summary = %+v", snap.Manifest)
	}
	if snap.StoppedRun == nil || snap.StoppedRun.RunID != "run-0" || snap.StoppedRun.Epoch != 1 {
		t.Errorf("stopped-run summary = %+v", snap.StoppedRun)
	}
	if snap.StateStoreErr != "" {
		t.Errorf("unexpected state store error %q", snap.StateStoreErr)
	}
	// No dispatch context: the workflow states are left out, as the route does.
	bare, err := mod.statusSnapshot(ctx, nil)
	if err != nil || len(bare.Workflows) != 0 || bare.Manifest == nil {
		t.Errorf("nil describer: err=%v workflows=%v manifest=%v", err, bare.Workflows, bare.Manifest)
	}
}

func TestStatusSnapshotMultitenantRequiresTenant(t *testing.T) {
	withMemStore(t)
	mod := &Service{cfg: &ModuleConfig{CDCEnabled: true}, tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti), logger: slog.Default()}
	if _, err := mod.statusSnapshot(context.Background(), fakeDescriber{}); err == nil {
		t.Fatal("expected an error without tenant context in multitenant mode")
	}
	snap, err := mod.statusSnapshot(tenantContext(testTenantID, testTenantUUID), fakeDescriber{})
	if err != nil {
		t.Fatalf("with tenant context: %v", err)
	}
	if got := snap.WorkflowIDs[cdcManagerWorkflowID]; got != scopedID(testTenantID, testTenantUUID, cdcManagerWorkflowID) {
		t.Errorf("manager id = %q, want the tenant-scoped id", got)
	}
}

func TestDropRemnantAllowed(t *testing.T) {
	unanswered := errors.New("describe cdc-manager: temporal unavailable")
	for _, tc := range []struct {
		name     string
		wal      string
		active   bool
		manager  bool
		stager   bool
		stateErr error
		want     bool
		evict    bool // only a lost slot is dropped whatever holds it
	}{
		{"lost, attended", "lost", false, true, true, nil, true, true},
		{"lost, a walsender still attached", "lost", true, false, false, nil, true, true},
		{"lost, nothing runs", "lost", false, false, false, nil, true, true},
		{"lost, workflow state unknown", "lost", false, false, false, unanswered, true, true},
		{"unattended", "reserved", false, false, false, nil, true, false},
		{"unattended, extended", "extended", false, false, false, nil, true, false},
		{"manager runs", "reserved", false, true, false, nil, false, false},
		{"stager runs without a manager", "reserved", false, false, true, nil, false, false},
		{"a walsender holds it, no workflow runs", "reserved", true, false, false, nil, false, false},
		{"a walsender holds it, manager and stager run", "extended", true, true, true, nil, false, false},
		{"workflow state unknown", "reserved", false, false, false, unanswered, false, false},
		{"workflow state unknown, unreserved", "unreserved", false, false, false, unanswered, false, false},
	} {
		got, evict, reason := dropRemnantAllowed(tc.wal, tc.active, tc.manager, tc.stager, tc.stateErr)
		if got != tc.want || evict != tc.evict || reason == "" {
			t.Errorf("%s: allowed=%v evict=%v (%q), want allowed=%v evict=%v", tc.name, got, evict, reason, tc.want, tc.evict)
		}
	}
	// The refusal for a slot in use names no step to take first: the recovery
	// program reads "stop the pipeline first" as an ordering instruction, and a
	// streaming slot under a stopped manager is resumed, not torn down.
	if _, _, reason := dropRemnantAllowed("reserved", true, false, false, nil); strings.Contains(reason, "first") {
		t.Errorf("in-use refusal names a first step: %q", reason)
	}
}

// TestResumeRefusalFollowsTheManagersBranches pins cdc_resume's guard to what a
// manager started on the same state does first (the reconcile loop in
// cdc_manager.go): it is allowed only where the manager continues the run.
func TestResumeRefusalFollowsTheManagersBranches(t *testing.T) {
	seeded := &cdcManifest{RunID: "run-1", ConsistentLSN: "0/16B3748", SeedComplete: true, Epoch: 2}
	seeding := &cdcManifest{RunID: "run-1", ConsistentLSN: "0/16B3748"}
	noPoint := &cdcManifest{RunID: "run-1"}
	repairOwed := &cdcManifest{RunID: "run-1", ConsistentLSN: "0/16B3748", RepairPending: true, Epoch: 3}
	repairDone := &cdcManifest{RunID: "run-1", ConsistentLSN: "0/16B3748", RepairPending: true, SeedComplete: true, Epoch: 3}
	for _, tc := range []struct {
		name       string
		m          *cdcManifest
		slotExists bool
		slotLost   bool
		allowed    bool
		names      string
	}{
		{"seeded run, slot intact: the manager watches", seeded, true, false, true, ""},
		{"seed unfinished, consistent point, slot intact: the manager finishes the seed", seeding, true, false, true, ""},
		{"a repair whose seed completed is an ordinary seeded run", repairDone, true, false, true, ""},
		{"no manifest: a start bootstraps", nil, true, false, false, "truncates"},
		{"no manifest, no slot", nil, false, false, false, "truncates"},
		{"seeded run, slot gone: the manager stops again", seeded, false, false, false, "no slot"},
		{"seeded run, WAL lost", seeded, true, true, false, "WAL lost"},
		{"seed unfinished, slot gone: a start bootstraps", seeding, false, false, false, "no slot"},
		{"no consistent point: a start bootstraps", noPoint, true, false, false, "truncates"},
		{"a pending repair belongs to cdc_repair", repairOwed, true, false, false, "cdc_repair()"},
		{"a pending repair without its slot belongs to cdc_repair", repairOwed, false, false, false, "cdc_repair()"},
	} {
		got := resumeRefusal(tc.m, tc.slotExists, tc.slotLost)
		if (got == "") != tc.allowed {
			t.Errorf("%s: refusal %q, want allowed=%v", tc.name, got, tc.allowed)
		}
		if tc.names != "" && !strings.Contains(got, tc.names) {
			t.Errorf("%s: refusal %q does not name %q", tc.name, got, tc.names)
		}
		// The guard and the manager must agree: where the guard allows, the
		// manager's first branch is the watch loop or the seed resume, never
		// the stop on slot loss and never a bootstrap.
		if tc.m != nil && got == "" {
			p := &cdcProbeResult{ManifestExists: true, HasC: tc.m.ConsistentLSN != "", SeedComplete: tc.m.SeedComplete, SlotExists: tc.slotExists, SlotLost: tc.slotLost}
			stops := cdcSlotLostAfterSeed(p.SeedComplete, p)
			watches := p.ManifestExists && p.SlotExists && !p.SlotLost && p.SeedComplete
			resumesSeed := p.ManifestExists && p.HasC && p.SlotExists && !p.SlotLost
			if stops || (!watches && !resumesSeed) {
				t.Errorf("%s: the guard allows a state the manager does not continue (stops=%v watches=%v resumes seed=%v)", tc.name, stops, watches, resumesSeed)
			}
		}
	}
}

func TestSlotAttendantsFailsClosed(t *testing.T) {
	ctx := context.Background()
	running, completed := enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING, enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED
	// A manager that ended while its stager still streams.
	m, s, err := slotAttendants(ctx, fakeDescriber{statuses: map[string]enumspb.WorkflowExecutionStatus{cdcManagerWorkflowID: completed, cdcStagerWorkflowID: running}}, cdcManagerWorkflowID, cdcStagerWorkflowID)
	if err != nil || m || !s {
		t.Errorf("ended manager, running stager: manager=%v stager=%v err=%v", m, s, err)
	}
	// NotFound is definitively not running.
	m, s, err = slotAttendants(ctx, fakeDescriber{}, cdcManagerWorkflowID, cdcStagerWorkflowID)
	if err != nil || m || s {
		t.Errorf("no workflows: manager=%v stager=%v err=%v", m, s, err)
	}
	// Any other Describe error is returned, for either workflow: the guard must not read it as "not running".
	for _, id := range []string{cdcManagerWorkflowID, cdcStagerWorkflowID} {
		fd := fakeDescriber{
			statuses: map[string]enumspb.WorkflowExecutionStatus{cdcManagerWorkflowID: running, cdcStagerWorkflowID: running},
			errs:     map[string]error{id: errors.New("temporal unavailable")},
		}
		if _, _, err = slotAttendants(ctx, fd, cdcManagerWorkflowID, cdcStagerWorkflowID); err == nil || !strings.Contains(err.Error(), id) {
			t.Errorf("describe error on %s: err=%v, want an error naming it", id, err)
		}
		if allowed, _, _ := dropRemnantAllowed("reserved", false, false, false, err); allowed {
			t.Errorf("describe error on %s allowed the drop", id)
		}
	}
}

func TestMissingColumnsIsTheSortedDifference(t *testing.T) {
	plan := map[string]string{"id": "bigint", "name": "text", "_cdc_commit_lsn": "string", "updated_at": "timestamp"}
	known := map[string]bool{"id": true, "name": true}
	if got := missingColumns(plan, known); !reflect.DeepEqual(got, []string{"_cdc_commit_lsn", "updated_at"}) {
		t.Errorf("missing = %v", got)
	}
	if got := missingColumns(plan, map[string]bool{"id": true, "name": true, "_cdc_commit_lsn": true, "updated_at": true}); len(got) != 0 {
		t.Errorf("nothing missing, got %v", got)
	}
}

func TestToDictKeepsIntegersAndNesting(t *testing.T) {
	d, err := toDict(&cdcSlotResult{SlotName: "s", Present: true, RetainedBytes: 1 << 40, BudgetBytes: 10, BudgetUsedPct: 12.5})
	if err != nil {
		t.Fatal(err)
	}
	if d["retained_bytes"] != int64(1<<40) || d["budget_used_pct"] != 12.5 || d["present"] != true || d["slot_name"] != "s" {
		t.Errorf("dict = %v", d)
	}
	nested, err := toDict(&cdcPublicationDiffResult{Tables: []string{"a"}, MissingColumns: map[string][]string{"a": {"x"}}})
	if err != nil {
		t.Fatal(err)
	}
	cols, _ := nested["missing_columns"].(map[string]any)
	if list, _ := cols["a"].([]any); len(list) != 1 || list[0] != "x" {
		t.Errorf("nested = %v", nested)
	}
}

// Every activity of the surface takes one struct and returns one struct, the
// shapes the dynamic loader supports (cdc_workflow_shapes_test.go for workflows).
func TestScriptActivityShapes(t *testing.T) {
	mod := &Service{}
	ctxType := reflect.TypeFor[context.Context]()
	errType := reflect.TypeFor[error]()
	for name, act := range map[string]any{
		"cdc_script_status":            mod.cdcScriptStatusActivity,
		"cdc_script_slot":              mod.cdcScriptSlotActivity,
		"cdc_script_publication_diff":  mod.cdcScriptPublicationDiffActivity,
		"cdc_script_freshness":         mod.cdcScriptFreshnessActivity,
		"cdc_script_parity":            mod.cdcScriptParityActivity,
		"cdc_script_credential_status": mod.cdcScriptCredentialStatusActivity,
		"cdc_script_prepare_source":    mod.cdcScriptPrepareSourceActivity,
		"cdc_script_start":             mod.cdcScriptStartActivity,
		"cdc_script_resume":            mod.cdcScriptResumeActivity,
		"cdc_script_stop":              mod.cdcScriptStopActivity,
		"cdc_script_repair":            mod.cdcScriptRepairActivity,
		"cdc_script_drop_slot_remnant": mod.cdcScriptDropSlotRemnantActivity,
		"cdc_script_ensure_raw_table":  mod.cdcScriptEnsureRawTableActivity,
	} {
		fn := reflect.TypeOf(act)
		if fn.NumIn() != 2 || fn.In(0) != ctxType || fn.In(1).Kind() != reflect.Struct {
			t.Errorf("%s: want (context.Context, struct) inputs, got %v", name, fn)
		}
		if fn.NumOut() != 2 || fn.Out(0).Kind() != reflect.Ptr || fn.Out(0).Elem().Kind() != reflect.Struct || fn.Out(1) != errType {
			t.Errorf("%s: want (*struct, error) outputs, got %v", name, fn)
		}
	}
}

func TestFreshnessHelpers(t *testing.T) {
	for _, tc := range []struct {
		err  string
		auth bool
	}{
		{"SQL API request failed: HTTP 401 Unauthorized", true},
		{"Invalid access token", true},
		{"PERMISSION_DENIED: no warehouse", true},
		{"TABLE_OR_VIEW_NOT_FOUND", false},
		{"", false},
	} {
		var err error
		if tc.err != "" {
			err = errors.New(tc.err)
		}
		if got := isAuthError(err); got != tc.auth {
			t.Errorf("isAuthError(%q) = %v, want %v", tc.err, got, tc.auth)
		}
	}
	if n, ok := cellInt64("123456789012"); !ok || n != 123456789012 {
		t.Errorf("cellInt64 string = %d %v", n, ok)
	}
	if _, ok := cellInt64(nil); ok {
		t.Error("cellInt64(nil) must report no value")
	}
	if n, ok := cellInt64(float64(42)); !ok || n != 42 {
		t.Errorf("cellInt64 float = %d %v", n, ok)
	}
}

func TestIsMissingObjectError(t *testing.T) {
	if isMissingObjectError(nil) {
		t.Fatal("nil is not a missing-object error")
	}
	if !isMissingObjectError(errors.New("SQL failed: [TABLE_OR_VIEW_NOT_FOUND] The table or view `c`.`s`.`v_bg_t` cannot be found. SQLSTATE: 42P01")) {
		t.Fatal("TABLE_OR_VIEW_NOT_FOUND must be recognised")
	}
	if isMissingObjectError(errors.New("SQL failed: [INSUFFICIENT_PERMISSIONS] no SELECT on table")) {
		t.Fatal("a permission error is not a missing object")
	}
}

func TestIsFootprintRefusal(t *testing.T) {
	if !isFootprintRefusal(errors.New("a run manifest exists in the CDC state store — POST /lakehouse/cdc/stop (full teardown) before changing the source footprint")) {
		t.Fatal("the manifest refusal must be recognised")
	}
	if !isFootprintRefusal(errors.New(`replication slot "s" exists — POST /lakehouse/cdc/stop (full teardown) before changing the source footprint`)) {
		t.Fatal("the slot refusal must be recognised")
	}
	if isFootprintRefusal(errors.New("read manifest: connection refused")) || isFootprintRefusal(nil) {
		t.Fatal("a read error or nil is not a refusal")
	}
}

// Days left are whole days rounded down, so the sign alone says whether the
// credential is still valid: 0 up to a day before the expiry, -1 from the
// expiry on. Not set is nil (a reminder must not read it as expired), and a
// value in neither layout is an error, not "not set".
func TestParseExpiryAndDaysLeft(t *testing.T) {
	now := time.Date(2026, 10, 27, 22, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, expiry string
		want         int64
	}{
		{"plain date", "2027-02-16", 111},
		{"rfc3339", "2026-10-30T22:00:00Z", 3},
		{"expires in one hour", "2026-10-27T23:00:00Z", 0},
		{"expires in a day and an hour", "2026-10-28T23:00:00Z", 1},
		{"expired one hour ago", "2026-10-27T21:00:00Z", -1},
		{"expired exactly a day ago", "2026-10-26T22:00:00Z", -1},
		{"expired three days and 22 hours ago", "2026-10-24", -4},
	} {
		expiry, err := parseExpiry(tc.expiry)
		if err != nil {
			t.Errorf("%s: parseExpiry(%q): %v", tc.name, tc.expiry, err)
			continue
		}
		if d := daysLeft(now, expiry); d == nil || *d != tc.want {
			t.Errorf("%s: days left = %v, want %d", tc.name, d, tc.want)
		}
	}
	expiry, err := parseExpiry("  ")
	if err != nil || !expiry.IsZero() {
		t.Fatalf("not set: parseExpiry = %v, %v, want the zero time and no error", expiry, err)
	}
	if d := daysLeft(now, expiry); d != nil {
		t.Fatalf("not set: days left = %d, want nil", *d)
	}
	for _, v := range []string{"not a date", "30/10/2026", "2026-13-01"} {
		if _, err := parseExpiry(v); err == nil || !strings.Contains(err.Error(), v) {
			t.Errorf("parseExpiry(%q) = %v, want an error naming the value", v, err)
		}
	}
}

func TestNearestExpiryKeepsAnExpiredCredentialAndSkipsAnUnknownOne(t *testing.T) {
	days := func(v int64) *int64 { return &v }
	for _, tc := range []struct {
		name     string
		pat, sp  *int64
		want     *int64
		wantName string
	}{
		{"an expired SP secret beside a valid PAT", days(30), days(-2), days(-2), "sp_secret"},
		{"an expired PAT beside a valid SP secret", days(-1), days(300), days(-1), "pat"},
		{"SP expiry not known", days(30), nil, days(30), "pat"},
		{"PAT expiry not known", nil, days(300), days(300), "sp_secret"},
		{"neither known", nil, nil, nil, ""},
		{"a tie names the PAT", days(5), days(5), days(5), "pat"},
	} {
		got, name := nearestExpiry(tc.pat, tc.sp)
		if name != tc.wantName || (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("%s: nearest=%v (%q), want %v (%q)", tc.name, got, name, tc.want, tc.wantName)
		}
	}
}

func TestParityAllMatchNeedsEveryRequestedTableCompared(t *testing.T) {
	for _, tc := range []struct {
		checked, matched, unchecked int
		want                        bool
	}{
		{3, 3, 0, true},
		{3, 2, 0, false},
		{1, 1, 1, false}, // one table matched, one could not be counted: not parity
		{30, 30, 7, false},
		{0, 0, 0, false},
		{0, 0, 2, false},
	} {
		if got := parityAllMatch(tc.checked, tc.matched, tc.unchecked); got != tc.want {
			t.Errorf("checked=%d matched=%d unchecked=%d: all_match=%v, want %v", tc.checked, tc.matched, tc.unchecked, got, tc.want)
		}
	}
}

func TestSoftReadErrorCarriesOnlyTheError(t *testing.T) {
	got := softReadError(errors.New("warehouse unreachable"))
	if len(got) != 1 || got["error"] != "warehouse unreachable" {
		t.Errorf("soft read error = %v, want only the error text", got)
	}
}

// Only an execution Temporal does not know is "not running"; every other
// failure to answer is an error naming the workflow, and so is a missing
// client.
func TestWorkflowRunningTellsNotFoundFromUnanswered(t *testing.T) {
	ctx := context.Background()
	running, completed := enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING, enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED
	fd := fakeDescriber{
		statuses: map[string]enumspb.WorkflowExecutionStatus{"runs": running, "ended": completed, "unanswered": running},
		errs:     map[string]error{"unanswered": errors.New("temporal unavailable")},
	}
	for _, tc := range []struct {
		id   string
		want bool
	}{{"runs", true}, {"ended", false}, {"never started", false}} {
		if got, err := workflowRunning(ctx, fd, tc.id); err != nil || got != tc.want {
			t.Errorf("%s: running=%v err=%v, want %v", tc.id, got, err, tc.want)
		}
	}
	if got, err := workflowRunning(ctx, fd, "unanswered"); err == nil || got || !strings.Contains(err.Error(), "unanswered") {
		t.Errorf("a failed Describe: running=%v err=%v, want an error naming the workflow", got, err)
	}
	if got, err := workflowRunning(ctx, nil, "runs"); err == nil || got {
		t.Errorf("no client: running=%v err=%v, want an error", got, err)
	}
}

// cdc_slot reports a manager state it could not read as unknown: no value for
// manager_running, and the reason beside it.
func TestSlotResultCarriesAnUnknownManagerState(t *testing.T) {
	for _, tc := range []struct {
		name     string
		running  bool
		stateErr error
		want     any
	}{
		{"running", true, nil, true},
		{"not running", false, nil, false},
		{"unknown", false, errors.New("describe cdc-manager: temporal unavailable"), nil},
	} {
		res := &cdcSlotResult{SlotName: "s", Present: true}
		res.setManagerState(tc.running, tc.stateErr)
		d, err := toDict(res)
		if err != nil {
			t.Fatal(err)
		}
		got, present := d["manager_running"]
		if !present || got != tc.want {
			t.Errorf("%s: manager_running = %v (present %v), want %v", tc.name, got, present, tc.want)
		}
		reason, _ := d["workflow_state_error"].(string)
		if (tc.stateErr != nil) != strings.Contains(reason, "temporal unavailable") {
			t.Errorf("%s: workflow_state_error = %q", tc.name, reason)
		}
	}
}

// cdc_resume answers from the manager's own state first: a state that could
// not be read refuses the start, a running manager is reported and not
// started, and only "no manager runs" goes on to the run's state.
func TestResumeBlockedByManager(t *testing.T) {
	m := &cdcManifest{RunID: "run-1", Epoch: 2}
	h := resumeBlockedByManager("cdc-manager", false, errors.New("describe cdc-manager: temporal unavailable"), m)
	if h == nil || h.Started || h.Refused == "" || !strings.Contains(h.Refused, "temporal unavailable") {
		t.Errorf("unknown manager state: %+v, want a refusal carrying the reason", h)
	}
	h = resumeBlockedByManager("cdc-manager", true, nil, m)
	if h == nil || h.Started || h.Refused != "" || h.WorkflowID != "cdc-manager" || h.CDCRunID != "run-1" || h.Epoch != 2 || h.Message == "" {
		t.Errorf("running manager: %+v, want started false with the manager's id and the run", h)
	}
	if h = resumeBlockedByManager("cdc-manager", true, nil, nil); h == nil || h.Started || h.CDCRunID != "" {
		t.Errorf("running manager without a manifest: %+v", h)
	}
	if h = resumeBlockedByManager("cdc-manager", false, nil, m); h != nil {
		t.Errorf("no manager runs: %+v, want nil", h)
	}
}

// A start on a workflow id that already runs is told from every other start
// failure, and carries the running execution's run id.
func TestAlreadyStartedRunID(t *testing.T) {
	already := serviceerror.NewWorkflowExecutionAlreadyStarted("workflow execution already started", "request-1", "run-9")
	if runID, ok := alreadyStartedRunID(fmt.Errorf("start cdc-manager: %w", already)); !ok || runID != "run-9" {
		t.Errorf("already started: run id %q, ok %v, want run-9", runID, ok)
	}
	for _, err := range []error{errors.New("temporal unavailable"), serviceerror.NewNotFound("no such namespace"), nil} {
		if runID, ok := alreadyStartedRunID(err); ok || runID != "" {
			t.Errorf("%v: run id %q, ok %v, want not already started", err, runID, ok)
		}
	}
}

// A count is a parsed cell or an error: a result without one is never zero,
// and a parsed zero is a count.
func TestScalarCount(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows [][]interface{}
		want int64
	}{
		{"a string cell", [][]interface{}{{"42"}}, 42},
		{"zero", [][]interface{}{{"0"}}, 0},
	} {
		if n, err := scalarCount(tc.rows); err != nil || n != tc.want {
			t.Errorf("%s: count = %d, %v, want %d", tc.name, n, err, tc.want)
		}
	}
	for name, rows := range map[string][][]interface{}{
		"no row":       nil,
		"an empty row": {{}},
		"a null cell":  {{nil}},
		"not a number": {{"n/a"}},
	} {
		if n, err := scalarCount(rows); err == nil {
			t.Errorf("%s: count = %d and no error, want an error", name, n)
		}
	}
}

// A table whose deduplicated view does not exist yet is not compared: its row
// carries an error, so it counts as unchecked, and the raw table's count is
// kept for information only.
func TestMarkViewMissing(t *testing.T) {
	row := cdcTableParity{Table: "t", PGRows: 2}
	row.markViewMissing(2, nil)
	if !row.ViewMissing || row.Error == "" || row.Match || row.DeltaRows != 0 || row.RawRows == nil || *row.RawRows != 2 {
		t.Errorf("view missing, raw count read: %+v", row)
	}
	failed := cdcTableParity{Table: "t", PGRows: 2}
	failed.markViewMissing(0, errors.New("warehouse unreachable"))
	if !failed.ViewMissing || failed.RawRows != nil || !strings.Contains(failed.Error, "warehouse unreachable") {
		t.Errorf("view missing, raw count failed: %+v", failed)
	}
	// One table compared and matched beside the view-missing one is not parity.
	if parityAllMatch(1, 1, 1) {
		t.Error("a view-missing table must keep all_match false")
	}
}

func testSchemaManager(t *testing.T, workspace string) *schemaManager {
	t.Helper()
	sm, err := newSchemaManager(databricksConfig{DatabricksWorkspace: workspace, DatabricksHTTPPath: "/sql/1.0/warehouses/w", DatabricksCatalog: "c", DatabricksSchema: "s"}, "pat", slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	return sm
}

// A token list whose body cannot be read to its end is an error from the
// read, even when the bytes that arrived decode.
func TestListTokensReturnsABodyReadError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write([]byte(`{"token_infos":[]}`))
	}))
	defer srv.Close()
	if _, err := testSchemaManager(t, srv.URL).listTokens(context.Background()); err == nil || !strings.Contains(err.Error(), "token list: read body") {
		t.Fatalf("a body cut short: err = %v, want the read error", err)
	}
}

// DESCRIBE prints a blank row and "# ..." headers before the partitioning and
// clustering sections: neither is a column, so neither is an extra column.
func TestLoadExistingColumnsSkipsSeparatorRows(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"statement_id":"st-1","status":{"state":"SUCCEEDED"},"result":{"data_array":[
			["id","bigint",null],["name","string",null],["","",""],["# Clustering Information","",""],["# col_name","data_type","comment"],["id","bigint",null]]}}`))
	}))
	defer srv.Close()
	sm := testSchemaManager(t, srv.URL)
	if err := sm.loadExistingColumns(context.Background(), "t"); err != nil {
		t.Fatal(err)
	}
	if known := sm.knownColumns["t"]; len(known) != 2 || !known["id"] || !known["name"] {
		t.Errorf("known columns = %v, want id and name only", known)
	}
	if extra := extraColumns(map[string]string{"id": "bigint", "name": "text"}, sm.knownColumns["t"]); len(extra) != 0 {
		t.Errorf("extra columns = %q, want none", extra)
	}
	if types := sm.knownColumnTypes["t"]; len(types) != 2 || types["id"] != "bigint" || types["name"] != "string" {
		t.Errorf("column types = %v, want the column list's two", types)
	}
}
