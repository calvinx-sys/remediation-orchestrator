// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantstore"
)

const (
	workflowsUIScriptName       = "ui/workflows-ui.star"
	workflowsUIEnabledWorkflow  = "enabled_hello"
	workflowsUIDisabledWorkflow = "disabled_hello"
	workflowsUIBreakerClosed    = "breaker_closed"
	workflowsUIBreakerTripped   = "breaker_tripped"

	workflowsTenantID          = "workflows-tenant"
	workflowsTenantDisplayName = "Workflows Tenant"

	workflowsUIScript = `
def enabled_hello(version, seconds, optional_seconds=0, ratio=1.0, suffix=""):
    """An enabled workflow with typed arguments.

    Args:
        version: string, run label
        seconds: int, number to return

    Kwargs:
        optional_seconds: int, optional number
        ratio: float, optional ratio
        suffix: string, optional label suffix

    Returns:
        dict: workflow result.
    """
    return {"status": "enabled"}

def disabled_hello():
    """Run the workflow.

    Returns:
        dict: workflow result.
    """
    return {"status": "disabled"}

def breaker_closed():
    """Run the workflow.

    Returns:
        dict: workflow result.
    """
    return {"status": "breaker_closed"}

def breaker_tripped():
    """Run the workflow.

    Returns:
        dict: workflow result.
    """
    return {"status": "breaker_tripped"}

register_workflow(enabled_hello)
register_workflow(disabled_hello)
register_workflow(breaker_closed)
register_workflow(breaker_tripped)
`
)

func init() {
	RegisterBeforeEnvStartedSetup("workflows.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithTestUserRole("admin"),
			integration.WithDynamicModuleLoading(),
			integration.WithScript(workflowsUIScriptName, workflowsUIScript),
		}
	})

	RegisterAfterEnvStartedSetup("workflows.spec.ts", func(env *integration.TestEnvironment) {
		tenantUUID := createWorkflowsTenant(env, workflowsTenantID, workflowsTenantDisplayName)

		ctx := tenantcontext.WithTenantUUIDInContext(env.Context(), tenantUUID.String())
		seedWorkflowsUITestData(ctx, env)

		PassDataToPlaywrightTest(env.T, "workflows.spec.ts", map[string]string{
			"TENANT_ID":                workflowsTenantID,
			"SCRIPT_NAME":              workflowsUIScriptName,
			"WORKFLOW_ENABLED":         workflowsUIEnabledWorkflow,
			"WORKFLOW_DISABLED":        workflowsUIDisabledWorkflow,
			"WORKFLOW_BREAKER_CLOSED":  workflowsUIBreakerClosed,
			"WORKFLOW_BREAKER_TRIPPED": workflowsUIBreakerTripped,
		})
	})
}

func createWorkflowsTenant(env *integration.TestEnvironment, id, displayName string) uuid.UUID {
	ctx := context.Background()
	store := tenantstore.NewPgxTenantStore(env.Pool)

	baseConfig, err := store.GetActiveConfig(ctx, tenant.DefaultTenantUUID)
	if err != nil {
		env.T.Fatalf("get default tenant config: %v", err)
	}

	createdBy := "test@nvidia.com"
	clusterType := "slurm"
	t, err := store.Create(ctx, &tenantstore.Tenant{
		ID:          &id,
		DisplayName: &displayName,
		ClusterType: &clusterType,
		Status:      tenantstore.TenantStatusActive,
		CreatedBy:   &createdBy,
	})
	if err != nil {
		env.T.Fatalf("create tenant %q: %v", id, err)
	}

	reason := "Workflows UI test tenant"
	config, err := store.CreateConfig(ctx, t.UUID, baseConfig.ConfigTOML, createdBy, &reason)
	if err != nil {
		env.T.Fatalf("create config for tenant %q: %v", id, err)
	}
	if err := store.SetActiveConfig(ctx, t.UUID, config.ID); err != nil {
		env.T.Fatalf("activate config for tenant %q: %v", id, err)
	}

	return t.UUID
}

func seedWorkflowsUITestData(ctx context.Context, env *integration.TestEnvironment) {
	threshold := 5
	interval := time.Hour

	tenantUUID := tenantcontext.ResolveUUIDFromContext(ctx)
	if tenantUUID != nil {
		if err := env.AddScriptWithTenant(workflowsUIScriptName, workflowsUIScript, tenantUUID.String()); err != nil {
			env.T.Fatalf("add script for tenant %s: %v", tenantUUID, err)
		}
	}

	if err := env.Store.UpsertWorkflow(ctx, workflowsUIScriptName, workflowsUIEnabledWorkflow, nil); err != nil {
		env.T.Fatalf("seed enabled workflow: %v", err)
	}
	if err := env.Store.SetWorkflowPauseOnMaintenance(ctx, workflowsUIScriptName, workflowsUIEnabledWorkflow, true); err != nil {
		env.T.Fatalf("set pause_on_maintenance for enabled workflow: %v", err)
	}
	if err := env.Store.UpsertWorkflow(ctx, workflowsUIScriptName, workflowsUIDisabledWorkflow, nil); err != nil {
		env.T.Fatalf("seed disabled workflow: %v", err)
	}
	if err := env.Store.DisableWorkflow(ctx, workflowsUIScriptName, workflowsUIDisabledWorkflow); err != nil {
		env.T.Fatalf("disable workflow: %v", err)
	}
	if err := env.Store.UpsertWorkflow(ctx, workflowsUIScriptName, workflowsUIBreakerClosed, nil); err != nil {
		env.T.Fatalf("seed breaker_closed workflow: %v", err)
	}
	if err := env.Store.UpdateCircuitBreakerConfig(ctx, workflowsUIScriptName, workflowsUIBreakerClosed, &threshold, &interval, true); err != nil {
		env.T.Fatalf("configure breaker_closed: %v", err)
	}
	if err := env.Store.UpsertWorkflow(ctx, workflowsUIScriptName, workflowsUIBreakerTripped, nil); err != nil {
		env.T.Fatalf("seed breaker_tripped workflow: %v", err)
	}
	if err := env.Store.UpdateCircuitBreakerConfig(ctx, workflowsUIScriptName, workflowsUIBreakerTripped, &threshold, &interval, false); err != nil {
		env.T.Fatalf("configure breaker_tripped: %v", err)
	}
	for i := 0; i <= threshold; i++ {
		if _, _, err := env.Store.CheckIncrementAndTripCircuitBreaker(ctx, workflowsUIScriptName, workflowsUIBreakerTripped); err != nil {
			env.T.Fatalf("trip breaker_tripped (attempt %d): %v", i+1, err)
		}
	}
}
