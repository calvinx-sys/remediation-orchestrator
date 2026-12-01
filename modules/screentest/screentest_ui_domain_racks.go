// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

func (m *Module) newDomainRacksTable(domain string, racks []*topology.Scope, resultsView screenTestResultsView) (*htmlutil.Table, error) {
	rackHref := func(row any) string {
		fields, ok := row.(map[string]any)
		if !ok {
			return ""
		}
		rack, ok := fields["rack"].(string)
		if !ok || rack == "" {
			return ""
		}
		return resultsViewPath(rackDetailPath(domain, rack), rowResultsView(fields), rowShowsPreResetRuns(fields))
	}
	fieldFormatters := map[string]htmlutil.FieldFormatter{
		"prod_ready":    formatDomainProdReadyCell,
		"healthy":       formatDomainClearedNodesCell,
		"last_activity": formatTimeCell,
		"notifications": formatDomainIndicatorsCell,
	}
	columns := []htmlutil.Column{
		{ID: "rack", Header: "Rack", Filterable: true, Sortable: true, MinWidth: "24ch", Href: rackHref},
		{ID: "nodes", Header: "Nodes", Sortable: true, Width: "100px"},
	}
	if _, includePipelineState := resultsView.pipelineScope(); includePipelineState {
		columns = append(columns,
			htmlutil.Column{ID: "prod_ready", Header: pipelineStatusHeader, Sortable: true, Width: "180px"},
			htmlutil.Column{
				ID:                                   "healthy",
				Header:                               "Cleared Nodes",
				Sortable:                             true,
				Width:                                "280px",
				ShowCopyButtonWithFullContentTooltip: true,
				CopyValue:                            copyDomainClearedNodesCell,
			},
		)
	}
	summaryPhaseColumns := resultsView.phaseColumns
	for _, col := range summaryPhaseColumns {
		id := strings.ToLower(string(col.Phase))
		columns = append(columns, htmlutil.Column{ID: id, Header: string(col.Phase), Sortable: true, Width: "100px", HiddenByDefault: col.HiddenByDefault})
		fieldFormatters[id] = formatDomainPhaseCell
	}
	columns = append(columns,
		htmlutil.Column{ID: "last_activity", Header: "Last Activity", Sortable: true, Width: htmlutil.TimestampColumnWidth},
		htmlutil.Column{ID: "notifications", Header: "Indicators", Sortable: true, MinWidth: "180px", WrapContent: true},
	)

	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:                "screentest-domain-racks-table",
		Title:             "Racks",
		Subtitle:          "Racks contained in " + domain,
		BasePath:          "/screen-test/domain/" + url.PathEscape(domain),
		Columns:           columns,
		FieldFormatters:   fieldFormatters,
		DefaultSort:       &htmlutil.SortOption{Column: "rack", Direction: htmlutil.SortAsc},
		ExtraQueryParams:  []string{tenant.QueryParam, "tab"},
		ExtraFilterParams: []string{screenTestPipelineQueryParam, screenTestResultsViewParam, showPreResetRunsParam},
	}, htmlutil.FuncDataProvider(func(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
		return m.getDomainRacksData(ctx, domain, racks, resultsView, req)
	}))
}

