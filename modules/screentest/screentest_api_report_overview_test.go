// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser/factory"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
)

const reportOverviewDocument = `{
 "schema_version":"2.1.0","test_id":"20000000-0000-4000-8000-000000000002","test_type":"SNST",
 "timestamp":"2000-01-01T00:00:00Z",
 "result_summary":{"overall_status":"FAIL","should_retry":false,"hosts_passed":0,"hosts_failed":1,"hosts_excluded":0},
 "execution_summary":{"hosts_targeted":1,"hosts_tested":1},
 "environment":{"hosts":[{"hostname":"node-09"}]},
 "artifacts":[
  {"id":"30000000-0000-4000-8000-000000000001","name":"logs/producer.log","location":"s3://report-fixtures/slurm.out"},
  {"id":"30000000-0000-4000-8000-000000000002","name":"local.txt","location":"/tmp/local.txt"}],
 "results":{"tests":[
  {"test_name":"setup","status":"PASS"},
  {"test_name":"stress","status":"FAIL","message":"stress failed","artifact_ids":["30000000-0000-4000-8000-000000000001"],"subtests":[
   {"test_name":"gpu","status":"SKIPPED"},
   {"test_name":"memory","status":"ERROR","message":"memory failed"}]}
 ]}
}`

type reportOverviewWireResponse struct {
	WorkflowID    string         `json:"workflow_id"`
	RunID         string         `json:"run_id"`
	Status        string         `json:"status"`
	StartedAt     *time.Time     `json:"started_at"`
	CompletedAt   *time.Time     `json:"completed_at"`
	Configuration map[string]any `json:"configuration"`
	Warnings      []string       `json:"warnings"`
	Phases        []struct {
		Key    string `json:"key"`
		Name   string `json:"name"`
		Number int    `json:"number"`
		Groups []struct {
			Key       string   `json:"key"`
			Hostnames []string `json:"hostnames"`
		} `json:"groups"`
	} `json:"phases"`
	Sources []struct {
		SummaryID      int64   `json:"summary_id"`
		UpdatedAt      string  `json:"updated_at"`
		OverallPassed  bool    `json:"overall_passed"`
		TotalTests     int     `json:"total_tests"`
		PassedTests    int     `json:"passed_tests"`
		ChildRunID     string  `json:"child_run_id"`
		Name           string  `json:"name"`
		PhaseKey       *string `json:"phase_key"`
		GroupKey       *string `json:"group_key"`
		FlaggedResults []struct {
			Position int    `json:"position"`
			TestName string `json:"test_name"`
		} `json:"flagged_results"`
	} `json:"sources"`
	Artifacts  []runArtifactResponse `json:"artifacts"`
	Categories []map[string]string   `json:"categories"`
}

