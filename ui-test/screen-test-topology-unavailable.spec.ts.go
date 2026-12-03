// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// screen-test-topology-unavailable.spec.ts.go provides test setup for the
// "Status By Topology" page when the tenant has no topology provider configured.
//
// Unlike screen-test.spec.ts.go, this environment deliberately omits
// slurm.topology_enabled so TenantContext.TopologyAvailable resolves to false.
// This exercises the "No Topology Available" card rendered by handleTopologyTable
// instead of the waffle topology table.
package uitest

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
)

func init() {
	RegisterBeforeEnvStartedSetup("screen-test-topology-unavailable.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithModuleConfig("screentest", `max_parallel_tests = 2
validation_timeout = "180s"
category_selection_enabled = true`),
			// slurm module is enabled but topology_enabled is intentionally omitted,
			// so no topology provider is available for this tenant.
			integration.WithModuleConfig("slurm", `
sync_interval = "5m"
breakfix_batch_size = 5
scontrol_node_tag = "scontrol-host"
managed_cluster_ids = ["test-cluster-1"]
`),
		}
	})
}
