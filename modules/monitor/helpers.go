// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package monitor

import (
	"fmt"
	"html"
	"html/template"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

/*
Config Helpers
*/

func getTicketPrefixURLMap(mc *ModuleConfig) map[string]ticketSettings {
	ticketMap := make(map[string]ticketSettings)
	for _, project := range mc.JiraIssueProjects {
		ticketMap[project] = history.TicketSettings{
			Prefix:     project,
			BaseURL:    mc.JiraIssueBaseURL,
			IsProvider: false,
		}
	}
	if mc.ProviderIssuePrefix != "" || mc.ProviderIssueBaseURL != "" {
		ticketMap[mc.ProviderIssuePrefix] = history.TicketSettings{
			Prefix:     mc.ProviderIssuePrefix,
			BaseURL:    mc.ProviderIssueBaseURL,
			IsProvider: true,
		}
	}
	return ticketMap
}

/*
Table Helpers
*/

// generateTimelineHTML creates a tiny-timeline component from a list of events (for overview pages)
func generateTimelineHTML(events []*history.NodeHistory) template.HTML {
	if len(events) == 0 {
		return template.HTML(`<span class="text-xs text-gray-400">No timeline</span>`)
	}

	// Build the timeline HTML
	var timelineHTML strings.Builder
	timelineHTML.WriteString(`<tiny-timeline>`)

	for _, event := range events {
		fmt.Fprintf(&timelineHTML,
			`<timeline-event timestamp="%s" event-type="%s" event-id="%d">`,
			event.OccurredAt.Format(time.RFC3339Nano),
			html.EscapeString(event.EventType),
			event.ID)

		// Render tags as HTML content inside the timeline-event
		if len(event.Tags) > 0 {
			// Sort keys for consistent ordering
			var keys []string
			for key := range event.Tags {
				keys = append(keys, key)
			}
			sort.Strings(keys)

			for _, key := range keys {
				value := event.Tags[key]
				if value != "" {
					fmt.Fprintf(&timelineHTML,
						`<div class="mb-density-sm"><span class="font-medium capitalize">%s:</span> <span style="color: var(--nve-sys-text-muted-color)">%s</span></div>`,
						html.EscapeString(strings.Title(key)),
						html.EscapeString(value),
					)
				}
			}
		} else {
			timelineHTML.WriteString(`<span style="color: var(--nve-sys-text-muted-color)">No additional details</span>`)
		}

		timelineHTML.WriteString(`</timeline-event>`)
	}

	timelineHTML.WriteString(`</tiny-timeline>`)
	return template.HTML(timelineHTML.String())
}

// generateExpandedTimelineHTML creates an expanded-timeline component from a list of events (for node pages)
func generateExpandedTimelineHTML(events []*history.NodeHistory) template.HTML {
	if len(events) == 0 {
		return template.HTML(`<span class="text-xs text-gray-400">No timeline</span>`)
	}

	// Build the timeline HTML
	var timelineHTML strings.Builder
	timelineHTML.WriteString(`<expanded-timeline>`)

	for _, event := range events {
		fmt.Fprintf(&timelineHTML,
			`<timeline-event timestamp="%s" event-type="%s" event-id="%d" owner="%s">`,
			html.EscapeString(event.OccurredAt.Format(time.RFC3339Nano)),
			html.EscapeString(event.EventType),
			event.ID,
			html.EscapeString(determineOwnerFromEventType(event.EventType)),
		)

		// Render tags as HTML content inside the timeline-event
		if len(event.Tags) > 0 {
			// Sort keys for consistent ordering
			var keys []string
			for key := range event.Tags {
				keys = append(keys, key)
			}
			sort.Strings(keys)

			for _, key := range keys {
				value := event.Tags[key]
				if value != "" {
					fmt.Fprintf(&timelineHTML,
						`<div class="mb-density-sm"><span class="font-medium capitalize">%s:</span> <span style="color: var(--nve-sys-text-muted-color)">%s</span></div>`,
						html.EscapeString(strings.Title(key)),
						html.EscapeString(value),
					)
				}
			}
		} else {
			timelineHTML.WriteString(`<span style="color: var(--nve-sys-text-muted-color)">No additional details</span>`)
		}

		timelineHTML.WriteString(`</timeline-event>`)
	}

	timelineHTML.WriteString(`</expanded-timeline>`)
	return template.HTML(timelineHTML.String())
}

// determineOwnerFromEventType maps event types to their appropriate owners
func determineOwnerFromEventType(eventType string) string {
	switch eventType {
	case "ENTERED_BREAKFIX", "DIAGNOSED", "AUTOMATED_REMEDIATION", "VALIDATION", "REPAIR":
		return "automation"
	case "ASSIGNED_TO_ENGINEER", "QUARANTINE":
		return "engineer"
	case "ASSIGNED_TO_OPERATOR":
		return "operator"
	case "ASSIGNED_TO_PROVIDER":
		return "provider"
	case "EXITED_BREAKFIX":
		return "automation"
	default:
		return "automation"
	}
}

func filterTableRows(events []*history.NodeHistory, filters map[string]string) ([]*history.NodeHistory, error) {
	hostnameFilter, err := slurmutil.NewNodeListFilter(filters["hostname"])
	if err != nil {
		return nil, err
	}

	var filteredEvents []*history.NodeHistory

	// Build tag filters
	tagFilters := make(map[string]string)
	for key, value := range filters {
		if strings.HasPrefix(key, "tag_") {
			tagKey := strings.TrimPrefix(key, "tag_")
			tagFilters[tagKey] = value
		}
	}

	for _, event := range events {
		if !hostnameFilter.Matches(event.Hostname) {
			continue
		}
		if filters["event_type"] != "" && event.EventType != filters["event_type"] {
			continue
		}
		if filters["ticket_key"] != "" && !strings.Contains(strings.ToLower(event.Tags["ticket"]), strings.ToLower(strings.TrimSpace(filters["ticket_key"]))) {
			continue
		}
		if filters["ticket_status"] != "" && event.Tags["status"] != filters["ticket_status"] {
			continue
		}
		tagMatchPartial := true
		for tagKey, tagValue := range tagFilters {
			if !strings.Contains(strings.ToLower(event.Tags[tagKey]), strings.ToLower(tagValue)) {
				tagMatchPartial = false
				break
			}
		}
		if !tagMatchPartial {
			continue
		}
		filteredEvents = append(filteredEvents, event)
	}
	return filteredEvents, nil
}

func sortTableRows(events []*history.NodeHistory, sortBy string, sortOrder htmlutil.SortDirection) []*history.NodeHistory {
	sort.Slice(events, func(i, j int) bool {
		var less bool
		switch sortBy {
		case "hostname":
			less = events[i].Hostname < events[j].Hostname
		case "event_type":
			less = events[i].EventType < events[j].EventType
		case "occurred_at", "timestamp":
			less = events[i].OccurredAt.Before(events[j].OccurredAt)
		default:
			// default to sort by occurred_at descending
			less = events[i].OccurredAt.After(events[j].OccurredAt)
		}
		if sortOrder == htmlutil.SortDesc {
			return !less
		}
		return less
	})
	return events
}

func paginateTableRows(events []*history.NodeHistory, page, pageSize int) []*history.NodeHistory {
	totalCount := len(events)
	if page < 1 {
		page = 1
	}
	start := (page - 1) * pageSize // page starts at 1
	end := start + pageSize
	if start >= totalCount {
		start = totalCount
	}
	if end > totalCount {
		end = totalCount
	}
	return events[start:end]
}

func reverseTableRows(events []*history.NodeHistory) []*history.NodeHistory {
	for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
		events[i], events[j] = events[j], events[i]
	}
	return events
}

