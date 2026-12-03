// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantstore"
)

func init() {
	RegisterAfterEnvStartedSetup("tenant-detail.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		store := tenantstore.NewPgxTenantStore(env.Pool)

		id := "test-detail-tenant"
		displayName := "Test Detail Tenant"
		clusterType := "custom-runtime"
		createdBy := "test@nvidia.com"
		clusterName := "test-dc"
		csp := "custom-cloud"

		createTenant := func(id string, displayName string, status tenantstore.TenantStatus) *tenantstore.Tenant {
			tenant, err := store.Create(ctx, &tenantstore.Tenant{
				ID:                        &id,
				DisplayName:               &displayName,
				ClusterName:               &clusterName,
				CSP:                       &csp,
				ClusterType:               &clusterType,
				OnboardingSelectedModules: []string{"featureflags"},
				Status:                    status,
				CreatedBy:                 &createdBy,
			})
			if err != nil {
				env.T.Fatalf("Failed to create %s test tenant: %v", id, err)
			}
			return tenant
		}

		activeConfigTOML := `datacenter = "test-dc"
csp = "custom-cloud"
env_color = "#76b900"
temporal_ui_base_url = "http://localhost:8080/namespaces/default/"

[modules.featureflags]
use_ambient_featureflags = true`
		// The wizard rebuilds every persisted module on save, so the edit fixture
		// carries an array of tables through that round trip. The sync table is
		// the nested table the server writes back for each node after a save.
		editHardcodedNodeID := "edit-scontrol"
		editConfigTOML := activeConfigTOML + `

[modules.noderegistry]

[modules.scriptnoderegistrypopulator]

[modules.syncnoderegistry]
sync_interval = "5m"
populator = "script"

[[modules.syncnoderegistry.hardcoded_nodes]]
datacenter_node_id = "` + editHardcodedNodeID + `"
cluster_id = "test-dc"
hostname = "edit-scontrol"
tags = ["scontrol"]

[modules.syncnoderegistry.hardcoded_nodes.sync]
status = "unknown"`
		reason := "Initial configuration"
		createActiveConfig := func(tenant *tenantstore.Tenant, configTOML string) *tenantstore.TenantConfig {
			config, err := store.CreateConfig(ctx, tenant.UUID, configTOML, createdBy, &reason)
			if err != nil {
				env.T.Fatalf("Failed to create tenant config for %s: %v", tenant.UUID, err)
			}
			err = store.SetActiveConfig(ctx, tenant.UUID, config.ID)
			if err != nil {
				env.T.Fatalf("Failed to set active tenant config for %s: %v", tenant.UUID, err)
			}
			return config
		}

		tenant := createTenant(id, displayName, tenantstore.TenantStatusCreating)
		statusTransitions := []tenantstore.TenantStatus{
			tenantstore.TenantStatusInProgress,
			tenantstore.TenantStatusRegistered,
			tenantstore.TenantStatusActive,
		}
		for _, status := range statusTransitions {
			if err := store.UpdateStatus(ctx, tenant.UUID, status); err != nil {
				env.T.Fatalf("Failed to update tenant status to %s: %v", status, err)
			}
		}

		createActiveConfig(tenant, activeConfigTOML)

		// Editing adds config history, so it must not mutate the read-only fixture.
		editTenant := createTenant(id+"-edit", displayName+" Edit", tenantstore.TenantStatusActive)
		createActiveConfig(editTenant, editConfigTOML)

		noActiveConfigTenant := createTenant("no-active-config-detail-tenant", "No Active Config Detail Tenant", tenantstore.TenantStatusActive)

		validatingStatusTenant := createTenant("validating-status-detail-tenant", "Validating Status Detail Tenant", tenantstore.TenantStatusValidating)

		staleValidationTenant := createTenant("stale-validation-detail-tenant", "Stale Validation Detail Tenant", tenantstore.TenantStatusValidating)

		staleValidationConfig := createActiveConfig(staleValidationTenant, activeConfigTOML)
		if err := store.UpdateConfigValidation(ctx, staleValidationConfig.ID, tenantstore.ConfigValidationValidating, nil); err != nil {
			env.T.Fatalf("Failed to simulate stale validation write for active config: %v", err)
		}

		PassDataToPlaywrightTest(env.T, "tenant-detail.spec.ts", map[string]string{
			"TENANT_UUID":                   tenant.UUID.String(),
			"ACTIVE_CONFIG_TOML":            activeConfigTOML,
			"EDIT_TENANT_UUID":              editTenant.UUID.String(),
			"EDIT_TENANT_ID":                *editTenant.ID,
			"EDIT_TENANT_DISPLAY_NAME":      *editTenant.DisplayName,
			"EDIT_TENANT_HARDCODED_NODE_ID": editHardcodedNodeID,
			"NO_ACTIVE_CONFIG_TENANT_UUID":  noActiveConfigTenant.UUID.String(),
			"VALIDATING_STATUS_TENANT_UUID": validatingStatusTenant.UUID.String(),
			"STALE_VALIDATION_TENANT_UUID":  staleValidationTenant.UUID.String(),
		})
		env.T.Logf("Seeded tenant detail test data: uuid=%s id=%s", tenant.UUID, id)
	})
}
