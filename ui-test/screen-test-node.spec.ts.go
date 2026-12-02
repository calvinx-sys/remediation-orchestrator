// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"net/netip"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
)

func init() {
	const clusterID = "cluster01"
	const nodeHostname = "node001"

	RegisterBeforeEnvStartedSetup("screen-test-node.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithModuleConfig("screentest", `max_parallel_tests = 2
validation_timeout = "180s"`),
			integration.WithModuleConfig("history", ``),
			integration.WithModuleConfig("noderegistry", ``),
			integration.WithModuleConfig("slurm", `
jwt_secret = "test-secret"
sync_interval = "5m"
managed_cluster_ids = ["`+clusterID+`"]
scontrol_node_tag = "scontrol-host"
breakfix_batch_size = 5`),
		}
	})

	RegisterAfterEnvStartedSetup("screen-test-node.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		now := time.Now()

		const datacenterNodeID = "dc-node-view-001"

		// Seed a single node for focused node-view testing
		_, err := env.Pool.Exec(ctx, `
			INSERT INTO slurm_nodes (cluster_id, node_id, scontrol_state, reason)
			VALUES ($1, $2, '{"IDLE"}', '')
			ON CONFLICT (tenant_uuid, cluster_id, node_id) DO NOTHING
		`, clusterID, nodeHostname)
		if err != nil {
			env.T.Fatalf("Failed to insert slurm_node: %v", err)
		}

		// Register in noderegistry so the handler can resolve the node
		nrStore := noderegistry.NewNodeRegistryStore(env.Pool, nil)
		_, err = nrStore.SetNodeIdentifiers(ctx, noderegistry.SetNodeIdentifiersArgs{
			Nodes: []*noderegistry.DatacenterNode{
				{
					DatacenterNodeID: datacenterNodeID,
					ClusterID:        clusterID,
					Hostname:         nodeHostname,
					IP:               netip.MustParseAddr("10.0.0.1"),
				},
			},
			SyncSource: "node-view-test-seed",
		})
		if err != nil {
			env.T.Fatalf("Failed to insert noderegistry node: %v", err)
		}

		// Two separate runs to produce distinct summaries (StoreResult upserts on run_id).
		// Run 1 (older): gpu_health_check PASSED, network_test FAILED
		// Run 2 (newer): gpu_health_check FAILED, memory_check PASSED
		// Without dedupe: 4 rows total.
		// With dedupe: 3 rows (only the newer gpu_health_check is kept).
		olderTime := now.Add(-2 * time.Hour)
		type runInfo struct {
			workflowID      string
			runID           string
			orchestrationID int64
			timestamp       time.Time
		}
		runs := []runInfo{
			{"node-view-workflow-1", "node-view-run-1", 500, olderTime},
			{"node-view-workflow-2", "node-view-run-2", 501, now},
		}

		hostname := nodeHostname
		dcnID := datacenterNodeID
		phaseNumber := 1
		groupID := "node-view-group"

		for _, run := range runs {
			// Orchestration-level history event (PhaseNumber=nil, GroupID=nil)
			// so the parent_workflow_lookup CTE in GetTests can resolve workflow_id
			err = history.Insert(ctx, env.Pool, &history.ScreenTestHistory{
				OccurredAt:       run.timestamp,
				OrchestrationID:  run.orchestrationID,
				DatacenterNodeID: &dcnID,
				TestKind:         "screen-test",
				EventType:        history.EventTypePassed,
				WorkflowID:       run.workflowID,
				RunID:            run.runID,
				Tags:             map[string]string{},
			})
			if err != nil {
				env.T.Fatalf("Failed to insert orchestration history event for %s: %v", run.runID, err)
			}

			// Group-level history event for the node
			err = history.Insert(ctx, env.Pool, &history.ScreenTestHistory{
				OccurredAt:       run.timestamp,
				OrchestrationID:  run.orchestrationID,
				PhaseNumber:      &phaseNumber,
				GroupID:          &groupID,
				Hostname:         &hostname,
				DatacenterNodeID: &dcnID,
				TestKind:         "screen-test",
				EventType:        history.EventTypePassed,
				WorkflowID:       run.workflowID,
				RunID:            run.runID,
				Tags:             map[string]string{},
			})
			if err != nil {
				env.T.Fatalf("Failed to insert group history event for %s: %v", run.runID, err)
			}

			// Create screentest run so tags can be resolved
			screenTestRun := &screentest.ScreenTestRun{
				WorkflowID:       run.workflowID,
				RunID:            run.runID,
				ScriptName:       "node-view-script.star",
				EntrypointName:   "validate",
				NodeSelection:    &screentest.NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
				MaxParallelTests: 1,
				Tags:             []string{"node-view-tag"},
				CreatedAt:        run.timestamp,
				UpdatedAt:        run.timestamp,
			}
			if err = screentest.Insert(ctx, env.Pool, screenTestRun); err != nil {
				env.T.Fatalf("Failed to insert screentest_run for %s: %v", run.runID, err)
			}
		}

		store := results.NewStore(env.Pool, nil)
		passedStatus := "PASSED"
		failedStatus := "FAILED"

		olderResult := &parser.ParsedResult{
			Summary: &parser.ParsedSummary{
				RunID:         runs[0].runID,
				TestTimestamp: runs[0].timestamp,
				SchemaVersion: "1.0.0",
				TestType:      "SNST",
				ResultPath:    "/results/node-view-older",
				OverallPassed: false,
				TotalTests:    2,
				PassedTests:   1,
				FailedTests:   1,
				SkippedTests:  0,
			},
			Results: []*parser.ParsedTest{
				{
					TestName: "gpu_health_check",
					Status:   "PASSED",
					Nodes: []parser.ParsedNode{
						{Hostname: nodeHostname, HostStatus: &passedStatus},
					},
				},
				{
					TestName: "network_test",
					Status:   "FAILED",
					Nodes: []parser.ParsedNode{
						{Hostname: nodeHostname, HostStatus: &failedStatus},
					},
				},
			},
		}
		if _, err = store.StoreResult(ctx, olderResult); err != nil {
			env.T.Fatalf("Failed to store older result: %v", err)
		}

		newerResult := &parser.ParsedResult{
			Summary: &parser.ParsedSummary{
				RunID:         runs[1].runID,
				TestTimestamp: runs[1].timestamp,
				SchemaVersion: "1.0.0",
				TestType:      "SNST",
				ResultPath:    "/results/node-view-newer",
				OverallPassed: false,
				TotalTests:    2,
				PassedTests:   1,
				FailedTests:   1,
				SkippedTests:  0,
			},
			Results: []*parser.ParsedTest{
				{
					TestName: "gpu_health_check",
					Status:   "FAILED",
					Nodes: []parser.ParsedNode{
						{Hostname: nodeHostname, HostStatus: &failedStatus},
					},
				},
				{
					TestName: "memory_check",
					Status:   "PASSED",
					Nodes: []parser.ParsedNode{
						{Hostname: nodeHostname, HostStatus: &passedStatus},
					},
				},
			},
		}
		if _, err = store.StoreResult(ctx, newerResult); err != nil {
			env.T.Fatalf("Failed to store newer result: %v", err)
		}

		// Pass the newer workflow ID so the playwright test can assert the link is present.
		PassDataToPlaywrightTest(env.T, "screen-test-node.spec.ts", map[string]string{
			"LATEST_WORKFLOW_ID": runs[1].workflowID,
		})

		env.T.Logf("Seeded node-view UI test data: 1 node, 2 runs, 4 total result rows (3 after dedupe)")
	})
}
