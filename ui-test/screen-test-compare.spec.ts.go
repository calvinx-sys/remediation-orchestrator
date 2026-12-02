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
	RegisterAfterEnvStartedSetup("screen-test-compare.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		store := results.NewStore(env.Pool, nil)
		now := time.Now()

		// The per-config aggregate path joins metric observations to their
		// parent run's hw_config/sw_config tags through the orchestration
		// bridge (parent run -> phase run -> node-group run -> metrics). Seed
		// that whole chain via the production inserters so the aggregate query
		// has real bridged data and a schema change surfaces here.
		seedConfigRun := func(hw, sw string, tests []*parser.ParsedTest) {
			parentRunID := "cmp-" + hw + "-" + sw
			if err := screentest.Insert(ctx, env.Pool, &screentest.ScreenTestRun{
				WorkflowID:       "wf-" + parentRunID,
				RunID:            parentRunID,
				ScriptName:       "test.star",
				EntrypointName:   "fn",
				NodeSelection:    &screentest.NodeSelectionConfig{},
				MaxParallelTests: 1,
				Tags:             []string{"hw_config:" + hw, "sw_config:" + sw},
			}); err != nil {
				env.T.Fatalf("seed parent run %q: %v", parentRunID, err)
			}

			phaseWorkflowID := "phase-" + parentRunID
			if _, err := screentest.InsertPhaseRun(ctx, env.Pool, screentest.InsertPhaseRunArgs{
				ScreenTestRunID: parentRunID,
				WorkflowID:      phaseWorkflowID,
				RunID:           phaseWorkflowID,
				PhaseNumber:     1,
				PhaseName:       "phase-1",
				StartedAt:       now,
				Input:           []byte("{}"),
			}); err != nil {
				env.T.Fatalf("seed phase run for %q: %v", parentRunID, err)
			}

			childRunID := "child-" + parentRunID
			if _, err := screentest.InsertNodeGroupRunsBatch(ctx, env.Pool, screentest.InsertNodeGroupRunsBatchArgs{
				PhaseRunID: phaseWorkflowID,
				Rows: []screentest.NodeGroupRunRow{
					{
						WorkflowID:    "grp-" + childRunID,
						RunID:         childRunID,
						NodeHostnames: []string{"gpu-node-001"},
						GroupID:       "g1",
						GroupType:     "single",
						Status:        screentest.ScreenTestRunStatusCompleted,
						TestStatus:    screentest.HostStatusPassed,
					},
				},
			}); err != nil {
				env.T.Fatalf("seed node group run for %q: %v", parentRunID, err)
			}

			if _, err := store.StoreResult(ctx, &parser.ParsedResult{
				Summary: &parser.ParsedSummary{
					RunID:         childRunID,
					TestTimestamp: now,
					SchemaVersion: "1.0.2",
					TestType:      "SNST",
					ResultPath:    "/results/" + childRunID,
					OverallPassed: true,
					TotalTests:    len(tests),
					PassedTests:   len(tests),
				},
				Results: tests,
			}); err != nil {
				env.T.Fatalf("store result for %q: %v", parentRunID, err)
			}
		}

		host := "gpu-node-001"
		ncclTest := func(busbw float64) *parser.ParsedTest {
			return &parser.ParsedTest{
				TestName: "nccl",
				Status:   "PASSED",
				Nodes:    []parser.ParsedNode{{Hostname: host, HostStatus: ptr("PASSED")}},
				Metrics:  []parser.ParsedMetric{makeMetric(&host, "busbw", busbw, "GB/s", nil)},
			}
		}
		singleMetricTest := func(name, metric, unit string, value float64) *parser.ParsedTest {
			return &parser.ParsedTest{
				TestName: name,
				Status:   "PASSED",
				Nodes:    []parser.ParsedNode{{Hostname: host, HostStatus: ptr("PASSED")}},
				Metrics:  []parser.ParsedMetric{makeMetric(&host, metric, value, unit, nil)},
			}
		}

		// The shared metric (nccl/busbw) is on both pairs; dcgm/temp is on pair A
		// only and power/watts on pair B only — so the table exercises a "--"
		// cell in each column direction, not just one.
		seedConfigRun("gb200", "fw-1.0", []*parser.ParsedTest{
			ncclTest(100),
			singleMetricTest("dcgm", "temp", "C", 65),
		})
		seedConfigRun("gb200", "fw-2.0", []*parser.ParsedTest{
			ncclTest(110),
			singleMetricTest("power", "watts", "W", 300),
		})

		PassDataToPlaywrightTest(env.T, "screen-test-compare.spec.ts", map[string]string{
			"HW":            "gb200",
			"SW_A":          "fw-1.0",
			"SW_B":          "fw-2.0",
			"SHARED_TEST":   "nccl",
			"SHARED_METRIC": "busbw",
			"A_ONLY_TEST":   "dcgm",
			"A_ONLY_METRIC": "temp",
		})

		env.T.Logf("Seeded config comparison test data: 2 config pairs")
	})
}
