// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

// handleDomainDetail serves /screen-test/domain/{domain}. Domains with direct
// Rack children show one aggregate row per Rack; deployments without that tier
// keep the existing node table.
func (m *Module) handleDomainDetail(w http.ResponseWriter, r *http.Request) {
	tenantCtx := tenant.FromContext(r.Context())
	if tenantCtx != nil && !tenantCtx.TopologyAvailable {
		// Domains come from the topology/rack-naming configuration, so the
		// page cannot exist without it; mirror the domains summary's 404.
		htmlutil.WriteNotFound(w, r, "Topology not available")
		return
	}
	domain := r.PathValue("domain")
	if domain == "" {
		http.Error(w, "domain is required", http.StatusBadRequest)
		return
	}
	resultsView, ok := m.screenTestResultsViewFromRequest(w, r)
	if !ok {
		return
	}

	showPreResetRuns := resultsView.showsPreResetRuns(r)
	domainScope, err := m.domainScope(r.Context(), topologyHistoryOptions(resultsView, showPreResetRuns), domain)
	if err != nil {
		m.logger.Error("failed to get domain scope", "error", err, "domain", domain)
		htmlutil.WriteInternalServerError(w, r, "Failed to get domain scope")
		return
	}
	if domainScope == nil {
		htmlutil.WriteNotFound(w, r, "unknown domain")
		return
	}
	hostnames := topologyScopeHostnames(domainScope)
	slices.Sort(hostnames)
	racks := domainScope.ChildrenOfType(topology.ScopeTypeRack)
	if len(racks) != 0 {
		directNodes := domainScope.ChildrenOfType(topology.ScopeTypeNode)
		directNodes = slices.DeleteFunc(directNodes, func(node *topology.Scope) bool {
			return isSlurmTopologyPlaceholder(node.Name)
		})
		if len(directNodes) != 0 {
			m.logger.Error("domain topology mixes rack-scoped and direct nodes", "domain", domain, "direct_node_count", len(directNodes))
			htmlutil.WriteInternalServerError(w, r, "domain topology mixes rack-scoped and direct nodes")
			return
		}
	}

	var thresholdOverridesPanel *domainThresholdOverridesPanel
	if resultsView.selected != nil {
		thresholdOverridesPanel, err = m.newDomainThresholdOverridesPanel(r.Context(), domain, hostnames, *resultsView.selected)
		if err != nil {
			m.logger.Error("failed to prepare threshold overrides for domain detail", "error", err, "domain", domain)
			htmlutil.WriteInternalServerError(w, r, "failed to get threshold overrides")
			return
		}
		if thresholdOverridesPanel.serveTableRequest(w, r) {
			return
		}
	} else if r.Header.Get("HX-Target") == "table-content-"+domainThresholdOverridesTableID {
		http.Error(w, "threshold overrides require a pipeline", http.StatusBadRequest)
		return
	}

	phaseColumns, err := m.phaseColumns(r.Context(), resultsView)
	if err != nil {
		m.logger.ErrorContext(r.Context(), "failed to get domain detail phase columns", "error", err, "domain", domain)
		htmlutil.WriteInternalServerError(w, r, "failed to get phase columns")
		return
	}
	var table *htmlutil.Table
	var tableID string
	description := ""
	if len(racks) == 0 {
		table, err = m.newDomainNodesTable(domain, hostnames, resultsView, phaseColumns)
		tableID = "screentest-domain-detail-table"
	} else {
		table, err = m.newDomainRacksTable(domain, racks, resultsView, phaseColumns)
		tableID = "screentest-domain-racks-table"
		description = "Choose a rack to view its nodes and ScreenTest results."
	}
	if err != nil {
		m.logger.ErrorContext(r.Context(), "failed to create table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to create table")
		return
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		infrastructure, err := m.domainInfrastructureView(r.Context(), domain, hostnames)
		if err != nil {
			m.logger.Error("failed to prepare domain infrastructure panel", "error", err, "domain", domain)
			return nil, fmt.Errorf("failed to prepare domain infrastructure panel: %w", err)
		}
		var thresholdOverridesView *domainThresholdOverridesPanelView
		if thresholdOverridesPanel != nil {
			view, err := thresholdOverridesPanel.view(r)
			if err != nil {
				return nil, err
			}
			thresholdOverridesView = &view
		}
		return renderTopologyDetailPage(r.Context(), topologyDetailPageView{
			Title:      "Screen Test Domain " + domain,
			ScopeLabel: "Domain",
			Breadcrumbs: []topologyDetailBreadcrumb{
				{Label: "Domains Summary", Path: resultsViewPath(domainsSummaryPath, resultsView.Name, showPreResetRuns)},
				{Label: "Domain " + domain},
			},
			Description:        description,
			ResultsView:        newScreenTestResultsViewSelector(r, resultsView),
			Infrastructure:     infrastructure,
			ThresholdOverrides: thresholdOverridesView,
			Notifications: &topologyNotificationsPanelView{
				Endpoint: resultsViewPath("/screen-test/domain/"+url.PathEscape(domain)+"/notifications", resultsView.Name, false),
			},
			Table:            tableHTML,
			HistoryTableID:   tableID,
			ShowPreResetRuns: showPreResetRuns,
		})
	}
	m.serveScreenTestResultsPage(w, r, table, pageRenderer)
}

// domainHostnames returns the domain scope's descendant nodes with Slurm's
// fakeNNNNN placeholders dropped. Empty means the domain is unknown. A
// departed domain is rebuilt from all of its screen test history, with no
// view or reset filter, so every domain a detail page can render in any view
// also resolves here.
func (m *Module) domainHostnames(ctx context.Context, domain string) ([]string, error) {
	domainScope, err := m.domainScope(ctx, history.HistoryQueryOptions{}, domain)
	if err != nil || domainScope == nil {
		return nil, err
	}
	return topologyScopeHostnames(domainScope), nil
}

func (m *Module) domainScope(ctx context.Context, options history.HistoryQueryOptions, domain string) (*topology.Scope, error) {
	domainScope, err := m.resolveTopologyScope(ctx, options, topologyScopeRef{Type: topology.ScopeTypeDomain, Name: domain})
	if err != nil {
		m.logger.Error("failed to resolve domain for domain detail", "error", err, "domain", domain)
		return nil, fmt.Errorf("failed to resolve domain")
	}
	if domainScope == nil {
		return nil, nil
	}
	return domainScope, nil
}
