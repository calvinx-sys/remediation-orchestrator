// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
)

func init() {
	RegisterBeforeEnvStartedSetup("temporal-indexer-workflow-runs.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithTestUserRole("admin"),
		}
	})
	RegisterAfterEnvStartedSetup("temporal-indexer-workflow-runs.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		now := time.Now()

		// Insert a RUNNING temporal workflow run
		_, err := env.Pool.Exec(ctx, `
			INSERT INTO temporal_runs (workflow_id, run_id, workflow_type, status, started_at)
			VALUES (@workflow_id, @run_id, @workflow_type, @status, @started_at)
			ON CONFLICT DO NOTHING`,
			pgx.NamedArgs{
				"workflow_id":   "ti-screen-test-orch-001",
				"run_id":        "ti-run-id-001",
				"workflow_type": "ScreenTestOrchestration",
				"status":        "RUNNING",
				"started_at":    now.Add(-10 * time.Minute),
			})
		if err != nil {
			env.T.Fatalf("Failed to insert RUNNING temporal run: %v", err)
		}

		// Insert a COMPLETED temporal workflow run
		completedAt := now.Add(-2 * time.Minute)
		_, err = env.Pool.Exec(ctx, `
			INSERT INTO temporal_runs (workflow_id, run_id, workflow_type, status, started_at, completed_at, last_analyzed_at, indexed_by_version)
			VALUES (@workflow_id, @run_id, @workflow_type, @status, @started_at, @completed_at, @last_analyzed_at, @indexed_by_version)
			ON CONFLICT DO NOTHING`,
			pgx.NamedArgs{
				"workflow_id":        "ti-screen-test-phase-002",
				"run_id":             "ti-run-id-002",
				"workflow_type":      "ScreenTestPhase",
				"status":             "COMPLETED",
				"started_at":         now.Add(-15 * time.Minute),
				"completed_at":       completedAt,
				"last_analyzed_at":   completedAt,
				"indexed_by_version": 1,
			})
		if err != nil {
			env.T.Fatalf("Failed to insert COMPLETED temporal run: %v", err)
		}

		// Insert a FAILED temporal workflow run with an indexing error
		failedAt := now.Add(-5 * time.Minute)
		indexingError := "failed to analyze workflow: context deadline exceeded"
		_, err = env.Pool.Exec(ctx, `
			INSERT INTO temporal_runs (workflow_id, run_id, workflow_type, status, started_at, completed_at, indexing_error, indexing_retries)
			VALUES (@workflow_id, @run_id, @workflow_type, @status, @started_at, @completed_at, @indexing_error, @indexing_retries)
			ON CONFLICT DO NOTHING`,
			pgx.NamedArgs{
				"workflow_id":      "ti-screen-test-phase-003",
				"run_id":           "ti-run-id-003",
				"workflow_type":    "ScreenTestPhase",
				"status":           "FAILED",
				"started_at":       now.Add(-20 * time.Minute),
				"completed_at":     failedAt,
				"indexing_error":   indexingError,
				"indexing_retries": 2,
			})
		if err != nil {
			env.T.Fatalf("Failed to insert FAILED temporal run: %v", err)
		}

		env.T.Logf("Seeded 3 temporal_runs rows for temporal-indexer-workflow-runs tests")
	})
}
