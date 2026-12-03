// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
)

// Seeds two screen test runs directly in the DB so the status page renders with a
// known orchestration status without needing a real Temporal workflow: a RUNNING run
// (non-terminal, so the page's htmx auto-refresh is on) and a COMPLETED run (terminal,
// auto-refresh off). The spec asserts the polling attributes are present/absent
// accordingly.
func init() {
	RegisterBeforeEnvStartedSetup("screen-test-status-autorefresh.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithModuleConfig("screentest", `max_parallel_tests = 1`),
		}
	})

	RegisterAfterEnvStartedSetup("screen-test-status-autorefresh.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		now := time.Now()

		type runSeed struct {
			run    *screentest.ScreenTestRun
			status screentest.ScreenTestRunStatus
		}

		seeds := []runSeed{
			{
				run: &screentest.ScreenTestRun{
					WorkflowID:     "autorefresh-ui-wf-running",
					RunID:          "autorefresh-ui-run-running",
					ScriptName:     "script-alpha.star",
					EntrypointName: "alpha_test",
					NodeSelection:  &screentest.NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
					Tags:           []string{"tag-running"},
					RequestedBy:    "requester-running",
					CreatedAt:      now,
					UpdatedAt:      now,
				},
				status: screentest.ScreenTestRunStatusRunning,
			},
			{
				run: &screentest.ScreenTestRun{
					WorkflowID:     "autorefresh-ui-wf-completed",
					RunID:          "autorefresh-ui-run-completed",
					ScriptName:     "script-alpha.star",
					EntrypointName: "alpha_test",
					NodeSelection:  &screentest.NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
					Tags:           []string{"tag-completed"},
					RequestedBy:    "requester-completed",
					CreatedAt:      now.Add(-24 * time.Hour),
					UpdatedAt:      now.Add(-24 * time.Hour),
				},
				status: screentest.ScreenTestRunStatusCompleted,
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

		PassDataToPlaywrightTest(env.T, "screen-test-status-autorefresh.spec.ts", map[string]string{
			"RUNNING_WORKFLOW_ID":   seeds[0].run.WorkflowID,
			"COMPLETED_WORKFLOW_ID": seeds[1].run.WorkflowID,
		})
	})
}
