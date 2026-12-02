// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

func init() {
	// Register after-environment setup to seed node registry data for Playwright tests
	RegisterAfterEnvStartedSetup("debug-noderegistry.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()

		// Seed node registry with test nodes
		// SeedDB creates nodes with various system types (slurm, k8s, pbspro, lsf),
		// sync statuses (current, stale, unknown), and tags for comprehensive testing
		nodeCount := 20
		clearExisting := true

		created, err := noderegistry.SeedDB(ctx, env.Pool, nodeCount, clearExisting)
		if err != nil {
			env.T.Fatalf("Failed to seed node registry database: %v", err)
		}
		env.T.Logf("Seeded %d nodes for debug-noderegistry tests", created)
	})
}