func (m *Module) getDomainRacksData(ctx context.Context, domain string, racks []*topology.Scope, resultsView screenTestResultsView, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	filter := strings.ToLower(req.Filters["rack"])
	hostnamesByRack := make(map[string][]string, len(racks))
	rackNames := make([]string, 0, len(racks))
	allHostnames := make([]string, 0)
	seenHostnames := make(map[string]bool)
	for _, rack := range racks {
		if filter != "" && !strings.Contains(strings.ToLower(rack.Name), filter) {
			continue
		}
		hostnames := make([]string, 0)
		for _, hostname := range topologyScopeHostnames(rack) {
			if seenHostnames[hostname] {
				continue
			}
			seenHostnames[hostname] = true
			hostnames = append(hostnames, hostname)
		}
		hostnamesByRack[rack.Name] = hostnames
		rackNames = append(rackNames, rack.Name)
		allHostnames = append(allHostnames, hostnames...)
	}
	if len(rackNames) == 0 {
		return htmlutil.TableData{Rows: []any{}, TotalItems: 0}, nil
	}

	showPreResetRuns := req.Filters[showPreResetRunsParam] == "true"
	rollup, err := m.loadTopologySummaryRollup(ctx, allHostnames, resultsView, topologyHistoryOptions(resultsView, showPreResetRuns))
	if err != nil {
		m.logger.Error("failed to load topology rollup for domain racks", "error", err, "domain", domain)
		return htmlutil.TableData{}, fmt.Errorf("failed to load rack summary status")
	}
	summaryPhaseColumns := resultsView.phaseColumns
	var notificationCounts map[string]int
	if scope, includePipelineState := resultsView.pipelineScope(); includePipelineState {
		notificationCounts, err = getActivePipelineNotificationCountsByRacks(ctx, m.pool, scope, domain, rackNames)
		if err != nil {
			m.logger.Error("failed to get notification counts for domain racks", "error", err, "domain", domain)
			return htmlutil.TableData{}, fmt.Errorf("failed to get rack notification counts")
		}
	}
	type rackRow struct {
		name         string
		lastActivity time.Time
		row          map[string]any
	}
	rackRows := make([]rackRow, 0, len(rackNames))
	for _, rackName := range rackNames {
		hostnames := hostnamesByRack[rackName]
		cells := rollup.cells(hostnames, summaryPhaseColumns)
		row := map[string]any{
			"rack":       rackName,
			"nodes":      len(hostnames),
			"prod_ready": cells.ProdReady,
			"healthy":    cells.Healthy,
			"notifications": domainIndicatorsCell{
				Notifications:   pipelineNotificationSummary{RackActions: notificationCounts[rackName]},
				RackActionsPath: resultsViewPath(rackDetailPath(domain, rackName), resultsView.Name, showPreResetRuns) + "&tab=action-notifications",
			},
			screenTestPipelineQueryParam: resultsView.Name,
			showPreResetRunsParam:        showPreResetRuns,
		}
		for _, col := range summaryPhaseColumns {
			row[strings.ToLower(string(col.Phase))] = cells.Phases[col.Phase]
		}
		if !cells.LastActivity.IsZero() {
			row["last_activity"] = cells.LastActivity
		}
		rackRows = append(rackRows, rackRow{name: rackName, lastActivity: cells.LastActivity, row: row})
	}

	dir := 1
	if req.SortDir == htmlutil.SortDesc {
		dir = -1
	}
	slices.SortFunc(rackRows, func(a, b rackRow) int {
		var result int
		switch req.SortColumn {
		case "nodes":
			result = cmp.Compare(a.row["nodes"].(int), b.row["nodes"].(int))
		case "prod_ready":
			aState, _ := a.row["prod_ready"].(string)
			bState, _ := b.row["prod_ready"].(string)
			result = cmp.Compare(prodReadyRanks[aState], prodReadyRanks[bState])
		case "healthy":
			result = cmp.Compare(clearedNodesCount(a.row), clearedNodesCount(b.row))
		case "last_activity":
			result = a.lastActivity.Compare(b.lastActivity)
		case "notifications":
			result = cmp.Compare(domainIndicatorCount(a.row["notifications"]), domainIndicatorCount(b.row["notifications"]))
		case "rack", "":
			result = cmp.Compare(a.name, b.name)
		default:
			phase := pipeline.PhaseType(strings.ToUpper(req.SortColumn))
			result = cmp.Compare(domainPhaseRank(a.row, phase), domainPhaseRank(b.row, phase))
		}
		if result != 0 {
			return result * dir
		}
		return cmp.Compare(a.name, b.name)
	})

	items := make([]any, len(rackRows))
	for i, rack := range rackRows {
		items[i] = rack.row
	}
	paged, total := paginateRows(items, req.Page, req.PageSize)
	return htmlutil.TableData{Rows: paged, TotalItems: total}, nil
}
