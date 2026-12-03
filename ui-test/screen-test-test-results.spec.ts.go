// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
)

func init() {
	RegisterBeforeEnvStartedSetup("screen-test-test-results.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithModuleConfig("screentest", `max_parallel_tests = 2
validation_timeout = "180s"`),
			integration.WithModuleConfig("slurm", `
sync_interval = "5m"
breakfix_batch_size = 5
scontrol_node_tag = "scontrol-host"
managed_cluster_ids = ["test-cluster-test-results"]`),
			integration.WithModuleConfig("history", ``),
			integration.WithModuleConfig("noderegistry", ``),
		}
	})

	RegisterAfterEnvStartedSetup("screen-test-test-results.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		now := time.Now()
		oldTime := now.AddDate(0, 0, -100) // 100 days ago (older than any quick filter)

		// Create the results store
		store := results.NewStore(env.Pool, nil)

		// === RECENT DATA (within all quick filter ranges) ===
		// Create a screentest run for recent data
		recentRun := &screentest.ScreenTestRun{
			WorkflowID:       "test-results-ui-test-workflow",
			RunID:            "test-results-ui-test-run-001",
			ScriptName:       "ui-test-script.star",
			EntrypointName:   "screen_test",
			NodeSelection:    &screentest.NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
			MaxParallelTests: 4,
			Tags:             []string{"ui-test", "test-results-page"},
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		if err := screentest.Insert(ctx, env.Pool, recentRun); err != nil {
			env.T.Fatalf("Failed to insert recent screentest_run: %v", err)
		}

		// Define recent test results with various statuses for comprehensive testing
		// This seeds:
		// - 2 FAILED hosts (node-001, node-002)
		// - 2 ERRORED hosts (node-003, node-004)
		// - 1 PASSED host (node-005)
		// - 1 SKIPPED host (node-006)
		// - 1 UNKNOWN host (v1-node-007, HostStatus: nil — simulates historical v1 data)
		// Total: 7 recent entries; bare page load shows all 9 (no hidden time bound)
		failedStatus := "FAILED"
		erroredStatus := "ERRORED"
		passedStatus := "PASSED"
		skippedStatus := "SKIPPED"

		recentResult := &parser.ParsedResult{
			Summary: &parser.ParsedSummary{
				RunID:         "test-results-ui-test-run-001",
				TestTimestamp: now,
				SchemaVersion: "1.0.0",
				TestType:      "SNST",
				ResultPath:    "/test/results/test-results-ui-test",
				OverallPassed: false,
				TotalTests:    5,
				PassedTests:   1,
				FailedTests:   3,
				SkippedTests:  1,
			},
			Results: []*parser.ParsedTest{
				{
					TestName: "gpu_health_check",
					Status:   "FAILED",
					Nodes: []parser.ParsedNode{
						{Hostname: "node-001", HostStatus: &failedStatus},
						{Hostname: "node-002", HostStatus: &failedStatus},
					},
				},
				{
					TestName: "network_connectivity",
					Status:   "ERRORED",
					Nodes: []parser.ParsedNode{
						{Hostname: "node-003", HostStatus: &erroredStatus},
						{Hostname: "node-004", HostStatus: &erroredStatus},
					},
				},
				{
					TestName: "memory_check",
					Status:   "PASSED",
					Nodes: []parser.ParsedNode{
						{Hostname: "node-005", HostStatus: &passedStatus},
					},
				},
				{
					TestName: "storage_validation",
					Status:   "SKIPPED",
					Nodes: []parser.ParsedNode{
						{Hostname: "node-006", HostStatus: &skippedStatus},
					},
				},
				{
					TestName: "v1_legacy_check",
					Status:   "FAILED",
					Nodes: []parser.ParsedNode{
						{Hostname: "v1-node-007", HostStatus: nil},
					},
					Failures: []parser.ParsedFailure{
						{TestName: "v1_legacy_check", ErrorMessage: "legacy v1 failure"},
					},
				},
			},
		}

		if _, err := store.StoreResult(ctx, recentResult); err != nil {
			env.T.Fatalf("Failed to store recent screentest result: %v", err)
		}

		// === OLD DATA (100 days ago, outside all quick filter ranges) ===
		// Create a screentest run for old data
		oldRun := &screentest.ScreenTestRun{
			WorkflowID:       "test-results-ui-test-workflow-old",
			RunID:            "test-results-ui-test-run-old",
			ScriptName:       "ui-test-script.star",
			EntrypointName:   "screen_test",
			NodeSelection:    &screentest.NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
			MaxParallelTests: 4,
			Tags:             []string{"ui-test", "old-data"},
			CreatedAt:        oldTime,
			UpdatedAt:        oldTime,
		}
		if err := screentest.Insert(ctx, env.Pool, oldRun); err != nil {
			env.T.Fatalf("Failed to insert old screentest_run: %v", err)
		}

		// Old data: 2 FAILED nodes from 100 days ago
		// These should be excluded by 7d, 14d, 30d, 90d filters
		// but included when showing ALL (no time filter)
		oldResult := &parser.ParsedResult{
			Summary: &parser.ParsedSummary{
				RunID:         "test-results-ui-test-run-old",
				TestTimestamp: oldTime,
				SchemaVersion: "1.0.0",
				TestType:      "SNST",
				ResultPath:    "/test/results/test-results-ui-test-old",
				OverallPassed: false,
				TotalTests:    1,
				PassedTests:   0,
				FailedTests:   1,
				SkippedTests:  0,
			},
			Results: []*parser.ParsedTest{
				{
					TestName: "old_gpu_check",
					Status:   "FAILED",
					Nodes: []parser.ParsedNode{
						{Hostname: "old-node-001", HostStatus: &failedStatus},
						{Hostname: "old-node-002", HostStatus: &failedStatus},
					},
				},
			},
		}

		if _, err := store.StoreResult(ctx, oldResult); err != nil {
			env.T.Fatalf("Failed to store old screentest result: %v", err)
		}

		// === OVERRIDE SEEDING ===
		// Seed a second run with FAILED results specifically for classification testing.
		// These results are separate from the existing test data to avoid breaking existing test counts.
		classifyRun := &screentest.ScreenTestRun{
			WorkflowID:       "test-results-classify-test-workflow",
			RunID:            "test-results-classify-test-run-001",
			ScriptName:       "ui-test-script.star",
			EntrypointName:   "screen_test",
			NodeSelection:    &screentest.NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
			MaxParallelTests: 4,
			Tags:             []string{"ui-test", "classify-test"},
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		if err := screentest.Insert(ctx, env.Pool, classifyRun); err != nil {
			env.T.Fatalf("Failed to insert classify screentest_run: %v", err)
		}

		classifyResult := &parser.ParsedResult{
			Summary: &parser.ParsedSummary{
				RunID:         "test-results-classify-test-run-001",
				TestTimestamp: now,
				SchemaVersion: "1.0.0",
				TestType:      "SNST",
				ResultPath:    "/test/results/classify-test",
				OverallPassed: false,
				TotalTests:    3,
				PassedTests:   0,
				FailedTests:   3,
				SkippedTests:  0,
			},
			Results: []*parser.ParsedTest{
				{
					TestName: "classify_transient_test",
					Status:   "FAILED",
					Nodes:    []parser.ParsedNode{{Hostname: "ovr-host-alpha", HostStatus: &failedStatus}},
					Failures: []parser.ParsedFailure{{TestName: "classify_transient_test", ErrorMessage: "transient network error"}},
				},
				{
					TestName: "classify_fp_test",
					Status:   "FAILED",
					Nodes:    []parser.ParsedNode{{Hostname: "ovr-host-beta", HostStatus: &failedStatus}},
					Failures: []parser.ParsedFailure{{TestName: "classify_fp_test", ErrorMessage: "lustre mount flaky"}},
				},
				{
					TestName: "classify_unclassified_test",
					Status:   "FAILED",
					Nodes:    []parser.ParsedNode{{Hostname: "ovr-host-gamma", HostStatus: &failedStatus}},
					Failures: []parser.ParsedFailure{{TestName: "classify_unclassified_test", ErrorMessage: "GPU memory error"}},
				},
			},
		}

		if _, err := store.StoreResult(ctx, classifyResult); err != nil {
			env.T.Fatalf("Failed to store classify screentest result: %v", err)
		}

		// Pre-classify two of the three results so Playwright can verify the UI state.
		// Find the result IDs for the seeded classify tests.
		classifyRows, err := env.Pool.Query(ctx, `
			SELECT r.id, r.test_name FROM screentest_run_results r
			JOIN screentest_run_summaries s ON s.id = r.summary_id
			WHERE s.run_id = 'test-results-classify-test-run-001'
			ORDER BY r.test_name`)
		if err != nil {
			env.T.Fatalf("Failed to query classify results: %v", err)
		}
		defer classifyRows.Close()

		classifyIDs := make(map[string]int64)
		for classifyRows.Next() {
			var id int64
			var name string
			if err := classifyRows.Scan(&id, &name); err != nil {
				env.T.Fatalf("Failed to scan classify result: %v", err)
			}
			classifyIDs[name] = id
		}
		if err := classifyRows.Err(); err != nil {
			env.T.Fatalf("classify rows error: %v", err)
		}

		// Mark classify_transient_test as transient (stays FAILED)
		if tid, ok := classifyIDs["classify_transient_test"]; ok {
			if _, err := store.ClassifyTestResults(ctx, []int64{tid}, results.OverrideCategoryTransientFailure, "Seeded transient for UI test", "ui-test-seeder"); err != nil {
				env.T.Fatalf("Failed to classify transient: %v", err)
			}
		}

		// Mark classify_fp_test as false positive (cascades to PASSED)
		if fpid, ok := classifyIDs["classify_fp_test"]; ok {
			if _, err := store.ClassifyTestResults(ctx, []int64{fpid}, results.OverrideCategoryInfrastructureError, "Seeded FP for UI test", "ui-test-seeder"); err != nil {
				env.T.Fatalf("Failed to classify FP: %v", err)
			}
		}

		// classify_unclassified_test is left as-is (FAILED, not overridden)

		env.T.Logf("Seeded screentest test-results UI test data:")
		env.T.Logf("  - Recent (today): 7 nodes (2 FAILED, 2 ERRORED, 1 PASSED, 1 SKIPPED, 1 UNKNOWN/nil)")
		env.T.Logf("  - Old (100 days ago): 2 FAILED nodes")
		env.T.Logf("  - Classify test: 3 results (1 transient=FAILED+overridden, 1 FP=PASSED+overridden, 1 unclassified=FAILED)")
		env.T.Logf("  - Total: 12 nodes")
	})
}