func toEnumOptions(options []string) map[string]string {
	m := make(map[string]string, len(options))
	for _, v := range options {
		m[v] = v
	}
	return m
}

// Table Formatters

// MonitorFieldFormattersConfig configures the field formatters for monitor tables.
type MonitorFieldFormattersConfig struct {
	TemporalBase        string
	WorkflowLogsBaseURL string
	TicketMap           map[string]ticketSettings
	CurrentSessionID    int // The current (most recent) session ID, used for tooltip context
}

func MonitorFieldFormatters(temporalBase, workflowLogsBaseURL string, ticketMap map[string]ticketSettings) map[string]htmlutil.FieldFormatter {
	return MonitorFieldFormattersWithConfig(MonitorFieldFormattersConfig{
		TemporalBase:        temporalBase,
		WorkflowLogsBaseURL: workflowLogsBaseURL,
		TicketMap:           ticketMap,
		CurrentSessionID:    0, // Unknown, tooltip will be generic
	})
}

func MonitorFieldFormattersWithConfig(cfg MonitorFieldFormattersConfig) map[string]htmlutil.FieldFormatter {
	return map[string]htmlutil.FieldFormatter{
		"timestamp":     timestampFormatter,
		"occurred_at":   timestampFormatter,
		"event_type":    eventTypeFormatter,
		"workflow_info": workflowInfoFormatter(cfg.TemporalBase, cfg.WorkflowLogsBaseURL),
		"ticket_key":    makeTicketKeyFormatter(cfg.TicketMap),
		"ticket_status": ticketStatusFormatter,
		"details":       detailsFormatter,
		"tags":          tagsFormatter,
		"breakfix_id":   makeSessionIDFormatter(cfg.CurrentSessionID),
	}
}

func detailsFormatter(value any) template.HTML {
	val, ok := value.(string)
	if !ok || val == "" {
		return ""
	}
	return template.HTML(template.HTMLEscapeString(val))
}

func timestampFormatter(value any) template.HTML {
	val, ok := value.(time.Time)
	if !ok || val.IsZero() {
		return ""
	}
	return template.HTML(fmt.Sprintf(
		`<time-renderer timestamp="%s"></time-renderer>`,
		val.Format(time.RFC3339Nano),
	))
}

