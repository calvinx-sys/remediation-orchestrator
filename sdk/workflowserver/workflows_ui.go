// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflowserver

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
)

type workflowsPageData struct {
	Title string
	Table template.HTML
}

func (d workflowsPageData) PageTitle() string { return d.Title }

// workflowCaps holds the current user's workflow capabilities, resolved once
// per render so the action formatters can hide buttons the user cannot use.
type workflowCaps struct {
	canOperate bool // run a workflow (workflow:operate)
	canAdmin   bool // enable/disable and circuit breaker actions (workflow:admin)
}

// createWorkflowsTable creates the htmlutil.Table for displaying workflows
func (s *Server) createWorkflowsTable(ctx context.Context) (*htmlutil.Table, error) {
	caps := workflowCaps{
		canOperate: rbac.Allowed(ctx, rbac.ScopeWorkflowOperate),
		canAdmin:   rbac.Allowed(ctx, rbac.ScopeWorkflowAdmin),
	}

	pauseWorkflows, err := s.store.GetPauseOnMaintenanceWorkflows(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to check maintenance pause state: %w", err)
	}
	maintenancePaused := false
	for _, wf := range pauseWorkflows {
		if wf.MaintenanceDisabledAt != nil {
			maintenancePaused = true
			break
		}
	}

	fieldFormatters := map[string]htmlutil.FieldFormatter{
		"status":                  formatStatusWithActions(caps),
		"triggers":                formatTriggers,
		"circuit_breaker_actions": formatCircuitBreakerActions(caps),
		"circuit_breaker":         formatCircuitBreakerInfo,
		"breaker_status":          formatBreakerStatus,
		"pause_on_maintenance":    formatPauseOnMaintenance(caps, maintenancePaused),
		"run":                     formatRunAction(caps),
	}

	dataProvider := htmlutil.FuncDataProvider(func(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
		return s.getWorkflowsTableData(ctx, req)
	})

	columns := []htmlutil.Column{
		{
			ID: "script", Header: "Script", Field: "script", Sortable: true, Filterable: true,
			Width: "300px",
		},
		{
			ID: "workflow", Header: "Workflow", Field: "workflow", Sortable: true, Filterable: true,
		},
		{
			ID:          "triggers",
			Header:      "Triggers",
			Field:       "triggers",
			WrapContent: true,
		},
	}
	if caps.canAdmin {
		columns = append(columns, htmlutil.Column{
			ID: "circuit_breaker_actions", Header: "Circuit Breaker", Field: "circuit_breaker_actions", Width: "140px",
		})
	}
	columns = append(columns,
		htmlutil.Column{
			ID: "circuit_breaker", Header: "Breaker Threshold", Field: "circuit_breaker", Width: "140px",
		},
		htmlutil.Column{
			ID: "breaker_status", Header: "Breaker Status", Field: "breaker_status", Width: "180px", EnumOptions: map[string]string{"closed": "Closed", "tripped": "Tripped", "none": "No Breaker"},
		},
		htmlutil.Column{
			ID: "status", Header: "Status", Field: "status", Sortable: true, Width: "160px", EnumOptions: map[string]string{"enabled": "Enabled", "disabled": "Disabled"},
		},
		htmlutil.Column{
			ID:         "pause_on_maintenance",
			HeaderHTML: `<span nve-layout="row gap:xs align:center">Pause on Maintenance<nve-icon-button icon-name="information-circle-stroke" container="inline" interestfor="pause-on-maintenance-tooltip" data-tooltip-content="When enabled, this workflow will be automatically paused when maintenance mode is active."></nve-icon-button></span>`,
			Field:      "pause_on_maintenance",
			Width:      "210px",
		},
	)
	if caps.canOperate {
		columns = append(columns, htmlutil.Column{
			ID: "run", Header: "Run", Field: "run", Width: "80px",
		})
	}

	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:             "workflows-table",
		BasePath:       "/workflows",
		Columns:        columns,
		HidePagination: true,
		DefaultSort: &htmlutil.SortOption{
			Column:    "script",
			Direction: htmlutil.SortAsc,
		},
		FieldFormatters: fieldFormatters,
	}, dataProvider)
}

