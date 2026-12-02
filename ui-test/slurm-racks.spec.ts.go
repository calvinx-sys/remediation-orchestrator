// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// slurm-racks.spec.ts.go provides test setup for the Slurm racks page Playwright tests.
//
// This file configures:
//   - Slurm module settings including rack_naming_pattern for NVL72 topology
//   - Seed data: 180 nodes across 10 racks (18 nodes per rack)
//
// The seeded data creates a deterministic distribution of unhealthy nodes based on
// rack number. See slurm_seed.go for the rackProfile formula:
//   - rackProfile = (20 - rackNumber%20) % 20
//   - rackProfile < 12: fully healthy (0 unhealthy)
//   - rackProfile 12-14: 2 unhealthy nodes (positions 3, 12)
//   - rackProfile 15-16: 3 unhealthy nodes (positions 3, 7, 12)
//   - rackProfile 17-18: 6 unhealthy nodes (positions 1-4, 9, 10)
//   - Rack 1 is overridden to all IDLE (0 unhealthy)
//
// Expected distribution for 10 racks:
//   - 0 unhealthy: 3 racks (1, 9, 10)
//   - 2 unhealthy: 3 racks (6, 7, 8)
//   - 3 unhealthy: 2 racks (4, 5)
//   - 6 unhealthy: 2 racks (2, 3)
package uitest

import (
	"context"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

func init() {
	// Configure slurm module with rack naming pattern BEFORE environment starts.
	// WithModuleConfig replaces the entire module section, so we include all
	// required settings from local_config.example.toml plus rack_naming_pattern.
	RegisterBeforeEnvStartedSetup("slurm-racks.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithTestUserRole("maintainer"),
			integration.WithModuleConfig("slurm", `
sync_enabled = false
managed_cluster_ids = ["cluster-1"]
sync_interval = "5m"
datacenter_name = "test-dc"
breakfix_batch_size = 5
scontrol_node_tag = "scontrol"

[rack_naming_pattern]
# Pattern matches NVL72 rack node IDs: nvl72001-T01 through nvl72010-T18
# Group 1: rack name (e.g., "nvl72001")
# Group 2: node index within rack (e.g., "01")
node_id_pattern = "(nvl72\\d+)-T(\\d+)"
rack_name_match_group = 1
node_index_match_group = 2
nodes_per_rack = 18
`),
		}
	})

	// Seed data AFTER environment starts
	RegisterAfterEnvStartedSetup("slurm-racks.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()

		// Configuration for deterministic test data:
		// - 180 nodes = 10 racks × 18 nodes per rack
		// - 4 reservations for varied distribution testing
		// - nvl72Racks=true enables rack-based node naming (required for racks page)
		const (
			nodeCount              = 180
			partitionCount         = 3
			reservationCount       = 4
			nvl72Racks             = true  // Required for racks page to parse node IDs
			syncToNodeRegistry     = false // Not needed for UI tests
			addGuaranteedTestNodes = false // Not needed for racks tests
		)

		created, err := slurm.PrepopulateDB(ctx, env.Pool, nodeCount, partitionCount, reservationCount, nvl72Racks, syncToNodeRegistry, addGuaranteedTestNodes)
		if err != nil {
			env.T.Fatalf("Failed to prepopulate slurm database: %v", err)
		}
		env.T.Logf("Seeded %d slurm nodes for slurm-racks tests", created)
	})
}
