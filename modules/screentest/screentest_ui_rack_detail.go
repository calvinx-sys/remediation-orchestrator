// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"html/template"
	"net/http"
	"net/url"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

func (m *Module) handleRackDetail(w http.ResponseWriter, r *http.Request) {
	tenantCtx := tenant.FromContext(r.Context())
	if tenantCtx != nil && !tenantCtx.TopologyAvailable {
		htmlutil.WriteNotFound(w, r, "Topology not available")
		return
	}
	domain := r.PathValue("domain")
	if domain == "" {
		http.Error(w, "domain is required", http.StatusBadRequest)
		return
	}
	rack := r.PathValue("rack")
	if rack == "" {
		http.Error(w, "rack is required", http.StatusBadRequest)
		return
	}
	resultsView, ok := m.screenTestResultsViewFromRequest(w, r)
	if !ok {
		return
	}

	showPreResetRuns := resultsView.showsPreResetRuns(r)
	rackScope, err := m.resolveTopologyScope(r.Context(), topologyHistoryOptions(resultsView, showPreResetRuns),
		topologyScopeRef{Type: topology.ScopeTypeDomain, Name: domain},
		topologyScopeRef{Type: topology.ScopeTypeRack, Name: rack},
	)
	if err != nil {
		m.logger.Error("failed to get topology hierarchy for rack detail", "error", err, "domain", domain, "rack", rack)
		htmlutil.WriteInternalServerError(w, r, "failed to get topology hierarchy")
		return
	}
	if rackScope == nil {
		htmlutil.WriteNotFound(w, r, "unknown rack")
		return
	}
	hostnames := topologyScopeHostnames(rackScope)
	phaseColumns, err := m.phaseColumns(r.Context(), resultsView)
	if err != nil {
		m.logger.ErrorContext(r.Context(), "failed to get rack detail phase columns", "error", err, "domain", domain, "rack", rack)
		htmlutil.WriteInternalServerError(w, r, "failed to get phase columns")
		return
	}
	table, err := m.newTopologyNodesTable(topologyNodesTableOptions{
		ID:           "screentest-rack-detail-table",
		Title:        "Nodes",
		Subtitle:     "Nodes contained in " + rack,
		BasePath:     rackDetailPath(domain, rack),
		ScopeType:    "rack",
		ScopeName:    domain + "/" + rack,
		Hostnames:    hostnames,
		ResultsView:  resultsView,
		PhaseColumns: phaseColumns,
	})
	if err != nil {
		m.logger.ErrorContext(r.Context(), "failed to create rack detail table", "error", err, "domain", domain, "rack", rack)
		htmlutil.WriteInternalServerError(w, r, "Failed to create rack detail table")
		return
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return renderTopologyDetailPage(r.Context(), topologyDetailPageView{
			Title:      "Screen Test Rack " + rack,
			ScopeLabel: "Rack",
			Breadcrumbs: []topologyDetailBreadcrumb{
				{Label: "Domains Summary", Path: resultsViewPath(domainsSummaryPath, resultsView.Name, showPreResetRuns)},
				{Label: "Domain " + domain, Path: resultsViewPath("/screen-test/domain/"+url.PathEscape(domain), resultsView.Name, showPreResetRuns)},
				{Label: "Rack " + rack},
			},
			Description:      "Domain " + domain,
			ResultsView:      newScreenTestResultsViewSelector(r, resultsView),
			Notifications:    &topologyNotificationsPanelView{Endpoint: resultsViewPath(rackDetailPath(domain, rack)+"/notifications", resultsView.Name, false)},
			Table:            tableHTML,
			HistoryTableID:   "screentest-rack-detail-table",
			ShowPreResetRuns: showPreResetRuns,
		})
	}
	m.serveScreenTestResultsPage(w, r, table, pageRenderer)
}