func (s *Server) getWorkflowsTableData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	workflows, err := s.loadWorkflowsWithStatus(ctx)
	if err != nil {
		return htmlutil.TableData{}, err
	}

	// Apply filters
	var filtered []workflowWithStatus
	for _, w := range workflows {
		match := true
		for key, val := range req.Filters {
			if val == "" {
				continue
			}
			switch key {
			case "script":
				if !strings.Contains(strings.ToLower(w.Workflow.ScriptName), strings.ToLower(val)) {
					match = false
				}
			case "workflow":
				if !strings.Contains(strings.ToLower(w.Workflow.WorkflowName), strings.ToLower(val)) {
					match = false
				}
			case "status":
				if val == "enabled" && !w.IsEnabled {
					match = false
				} else if val == "disabled" && w.IsEnabled {
					match = false
				}
			case "breaker_state":
				if val == "closed" && (!w.HasBreaker || w.CircuitBreaker.State != store.CircuitBreakerStateClosed) {
					match = false
				} else if val == "tripped" && (!w.HasBreaker || w.CircuitBreaker.State != store.CircuitBreakerStateTripped) {
					match = false
				} else if val == "none" && w.HasBreaker {
					match = false
				}
			}
		}
		if match {
			filtered = append(filtered, w)
		}
	}

	// Apply sorting
	if req.SortColumn != "" {
		sort.Slice(filtered, func(i, j int) bool {
			var less bool
			switch req.SortColumn {
			case "script":
				less = filtered[i].Workflow.ScriptName < filtered[j].Workflow.ScriptName
			case "workflow":
				less = filtered[i].Workflow.WorkflowName < filtered[j].Workflow.WorkflowName
			case "status":
				less = filtered[i].IsEnabled && !filtered[j].IsEnabled
			default:
				less = filtered[i].Workflow.ScriptName < filtered[j].Workflow.ScriptName
			}
			if req.SortDir == htmlutil.SortDesc {
				return !less
			}
			return less
		})
	}

	// Convert to row data (no pagination - show all rows)
	total := len(filtered)
	var rows []any
	for _, w := range filtered {
		rows = append(rows, map[string]any{
			"script":                  w.Workflow.ScriptName,
			"workflow":                w.Workflow.WorkflowName,
			"status":                  w,
			"triggers":                w.EntrypointTypes,
			"circuit_breaker_actions": w,
			"circuit_breaker":         w,
			"breaker_status":          w,
			"pause_on_maintenance":    w,
			"run":                     w,
		})
	}

	return htmlutil.TableData{
		Rows:       rows,
		TotalItems: total,
	}, nil
}

func (s *Server) getWorkflows(w http.ResponseWriter, r *http.Request) {
	user := router.UserFromRequest(r)

	table, err := s.createWorkflowsTable(r.Context())
	if err != nil {
		s.logger.ErrorContext(r.Context(), "failed to create workflows table", "error", err, "user", user)
		htmlutil.WriteInternalServerError(w, r, "Failed to create workflows table")
		return
	}

	// Use the table's handler with a page renderer
	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/workflows.html", workflowsPageData{
			Title: "Workflow Management",
			Table: tableHTML,
		})
	}

	handler := table.CreateHandler(pageRenderer)
	handler(w, r)
}

func (s *Server) renderTableOnly(w http.ResponseWriter, r *http.Request) {
	table, err := s.createWorkflowsTable(r.Context())
	if err != nil {
		s.logger.ErrorContext(r.Context(), "failed to create workflows table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to create workflows table")
		return
	}

	// Render the table content directly for HTMX requests
	tableHTML, err := table.RenderWithRequest(r)
	if err != nil {
		s.logger.ErrorContext(r.Context(), "failed to render workflows table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to render workflows table")
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(tableHTML))
}

// Field formatters for the workflows table

const noActionPlaceholder = `<span class="text-sm text-gray-500 dark:text-gray-400">—</span>`

