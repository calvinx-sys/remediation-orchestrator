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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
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
