// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
)

func init() {
	RegisterBeforeEnvStartedSetup("debug-signals.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithModuleConfig("signalstore", `disable_cleanup = true`),
		}
	})

	RegisterAfterEnvStartedSetup("debug-signals.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		_, err := env.SignalStore.Create(ctx, "test-kind", "test-workflow-id", "test-run-id", map[string]any{
			"reason": "seeded for playwright test",
		})
		if err != nil {
			env.T.Fatalf("failed to seed signal: %v", err)
		}
	})
}
