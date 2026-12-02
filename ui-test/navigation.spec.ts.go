// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantstore"
)

func init() {
	RegisterAfterEnvStartedSetup("navigation.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		store := tenantstore.NewPgxTenantStore(env.Pool)

		id := "test-navigation-tenant"
		displayName := "Test Navigation Tenant"
		clusterType := "slurm"
		createdBy := "test@nvidia.com"

		navigationTenant, err := store.Create(ctx, &tenantstore.Tenant{
			ID:          &id,
			DisplayName: &displayName,
			ClusterType: &clusterType,
			Status:      tenantstore.TenantStatusActive,
			CreatedBy:   &createdBy,
		})
		if err != nil {
			env.T.Fatalf("Failed to create navigation test tenant: %v", err)
		}

		defaultConfig, err := store.GetActiveConfig(ctx, tenant.DefaultTenantUUID)
		if err != nil {
			env.T.Fatalf("Failed to get default tenant config: %v", err)
		}

		reason := "Navigation tenant configuration"
		config, err := store.CreateConfig(ctx, navigationTenant.UUID, defaultConfig.ConfigTOML, createdBy, &reason)
		if err != nil {
			env.T.Fatalf("Failed to create navigation test tenant config: %v", err)
		}
		if err := store.SetActiveConfig(ctx, navigationTenant.UUID, config.ID); err != nil {
			env.T.Fatalf("Failed to activate navigation test tenant config: %v", err)
		}

		PassDataToPlaywrightTest(env.T, "navigation.spec.ts", map[string]string{
			"NAVIGATION_TENANT_ID":           id,
			"NAVIGATION_TENANT_DISPLAY_NAME": displayName,
		})
	})
}
