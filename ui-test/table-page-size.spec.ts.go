// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

func init() {
	RegisterAfterEnvStartedSetup("table-page-size.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()

		// The page-size select only renders while there is more than one page, so every table
		// the spec visits needs more rows than the largest size it selects there.

		// Slurm offers up to 250, and the spec selects it.
		const nodeCount = 260

		created, err := slurm.PrepopulateDB(ctx, env.Pool, nodeCount, 3, 5, false, false, true)
		if err != nil {
			env.T.Fatalf("Failed to prepopulate slurm database: %v", err)
		}
		env.T.Logf("Seeded %d slurm nodes for table page-size tests", created)

		historyCount, err := history.PrepopulateDB(ctx, env.Pool, 0, nodeCount, false)
		if err != nil {
			env.T.Fatalf("Failed to prepopulate history database: %v", err)
		}
		env.T.Logf("Seeded %d history rows for table page-size tests", historyCount)

		// Feature flags cap at 100, which is what a stored preference of 250 clamps down to.
		const flagCount = 101

		for i := range flagCount {
			name := fmt.Sprintf("ui-test-page-size-flag-%03d", i)
			if _, _, flagErr := env.Store.SetFeatureFlagWithUser(ctx, name, false, "ui-test"); flagErr != nil {
				env.T.Fatalf("Failed to seed feature flag %s: %v", name, flagErr)
			}
		}
		env.T.Logf("Seeded %d feature flags for table page-size tests", flagCount)
	})
}
