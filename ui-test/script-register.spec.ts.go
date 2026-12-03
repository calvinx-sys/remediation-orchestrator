// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import "github.com/dsx-ai-factory/remediation-orchestrator/integration"

func init() {
	RegisterBeforeEnvStartedSetup("script-register.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithTestUserRole("maintainer"),
			// Bundle routes resolve the role from the path tenant's configuration.
			integration.WithRawTOMLOverrides(`
[rbac]
default_role = "maintainer"
`),
			integration.WithDynamicModuleLoading(),
			integration.WithScript("plans/script-register-retained.star", `RETAINED_VALUE = "preserved"`),
		}
	})

	RegisterAfterEnvStartedSetup("script-register.spec.ts", func(env *integration.TestEnvironment) {
		PassDataToPlaywrightTest(env.T, "script-register.spec.ts", map[string]string{
			"REGISTERED_SCRIPT_NAME": "script-register-created.star",
			"RETAINED_SCRIPT_NAME":   "plans/script-register-retained.star",
		})
	})
}
