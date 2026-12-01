// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflowserver

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
)

const maintenancePageDescription = "Temporarily stop configured breakfix workflows from starting new runs during maintenance. Runs already in progress continue."

type siteConfigPageData struct {
	Title                       string
	Description                 string
	WorkflowsTable              template.HTML
	SystemFlagsTable            template.HTML
	IsPaused                    bool
	MaintenanceMode             bool
	PauseOnMaintenanceWorkflows []store.MaintenanceWorkflowRow
}

func (d siteConfigPageData) PageTitle() string { return d.Title }

func (d siteConfigPageData) PageDescription() string { return d.Description }

func (s *Server) getSiteConfiguration(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	workflowsTable, err := s.createSiteConfigWorkflowsTable(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to create workflows table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to create workflows table")
		return
	}
	workflowsHTML, err := workflowsTable.RenderWithRequest(r)
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to render workflows table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to render workflows table")
		return
	}

	systemFlagsTable, err := s.createSiteConfigSystemFlagsTable(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to create system flags table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to create system flags table")
		return
	}
	systemFlagsHTML, err := systemFlagsTable.RenderWithRequest(r)
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to render system flags table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to render system flags table")
		return
	}

	pauseWorkflows, err := s.store.GetPauseOnMaintenanceWorkflows(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to get pause workflows", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to get pause workflows")
		return
	}
	isPaused := false
	for _, wf := range pauseWorkflows {
		if wf.MaintenanceDisabledAt != nil {
			isPaused = true
			break
		}
	}

	maintenanceMode, err := s.store.GetFeatureFlag(ctx, "maintenance_mode")
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to get maintenance_mode", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to get maintenance_mode")
		return
	}

	data := siteConfigPageData{
		Title:                       "Break/Fix Maintenance",
		Description:                 maintenancePageDescription,
		WorkflowsTable:              workflowsHTML,
		SystemFlagsTable:            systemFlagsHTML,
		IsPaused:                    isPaused,
		MaintenanceMode:             maintenanceMode,
		PauseOnMaintenanceWorkflows: pauseWorkflows,
	}

	pageBytes, err := htmlutil.RenderTemplateBytes(ctx, templateFS, "templates/maintenance.html", data)
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to render page", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to render page")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(pageBytes) //nolint:errcheck
}

func (s *Server) createSiteConfigWorkflowsTable(ctx context.Context) (*htmlutil.Table, error) {
	dataProvider := htmlutil.FuncDataProvider(func(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
		data, err := s.getWorkflowsTableData(ctx, req)
		if err != nil {
			return data, err
		}
		filtered := data.Rows[:0]
		for _, row := range data.Rows {
			if m, ok := row.(map[string]any); ok {
				// A workflow opted out during a pause stays until resume releases it.
				if ws, ok2 := m["pause_on_maintenance"].(workflowWithStatus); ok2 && (ws.Workflow.PauseOnMaintenance || ws.Workflow.MaintenanceDisabledAt != nil) {
					filtered = append(filtered, row)
				}
			}
		}
		data.Rows = filtered
		data.TotalItems = len(filtered)
		return data, nil
	})

	columns := []htmlutil.Column{
		{ID: "script", Header: "Script", Field: "script", Width: "300px", Pinned: true},
		{ID: "workflow", Header: "Workflow", Field: "workflow", Pinned: true},
		{ID: "triggers", Header: "Triggers", Field: "triggers", WrapContent: true, Pinned: true},
		{
			ID:         "status",
			Field:      "status",
			HeaderHTML: `<span nve-layout="row gap:xs align:center">Status<nve-icon-button icon-name="information-circle-stroke" container="inline" interestfor="site-config-status-tip" data-tooltip-content='To enable or disable individual workflows, visit the "Workflow Management" page. Use the "Pause" button above to pause workflows.' aria-label="Status info"></nve-icon-button></span>`,
			Width:      "180px",
			Pinned:     true,
		},
		{
			ID:         "pause_on_maintenance",
			HeaderHTML: `<span nve-layout="row gap:xs align:center">Pause on Maintenance<nve-icon-button icon-name="information-circle-stroke" container="inline" interestfor="site-config-status-tip" data-tooltip-content='To change this setting, go to the "Workflow Management" page.' aria-label="Pause on Maintenance info"></nve-icon-button></span>`,
			Field:      "pause_on_maintenance",
			Width:      "210px",
			Pinned:     true,
		},
	}

	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:             "site-config-workflows-table",
		BasePath:       "/workflows/maintenance",
		Columns:        columns,
		HidePagination: true,
		Compact:        true,
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			"status":               formatStatusReadOnly,
			"triggers":             formatTriggers,
			"pause_on_maintenance": pauseOnMaintenanceReadOnly,
		},
	}, dataProvider)
}

