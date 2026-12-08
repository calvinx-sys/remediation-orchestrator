// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package insights

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// registerHostDeterminationRoutes registers host determination specific routes
func (mod *Module) registerHostDeterminationRoutes(mux *authz.AuthorizedMux) {
	mux.HandleFunc("GET /insights/host-determination", rbac.ScopeNodeView, mod.uiHostDetermination)
}

// uiHostDetermination serves the /insights/host-determination endpoint
func (mod *Module) uiHostDetermination(w http.ResponseWriter, r *http.Request) {
	determinationData, err := mod.HostDetermination(r.Context())
	if err != nil {
		mod.logger.Error("failed to get host determination data", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to get host determination data")
		return
	}

	irregularData, err := mod.IrregularHosts(r.Context())
	if err != nil {
		mod.logger.Error("failed to get irregular hosts", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to get irregular hosts")
		return
	}

	recidivismData, err := mod.RecidivousHosts(r.Context())
	if err != nil {
		mod.logger.Error("failed to get recidivism data", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to get recidivism data")
		return
	}

	determinationPage := &hostDeterminationPage{
		determinationData: determinationData,
		irregularData:     irregularData,
		recidivismData:    recidivismData,
	}
	allClusterIDs := determinationPage.getClusterIDs()

	// Get cluster_id from URL parameters
	clusterID := r.URL.Query().Get("cluster_id")

	// Filter data based on cluster_id if specified
	if clusterID != "" {
		filteredDeterminationData := []*HostDetermination{}
		for _, node := range determinationData {
			if node.ClusterID == clusterID {
				filteredDeterminationData = append(filteredDeterminationData, node)
			}
		}
		determinationPage.determinationData = filteredDeterminationData

		filteredIrregularData := []*IrregularHost{}
		for _, node := range irregularData {
			if node.ClusterID == clusterID {
				filteredIrregularData = append(filteredIrregularData, node)
			}
		}
		determinationPage.irregularData = filteredIrregularData
		determinationPage.clusterID = clusterID
	}

	table, err := determinationPage.getHostDeterminationTable(mod.ticketPrefixURLMap)
	if err != nil {
		mod.logger.Error("failed to get host determination table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to get host determination table")
		return
	}

	// Get SLURM sync info for the banner
	var slurmDataAge string
	var slurmSyncInterval string
	if mod.slurmModule != nil {
		// Get the last update time directly from SLURM module
		lastUpdateTime, err := mod.slurmModule.GetLastUpdateTime(r.Context())
		if err == nil && !lastUpdateTime.IsZero() {
			slurmDataAge = htmlutil.FormatDuration(time.Since(lastUpdateTime))
		}
		slurmSyncInterval = mod.slurmModule.GetSyncInterval().String()
	}

	// Get history data freshness for the banner
	var historyDataAge string
	if mod.historyModule != nil {
		// Get the most recent history event to show how fresh the breakfix data is
		_, events, err := mod.historyModule.Query(r.Context(), history.QueryConditions{
			SortBy:    "occurred_at",
			SortOrder: "desc",
			Limit:     1,
		})
		if err == nil && len(events) > 0 {
			historyDataAge = htmlutil.FormatDuration(time.Since(events[0].OccurredAt))
		}
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/determination.html", htmlutil.MapPage{
			"Title":               "Host Determination",
			"ClusterIDs":          allClusterIDs,
			"Badges":              determinationPage.getBadges(),
			"Table":               tableHTML,
			"SlurmDataAge":        slurmDataAge,
			"SlurmSyncInterval":   slurmSyncInterval,
			"HistoryDataAge":      historyDataAge,
			"IrregularityDetails": mod.irregularityDetails(),
		})
	}

	handler := table.CreateHandler(pageRenderer)
	handler(w, r)
}

type hostDeterminationPage struct {
	determinationData []*HostDetermination
	irregularData     []*IrregularHost
	recidivismData    []*RecidivousHost
	clusterID         string
}

// getHostDeterminationTable creates and configures the nodes table
func (hp *hostDeterminationPage) getHostDeterminationTable(ticketPrefixURLMap map[string]history.TicketSettings) (*htmlutil.Table, error) {
	ticketURLResolver := history.NewTicketURLResolver(ticketPrefixURLMap)
	fieldFormatters := map[string]htmlutil.FieldFormatter{
		"determination": func(value any) template.HTML {
			if determinations, ok := value.([]string); ok {
				return formatDetermination(determinations)
			}
			return template.HTML(fmt.Sprintf("%v", value))
		},
		"irregularity": func(value any) template.HTML {
			m, ok := value.(map[string]string)
			if !ok {
				return ""
			}
			irregType := m["type"]
			if irregType == "" {
				return ""
			}
			dialogID := fmt.Sprintf("irregularity-dialog-%s", irregType)
			vars := make(map[string]string)
			for k, v := range m {
				if k != "type" {
					vars[k] = v
				}
			}
			varsJSON, _ := json.Marshal(vars)
			return template.HTML(fmt.Sprintf(
				`<a nve-text="link" href="javascript:void(0)" data-dialog-id="%s" data-template-vars="%s" onclick="openIrregularityDialog(this)">%s</a>`,
				template.HTMLEscapeString(dialogID),
				template.HTMLEscapeString(string(varsJSON)),
				template.HTMLEscapeString(irregType),
			))
		},
		"state": func(value any) template.HTML {
			if states, ok := value.([]string); ok {
				return slurm.FormatSlurmState(states)
			}
			return template.HTML(fmt.Sprintf("%v", value))
		},
		"reservations": func(value any) template.HTML {
			if reservations, ok := value.([]string); ok {
				return htmlutil.FormatSlurmReservations(reservations)
			}
			return template.HTML(fmt.Sprintf("%v", value))
		},
	}

	table, err := htmlutil.NewTable(
		htmlutil.TableOptions{
			ID:               "host-determination",
			BasePath:         "/insights/host-determination",
			ResizableColumns: true,
			FieldFormatters:  fieldFormatters,
			Columns: []htmlutil.Column{
				{
					ID:                "hostname",
					Header:            "Hostname",
					Field:             "hostname",
					Sortable:          true,
					Filterable:        true,
					FilterType:        "text",
					FilterDescription: slurmutil.NodeListFilterDescription,
					Width:             "165px",
					Href: func(row any) string {
						if m, ok := row.(map[string]any); ok {
							if hostname, ok := m["hostname"].(string); ok && hostname != "" {
								return "/monitor/node?nodeId=" + hostname
							}
						}
						return ""
					},
					HrefTarget: "_blank",
				},
				{
					ID:          "determination",
					Header:      "Determination",
					Field:       "determination",
					Sortable:    true,
					Filterable:  true,
					FilterType:  "select",
					WrapContent: true,
					Width:       "165px",
					EnumOptions: func() map[string]string {
						// Use constants from host_determination.go for primary determinations
						options := append([]string{}, AllPrimaryDeterminations...)
						// Add special filter-only options (these are overlays, not primary determinations)
						options = append(options, "IRREGULAR", "RECIDIVIST")
						m := make(map[string]string, len(options))
						for _, v := range options {
							m[v] = v
						}
						return m
					}(),
				},
				{
					ID:          "sub_determination",
					Header:      "Sub Determination",
					Field:       "sub_determination",
					Sortable:    true,
					Filterable:  true,
					FilterType:  "select",
					EnumOptions: hp.getSubDeterminationEnumOptions(),
					Width:       "165px",
				},
				{
					ID:          "irregularity",
					Header:      "Irregularity",
					Field:       "irregularity",
					Sortable:    false,
					Filterable:  true,
					FilterType:  "select",
					EnumOptions: hp.getIrregularityEnumOptions(),
					Width:       "165px",
					CopyValue: func(value any) string {
						if m, ok := value.(map[string]string); ok {
							return m["type"]
						}
						return ""
					},
				},
				{
					ID:          "state",
					Header:      "State",
					Field:       "state",
					Filterable:  true,
					FilterType:  "text",
					WrapContent: true,
					Width:       "165px",
				},
				{
					ID:          "reservations",
					Header:      "Reservations",
					Field:       "reservations",
					Filterable:  true,
					FilterType:  "select",
					QuickFilter: true,
					QuickFilterOptions: []htmlutil.QuickFilterOpt{
						{Label: "Zero", FilterValue: "=0"},
						{Label: "One", FilterValue: "=1"},
						{Label: "Multiple", FilterValue: ">1"},
					},
					WrapContent: true,
					Width:       "165px",
				},
				{
					ID:              "drain_reason",
					Header:          "Drain Reason",
					Field:           "drain_reason",
					Filterable:      true,
					FilterType:      "text",
					WrapContent:     true,
					HiddenByDefault: true,
					Width:           "280px",
				},
				{
					ID:         "ticket",
					Header:     "Ticket",
					Field:      "ticket",
					Filterable: true,
					FilterType: "text",
					Width:      "165px",
					Href: func(row any) string {
						rowMap, ok := row.(map[string]any)
						if !ok {
							return ""
						}
						ticket, ok := rowMap["ticket"].(string)
						if !ok || ticket == "" {
							return ""
						}
						return ticketURLResolver.URL(ticket)
					},
					HrefTarget: "_blank",
				},
			},
			DefaultSort: &htmlutil.SortOption{
				Column:    "hostname",
				Direction: htmlutil.SortAsc,
			},
			PageSizes:        []int{25, 50, 100, 250},
			ExtraQueryParams: []string{tenant.QueryParam},
			ExportFormats: []htmlutil.ExportFormat{
				{
					Format: "CSV",
					Options: []htmlutil.ExportOption{
						{Label: "Filtered", URL: "#"},
						{Label: "Full", URL: "/insights/host-determination?format=csv"},
					},
				},
				{
					Format: "JSON",
					Options: []htmlutil.ExportOption{
						{Label: "Host Determination", URL: "/api/v1/insights/host_determination?download=true"},
						{Label: "Irregular Hosts", URL: "/api/v1/insights/irregular_hosts?download=true"},
						{Label: "Recidivists", URL: "/api/v1/insights/recidivous_hosts?download=true"},
					},
				},
			},
		},
		&hostDeterminationTableProvider{
			determinationData: hp.determinationData,
			irregularData:     hp.irregularData,
			recidivismData:    hp.recidivismData,
		},
	)
	if err != nil {
		return nil, err
	}

	return table, nil
}

func (hp *hostDeterminationPage) getSubDeterminationEnumOptions() map[string]string {
	options := make(map[string]string)
	for _, node := range hp.determinationData {
		if options[node.Subdetermination] == "" {
			options[node.Subdetermination] = node.Subdetermination
		}
	}
	return options
}

func (hp *hostDeterminationPage) getIrregularityEnumOptions() map[string]string {
	options := make(map[string]string)
	for _, node := range hp.irregularData {
		options[node.Irregularity] = node.Irregularity
	}
	return options
}

func (hp *hostDeterminationPage) getClusterIDs() []string {
	clusterIDs := make(map[string]bool)

	// Get cluster IDs from determination data
	for _, node := range hp.determinationData {
		clusterIDs[node.ClusterID] = true
	}

	// Convert map keys to slice
	result := make([]string, 0, len(clusterIDs))
	for clusterID := range clusterIDs {
		result = append(result, clusterID)
	}

	// Sort for consistent ordering
	sort.Strings(result)
	return result
}

func (hp *hostDeterminationPage) getBadges() template.HTML {
	counters := struct {
		broken     int
		healthy    int
		unattended int
		irregular  int
		recidivist int
	}{
		broken:     0,
		healthy:    0,
		unattended: 0,
		irregular:  0,
		recidivist: 0,
	}

	for _, node := range hp.determinationData {
		switch node.Determination {
		case DeterminationBroken:
			counters.broken++
		case DeterminationHealthy:
			counters.healthy++
		case DeterminationUnattended:
			counters.unattended++
		}
	}

	counters.irregular = len(hp.irregularData)
	counters.recidivist = len(hp.recidivismData)

	// Use nve-badge so the filters match Remediation Orchestrator's tag system; the template
	// delegates click and keyboard activation through data-determination-filter. Tooltip
	// delegation is also set up there. nve-badge has no built-in outline variant, so
	// Irregular/Recidivist override --background/--color/--border to mimic the
	// old Tailwind nv-badge--kind-outline styling.
	const tooltipID = "host-det-badge-tooltip"
	const sizeStyle = "--font-size: var(--nve-ref-font-size-200); --padding: 0 var(--nve-ref-size-300); --height: var(--nve-ref-size-800);"
	type badge struct {
		contentID, color, label, tooltip, filter string
		count                                    int
		outline                                  bool
	}
	badges := []badge{
		{"host-det-tip-broken", "purple-plum", "Broken", "", DeterminationBroken, counters.broken, false},
		{"host-det-tip-healthy", "teal-cyan", "Healthy", "", DeterminationHealthy, counters.healthy, false},
		{"host-det-tip-unattended", "gray-slate", "Unattended", "The table only shows unattended nodes with irregularity. Check <code>/api/v1/insights/host_determination</code> for the full list of nodes.", DeterminationUnattended, counters.unattended, false},
		{"host-det-tip-irregular", "red-cardinal", "Irregular", "Check <code>/api/v1/insights/irregular_hosts</code> for the full list of nodes.", "IRREGULAR", counters.irregular, true},
		{"host-det-tip-recidivist", "gray-slate", "Recidivist", "Recidivists may not show in the table if the nodes are excluded from Breakfix. Check <code>/api/v1/insights/recidivous_hosts</code> for the full list of nodes.", "RECIDIVIST", counters.recidivist, true},
	}

	var sb strings.Builder
	for _, b := range badges {
		hasTooltip := b.tooltip != ""
		style := "cursor: pointer; " + sizeStyle
		if b.outline {
			// Match the colored-text-and-border look the old nv-badge--kind-outline gave us.
			style += fmt.Sprintf(
				" --background: transparent; --color: var(--nve-ref-color-%[1]s-1100); --border: var(--nve-ref-border-width-sm) solid var(--nve-ref-color-%[1]s-1100);",
				b.color,
			)
		}
		if hasTooltip {
			fmt.Fprintf(&sb, `
				<div id="%[2]s" style="display: none;">%[7]s</div>
				<nve-badge color="%[3]s" data-shared-tooltip-id="%[1]s" data-tooltip-content-id="%[2]s" style="%[4]s" role="button" tabindex="0" data-determination-filter="%[8]s" aria-label="Filter table by %[6]s determination">
					%[5]d %[6]s
				</nve-badge>
			`,
				tooltipID, b.contentID, b.color, style, b.count, b.label, b.tooltip, b.filter,
			)
		} else {
			fmt.Fprintf(&sb, `
				<nve-badge color="%[1]s" style="%[2]s" role="button" tabindex="0" data-determination-filter="%[5]s" aria-label="Filter table by %[4]s determination">
					%[3]d %[4]s
				</nve-badge>
			`,
				b.color, style, b.count, b.label, b.filter,
			)
		}
	}
	return template.HTML(sb.String())
}

type hostDeterminationTableProvider struct {
	determinationData []*HostDetermination
	irregularData     []*IrregularHost
	recidivismData    []*RecidivousHost
}

// parseFilterValue interprets encoded filter values like "=0", ">1", etc.
func parseFilterValue(filterValue string) (string, int, error) {
	if len(filterValue) < 2 {
		return "", 0, fmt.Errorf("invalid filter value: %s", filterValue)
	}

	operator := ""
	valueStr := ""

	// Check for two-character operators first
	if len(filterValue) >= 3 && (filterValue[:2] == "!=" || filterValue[:2] == "<=" || filterValue[:2] == ">=") {
		operator = filterValue[:2]
		valueStr = filterValue[2:]
	} else {
		// Single-character operators
		operator = string(filterValue[0])
		valueStr = filterValue[1:]
	}

	value, err := strconv.Atoi(valueStr)
	if err != nil {
		return "", 0, fmt.Errorf("invalid filter value: %s", filterValue)
	}

	// Convert to SQL-style operators
	switch operator {
	case "=":
		operator = "eq"
	case "!=":
		operator = "ne"
	case ">":
		operator = "gt"
	case "<":
		operator = "lt"
	case ">=":
		operator = "gte"
	case "<=":
		operator = "lte"
	default:
		return "", 0, fmt.Errorf("unsupported operator: %s", operator)
	}

	return operator, value, nil
}

func (p *hostDeterminationTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	irregularHostsMap := make(map[string]*IrregularHost)
	for _, node := range p.irregularData {
		irregularHostsMap[fmt.Sprintf("%s:%s", node.ClusterID, node.Hostname)] = node
	}

	recidivismHostsMap := make(map[string]*RecidivousHost)
	for _, node := range p.recidivismData {
		recidivismHostsMap[fmt.Sprintf("%s:%s", node.ClusterID, node.Hostname)] = node
	}

	hostnameFilter, err := slurmutil.NewNodeListFilter(req.Filters["hostname"])
	if err != nil {
		return htmlutil.TableData{}, err
	}

	nodes := []*HostDetermination{}
	for _, node := range p.determinationData {
		clusterHostname := fmt.Sprintf("%s:%s", node.ClusterID, node.Hostname)

		// apply filters
		if req.Filters != nil {
			if !hostnameFilter.Matches(node.Hostname) {
				continue
			}
			if req.Filters["determination"] != "" {
				if req.Filters["determination"] == "IRREGULAR" {
					// For IRREGULAR filter, only include nodes that exist in irregularHostsMap
					if irregularHostsMap[clusterHostname] == nil {
						continue
					}
				} else if req.Filters["determination"] == "RECIDIVIST" {
					if recidivismHostsMap[clusterHostname] == nil {
						continue
					}
				} else {
					// For other determinations, use normal comparison
					if node.Determination != req.Filters["determination"] {
						continue
					}
				}
			}
			if req.Filters["sub_determination"] != "" && node.Subdetermination != req.Filters["sub_determination"] {
				continue
			}
			if req.Filters["irregularity"] != "" {
				if irregularHost, ok := irregularHostsMap[clusterHostname]; !ok || irregularHost.Irregularity != req.Filters["irregularity"] {
					continue
				}
			}
			if req.Filters["state"] != "" {
				matched := false
				keyword := strings.ToUpper(req.Filters["state"])
				for _, state := range node.State {
					if strings.Contains(strings.ToUpper(state), keyword) {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
			if req.Filters["reservations"] != "" {
				filterValue := req.Filters["reservations"]
				operator, targetCount, err := parseFilterValue(filterValue)
				if err != nil {
					continue
				}

				resCount := len(node.Reservations)
				matched := false
				switch operator {
				case "eq":
					matched = resCount == targetCount
				case "ne":
					matched = resCount != targetCount
				case "gt":
					matched = resCount > targetCount
				case "lt":
					matched = resCount < targetCount
				case "gte":
					matched = resCount >= targetCount
				case "lte":
					matched = resCount <= targetCount
				}

				if !matched {
					continue
				}
			}
			// Handle text filter for reservations (e.g., searching for specific reservation names)
			if req.Filters["reservations_text"] != "" {
				matched := false
				keyword := strings.ToUpper(req.Filters["reservations_text"])
				for _, res := range node.Reservations {
					if strings.Contains(strings.ToUpper(res), keyword) {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
			if req.Filters["drain_reason"] != "" {
				if !strings.Contains(strings.ToLower(node.Reason), strings.ToLower(req.Filters["drain_reason"])) {
					continue
				}
			}
			if req.Filters["ticket"] != "" {
				if !strings.Contains(node.Ticket, req.Filters["ticket"]) {
					continue
				}
			}
		}
		if node.Determination == "UNATTENDED" && irregularHostsMap[clusterHostname] == nil {
			continue
		}
		nodes = append(nodes, node)
	}

	// apply sorting
	if req.SortColumn != "" {
		sort.Slice(nodes, func(i, j int) bool {
			var less bool
			switch req.SortColumn {
			default:
			case "hostname":
				less = nodes[i].Hostname < nodes[j].Hostname
			case "determination":
				less = nodes[i].Determination < nodes[j].Determination
			case "sub_determination":
				less = nodes[i].Subdetermination < nodes[j].Subdetermination
			}
			if req.SortDir == htmlutil.SortDesc {
				return !less
			}
			return less
		})
	}

	// apply pagination
	totalCount := len(nodes)
	if req.Page != 0 {
		page := req.Page
		if page < 1 {
			page = 1
		}
		pageSize := req.PageSize
		if pageSize == 0 {
			pageSize = 25
		}
		start := (page - 1) * pageSize // page starts at 1
		end := start + pageSize
		if start >= totalCount {
			start = totalCount
		}
		if end > totalCount {
			end = totalCount
		}
		nodes = nodes[start:end]
	}

	// convert nodes to table rows
	rows := []any{}
	for _, node := range nodes {
		clusterHostname := fmt.Sprintf("%s:%s", node.ClusterID, node.Hostname)
		row := map[string]any{
			"cluster_id":        node.ClusterID,
			"hostname":          node.Hostname,
			"sub_determination": node.Subdetermination,
			"ticket":            node.Ticket,
			"reservations":      node.Reservations,
			"state":             node.State,
			"drain_reason":      node.Reason,
		}
		determinations := []string{node.Determination}
		if irregularHost, ok := irregularHostsMap[clusterHostname]; ok {
			row["irregularity"] = map[string]string{
				"type":     irregularHost.Irregularity,
				"Hostname": node.Hostname,
			}
			determinations = append(determinations, "IRREGULAR")
		}
		if recidivistHost, ok := recidivismHostsMap[clusterHostname]; ok {
			row["recidivist"] = recidivistHost.RecidivistID
			determinations = append(determinations, "RECIDIVIST")
		}
		row["determination"] = determinations
		rows = append(rows, row)
	}

	return htmlutil.TableData{
		TotalItems: totalCount,
		Rows:       rows,
	}, nil
}

func formatDetermination(determinations []string) template.HTML {
	var badges []string
	for _, determination := range determinations {
		color := "gray-slate"
		style := "--font-weight: 600;"

		switch strings.ToUpper(determination) {
		case "IRREGULAR":
			color = "red-cardinal"
			style += " --background: transparent; --color: var(--nve-ref-color-red-cardinal-1100); --border: var(--nve-ref-border-width-sm) solid var(--nve-ref-color-red-cardinal-1100);"
		case DeterminationBroken:
			color = "purple-plum"
		case DeterminationHealthy:
			color = "teal-cyan"
		case DeterminationUnattended:
			color = "gray-slate"
		case "RECIDIVIST":
			color = "gray-slate"
			style += " --background: transparent; --color: var(--nve-ref-color-gray-slate-1100); --border: var(--nve-ref-border-width-sm) solid var(--nve-ref-color-gray-slate-1100);"
		}

		badges = append(badges, fmt.Sprintf(
			`<span style="display: inline-flex; vertical-align: middle;"><nve-badge color="%s" style="%s">%s</nve-badge></span>`,
			color,
			style,
			template.HTMLEscapeString(determination),
		))
	}
	return template.HTML(strings.Join(badges, " "))
}
