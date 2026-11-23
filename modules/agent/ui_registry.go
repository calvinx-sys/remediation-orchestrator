// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"

func (mod *Module) RegisterUI() *tenant.ModuleUI {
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
				ID:    tenant.NavGroupSystem,
				Label: tenant.NavGroupSystemLabel,
				Order: tenant.NavGroupSystemOrder,
				Children: []tenant.NavItem{
					{ID: "system-agents", Label: "Agents", Path: "/system/agents", Order: 20},
					{ID: "system-agent-approvals", Label: "Remembered Approvals", Path: "/system/agent-approvals", Order: 21},
				},
			},
		},
	}
}