func formatStatusWithActions(caps workflowCaps) htmlutil.FieldFormatter {
	return func(value any) template.HTML {
		ws, ok := value.(workflowWithStatus)
		if !ok {
			return ""
		}
		scriptNameAttr := template.HTMLEscapeString(ws.Workflow.ScriptName)
		workflowNameAttr := template.HTMLEscapeString(ws.Workflow.WorkflowName)

		var badge string
		var actionButton string

		if ws.IsEnabled {
			badge = `<nve-badge status="success">Enabled</nve-badge>`
			if caps.canAdmin {
				actionButton = fmt.Sprintf(`
				<nve-icon-button container="flat" icon-name="pause" interestfor="workflow-action-tooltip" data-tooltip-content="Disable Workflow"
					data-action="disable" data-script-name="%s" data-workflow-name="%s"
					aria-label="Disable Workflow"></nve-icon-button>`,
					scriptNameAttr, workflowNameAttr)
			}
		} else {
			badge = disabledBadge(ws.Workflow)
			if caps.canAdmin {
				if ws.Workflow.MaintenanceDisabledAt != nil {
					actionButton = `<nve-icon-button container="flat" icon-name="play" disabled
						interestfor="workflow-action-tooltip" data-tooltip-content="Cannot enable while paused for maintenance"
						aria-label="Enable Workflow (disabled during maintenance)"></nve-icon-button>`
				} else {
					actionButton = fmt.Sprintf(`
					<nve-icon-button container="flat" icon-name="play" interestfor="workflow-action-tooltip" data-tooltip-content="Enable Workflow"
						data-action="enable" data-script-name="%s" data-workflow-name="%s"
						aria-label="Enable Workflow"></nve-icon-button>`,
						scriptNameAttr, workflowNameAttr)
				}
			}
		}

		if actionButton == "" {
			return template.HTML(badge)
		}
		return template.HTML(fmt.Sprintf(`<div class="flex items-center gap-2">%s%s</div>`, badge, actionButton))
	}
}

func formatTriggers(value any) template.HTML {
	types, ok := value.([]string)
	if !ok || len(types) == 0 {
		return template.HTML("")
	}
	var tags []string
	for _, t := range types {
		tags = append(tags, fmt.Sprintf(`<nve-badge>%s</nve-badge>`, t))
	}
	return template.HTML(strings.Join(tags, ""))
}

func formatCircuitBreakerActions(caps workflowCaps) htmlutil.FieldFormatter {
	return func(value any) template.HTML {
		ws, ok := value.(workflowWithStatus)
		if !ok {
			return ""
		}

		scriptNameAttr := template.HTMLEscapeString(ws.Workflow.ScriptName)
		workflowNameAttr := template.HTMLEscapeString(ws.Workflow.WorkflowName)

		if !caps.canAdmin {
			return template.HTML(noActionPlaceholder)
		}

		var buttons []string

		if ws.HasBreaker {
			buttons = append(buttons, fmt.Sprintf(`
				<nve-icon-button container="flat" icon-name="edit" interestfor="workflow-action-tooltip" data-tooltip-content="Edit Circuit Breaker"
					data-action="breaker-config" data-script-name="%s" data-workflow-name="%s"
					data-is-edit="true" data-threshold="%d" data-interval="%s" data-auto-reset="%t"
					aria-label="Edit Circuit Breaker"></nve-icon-button>`,
				scriptNameAttr, workflowNameAttr,
				ws.CircuitBreaker.Threshold, ws.CircuitBreaker.Interval, ws.CircuitBreaker.AutoReset))

			if ws.CircuitBreaker.State == store.CircuitBreakerStateTripped {
				buttons = append(buttons, fmt.Sprintf(`
					<nve-icon-button container="flat" interaction="destructive" icon-name="refresh" interestfor="workflow-action-tooltip" data-tooltip-content="Reset Circuit Breaker"
						data-action="breaker-reset" data-script-name="%s" data-workflow-name="%s"
						aria-label="Reset Circuit Breaker"></nve-icon-button>`,
					scriptNameAttr, workflowNameAttr))
			}

			buttons = append(buttons, fmt.Sprintf(`
				<nve-icon-button container="flat" interaction="destructive" icon-name="delete" interestfor="workflow-action-tooltip" data-tooltip-content="Remove Circuit Breaker"
					data-action="breaker-remove" data-script-name="%s" data-workflow-name="%s"
					aria-label="Remove Circuit Breaker"></nve-icon-button>`,
				scriptNameAttr, workflowNameAttr))
		} else {
			buttons = append(buttons, fmt.Sprintf(`
				<nve-icon-button container="flat" icon-name="add" interestfor="workflow-action-tooltip" data-tooltip-content="Add Circuit Breaker"
					data-action="breaker-config" data-script-name="%s" data-workflow-name="%s"
					aria-label="Add Circuit Breaker"></nve-icon-button>`,
				scriptNameAttr, workflowNameAttr))
		}

		return template.HTML(strings.Join(buttons, ""))
	}
}

