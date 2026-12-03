// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package htmlutil

import (
	"fmt"
	"html"
	"html/template"
	"net/url"
	"strings"
)

// WorkflowIDExtractor pulls a workflowID and runID from a table row.
type WorkflowIDExtractor func(row any) (workflowID, runID string)

// ExtractWorkflowIDs extracts workflow_id and run_id from a top-level map row.
func ExtractWorkflowIDs(row any) (string, string) {
	m, ok := row.(map[string]any)
	if !ok {
		return "", ""
	}
	wfID, _ := m["workflow_id"].(string)
	runID, _ := m["run_id"].(string)
	return wfID, runID
}

// ExtractNestedWorkflowIDs returns an extractor that reads workflow_id and
// run_id from a nested map field (e.g. "workflow_info").
func ExtractNestedWorkflowIDs(field string) WorkflowIDExtractor {
	return func(row any) (string, string) {
		m, ok := row.(map[string]any)
		if !ok {
			return "", ""
		}
		nested, ok := m[field].(map[string]any)
		if !ok {
			return "", ""
		}
		wfID, _ := nested["workflow_id"].(string)
		runID, _ := nested["run_id"].(string)
		return wfID, runID
	}
}

// ActionConfig is a declarative specification for a RowAction.
// Preset builders (Temporal, Timeline, etc.) return an ActionConfig
// that NewRowAction wires into a fully functional RowAction.
type ActionConfig struct {
	IconName        string
	Label           string
	Status          RowActionStatus
	Extract         WorkflowIDExtractor
	HrefFn          func(wfID, runID string) string
	OnClickFn       func(wfID, runID string) template.JS
	AttrsFn         func(wfID, runID string) map[string]string
	DisableFn       func(wfID, runID string) string
	HiddenFn        func(row any) bool
	HiddenFromTable bool
}

// NewRowAction converts an ActionConfig into a RowAction by wiring the
// extractor into the Href/OnClick/attrs callbacks.
func NewRowAction(cfg ActionConfig) RowAction {
	ra := RowAction{
		IconName:        cfg.IconName,
		Label:           cfg.Label,
		Status:          cfg.Status,
		HiddenFromTable: cfg.HiddenFromTable,
	}

	if cfg.Extract != nil && cfg.HrefFn != nil {
		ra.Href = func(row any) string {
			wfID, runID := cfg.Extract(row)
			if wfID == "" {
				return ""
			}
			return cfg.HrefFn(wfID, runID)
		}
	}

	if cfg.Extract != nil && cfg.OnClickFn != nil {
		ra.OnClick = func(row any) template.JS {
			wfID, runID := cfg.Extract(row)
			if wfID == "" {
				return ""
			}
			return cfg.OnClickFn(wfID, runID)
		}
	}

	if cfg.Extract != nil && cfg.AttrsFn != nil {
		ra.HtmlAttrs = func(row any) map[string]string {
			wfID, runID := cfg.Extract(row)
			if wfID == "" {
				return nil
			}
			return cfg.AttrsFn(wfID, runID)
		}
	}

	if cfg.Extract != nil {
		if cfg.DisableFn != nil {
			ra.DisableReason = func(row any) string {
				wfID, runID := cfg.Extract(row)
				return cfg.DisableFn(wfID, runID)
			}
		} else if cfg.HrefFn != nil || cfg.OnClickFn != nil {
			ra.DisableReason = func(row any) string {
				wfID, _ := cfg.Extract(row)
				if wfID == "" {
					return "Unavailable: missing workflow metadata."
				}
				return ""
			}
		}
	}

	if cfg.HiddenFn != nil {
		ra.Hidden = cfg.HiddenFn
	}

	return ra
}

func escapeTemporalPathSegment(segment string) string {
	escaped := url.PathEscape(segment)
	return strings.ReplaceAll(escaped, ":", "%3A") // scheduled workflow IDs contain timestamps like 2026-05-20T09:30:00Z which need to be escaped
}

// Temporal returns an ActionConfig that links to the Temporal UI for a workflow.
func TemporalWorkflow(baseURL string, extract WorkflowIDExtractor) ActionConfig {
	return ActionConfig{
		IconName: "maestro-temporal",
		Label:    "Open in Temporal",
		Extract:  extract,
		HrefFn: func(wfID, runID string) string {
			if wfID == "" || runID == "" {
				return ""
			}
			return fmt.Sprintf(
				"%sworkflows/%s/%s/history",
				baseURL,
				escapeTemporalPathSegment(wfID),
				escapeTemporalPathSegment(runID),
			)
		},
		AttrsFn: openInNewWindowAttrs,
		DisableFn: func(wfID, runID string) string {
			if wfID == "" || runID == "" {
				return "Unavailable: missing workflow or run ID."
			}
			return ""
		},
		HiddenFromTable: baseURL == "",
	}
}