func pauseOnMaintenanceReadOnly(value any) template.HTML {
	ws, ok := value.(workflowWithStatus)
	if !ok {
		return ""
	}
	if ws.Workflow.PauseOnMaintenance {
		return template.HTML(`<nve-badge status="success">On</nve-badge>`)
	}
	return template.HTML(`<nve-badge>Off</nve-badge>`)
}

// createSiteConfigSystemFlagsTable builds a read-only table of all system feature flags.
func (s *Server) createSiteConfigSystemFlagsTable(ctx context.Context) (*htmlutil.Table, error) {
	type flagRow struct {
		FlagName  string
		Enabled   bool
		UpdatedBy string
		UpdatedAt time.Time
	}

	// All columns are pinned so the "Hide columns" dropdown is suppressed.
	columns := []htmlutil.Column{
		{ID: "flag_name", Header: "Flag Name", Field: "flag_name", Pinned: true},
		{
			ID:         "flag_value",
			HeaderHTML: `<span nve-layout="row gap:xs align:center">Enabled<nve-icon-button icon-name="information-circle-stroke" container="inline" interestfor="site-config-flag-value-tip" data-tooltip-content="Use the Pause button above to toggle maintenance_mode."></nve-icon-button></span>`,
			Field:      "flag_value",
			Pinned:     true,
		},
		{ID: "updated_by", Header: "Last Updated By", Field: "updated_by", Pinned: true},
		{ID: "updated_at", Header: "Last Updated At", Field: "updated_at", Width: htmlutil.TimestampColumnWidth, Pinned: true},
	}

	flagValueFormatter := func(value any) template.HTML {
		row, ok := value.(flagRow)
		if !ok {
			return ""
		}
		if row.Enabled {
			return template.HTML(`<nve-badge status="success">On</nve-badge>`)
		}
		return template.HTML(`<nve-badge>Off</nve-badge>`)
	}

	updatedAtFormatter := func(value any) template.HTML {
		t, ok := value.(time.Time)
		if !ok || t.IsZero() {
			return ""
		}
		return template.HTML(fmt.Sprintf(`<time-renderer timestamp="%s" data-field="updated_at"/>`, t.Format(time.RFC3339Nano)))
	}

	storeRef := s.store
	provider := htmlutil.FuncDataProvider(func(ctx context.Context, _ htmlutil.TableRequest) (htmlutil.TableData, error) {
		const pageSize = 25

		isSystem := true
		var flags []*store.FeatureFlag
		for page := 1; ; page++ {
			res, err := storeRef.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{
				PageSize: pageSize,
				Page:     page,
				IsSystem: &isSystem,
			})
			if err != nil {
				return htmlutil.TableData{}, fmt.Errorf("failed to get feature flags: %w", err)
			}
			flags = append(flags, res.Flags...)
			if len(flags) >= res.Total || len(res.Flags) == 0 {
				break
			}
		}
		rows := make([]any, len(flags))
		for i, f := range flags {
			r := flagRow{FlagName: f.FlagName, Enabled: f.FlagValue, UpdatedBy: f.UpdatedBy, UpdatedAt: f.UpdatedAt}
			rows[i] = map[string]any{
				"flag_name":  template.HTML(template.HTMLEscapeString(f.FlagName)),
				"flag_value": r,
				"updated_by": f.UpdatedBy,
				"updated_at": f.UpdatedAt,
			}
		}
		return htmlutil.TableData{TotalItems: len(rows), Rows: rows}, nil
	})

	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:             "site-config-system-flags-table",
		BasePath:       "/workflows/maintenance",
		HidePagination: true,
		Compact:        true,
		Columns:        columns,
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			"flag_value": flagValueFormatter,
			"updated_at": updatedAtFormatter,
		},
	}, provider)
}

func formatStatusReadOnly(value any) template.HTML {
	ws, ok := value.(workflowWithStatus)
	if !ok {
		return ""
	}
	if ws.IsEnabled {
		return template.HTML(`<nve-badge status="success">Enabled</nve-badge>`)
	}
	return template.HTML(disabledBadge(ws.Workflow))
}

// disabledBadge tells a maintenance hold, which resume releases, apart from an
// operator disable, which resume keeps.
func disabledBadge(w *store.Workflow) string {
	if store.MaintenanceOwnsDisable(w.DisabledAt, w.MaintenanceDisabledAt) {
		return `<nve-badge status="warning">Paused for maintenance</nve-badge>`
	}
	return `<nve-badge>Disabled</nve-badge>`
}
