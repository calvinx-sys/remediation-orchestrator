// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import "github.com/dsx-ai-factory/remediation-orchestrator/integration"

func init() {
	RegisterBeforeEnvStartedSetup("maintenance.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithTestUserRole("admin"),
		}
	})
}
