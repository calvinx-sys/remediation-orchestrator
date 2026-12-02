// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
)

func init() {
	RegisterBeforeEnvStartedSetup("indexer-workflow-runs.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithTestUserRole("admin"),
		}
	})

	RegisterAfterEnvStartedSetup("indexer-workflow-runs.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		now := time.Now()

		// Insert a script so the workflow run has a valid script reference
		var scriptID uuid.UUID
		var scriptSHA256 string
		err := env.Pool.QueryRow(ctx, `
			INSERT INTO scripts (name, contents, created_at, tags)
			VALUES (@name, @contents, @created_at, @tags)
			RETURNING id, contents_sha256`,
			pgx.NamedArgs{
				"name":       "iw-test.star",
				"contents":   "def test_workflow(): pass\nregister_workflow(test_workflow)",
				"created_at": now,
				"tags":       []string{"test_script_tag"},
			},
		).Scan(&scriptID, &scriptSHA256)
		if err != nil {
			env.T.Fatalf("Failed to insert script: %v", err)
		}

		// Insert a workflow run referencing the script
		var runID int64
		err = env.Pool.QueryRow(ctx, `
			INSERT INTO script_workflow_runs (
				workflow_id, run_id, script_id, script_name, script_sha256,
				execution_metadata, started_at, status,
				indexed_by_version, indexing_retries, skip_indexing, created_by
			) VALUES (
				@workflow_id, @run_id, @script_id, @script_name, @script_sha256,
				@execution_metadata, @started_at, @status,
				@indexed_by_version, @indexing_retries, @skip_indexing, @created_by
			) RETURNING id`,
			pgx.NamedArgs{
				"workflow_id":        "iw-workflow-id",
				"run_id":             "iw-run-id",
				"script_id":          scriptID,
				"script_name":        "iw-test.star",
				"script_sha256":      scriptSHA256,
				"execution_metadata": []byte(`{}`),
				"started_at":         now.Add(-5 * time.Minute),
				"status":             "RUNNING",
				"indexed_by_version": 0,
				"indexing_retries":   0,
				"skip_indexing":      false,
				"created_by":         "testuser@nvidia.com",
			},
		).Scan(&runID)
		if err != nil {
			env.T.Fatalf("Failed to insert workflow run: %v", err)
		}

		// Insert a FunctionCall event so the latest function shows as slurm.get_node
		_, err = env.Pool.Exec(ctx, `
			INSERT INTO script_workflow_events (
				workflow_run_id, sequence_id, event_type, event_data,
				function_name, event_timestamp
			) VALUES (
				@workflow_run_id, @sequence_id, @event_type, @event_data,
				@function_name, @event_timestamp
			)`,
			pgx.NamedArgs{
				"workflow_run_id": runID,
				"sequence_id":     1,
				"event_type":      "FunctionCall",
				"event_data": []byte(`{
					"type": "FunctionCall",
					"details": {
						"functionName": "get_node",
						"args": [],
						"kwargs": {}
					}
				}`),
				"function_name":   "get_node",
				"event_timestamp": now.Add(-4 * time.Minute),
			},
		)
		if err != nil {
			env.T.Fatalf("Failed to insert FunctionCall event: %v", err)
		}

		env.T.Logf("Seeded workflow run with get_node function call for indexer-workflow-runs tests")
	})
}