// Conflicting history must not replace a checkpoint, and another attempt
// must not leak into this execution.
func seedReportOverview(t *testing.T, ctx context.Context, pool *pgxpool.Pool, prefix string) map[string]int64 {
	t.Helper()
	store := results.NewStore(pool, nil)
	now := time.Date(2026, 3, 3, 12, 0, 0, 0, time.UTC)
	ids := make(map[string]int64)
	for _, run := range []string{"run", "other", "empty"} {
		if err := Insert(ctx, pool, &ScreenTestRun{WorkflowID: prefix + "workflow", RunID: prefix + run, ScriptName: "test.star", EntrypointName: "main", NodeSelection: &NodeSelectionConfig{}, MaxParallelTests: 1, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for _, child := range []string{"a", "b", "c", "d", "e", "other"} {
		parsed, err := factory.Parse(ctx, []byte(reportOverviewDocument), prefix+child)
		if err != nil {
			t.Fatal(err)
		}
		parsed.Summary.ResultPath = "s3://report-fixtures/" + child + "/result.json"
		if ids[child], err = store.StoreResult(ctx, parsed); err != nil {
			t.Fatal(err)
		}
	}
	for _, phase := range []struct {
		run, workflow, name string
		number              int
		rows                []NodeGroupRunRow
	}{
		{"run", "burn-in", "Burn-in", 1, []NodeGroupRunRow{{WorkflowID: "child", RunID: prefix + "a", GroupID: "g-1", GroupType: "single", NodeHostnames: []string{"node-02", "node-01", "node-02"}, Status: ScreenTestRunStatusCompleted, TestStatus: HostStatusFailed}, {WorkflowID: "child", RunID: prefix + "e", NodeHostnames: []string{"node-04"}, Status: ScreenTestRunStatusCompleted, TestStatus: HostStatusFailed}}},
		{"run", "idle", "Idle", 4, nil},
		{"other", "other-phase", "Burn-in", 1, []NodeGroupRunRow{{WorkflowID: "child", RunID: prefix + "other", GroupID: "g-1", GroupType: "single", NodeHostnames: []string{"node-03"}, Status: ScreenTestRunStatusCompleted, TestStatus: HostStatusFailed}}},
	} {
		if _, err := InsertPhaseRun(ctx, pool, InsertPhaseRunArgs{ScreenTestRunID: prefix + phase.run, WorkflowID: prefix + phase.workflow, RunID: prefix + phase.workflow + "-run", PhaseNumber: phase.number, PhaseName: phase.name, StartedAt: now, Input: []byte("{}")}); err != nil {
			t.Fatal(err)
		}
		if len(phase.rows) > 0 {
			if _, err := InsertNodeGroupRunsBatch(ctx, pool, InsertNodeGroupRunsBatchArgs{PhaseRunID: prefix + phase.workflow, Rows: phase.rows}); err != nil {
				t.Fatal(err)
			}
		}
	}
	events := []*history.ScreenTestHistory{{OccurredAt: now, OrchestrationID: 1, TestKind: "test", EventType: history.EventTypeRunning, WorkflowID: prefix + "workflow", RunID: prefix + "run"}}
	for _, child := range []struct {
		run, group string
		phase      int
	}{{"a", "conflicting", 9}, {"b", "g-1", 1}, {"c", "", 3}, {"d", "g-0", 0}} {
		name := "Recovered"
		events = append(events, &history.ScreenTestHistory{OccurredAt: now, OrchestrationID: 1, PhaseNumber: &child.phase, PhaseName: &name, GroupID: &child.group, TestKind: "test", EventType: history.EventTypePassed, WorkflowID: "child", RunID: prefix + child.run})
	}
	for _, event := range events {
		if err := history.Insert(ctx, pool, event); err != nil {
			t.Fatal(err)
		}
	}
	updated := time.Date(2026, 3, 3, 12, 0, 0, 500000000, time.UTC)
	if _, err := pool.Exec(ctx, `UPDATE screentest_run_summaries SET updated_at = @updated WHERE id = @id`, pgx.NamedArgs{"updated": updated, "id": ids["a"]}); err != nil {
		t.Fatal(err)
	}

	return ids
}

func testAPIReportOverview(t *testing.T, pool *pgxpool.Pool) {
	ctx := ctxForTenant(t, uuid.New())
	prefix := uuid.NewString() + "-"
	ids := seedReportOverview(t, ctx, pool, prefix)
	m := newCorrectionsTestModule(t, pool, true)
	m.pool, m.resultsStore = pool, results.NewStore(pool, nil)
	read := func(ctx context.Context, workflowID, query string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/runs/"+workflowID+"/report-overview"+query, nil).WithContext(ctx)
		mux := http.NewServeMux()
		m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, request)
		return recorder
	}
	overview := func(t *testing.T) reportOverviewWireResponse {
		t.Helper()
		rec := read(ctx, prefix+"workflow", "?run_id="+prefix+"run")
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("overview=%d cache-control=%q %s", rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
		}
		var got reportOverviewWireResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	t.Run("exact execution with recorded and history phases", func(t *testing.T) {
		got := overview(t)
		if got.WorkflowID != prefix+"workflow" || got.RunID != prefix+"run" || got.Configuration["script_name"] != "test.star" || got.Configuration["max_parallel_tests"] != float64(1) || got.StartedAt != nil || got.CompletedAt != nil {
			t.Fatalf("identity/configuration=%+v", got)
		}
		if _, recorded := got.Configuration["node_lock_mode"]; recorded {
			t.Fatalf("configuration includes an unrecorded lock mode: %v", got.Configuration)
		}
		keys := make(map[string]bool)
		for _, phase := range got.Phases {
			if phase.Key == "" || keys[phase.Key] {
				t.Fatalf("phase key is empty or repeated: %q", phase.Key)
			}
			keys[phase.Key] = true
			for _, group := range phase.Groups {
				if group.Key == "" || keys[group.Key] {
					t.Fatalf("group key is empty or repeated: %q", group.Key)
				}
				keys[group.Key] = true
			}
		}
		var phases []string
		for _, phase := range got.Phases {
			phases = append(phases, strconv.Itoa(phase.Number)+" "+phase.Name+" "+strconv.Itoa(len(phase.Groups)))
		}
		if !reflect.DeepEqual(phases, []string{"1 Burn-in 1", "3 Recovered 0", "4 Idle 0"}) {
			t.Fatalf("phases=%v", phases)
		}
		if !reflect.DeepEqual(got.Phases[0].Groups[0].Hostnames, []string{"node-01", "node-02", "node-09"}) {
			t.Fatalf("hosts=%+v", got.Phases)
		}
		type source struct {
			id           int64
			child, name  string
			phase, group string
		}
		key := func(p *string) string {
			if p == nil {
				return "-"
			}
			return *p
		}
		var sources []source
		for _, s := range got.Sources {
			sources = append(sources, source{s.SummaryID, s.ChildRunID, s.Name, key(s.PhaseKey), key(s.GroupKey)})
		}
		want := []source{
			{ids["a"], prefix + "a", "result.json", got.Phases[0].Key, got.Phases[0].Groups[0].Key},
			{ids["b"], prefix + "b", "result.json", got.Phases[0].Key, got.Phases[0].Groups[0].Key},
			{ids["c"], prefix + "c", "result.json", got.Phases[1].Key, "-"},
			{ids["d"], prefix + "d", "result.json", "-", "-"},
			{ids["e"], prefix + "e", "result.json", got.Phases[0].Key, "-"},
		}
		if !reflect.DeepEqual(sources, want) {
			t.Fatalf("sources=%+v, want %+v", sources, want)
		}
		if a := got.Sources[0]; a.UpdatedAt != "2026-03-03T12:00:00.5Z" || a.TotalTests != 4 || a.PassedTests != 1 || a.OverallPassed {
			t.Fatalf("header=%+v", a)
		}
		var flaggedResults []string
		for _, a := range got.Sources[0].FlaggedResults {
			flaggedResults = append(flaggedResults, strconv.Itoa(a.Position)+":"+a.TestName)
		}
		if !reflect.DeepEqual(flaggedResults, []string{"1:stress", "3:memory"}) {
			t.Fatalf("flagged results=%v", flaggedResults)
		}
		var artifacts []string
		for _, a := range got.Artifacts {
			if a.ArtifactID <= 0 || a.CreatedAt.IsZero() {
				t.Fatalf("artifact identity/time=%+v", a)
			}
			if a.Name == "producer.log" {
				if a.ProducerArtifactID != "30000000-0000-4000-8000-000000000001" || a.ResultID == nil || *a.ResultID <= 0 || a.TestName == nil || *a.TestName != "stress" {
					t.Fatalf("test artifact association=%+v", a)
				}
			} else if a.ProducerArtifactID != "30000000-0000-4000-8000-000000000002" || a.ResultID != nil || a.TestName != nil {
				t.Fatalf("run artifact association=%+v", a)
			}
			artifacts = append(artifacts, strconv.FormatInt(a.SummaryID, 10)+":"+a.ChildRunID+":"+a.Name+":"+strconv.FormatBool(a.Downloadable))
		}
		var wantArtifacts []string
		for _, child := range []string{"a", "b", "c", "d", "e"} {
			id := strconv.FormatInt(ids[child], 10)
			wantArtifacts = append(wantArtifacts, id+":"+prefix+child+":local.txt:false", id+":"+prefix+child+":producer.log:true")
		}
		if !reflect.DeepEqual(artifacts, wantArtifacts) {
			t.Fatalf("artifacts=%v, want %v", artifacts, wantArtifacts)
		}
		if len(got.Categories) < 2 || !reflect.DeepEqual(got.Categories[1], map[string]string{"Value": "NETWORK", "Label": "Network"}) {
			t.Fatalf("categories=%v", got.Categories)
		}
	})

	for _, tc := range []struct {
		status   ScreenTestRunStatus
		want     []string
		finished bool
	}{
		{ScreenTestRunStatusCompleted, []string{}, false},
		{ScreenTestRunStatusRunning, []string{"This execution is not finished. Results and counts may change."}, false},
		{ScreenTestRunStatusCompleted, []string{}, true},
		{ScreenTestRunStatusFailed, []string{"This execution did not complete. Recorded results may be partial."}, true},
	} {
		t.Run("warning for "+string(tc.status), func(t *testing.T) {
			started := time.Date(2026, 3, 3, 11, 0, 0, 0, time.UTC)
			var completed *time.Time
			if tc.finished {
				end := started.Add(40 * time.Minute)
				completed = &end
			}
			if err := UpdateScreentestRun(ctx, pool, UpdateScreentestRunArgs{RunID: prefix + "run", Status: &tc.status, StartedAt: &started, CompletedAt: completed}); err != nil {
				t.Fatal(err)
			}
			got := overview(t)
			completedMatches := got.CompletedAt == nil && completed == nil ||
				got.CompletedAt != nil && completed != nil && got.CompletedAt.Equal(*completed)
			if got.Status != string(tc.status) || got.StartedAt == nil || !got.StartedAt.Equal(started) || !completedMatches || !reflect.DeepEqual(got.Warnings, tc.want) {
				t.Fatalf("run=%+v warnings=%v", got.Status, got.Warnings)
			}
		})
	}

	for _, tc := range []struct {
		name, workflow, query              string
		foreign, noStore, cancelled, empty bool
		storeFails                         bool
		status                             int
	}{
		{name: "execution summary read failure", workflow: "workflow", query: "?run_id=" + prefix + "run", storeFails: true, status: 500},
		{name: "cancelled request", workflow: "workflow", query: "?run_id=" + prefix + "run", cancelled: true, status: 500},
		{name: "empty execution", workflow: "workflow", query: "?run_id=" + prefix + "empty", empty: true, status: 200},
		{name: "missing run", workflow: "workflow", status: 400},
		{name: "empty run", workflow: "workflow", query: "?run_id=", status: 400},
		{name: "unknown query", workflow: "workflow", query: "?run_id=" + prefix + "run&page=1", status: 400},
		{name: "tenant query", workflow: "workflow", query: "?run_id=" + prefix + "run&tenant=demo", status: 200},
		{name: "run of another workflow", workflow: "elsewhere", query: "?run_id=" + prefix + "run", status: 404},
		{name: "unknown run", workflow: "workflow", query: "?run_id=" + prefix + "missing", status: 404},
		{name: "foreign tenant", workflow: "workflow", query: "?run_id=" + prefix + "run", foreign: true, status: 404},
		{name: "results store absent", workflow: "workflow", query: "?run_id=" + prefix + "run", noStore: true, status: 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requestCtx := ctx
			if tc.cancelled {
				var cancel context.CancelFunc
				requestCtx, cancel = context.WithCancel(requestCtx)
				cancel()
			}
			if tc.foreign {
				requestCtx = ctxForTenant(t, uuid.New())
			}
			if tc.noStore {
				m.resultsStore = nil
				t.Cleanup(func() { m.resultsStore = results.NewStore(pool, nil) })
			}
			if tc.storeFails {
				store := m.resultsStore
				m.resultsStore = failingReportStore{ResultsStoreProvider: store, executionErr: errors.New("private execution read failure")}
				t.Cleanup(func() { m.resultsStore = store })
			}
			rec := read(requestCtx, prefix+tc.workflow, tc.query)
			if rec.Code != tc.status || rec.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatalf("overview=%d cache-control=%q %s", rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
			}
			if tc.storeFails && rec.Body.String() != "failed to read screentest report overview\n" {
				t.Fatalf("public error=%q", rec.Body.String())
			}
			if tc.empty {
				var got reportOverviewWireResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Fatal(err)
				}
				if got.RunID != prefix+"empty" || got.Phases == nil || len(got.Phases) != 0 || got.Sources == nil || len(got.Sources) != 0 || got.Artifacts == nil || len(got.Artifacts) != 0 {
					t.Fatalf("empty execution=%+v", got)
				}
			}
		})
	}
}
