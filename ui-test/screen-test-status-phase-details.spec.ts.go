// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
)

const screenTestScript = `
def hello_world(node_group):
    """
    Performs a screentest that always passes.

    Args:
        node_group: screentest.NodeGroup, The nodes to validate

    Returns:
        dict: contain result
    """

    return {
        "result": True,
        "known_bad_nodes": {},
        "log_path": "/tmp/test.log",
        "repro_cmd": "",
        "failed_test": "",
        "failure_reason": "",
        "non_fatal_errors": [],
    }

wf = register_workflow(hello_world)
screentest.validator(wf)
`

func init() {
	RegisterBeforeEnvStartedSetup("screen-test-status-phase-details.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithModuleConfig("screentest", `max_parallel_tests = 1`),
			integration.WithModuleConfig("slurm", `
sync_interval = "5m"
breakfix_batch_size = 5
scontrol_node_tag = "scontrol-host"
managed_cluster_ids = ["example-cluster-v1"]`),
			integration.WithModuleConfig("history", ``),
			integration.WithModuleConfig("noderegistry", ``),
			integration.WithScript("screen-test-hello-world.star", screenTestScript),
		}
	})

	RegisterAfterEnvStartedSetup("screen-test-status-phase-details.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()

		// Test nodes
		testNodes := []string{
			"nvl72001-T01",
			"nvl72001-T02",
			"nvl72001-T03",
			"nvl72001-T04",
			"nvl72001-T05",
			"nvl72001-T06",
			"nvl72001-T07",
			"nvl72001-T08",
			"nvl72001-T09",
			"nvl72001-T10",

			"nvl72004-T01",
			"nvl72004-T02",
			"nvl72004-T03",
			"nvl72004-T04",
		}

		// Explicit-node selection resolves through the node registry; nothing in
		// this run reads slurm_nodes.
		integration.SeedRegistryNodes(env.T, env, testNodes...)

		// Options
		options := screentest.ScreenTestOptions{
			NodeSelection: &screentest.NodeSelectionConfig{
				ExplicitNodes: testNodes,
			},
			MaxParallelTests: 1,
			EntrypointName:   "screen_test_hello_world",
			ScriptName:       "screen-test-hello-world.star",
			FixedPhaseConfigs: []screentest.FixedPhaseConfig{
				{
					PhaseName:     "phase_one",
					PhaseType:     "individual",
					PhaseSettings: map[string]any{},
				},
				{
					PhaseName:     "phase_two",
					PhaseType:     "single",
					PhaseSettings: map[string]any{},
				},
			},
		}

		workflowRun := env.RunDefaultTenantNativeWorkflow(screentest.ScreenTestOrchestrationWorkflowName, options)

		if err := workflowRun.Get(ctx, nil); err != nil {
			env.T.Fatalf("Failed to get workflow result: %v", err)
		}

		PassDataToPlaywrightTest(env.T, "screen-test-status-phase-details.spec.ts", map[string]string{
			"SCREEN_TEST_WORKFLOW_ID": workflowRun.GetID(),
			"SCREEN_TEST_PHASE_NUM":   "1",
		})
	})
}