func formatCircuitBreakerInfo(value any) template.HTML {
	ws, ok := value.(workflowWithStatus)
	if !ok {
		return ""
	}

	if !ws.HasBreaker {
		return template.HTML(noActionPlaceholder)
	}

	cb := ws.CircuitBreaker
	autoResetClass := "text-orange-600 dark:text-orange-400"
	autoResetText := "disabled"
	if ws.AutoResetEnabled {
		autoResetClass = "text-green-600 dark:text-green-400"
		autoResetText = "enabled"
	}

	return template.HTML(fmt.Sprintf(`<div class="text-sm text-gray-900 dark:text-gray-100 py-1">
		<div class="font-medium">Threshold: %d</div>
		<div class="text-xs text-gray-500 dark:text-gray-400">Interval: %s</div>
		<div class="text-xs text-gray-500 dark:text-gray-400">Generation: %d</div>
		<div class="text-xs %s">Auto-reset: %s</div>
	</div>`, cb.Threshold, cb.Interval, cb.Generation, autoResetClass, autoResetText))
}

func formatBreakerStatus(value any) template.HTML {
	ws, ok := value.(workflowWithStatus)
	if !ok || !ws.HasBreaker {
		return template.HTML(noActionPlaceholder)
	}
	cb := ws.CircuitBreaker
	if cb.State == store.CircuitBreakerStateClosed {
		return template.HTML(`<nve-badge status="success">Closed</nve-badge>`)
	}
	if cb.State == store.CircuitBreakerStateTripped {
		var timing string
		if !ws.AutoResetEnabled {
			timing = `<div class="text-xs text-orange-600 dark:text-orange-400 mt-1 font-medium">Manual reset required</div>`
		} else if ws.AutoResetOverdue {
			timing = `<div class="text-xs text-yellow-600 dark:text-yellow-400 mt-1 font-medium">Will auto-reset next attempt</div>`
		} else if ws.AutoResetRemainingStr != "" {
			timing = fmt.Sprintf(`<div class="text-xs text-blue-600 dark:text-blue-400 mt-1 font-medium">Will auto-reset in %s</div>`, ws.AutoResetRemainingStr)
		}
		var trippedAt string
		if cb.TrippedAt != nil {
			trippedAt = fmt.Sprintf(`<div class="text-xs text-gray-500 dark:text-gray-400 mt-1">%s</div>`, htmlutil.RenderTime(*cb.TrippedAt))
		}
		return template.HTML(fmt.Sprintf(`<div class="flex flex-col py-1">
			<nve-badge status="danger">Tripped</nve-badge>
			%s%s
		</div>`, trippedAt, timing))
	}
	return template.HTML(fmt.Sprintf(`<nve-badge status="warning">%s</nve-badge>`, ws.BreakerStatus))
}

func formatPauseOnMaintenance(caps workflowCaps, maintenancePaused bool) htmlutil.FieldFormatter {
	return func(value any) template.HTML {
		ws, ok := value.(workflowWithStatus)
		if !ok {
			return ""
		}
		if !caps.canAdmin {
			return pauseOnMaintenanceReadOnly(ws)
		}
		scriptNameAttr := template.HTMLEscapeString(ws.Workflow.ScriptName)
		workflowNameAttr := template.HTMLEscapeString(ws.Workflow.WorkflowName)
		checked := ""
		if ws.Workflow.PauseOnMaintenance {
			checked = " checked"
		}
		disabled := ""
		tooltipAttr := ""
		if maintenancePaused {
			disabled = " disabled"
			tooltipAttr = ` interestfor="pause-on-maintenance-tooltip" data-tooltip-content="Cannot change while maintenance pause is active."`
		}
		endpoint := template.HTMLEscapeString(fmt.Sprintf("/workflows/%s/%s/pause_on_maintenance",
			url.PathEscape(ws.Workflow.ScriptName),
			url.PathEscape(ws.Workflow.WorkflowName)))
		return template.HTML(fmt.Sprintf(
			`<nve-switch%s%s data-pause-on-maintenance data-script-name="%s" data-workflow-name="%s" data-endpoint="%s"><input type="checkbox"%s%s /></nve-switch>`,
			disabled, tooltipAttr, scriptNameAttr, workflowNameAttr, endpoint, checked, disabled,
		))
	}
}

func formatRunAction(caps workflowCaps) htmlutil.FieldFormatter {
	return func(value any) template.HTML {
		ws, ok := value.(workflowWithStatus)
		if !ok {
			return ""
		}
		scriptNameAttr := template.HTMLEscapeString(ws.Workflow.ScriptName)
		workflowNameAttr := template.HTMLEscapeString(ws.Workflow.WorkflowName)

		if !caps.canOperate {
			return template.HTML(noActionPlaceholder)
		}

		return template.HTML(fmt.Sprintf(`
			<nve-icon-button container="flat" icon-name="play" interestfor="workflow-action-tooltip" data-tooltip-content="Run Workflow"
				data-action="run" data-script-name="%s" data-workflow-name="%s"
				aria-label="Run Workflow"></nve-icon-button>`,
			scriptNameAttr, workflowNameAttr))
	}
}

