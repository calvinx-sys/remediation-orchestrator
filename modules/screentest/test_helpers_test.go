// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline/pipelinetest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// Starlark fixtures used by Go tests.
const (
	classificationChoicesPath = "classification_choices.star"
	durationHistogramsPath    = "duration_histograms.star"
)

// readWorkflowTemplate reads a Starlark fixture from testdata.
func readWorkflowTemplate(t *testing.T, name string) string {
	t.Helper()

	contents, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(contents)
}

// insertTestScreentestRun inserts a minimal screentest_runs row scoped to the tenant in ctx.
// workflow_id is derived as "wf-<run_id>".
func insertTestScreentestRun(t *testing.T, pool *pgxpool.Pool, ctx context.Context, runID string) {
	t.Helper()
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err := pool.Exec(ctx,
		`INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		 VALUES (@tenant_uuid, @workflow_id, @run_id, 'test', 'main', '{}'::jsonb, 1)
		 ON CONFLICT (tenant_uuid, run_id) DO NOTHING`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "workflow_id": "wf-" + runID, "run_id": runID},
	)
	if err != nil {
		t.Fatalf("insertTestScreentestRun %q: %v", runID, err)
	}
}

func insertTaggedTestScreentestRun(t *testing.T, pool *pgxpool.Pool, ctx context.Context, runID, tag string) {
	t.Helper()
	insertTestScreentestRun(t, pool, ctx, runID)
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	if _, err := pool.Exec(ctx, `
		WITH inserted_tag AS (
			INSERT INTO screentest_tags (tenant_uuid, value)
			VALUES (@tenant_uuid, @tag)
			ON CONFLICT (tenant_uuid, value) DO UPDATE SET value = EXCLUDED.value
			RETURNING id
		)
		INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id)
		SELECT @tenant_uuid, @run_id, id FROM inserted_tag
		ON CONFLICT (tenant_uuid, run_id, tag_id) DO NOTHING`, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"run_id":      runID,
		"tag":         tag,
	}); err != nil {
		t.Fatalf("tag ScreenTest run %q with %q: %v", runID, tag, err)
	}
}

func insertMainTestOrchestration(t *testing.T, pool *pgxpool.Pool, ctx context.Context, orchestrationID int64, occurredAt time.Time) {
	t.Helper()
	insertTaggedTestOrchestration(t, pool, ctx, orchestrationID, occurredAt, E2ETouchlessPipelineTag)
}

func insertTaggedTestOrchestration(t *testing.T, pool *pgxpool.Pool, ctx context.Context, orchestrationID int64, occurredAt time.Time, tags ...string) {
	t.Helper()
	rootRunID := fmt.Sprintf("touchless-root-%d", orchestrationID)
	for _, tag := range tags {
		insertTaggedTestScreentestRun(t, pool, ctx, rootRunID, tag)
	}
	if err := history.Insert(ctx, pool, &history.ScreenTestHistory{
		OccurredAt:      occurredAt,
		OrchestrationID: orchestrationID,
		TestKind:        "screen_test_orchestration",
		EventType:       history.EventTypePassed,
		WorkflowID:      fmt.Sprintf("wf-orch-%d", orchestrationID),
		RunID:           rootRunID,
	}); err != nil {
		t.Fatalf("insert pipeline orchestration %d: %v", orchestrationID, err)
	}
}

func ptr[T any](v T) *T { return &v }

func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	aMap := make(map[string]int)
	bMap := make(map[string]int)

	for _, s := range a {
		aMap[s]++
	}
	for _, s := range b {
		bMap[s]++
	}

	if len(aMap) != len(bMap) {
		return false
	}

	for k, v := range aMap {
		if bMap[k] != v {
			return false
		}
	}

	return true
}

// The touchless pipelines the view tests register, named by the tags their
// runs carry, the way their ticks register them
const (
	liveResultsView = "e2e_touchless_pipeline"
	specResultsView = "e2e_touchless_spec_pipeline"
)

var (
	liveTestScope = pipeline.PipelineScope{ScriptName: "e2e_touchless_pipeline.star", EntrypointName: "pipeline_main_live"}
	specTestScope = pipeline.PipelineScope{ScriptName: "e2e_touchless_pipeline.star", EntrypointName: "pipeline_spec_main"}

	testRegistrations = []pipeline.PipelineRegistration{
		{Name: liveResultsView, Scope: liveTestScope},
		{Name: specResultsView, Scope: specTestScope},
	}
)

// seedTouchlessPipelines registers testRegistrations with the phases their
// specs run, each phase running the suite named by its test kind
func seedTouchlessPipelines(t testing.TB, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	phase := func(name pipeline.PhaseType, level pipeline.ScopeLevel, testKind string) pipeline.SpecPhase {
		return pipeline.SpecPhase{Name: name, ScopeLevel: level, Runs: []pipeline.SpecRun{{TestKind: testKind}}}
	}
	domain := func(name pipeline.PhaseType, testKind string) pipeline.SpecPhase {
		return phase(name, pipeline.ScopeLevelDomain, testKind)
	}
	pipelinetest.SeedRegisteredPipeline(t, ctx, pool, liveTestScope, liveResultsView, []pipeline.SpecPhase{
		domain(pipeline.PhaseSNST, "screen_test_snst_phase"),
		domain(pipeline.PhaseMNST, "screen_test_mnst_phase"),
		domain(pipeline.PhaseMRST, "screen_test_multi_rack_screen_test"),
		{Name: pipeline.PhaseWLST, ScopeLevel: pipeline.ScopeLevelDomain, Runs: []pipeline.SpecRun{
			{TestKind: "screen_test_wlst_phase"}, {TestKind: "screen_test_workload_screen_test_example_a_only"},
		}},
	})
	pipelinetest.SeedRegisteredPipeline(t, ctx, pool, specTestScope, specResultsView, []pipeline.SpecPhase{
		domain(pipeline.PhaseSNST, "screen_test_snst_phase"),
		phase(pipeline.PhaseFastInRack, pipeline.ScopeLevelRack, "screen_test_fast_in_rack_phase"),
		domain(pipeline.PhaseMNST, "screen_test_mnst_phase"),
		domain(pipeline.PhaseMRST, "screen_test_multi_rack_screen_test"),
		domain(pipeline.PhaseFastInDomain, "screen_test_fast_in_domain_phase"),
		domain(pipeline.PhaseFastCrossDomain, "screen_test_fast_cross_domain_phase"),
		domain(pipeline.PhaseWLST, "screen_test_wlst_phase"),
	})
}

// testResultsView is the view named name over testRegistrations, for tests
// that do not render phase columns and so need no database
func testResultsView(name string) screenTestResultsView {
	view := screenTestResultsView{Name: name, registered: testRegistrations}
	for i := range testRegistrations {
		if testRegistrations[i].Name == name {
			view.selected = &testRegistrations[i]
		}
	}
	return view
}

// newTouchlessTestDB is a test database with testRegistrations registered for
// the default tenant, so pages default to the live pipeline's view
func newTouchlessTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := dbtest.NewMaestroTestDB(t)
	seedTouchlessPipelines(t, tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID}}), pool)
	return pool
}

// resolvedTestView resolves name against module's registry; an empty name is
// the manual view
func resolvedTestView(t *testing.T, ctx context.Context, module *Module, name string) screenTestResultsView {
	t.Helper()
	viewValue := ""
	if name == "" {
		viewValue = screenTestResultsViewOthers
	}
	view, err := module.resolveScreenTestResultsView(ctx, name, viewValue)
	if err != nil {
		t.Fatal(err)
	}
	return view
}
