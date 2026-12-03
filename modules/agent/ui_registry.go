// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"

func (mod *Module) RegisterUI() *tenant.ModuleUI {
	system := []tenant.NavItem{
		{ID: "system-agents", Label: "Agents", Path: "/system/agents", Order: 20},
	}
	// An approval can be remembered only with policy_first on, so the page
	// that lists the remembered approvals joins the menu only then. Its
	// routes are registered either way, and a run page that names a
	// remembered approval links to it.
	if mod.config.PolicyFirst {
		system = append(system, tenant.NavItem{ID: "system-agent-approvals", Label: "Remembered Approvals", Path: "/system/agent-approvals", Order: 21})
	}
	return &tenant.ModuleUI{
		ModuleName: ModuleName,
		NavItems: []tenant.NavItem{
			{
				ID:    tenant.NavGroupDashboard,
				Label: tenant.NavGroupDashboardLabel,
				Order: tenant.NavGroupDashboardOrder,
				Children: []tenant.NavItem{
					{ID: "agent-dashboard", Label: "Agent Dashboard", Path: "/dashboards/agents", Order: 20},
				},
			},
			{
				ID:       tenant.NavGroupSystem,
				Label:    tenant.NavGroupSystemLabel,
				Order:    tenant.NavGroupSystemOrder,
				Children: system,
			},
		},
	}
}