func makeSessionIDFormatter(currentSessionID int) htmlutil.FieldFormatter {
	return func(value any) template.HTML {
		var id string
		switch v := value.(type) {
		case int:
			id = fmt.Sprintf("%d", v)
		case int64:
			id = fmt.Sprintf("%d", v)
		case string:
			id = v
		default:
			return ""
		}
		if id == "" || id == "0" {
			return ""
		}

		// Build tooltip content - include current breakfix ID if known
		tooltipContent := "Older breakfix session"
		if currentSessionID > 0 {
			tooltipContent = fmt.Sprintf("Older breakfix session (current: %d)", currentSessionID)
		}

		// Include a clock indicator for old session rows (hidden by default, shown via CSS for .row-muted)
		return template.HTML(fmt.Sprintf(
			`%s<nve-icon class="old-session-icon" name="clock-circle-arrow" size="sm" interestfor="old-session-tooltip" data-tooltip-content="%s"></nve-icon>`,
			template.HTMLEscapeString(id),
			template.HTMLEscapeString(tooltipContent),
		))
	}
}

func eventTypeFormatter(value any) template.HTML {
	val, ok := value.(string)
	if !ok || val == "" {
		return ""
	}
	return history.FormatEventTypeBadge(val)
}

func makeTicketKeyFormatter(ticketMap map[string]ticketSettings) htmlutil.FieldFormatter {
	ticketURLResolver := history.NewTicketURLResolver(ticketMap)
	return func(value any) template.HTML {
		val, ok := value.(string)
		if !ok || val == "" {
			return ""
		}
		if href := ticketURLResolver.URL(val); href != "" {
			return template.HTML(fmt.Sprintf(`<a href="%s" nve-text="link" target="_blank" rel="noopener noreferrer">%s</a>`, html.EscapeString(href), html.EscapeString(val)))
		}
		return template.HTML(fmt.Sprintf(`<span>%s</span>`, html.EscapeString(val)))
	}
}

func tagsFormatter(value any) template.HTML {
	tagsMap, ok := value.(map[string]string)
	if !ok || len(tagsMap) == 0 {
		return ""
	}
	keys := []string{}
	for key := range tagsMap {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var spans []string
	for _, key := range keys {
		val := tagsMap[key]
		key = html.EscapeString(key)
		val = html.EscapeString(val)
		spans = append(spans, fmt.Sprintf(`<span class="inline-flex items-center nv-badge nv-badge--color-purple" title="%s: %s"><u>%s</u>: %s</span> `, key, val, key, val))
	}
	return template.HTML(fmt.Sprintf(`<div class="flex flex-wrap gap-xs">%s</div>`, strings.Join(spans, "")))
}

func ticketStatusFormatter(value any) template.HTML {
	m, ok := value.(map[string]string)
	if !ok {
		return ""
	}
	status := m["status"]
	if status == "" {
		return ""
	}
	key := m["key"]
	return template.HTML(fmt.Sprintf(
		`<maestro-ticket-status-tag status="%s" ticket-id="%s"></maestro-ticket-status-tag>`,
		template.HTMLEscapeString(status),
		template.HTMLEscapeString(key),
	))
}

func workflowInfoFormatter(temporalBase, workflowLogsBaseURL string) htmlutil.FieldFormatter {
	return func(value any) template.HTML {
		workflowInfo, ok := value.(map[string]any)
		if !ok {
			return ""
		}
		workflowID, ok := workflowInfo["workflowID"].(string)
		if !ok {
			return ""
		}
		runID := workflowInfo["runID"].(string)

		// Use the temporal-button web component for unified workflow links
		return htmlutil.CreateTemporalButton(workflowID, runID, temporalBase, workflowLogsBaseURL)
	}
}

// createSessionRowClassFormatter returns a RowClassFormatter that marks rows from older sessions as muted.
// The most recent (highest) session ID is considered the "current" session, all others are grayed out.
// This enables visual focus on the current breakfix session while de-emphasizing historical data.
func createSessionRowClassFormatter() htmlutil.RowClassFormatter {
	// Cache the max breakfix ID to avoid O(n²) computation
	var cachedMaxBreakfixID int
	var cacheInitialized bool

	return func(row any, allRows []any) string {
		// Compute max breakfix ID once per render (when allRows changes)
		if !cacheInitialized || len(allRows) == 0 {
			cachedMaxBreakfixID = 0
			for _, r := range allRows {
				if rMap, ok := r.(map[string]any); ok {
					if id, ok := getBreakfixIDFromRow(rMap); ok && id > cachedMaxBreakfixID {
						cachedMaxBreakfixID = id
					}
				}
			}
			cacheInitialized = true
		}

		rowMap, ok := row.(map[string]any)
		if !ok {
			return ""
		}

		currentBreakfixID, hasBreakfixID := getBreakfixIDFromRow(rowMap)
		if !hasBreakfixID {
			return ""
		}

		// If this row's session is not the most recent, mark it as muted
		if currentBreakfixID < cachedMaxBreakfixID {
			return "row-muted"
		}

		return ""
	}
}

// getBreakfixIDFromRow extracts the breakfix_id from a row map, handling various types.
// Returns the breakfix_id and a boolean indicating if the field was present.
func getBreakfixIDFromRow(row map[string]any) (int, bool) {
	val, ok := row["breakfix_id"]
	if !ok {
		return 0, false
	}

	switch v := val.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	default:
		return 0, false
	}
}
