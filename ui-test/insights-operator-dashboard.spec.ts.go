// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

func init() {
	RegisterBeforeEnvStartedSetup("insights-operator-dashboard.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithModuleConfig("insights", `
unattendance_rules = [
    "partition !~ partition => NOT_GPU",
    "hostname =~ cpu => NOT_GPU",
    "reservation =~ ^oos_ => OOS",
]
`),
		}
	})

	RegisterAfterEnvStartedSetup("insights-operator-dashboard.spec.ts", func(env *integration.TestEnvironment) {
		const tenantID = "operator-dashboard&test-tenant"

		ctx := context.Background()

		nodeCount := 50
		partitionCount := 3
		reservationCount := 2

		created, err := slurm.PrepopulateDB(ctx, env.Pool, nodeCount, partitionCount, reservationCount, false, false, false)
		if err != nil {
			env.T.Fatalf("failed to prepopulate slurm database: %v", err)
		}
		env.T.Logf("seeded %d slurm nodes for operator dashboard tests", created)

		env.CreateTestTenant(tenantID)
		uuidOnlyTenant := env.CreateTestTenant("").String()
		PassDataToPlaywrightTest(env.T, "insights-operator-dashboard.spec.ts", map[string]string{
			"OPERATOR_DASHBOARD_TENANT_ID":   tenantID,
			"OPERATOR_DASHBOARD_TENANT_UUID": uuidOnlyTenant,
		})
	})
}
