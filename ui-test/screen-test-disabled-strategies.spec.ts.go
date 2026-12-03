// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

const scriptWithSlurmTopologyPreset = `
def slurm_topology_preset_test(node_group):
    """Run the workflow.

    Args:
        node_group: screentest.NodeGroup, node group.

    Returns:
        dict: workflow result.
    """
    return {
        "result": True,
        "known_bad_nodes": {},
        "log_path": "/tmp/test.log",
        "repro_cmd": "",
        "failed_test": "",
        "failure_reason": ""
    }

wf = register_workflow(slurm_topology_preset_test)
screentest.validator(wf, preset_config_json='{"phases": [{"name": "Topology Phase", "phase_type": "slurm_topology"}]}')
`

func init() {
	RegisterBeforeEnvStartedSetup("screen-test-disabled-strategies.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithModuleConfig("screentest", `max_parallel_tests = 2
validation_timeout = "180s"
disable_grouping_strategies = ["slurm_topology"]`),
			integration.WithModuleConfig("slurm", `
sync_interval = "5m"
breakfix_batch_size = 5
scontrol_node_tag = "scontrol-host"
managed_cluster_ids = ["test-cluster-1"]

[rack_naming_pattern]
node_id_pattern = "(node-.)-(\\d+)"
rack_name_match_group = 1
node_index_match_group = 2
nodes_per_rack = 2
`),
			integration.WithModuleConfig("noderegistry", ``),
			integration.WithScript("disabled_strategies_test.star", scriptWithSlurmTopologyPreset),
		}
	})

	RegisterAfterEnvStartedSetup("screen-test-disabled-strategies.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()

		_, err := env.Pool.Exec(ctx, `
			INSERT INTO slurm_nodes (cluster_id, node_id, scontrol_state, reason)
			VALUES ('test-cluster-1', 'node-A-001', '{"IDLE"}', '')
			ON CONFLICT (tenant_uuid, cluster_id, node_id) DO NOTHING
		`)
		if err != nil {
			env.T.Fatalf("Failed to insert slurm_node: %v", err)
		}

		nrStore := noderegistry.NewNodeRegistryStore(env.Pool, nil)
		_, err = nrStore.SetNodeIdentifiers(ctx, noderegistry.SetNodeIdentifiersArgs{
			Nodes: []*noderegistry.DatacenterNode{{
				DatacenterNodeID: "node-A-001",
				ClusterID:        "test-cluster-1",
				Hostname:         "node-A-001",
			}},
			SyncSource: "ui-test-seed",
		})
		if err != nil {
			env.T.Fatalf("Failed to insert noderegistry nodes: %v", err)
		}

		script, err := env.Store.GetLatestVersionOfScript(ctx, "disabled_strategies_test.star")
		if err != nil {
			env.T.Fatalf("Failed to get script for entrypoint registration: %v", err)
		}
		err = env.Store.AddOrUpdateEntrypoint(ctx, scriptrt.NewTestEntrypoint(
			"screen_test_slurm_topology_preset_test",
			screentest.ScreenTestEntrypoint,
			script.ID,
			script.Name,
		))
		if err != nil {
			env.T.Fatalf("Failed to register screentest entrypoint: %v", err)
		}
	})
}
