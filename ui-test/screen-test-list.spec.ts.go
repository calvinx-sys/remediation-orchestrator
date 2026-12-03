// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
)

func init() {
	RegisterBeforeEnvStartedSetup("screen-test-list.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithModuleConfig("screentest", `max_parallel_tests = 1`),
		}
	})

	RegisterAfterEnvStartedSetup("screen-test-list.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		now := time.Now()

		type runSeed struct {
			run    *screentest.ScreenTestRun
			status screentest.ScreenTestRunStatus
		}

		seeds := []runSeed{
			{
				run: &screentest.ScreenTestRun{
					WorkflowID:     "list-ui-wf-completed",
					RunID:          "list-ui-run-1",
					ScriptName:     "script-alpha.star",
					EntrypointName: "alpha_test",
					NodeSelection:  &screentest.NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
					Tags:           []string{"tag-alpha"},
					RequestedBy:    "requester-alpha",
					CreatedAt:      now.Add(-48 * time.Hour),
					UpdatedAt:      now.Add(-48 * time.Hour),
				},
				status: screentest.ScreenTestRunStatusCompleted,
			},
			{
				run: &screentest.ScreenTestRun{
					WorkflowID:     "list-ui-wf-failed",
					RunID:          "list-ui-run-2",
					ScriptName:     "script-beta.star",
					EntrypointName: "beta_test",
					NodeSelection:  &screentest.NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
					Tags:           []string{"tag-beta"},
					RequestedBy:    "requester-beta",
					CreatedAt:      now.Add(-24 * time.Hour),
					UpdatedAt:      now.Add(-24 * time.Hour),
				},
				status: screentest.ScreenTestRunStatusFailed,
			},
			{
				run: &screentest.ScreenTestRun{
					WorkflowID:     "list-ui-wf-running",
					RunID:          "list-ui-run-3",
					ScriptName:     "script-alpha.star",
					EntrypointName: "alpha_test",
					NodeSelection:  &screentest.NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
					Tags:           []string{"tag-gamma"},
					RequestedBy:    "requester-gamma",
					CreatedAt:      now,
					UpdatedAt:      now,
				},
				status: screentest.ScreenTestRunStatusRunning,
			},
		}

		for _, s := range seeds {
			if err := screentest.Insert(ctx, env.Pool, s.run); err != nil {
				env.T.Fatalf("Failed to insert screentest run %s: %v", s.run.RunID, err)
			}
			if err := screentest.UpdateScreentestRun(ctx, env.Pool, screentest.UpdateScreentestRunArgs{
				RunID:  s.run.RunID,
				Status: &s.status,
			}); err != nil {
				env.T.Fatalf("Failed to update status for run %s: %v", s.run.RunID, err)
			}
		}

		completedHostnames := []string{"host-one", "host-two"}
		if err := screentest.AddNodesToRun(ctx, env.Pool, seeds[0].run.RunID, completedHostnames); err != nil {
			env.T.Fatalf("Failed to add nodes to run %s: %v", seeds[0].run.RunID, err)
		}

		PassDataToPlaywrightTest(env.T, "screen-test-list.spec.ts", map[string]string{
			"COMPLETED_WORKFLOW_ID":   seeds[0].run.WorkflowID,
			"FAILED_WORKFLOW_ID":      seeds[1].run.WorkflowID,
			"RUNNING_WORKFLOW_ID":     seeds[2].run.WorkflowID,
			"COMPLETED_RUN_HOSTNAMES": strings.Join(completedHostnames, ","),
		})
	})
}