// openInNewWindowAttrs returns attributes so the link opens in a new tab.
func openInNewWindowAttrs(_, _ string) map[string]string {
	return map[string]string{
		"target": "_blank",
		"rel":    "noopener noreferrer",
	}
}

// Timeline returns an ActionConfig that links to the Remediation Orchestrator timeline view.
func Timeline(extract WorkflowIDExtractor) ActionConfig {
	return ActionConfig{
		IconName: "maestro-timeline",
		Label:    "Timeline",
		Extract:  extract,
		HrefFn: func(wfID, runID string) string {
			if runID != "" {
				return fmt.Sprintf("/script/timeline?workflow_id=%s&run_id=%s", wfID, runID)
			}
			return fmt.Sprintf("/script/timeline?workflow_id=%s", wfID)
		},
		AttrsFn: openInNewWindowAttrs,
	}
}

// Analysis keeps the synchronized timeline and source view available from workflow tables while it remains a preview.
func Analysis(extract WorkflowIDExtractor) ActionConfig {
	return ActionConfig{
		IconName: "maestro-timeline",
		Label:    "Analysis (Preview)",
		Extract:  extract,
		HrefFn: func(wfID, runID string) string {
			values := url.Values{"workflow_id": {wfID}}
			if runID != "" {
				values.Set("run_id", runID)
			}
			return "/script/analysis?" + values.Encode()
		},
	}
}

// DownloadWorkflowAnalysis makes the full export available without opening a
// viewer that may exceed browser memory limits.
func DownloadWorkflowAnalysis(extract WorkflowIDExtractor) ActionConfig {
	return ActionConfig{
		IconName: "download",
		Label:    "Download JSON",
		Extract:  extract,
		HrefFn: func(wfID, runID string) string {
			values := url.Values{"workflow_id": {wfID}}
			if runID != "" {
				values.Set("run_id", runID)
			}
			return "/api/v1/script/debug/download?" + values.Encode()
		},
		AttrsFn: func(_, _ string) map[string]string {
			return map[string]string{"download": ""}
		},
	}
}

// Debug returns an ActionConfig that links to the Remediation Orchestrator debug view.
func Debug(extract WorkflowIDExtractor) ActionConfig {
	return ActionConfig{
		IconName: "maestro-debug",
		Label:    "Debug",
		Extract:  extract,
		HrefFn: func(wfID, runID string) string {
			if runID != "" {
				return fmt.Sprintf("/script/debug?workflow_id=%s&run_id=%s", wfID, runID)
			}
			return fmt.Sprintf("/script/debug?workflow_id=%s", wfID)
		},
		AttrsFn: openInNewWindowAttrs,
	}
}

// Grafana returns an ActionConfig that links to Grafana logs for a workflow.
func Grafana(baseURL string, extract WorkflowIDExtractor) ActionConfig {
	return ActionConfig{
		IconName: "maestro-grafana",
		Label:    "Grafana Logs",
		Extract:  extract,
		HrefFn: func(wfID, runID string) string {
			return fmt.Sprintf("%s&var-WorkflowID=%s&var-RunID=%s&from=now-7d&to=now", baseURL, url.QueryEscape(wfID), url.QueryEscape(runID))
		},
		AttrsFn: openInNewWindowAttrs,
	}
}

// Cancel returns an ActionConfig that triggers a cancel-workflow confirmation
// dialog. The action is only visible when the row's "status" field matches
// runningStatus.
func Cancel(cancelBasePath string, runningStatus string, extract WorkflowIDExtractor) ActionConfig {
	return ActionConfig{
		IconName: "cancel",
		Label:    "Cancel Workflow",
		Status:   RowActionStatusDanger,
		Extract:  extract,
		OnClickFn: func(wfID, runID string) template.JS {
			return template.JS(fmt.Sprintf(
				`if(confirm('Cancel workflow %s?')){window.maestro.fetch('%s',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({workflow_id:'%s',run_id:'%s'})}).then(r=>{if(r.ok)location.reload();else r.text().then(t=>alert('Cancel failed: '+t))})}`,
				html.EscapeString(wfID),
				html.EscapeString(cancelBasePath),
				html.EscapeString(wfID),
				html.EscapeString(runID),
			))
		},
		HiddenFn: func(row any) bool {
			m, ok := row.(map[string]any)
			if !ok {
				return true
			}
			status, _ := m["status"].(string)
			return status != runningStatus
		},
	}
}
