// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptindexer

import (
	"fmt"
	"html"
	"html/template"
	"maps"
	"net/url"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

// scriptIndexerStatusEnumOptions extends the shared Temporal workflow status options
// with statuses specific to the script indexer.
func scriptIndexerStatusEnumOptions() map[string]string {
	opts := maps.Clone(htmlutil.TemporalWorkflowStatusEnumOptions)
	opts["INDEXING_ERROR"] = "Indexing Error"
	opts["INDEXING_SKIPPED"] = "Indexing Skipped"
	return opts
}

// createWorkflowRunsTableColumns returns column definitions for the workflow runs table
func createWorkflowRunsTableColumns(scriptTags []string) []htmlutil.Column {
	// for EnumOptions to display possible script tags to filter workflow runs by
	scriptTagOptions := make(map[string]string, len(scriptTags))
	for _, tag := range scriptTags {
		scriptTagOptions[tag] = tag
	}

	return []htmlutil.Column{
		{
			ID:                                   "workflow_id",
			Header:                               "Workflow ID",
			Field:                                "workflow_id",
			Sortable:                             true,
			Filterable:                           true,
			FilterType:                           "text",
			ShowCopyButtonWithFullContentTooltip: true,
			MinWidth:                             "150px",
			FilterDescription:                    slurmutil.NodeListFilterDescription,
			Href: func(row any) string {
				if m, ok := row.(map[string]any); ok {
					if id, ok := m["workflow_id"].(string); ok && id != "" {
						href := "/script/debug?workflow_id=" + id
						if runID, ok := m["run_id"].(string); ok && runID != "" {
							href += "&run_id=" + runID
						}
						return href
					}
				}
				return ""
			},
		},
		{
			ID:                                   "script_name",
			Header:                               "Script",
			Field:                                "script_name",
			Sortable:                             true,
			Filterable:                           true,
			FilterType:                           "text",
			FilterDescription:                    htmlutil.RegexFilterDescription,
			ShowCopyButtonWithFullContentTooltip: true,
			MinWidth:                             "130px",
		},
		{
			ID:                "workflow_name",
			Header:            "Workflow",
			Field:             "workflow_name",
			Sortable:          true,
			Filterable:        true,
			FilterType:        "text",
			FilterDescription: htmlutil.RegexFilterDescription,
			MinWidth:          "120px",
		},
		{
			ID:       "started_at",
			Header:   "Started",
			Field:    "started_at",
			Sortable: true,
			Width:    htmlutil.TimestampColumnWidth,
		},
		{
			ID:          "status",
			Header:      "Status",
			Field:       "status",
			Sortable:    true,
			Filterable:  true,
			FilterType:  "select",
			EnumOptions: scriptIndexerStatusEnumOptions(),
			Width:       htmlutil.TemporalStatusColumnWidth,
		},
		{
			ID:         "indexing_error",
			HeaderHTML: `<nve-icon name="exclamation-triangle" appearance="solid" interestfor="indexing-error-tooltip" data-tooltip-content="Indexing Error" style="cursor:help"></nve-icon>`,
			Field:      "indexing_error",
			Filterable: true,
			FilterType: "select",
			EnumOptions: map[string]string{
				"has_error": "Has Indexing Error",
				"no_error":  "No Indexing Error",
			},
		},
		{
			ID:     "runtime",
			Header: "Runtime",
			Field:  "runtime",
			Width:  htmlutil.DurationColumnWidth,
		},
		{
			ID:         "version_status",
			Header:     "Script Version",
			Field:      "version_status",
			Filterable: true,
			FilterType: "select",
			EnumOptions: map[string]string{
				"current": "Current",
				"behind":  "Behind",
				"unknown": "Unknown",
			},
			MinWidth: "120px",
		},
		{
			ID:                "created_by",
			Header:            "Created By",
			Field:             "created_by",
			Sortable:          true,
			Filterable:        true,
			FilterType:        "text",
			FilterDescription: htmlutil.RegexFilterDescription,
			HiddenByDefault:   true,
			MinWidth:          "120px",
		},
		{
			ID:                "script_tags",
			Header:            "Tags",
			Field:             "script_tags",
			Filterable:        len(scriptTagOptions) > 0,
			FilterType:        "select",
			EnumOptions:       scriptTagOptions,
			MultiSelectFilter: true,
			MinWidth:          "160px",
		},
		{
			ID:                                   "latest_function",
			HeaderHTML:                           `<span interestfor="latest-function-tooltip" data-tooltip-content="The waiting function for running workflows or the last-run function for completed workflows" style="cursor:help">Latest Function</span>`,
			Field:                                "latest_function",
			Filterable:                           true,
			FilterType:                           "text",
			ShowCopyButtonWithFullContentTooltip: true,
			FilterDescription:                    htmlutil.RegexFilterDescription + ". Slow on large datasets — filter by status first.",
		},
	}
}

// createWorkflowRunsTableFormatters returns field formatters for the workflow runs table
func createWorkflowRunsTableFormatters(temporalUIBaseURL string) map[string]htmlutil.FieldFormatter {
	return map[string]htmlutil.FieldFormatter{
		"created_by": func(value any) template.HTML {
			if name, ok := value.(*string); ok && name != nil {
				return template.HTML(html.EscapeString(*name))
			}
			return template.HTML("")
		},
		"script_tags": formatScriptTags,
		"workflow_name": func(value any) template.HTML {
			if name, ok := value.(*string); ok && name != nil {
				return template.HTML(html.EscapeString(*name))
			}
			if name, ok := value.(string); ok {
				return template.HTML(html.EscapeString(name))
			}
			return template.HTML("")
		},
		"status": func(value any) template.HTML {
			if status, ok := value.(string); ok {
				return template.HTML(htmlutil.TemporalStatusTagFromString(status))
			}
			return template.HTML(fmt.Sprintf("%v", value))
		},
		"indexing_error": func(value any) template.HTML {
			// Show warning icon if there's an indexing error
			if data, ok := value.(map[string]any); ok {
				errorPtr, _ := data["error"].(*string)
				retries, _ := data["retries"].(int)
				workflowID, _ := data["workflow_id"].(string)

				if errorPtr != nil && *errorPtr != "" {
					tooltipContent := html.EscapeString(*errorPtr)
					if retries > 0 {
						tooltipContent = fmt.Sprintf("Retries: %d<br/><br/>%s", retries, tooltipContent)
					}
					contentID := fmt.Sprintf("error-content-%s", html.EscapeString(workflowID))

					return template.HTML(fmt.Sprintf(
						`<span id="%s" style="display:none">%s</span><nve-icon name="exclamation-triangle" appearance="solid" style="color:var(--nve-ref-color-red-tomato-600);cursor:help" interestfor="workflow-error-tooltip" data-tooltip-content-id="%s"></nve-icon>`,
						contentID, tooltipContent, contentID,
					))
				}
			}
			return template.HTML("")
		},
		"version_status": func(value any) template.HTML {
			if data, ok := value.(map[string]any); ok {
				status, _ := data["status"].(string)
				versionsBehindPtr, _ := data["versions_behind"].(*int)
				workflowID, _ := data["workflow_id"].(string)

				switch status {
				case "current":
					return template.HTML(`<nve-badge status="success" container="flat">Up to date</nve-badge>`)
				case "behind":
					if versionsBehindPtr != nil && *versionsBehindPtr > 0 {
						tooltipContent := fmt.Sprintf("%d version(s) behind the latest script", *versionsBehindPtr)
						contentID := fmt.Sprintf("version-content-%s", html.EscapeString(workflowID))
						return template.HTML(fmt.Sprintf(
							`<span id="%s" style="display:none">%s</span><nve-badge status="warning" container="flat" style="cursor:help" interestfor="workflow-version-tooltip" data-tooltip-content-id="%s">Behind</nve-badge>`,
							contentID, html.EscapeString(tooltipContent), contentID,
						))
					}
					return template.HTML(`<nve-badge status="warning" container="flat">Behind</nve-badge>`)
				default:
					return template.HTML(`<nve-badge status="ignored" container="flat">Unknown</nve-badge>`)
				}
			}
			return template.HTML(`<nve-badge status="ignored" container="flat">Unknown</nve-badge>`)
		},
		"latest_function": func(value any) template.HTML {
			if fn, ok := value.(string); ok && fn != "" && fn != "No functions recorded" {
				return template.HTML(fmt.Sprintf(
					`<code nve-text="code truncate" style="font-size: var(--nve-ref-type-size-075)">%s</code>`,
					html.EscapeString(fn),
				))
			}
			return template.HTML("")
		},
		"started_at": func(value any) template.HTML {
			if t, ok := value.(time.Time); ok {
				return template.HTML(fmt.Sprintf(`<time-renderer timestamp="%s"/>`, t.Format(time.RFC3339Nano)))
			}
			return template.HTML("")
		},
		"runtime": func(value any) template.HTML {
			if runtime, ok := value.(string); ok {
				return template.HTML(html.EscapeString(runtime))
			}
			return template.HTML("")
		},
	}
}

// formatScriptTags builds the html to display the associated script tags to a workflow
func formatScriptTags(value any) template.HTML {
	tags, ok := value.([]string)
	if !ok || len(tags) == 0 {
		return template.HTML("")
	}

	var builder strings.Builder
	builder.WriteString(`<span nve-layout="row gap:xxs" style="display:flex;max-width:100%;min-width:0;overflow:hidden;white-space:nowrap">`)
	for _, tag := range tags {
		escaped := html.EscapeString(tag)
		fmt.Fprintf(&builder, `<nve-tag readonly color="gray-slate" style="--max-width: 150px; flex: 0 1 auto"><span nve-text="truncate" style="min-width:0">%s</span></nve-tag>`, escaped)
	}
	builder.WriteString(`</span>`)
	return template.HTML(builder.String())
}

func createWorkflowRunsInlineActions(temporalUIBaseURL, tenantID string) []htmlutil.RowAction {
	return []htmlutil.RowAction{
		workflowRunActionForTenant(htmlutil.Timeline(htmlutil.ExtractWorkflowIDs), tenantID),
		htmlutil.NewRowAction(htmlutil.TemporalWorkflow(temporalUIBaseURL, htmlutil.ExtractWorkflowIDs)),
	}
}

func createWorkflowRunsContextMenuActions(tenantID string) []htmlutil.RowAction {
	return []htmlutil.RowAction{
		workflowRunActionForTenant(htmlutil.Analysis(htmlutil.ExtractWorkflowIDs), tenantID),
		workflowRunActionForTenant(htmlutil.Debug(htmlutil.ExtractWorkflowIDs), tenantID),
		workflowRunActionForTenant(htmlutil.DownloadWorkflowAnalysis(htmlutil.ExtractWorkflowIDs), tenantID),
	}
}

// Context-menu navigation and copied links bypass the layout's click handler.
// These internal workflow actions already include a query for the workflow ID;
// bind the resolved tenant before the link reaches the browser.
func workflowRunActionForTenant(config htmlutil.ActionConfig, tenantID string) htmlutil.RowAction {
	if tenantID != "" {
		href := config.HrefFn
		config.HrefFn = func(workflowID, runID string) string {
			return href(workflowID, runID) + "&tenant=" + url.QueryEscape(tenantID)
		}
	}
	return htmlutil.NewRowAction(config)
}