func (s *Server) getRunForm(w http.ResponseWriter, r *http.Request) {
	scriptName := r.PathValue("script_name")
	workflowName := r.PathValue("workflow_name")

	argTypes, err := s.getWorkflowSchema(r.Context(), scriptName, workflowName)
	if err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if errors.Is(err, errEntrypointNotFound) {
			w.Write([]byte(`<p nve-text="body" class="text-gray-500">No HTTP entrypoint found for this workflow.</p>`))
		} else {
			s.logger.Error("failed to retrieve entrypoints for run form", "error", err, "script", scriptName, "workflow", workflowName)
			w.Write([]byte(`<p nve-text="body" class="text-gray-500">Failed to retrieve entrypoints.</p>`))
		}
		return
	}

	// Build ordered list of args: positional first (by declared order), then keyword args (by position)
	var args []scriptrt.ArgType
	if argTypes != nil {
		for _, name := range argTypes.PositionalArgsOrder {
			if arg, ok := argTypes.Args[name]; ok {
				args = append(args, arg)
			}
		}
		var kwargs []scriptrt.ArgType
		for _, arg := range argTypes.Args {
			if !arg.Positional {
				kwargs = append(kwargs, arg)
			}
		}
		sort.Slice(kwargs, func(i, j int) bool {
			return kwargs[i].Position < kwargs[j].Position
		})
		args = append(args, kwargs...)
	}

	var buf strings.Builder
	escapedScriptName := template.HTMLEscapeString(scriptName)
	escapedWorkflowName := template.HTMLEscapeString(workflowName)
	fmt.Fprintf(&buf, `<form id="run-form" data-script-name="%s" data-workflow-name="%s">`,
		escapedScriptName, escapedWorkflowName)
	buf.WriteString(`<div nve-layout="column gap:md">`)
	fmt.Fprintf(&buf, `
		<div nve-layout="column gap:xxs">
			<span nve-text="label">%s/%s</span>
		</div>`,
		escapedScriptName, escapedWorkflowName)

	if len(args) == 0 {
		buf.WriteString(`<p nve-text="body" class="text-gray-500">No parameters required.</p>`)
	}

	for _, arg := range args {
		argName := template.HTMLEscapeString(arg.Name)
		argType := template.HTMLEscapeString(arg.Type)
		required := ""
		if !arg.Optional {
			required = "required"
		}
		helpText := arg.Doc
		if helpText == "" {
			helpText = arg.Type
		}
		optionalLabel := ""
		if arg.Optional {
			optionalLabel = ` <span class="italic text-gray-400">optional</span>`
		}
		fmt.Fprintf(&buf, `
			<div nve-layout="column gap:xxs">
				<div nve-layout="row gap:xs align:vertical-center">
					<span nve-text="label">%s <span class="text-gray-400">(%s)</span>%s</span>
					<nve-icon name="information-circle-stroke" size="xs" interestfor="run-param-tooltip" data-tooltip-content="%s" style="cursor:help"></nve-icon>
				</div>
				<nve-input>
					<input type="text" name="%s" data-arg-type="%s" placeholder="%s" %s />
				</nve-input>
			</div>`,
			argName, argType, optionalLabel,
			template.HTMLEscapeString(helpText),
			argName, argType, argType, required)
	}

	// Optional execution context fields sent as headers on the API call
	buf.WriteString(`
		<nve-input>
			<label slot="label">Cluster ID <span class="italic text-gray-400">optional</span></label>
			<input type="text" name="cluster_id" data-header="X-Maestro-Cluster-ID" placeholder="cluster ID" />
			<nve-control-message nve-text="body sm">Scopes the workflow execution to a specific cluster</nve-control-message>
		</nve-input>
		<nve-input>
			<label slot="label">Datacenter ID <span class="italic text-gray-400">optional</span></label>
			<input type="text" name="datacenter_id" data-header="X-Maestro-Datacenter-ID" placeholder="datacenter ID" />
			<nve-control-message nve-text="body sm">Scopes the workflow execution to a specific datacenter</nve-control-message>
		</nve-input>`)

	buf.WriteString(`</div>`)
	buf.WriteString(`</form>`)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(buf.String()))
}
