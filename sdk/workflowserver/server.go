// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflowserver

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
)

//go:embed templates/*
var templateFS embed.FS

// MaintenanceModeSetter sets the maintenance_mode feature flag. Nil if the featureflags module is not configured.
type MaintenanceModeSetter func(ctx context.Context, enabled bool, updatedBy string) error

// Server is a HTTP server for managing workflows and circuit breakers.
// TODO[ian]: this should take over the roles of starting/querying/managing active workflows from scriptserver
type Server struct {
	store                 store.Store
	maestro               *core.Maestro
	logger                *slog.Logger
	authorizer            authz.Authorizer
	maintenanceModeSetter MaintenanceModeSetter
}

type workflowWithStatus struct {
	Workflow       *store.Workflow
	CircuitBreaker *store.CircuitBreakerInfo

	HasBreaker bool
	IsEnabled  bool

	BreakerStatus string

	// Auto-reset information for tripped breakers
	AutoResetEnabled      bool
	AutoResetRemaining    *time.Duration // Time remaining until auto-reset (nil if not applicable)
	AutoResetRemainingStr string         // Human-readable format of remaining time
	AutoResetOverdue      bool           // True if auto-reset time has passed but breaker is still tripped

	// List of entrypoints for this workflow
	EntrypointTypes []string
}

func NewServer(store store.Store, maestro *core.Maestro, logger *slog.Logger, maintenanceModeSetter MaintenanceModeSetter) *Server {
	return &Server{
		store:                 store,
		maestro:               maestro,
		logger:                logger,
		maintenanceModeSetter: maintenanceModeSetter,
	}
}

func (s *Server) RegisterRoutes(m *authz.AuthorizedMux) {
	s.authorizer = m.Authorizer()
	m.HandleFunc("GET /workflows", rbac.ScopeWorkflowList, s.getWorkflows)
	m.HandleFunc("GET /workflows/refresh", rbac.ScopeWorkflowList, s.renderTableOnly)

	m.HandleFunc("POST /workflows/{script_name}/{workflow_name}/disable", rbac.ScopeWorkflowAdmin, s.disableWorkflow)
	m.HandleFunc("POST /workflows/{script_name}/{workflow_name}/enable", rbac.ScopeWorkflowAdmin, s.enableWorkflow)
	m.HandleFunc("POST /workflows/{script_name}/{workflow_name}/pause_on_maintenance", rbac.ScopeWorkflowAdmin, s.setPauseOnMaintenance)
	m.HandleFunc("POST /workflows/{script_name}/{workflow_name}/breaker/reset", rbac.ScopeWorkflowAdmin, s.resetBreaker)

	// Circuit breaker configuration management
	m.HandleFunc("POST /workflows/{script_name}/{workflow_name}/breaker/config", rbac.ScopeWorkflowAdmin, s.updateBreakerConfig)
	m.HandleFunc("POST /workflows/{script_name}/{workflow_name}/breaker/config/remove", rbac.ScopeWorkflowAdmin, s.removeBreakerConfig)

	// Manual workflow execution
	m.HandleFunc("GET /workflows/{script_name}/{workflow_name}/run/form", rbac.ScopeWorkflowOperate, s.getRunForm)

	m.HandleFunc("GET /workflows/maintenance", rbac.ScopeWorkflowList, s.getSiteConfiguration)

	// Maintenance pause
	m.HandleFunc("POST /api/v1/workflows/workflow_pause", rbac.ScopeWorkflowAdmin, s.setWorkflowPause)
	m.HandleFunc("GET /api/v1/workflows/maintenance_status", rbac.ScopeWorkflowList, s.getMaintenanceStatus)
}

// @Summary Disable Workflow
// @Description Marks a workflow as disabled so new trigger events (drain/reserve callbacks, on_stage, etc.) drop with ErrEntrypointDisabled before launching. Runs that a temporal.schedule entrypoint starts are not checked. In-flight workflow executions are unaffected. Separate from the circuit breaker.
// @Tags workflows
// @Accept x-www-form-urlencoded
// @Param script_name path string true "Script name (e.g. breakfix.star)"
// @Param workflow_name path string true "Workflow name as registered (e.g. triage, screen)"
// @Param reason formData string true "Operator-supplied reason; logged and surfaced in the UI"
// @Success 200 {string} string "Workflow disabled; response is the refreshed workflows table HTML fragment"
// @Failure 400 {string} string "Missing script_name, workflow_name, or reason"
// @Failure 500 {string} string "Store update failed"
// @Router /workflows/{script_name}/{workflow_name}/disable [post]
func (s *Server) disableWorkflow(w http.ResponseWriter, r *http.Request) {
	user := router.UserFromRequest(r)
	scriptName := r.PathValue("script_name")
	workflowName := r.PathValue("workflow_name")

	if scriptName == "" || workflowName == "" {
		s.logger.Error("Missing script or workflow name", "user", user, "script", scriptName, "workflow", workflowName)
		http.Error(w, "Script name and workflow name are required", http.StatusBadRequest)
		return
	}

	// Parse and validate reason from form data
	reason := r.FormValue("reason")
	if reason == "" {
		http.Error(w, "Reason is required", http.StatusBadRequest)
		return
	}

	err := s.store.DisableWorkflow(r.Context(), scriptName, workflowName)
	if err != nil {
		s.logger.Error("Failed to disable workflow", "error", err, "user", user, "script", scriptName, "workflow", workflowName, "reason", reason)
		http.Error(w, fmt.Sprintf("Failed to disable workflow: %v", err), http.StatusInternalServerError)
		return
	}

	s.logger.Info("Workflow disabled", "user", user, "script", scriptName, "workflow", workflowName, "reason", reason)
	s.triggerOnWorkflowToggle(r.Context(), user, scriptName, workflowName, "disabled", reason)
	s.renderTableOnly(w, r)
}

// @Summary Enable Workflow
// @Description Clears the disabled flag on a workflow so new trigger events launch again. No effect on in-flight executions. Separate from the circuit breaker. Returns 409 while a maintenance pause fences the workflow, including a workflow an operator disabled before the pause.
// @Tags workflows
// @Accept x-www-form-urlencoded
// @Param script_name path string true "Script name (e.g. breakfix.star)"
// @Param workflow_name path string true "Workflow name as registered (e.g. triage, screen)"
// @Param reason formData string true "Operator-supplied reason; logged and surfaced in the UI"
// @Success 200 {string} string "Workflow enabled; response is the refreshed workflows table HTML fragment"
// @Failure 400 {string} string "Missing script_name, workflow_name, or reason"
// @Failure 500 {string} string "Store update failed"
// @Failure 409 {string} string "Workflow is fenced by an active maintenance pause"
// @Router /workflows/{script_name}/{workflow_name}/enable [post]
func (s *Server) enableWorkflow(w http.ResponseWriter, r *http.Request) {
	user := router.UserFromRequest(r)
	scriptName := r.PathValue("script_name")
	workflowName := r.PathValue("workflow_name")

	if scriptName == "" || workflowName == "" {
		s.logger.Error("Missing script or workflow name", "user", user, "script", scriptName, "workflow", workflowName)
		http.Error(w, "Script name and workflow name are required", http.StatusBadRequest)
		return
	}

	// Parse and validate reason from form data
	reason := r.FormValue("reason")
	if reason == "" {
		http.Error(w, "Reason is required", http.StatusBadRequest)
		return
	}

	// GetWorkflow only finds workflows of the tenant's active scripts, so a stale
	// workflow is never enabled. The maintenance fence is checked atomically by
	// EnableWorkflow itself.
	if _, err := s.store.GetWorkflow(r.Context(), scriptName, workflowName); err != nil {
		s.logger.Error("Failed to get workflow", "error", err, "user", user, "script", scriptName, "workflow", workflowName)
		http.Error(w, fmt.Sprintf("Failed to get workflow: %v", err), http.StatusInternalServerError)
		return
	}

	err := s.store.EnableWorkflow(r.Context(), scriptName, workflowName)
	if errors.Is(err, store.ErrMaintenancePaused) {
		http.Error(w, "Cannot enable a workflow that is paused for maintenance; use the maintenance resume action instead", http.StatusConflict)
		return
	}
	if err != nil {
		s.logger.Error("Failed to enable workflow", "error", err, "user", user, "script", scriptName, "workflow", workflowName, "reason", reason)
		http.Error(w, fmt.Sprintf("Failed to enable workflow: %v", err), http.StatusInternalServerError)
		return
	}

	s.logger.Info("Workflow enabled", "user", user, "script", scriptName, "workflow", workflowName, "reason", reason)
	s.triggerOnWorkflowToggle(r.Context(), user, scriptName, workflowName, "enabled", reason)
	s.renderTableOnly(w, r)
}

// @Summary Set Workflow Auto-pause on Maintenance
// @Description Configures whether later maintenance pauses include the workflow. An active pause keeps holding the workflow until resume, even after it opts out. Does not affect in-flight executions.
// @Tags workflows
// @Accept x-www-form-urlencoded
// @Param script_name path string true "Script name (e.g. breakfix.star)"
// @Param workflow_name path string true "Workflow name as registered (e.g. triage, screen)"
// @Param pause formData string true "Set to 'true' to enable auto-pause on maintenance, 'false' to disable"
// @Success 200 {string} string "Setting updated; response is the refreshed workflows table HTML fragment"
// @Failure 400 {string} string "Missing script_name or workflow_name"
// @Failure 500 {string} string "Store update failed"
// @Router /workflows/{script_name}/{workflow_name}/pause_on_maintenance [post]
func (s *Server) setPauseOnMaintenance(w http.ResponseWriter, r *http.Request) {
	if !isTenantExplicit(r) {
		http.Error(w, "tenant is required", http.StatusBadRequest)
		return
	}

	user := router.UserFromRequest(r)
	scriptName := r.PathValue("script_name")
	workflowName := r.PathValue("workflow_name")

	if scriptName == "" || workflowName == "" {
		s.logger.Error("Missing script or workflow name", "user", user, "script", scriptName, "workflow", workflowName)
		http.Error(w, "Script name and workflow name are required", http.StatusBadRequest)
		return
	}

	pause := r.FormValue("pause") == "true"

	err := s.store.SetWorkflowPauseOnMaintenance(r.Context(), scriptName, workflowName, pause)
	if err != nil {
		s.logger.Error("Failed to set pause_on_maintenance", "error", err, "user", user, "script", scriptName, "workflow", workflowName)
		http.Error(w, fmt.Sprintf("Failed to update workflow: %v", err), http.StatusInternalServerError)
		return
	}

	s.logger.Info("Workflow pause_on_maintenance updated", "user", user, "script", scriptName, "workflow", workflowName, "pause", pause)
	s.renderTableOnly(w, r)
}

type workflowPauseRequest struct {
	PauseWorkflows     bool `json:"pause_workflows"`
	SetMaintenanceMode bool `json:"set_maintenance_mode"`
}

type workflowPauseResponse struct {
	PauseWorkflows    bool                `json:"pause_workflows"`
	AffectedWorkflows []store.WorkflowKey `json:"affected_workflows"`
	// MaintenanceModeSet is true when set_maintenance_mode=true was requested and the
	// maintenance_mode feature flag was successfully updated to match pause_workflows.
	MaintenanceModeSet bool `json:"maintenance_mode_set,omitempty"`
}

// @Summary Set Workflow Pause for Maintenance
// @Description Pausing fences every workflow configured with pause_on_maintenance=true against new trigger launches and individual enable, and returns the workflows the pause disabled. Runs that a temporal.schedule entrypoint starts are not checked. Workflows an operator already disabled are fenced but not listed. Resuming lifts every fence, including on workflows that opted out during the pause. It returns the workflows it re-enables. Workflows an operator disabled before or during the pause stay disabled, with one upgrade exception: if the previous version recorded the operator disable and the pause in the same PostgreSQL transaction, resuming after the upgrade can re-enable that workflow. When set_maintenance_mode=true, the maintenance_mode feature flag is set to the same value as pause_workflows (enabled when pausing, disabled when unpausing).
// @Tags workflows
// @Accept json
// @Produce json
// @Param body body workflowPauseRequest true "Pause request"
// @Success 200 {object} workflowPauseResponse
// @Failure 400 {string} string "Invalid request body or maintenance_mode not configured"
// @Failure 500 {string} string "Store or feature flag update failed"
// @Router /api/v1/workflows/workflow_pause [post]
func (s *Server) setWorkflowPause(w http.ResponseWriter, r *http.Request) {
	if !isTenantExplicit(r) {
		http.Error(w, "tenant is required", http.StatusBadRequest)
		return
	}

	var req workflowPauseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	user := router.UserFromRequest(r)

	// Set the maintenance_mode flag before touching the store so that a setter
	// failure leaves the DB unchanged and the request is cleanly retryable.
	maintenanceModeSet := false
	if req.SetMaintenanceMode {
		if s.maintenanceModeSetter == nil {
			http.Error(w, "maintenance_mode feature flag is not configured", http.StatusBadRequest)
			return
		}
		if err := s.maintenanceModeSetter(r.Context(), req.PauseWorkflows, user); err != nil {
			s.logger.Error("failed to set maintenance_mode flag", "error", err, "user", user, "pause_workflows", req.PauseWorkflows)
			http.Error(w, fmt.Sprintf("failed to set maintenance_mode: %v", err), http.StatusInternalServerError)
			return
		}
		maintenanceModeSet = true
	}

	var (
		affected []store.WorkflowKey
		err      error
	)
	if req.PauseWorkflows {
		affected, err = s.store.BulkDisableWorkflowsForMaintenance(r.Context())
	} else {
		affected, err = s.store.BulkEnableWorkflowsForMaintenance(r.Context())
	}
	if err != nil {
		s.logger.Error("failed to set workflow pause for maintenance", "error", err, "user", user, "enabled", req.PauseWorkflows)
		http.Error(w, fmt.Sprintf("failed to update workflows: %v", err), http.StatusInternalServerError)
		return
	}

	s.logger.Info("workflow pause updated", "user", user, "enabled", req.PauseWorkflows, "affected_count", len(affected))

	if affected == nil {
		affected = []store.WorkflowKey{}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(workflowPauseResponse{ //nolint:errcheck
		PauseWorkflows:     req.PauseWorkflows,
		AffectedWorkflows:  affected,
		MaintenanceModeSet: maintenanceModeSet,
	})
}

type maintenanceWorkflowStatus struct {
	ScriptName   string `json:"script_name"`
	WorkflowName string `json:"workflow_name"`
	Status       string `json:"status"`
}

type maintenanceStatusResponse struct {
	Status          string                      `json:"status"`
	MaintenanceMode bool                        `json:"maintenance_mode"`
	Workflows       []maintenanceWorkflowStatus `json:"workflows"`
}

// isTenantExplicit reports whether the caller explicitly identified a tenant via
// the ?tenant= query param or X-Tenant-UUID header. The router falls back to
// the default tenant when neither is present, so checking the resolved UUID
// from context is not sufficient.
func isTenantExplicit(r *http.Request) bool {
	return strings.TrimSpace(r.URL.Query().Get(router.TenantQueryParam)) != "" ||
		strings.TrimSpace(r.Header.Get(router.TenantHeader)) != ""
}

func (s *Server) getMaintenanceStatus(w http.ResponseWriter, r *http.Request) {
	if !isTenantExplicit(r) {
		http.Error(w, "tenant is required", http.StatusBadRequest)
		return
	}

	workflows, err := s.store.GetPauseOnMaintenanceWorkflows(r.Context())
	if err != nil {
		s.logger.Error("failed to get pause-on-maintenance workflows", "error", err)
		http.Error(w, fmt.Sprintf("failed to get workflows: %v", err), http.StatusInternalServerError)
		return
	}

	maintenanceMode, err := s.store.GetFeatureFlag(r.Context(), "maintenance_mode")
	if err != nil {
		s.logger.Error("failed to get maintenance_mode feature flag", "error", err)
		http.Error(w, fmt.Sprintf("failed to get maintenance_mode: %v", err), http.StatusInternalServerError)
		return
	}

	var items []maintenanceWorkflowStatus
	maintenancePausedCount := 0
	effectivelyDownCount := 0
	for _, wf := range workflows {
		status := "running"
		if wf.MaintenanceDisabledAt != nil {
			maintenancePausedCount++
			effectivelyDownCount++
			status = "manually_disabled"
			if store.MaintenanceOwnsDisable(wf.DisabledAt, wf.MaintenanceDisabledAt) {
				status = "disabled"
			}
		} else if wf.DisabledAt != nil {
			status = "manually_disabled"
			effectivelyDownCount++
		}
		items = append(items, maintenanceWorkflowStatus{
			ScriptName:   wf.ScriptName,
			WorkflowName: wf.WorkflowName,
			Status:       status,
		})
	}
	if items == nil {
		items = []maintenanceWorkflowStatus{}
	}

	// overallStatus reflects maintenance activity, not general workflow health.
	// Manually-disabled workflows only count toward paused/partially_running when
	// maintenance is active (at least one workflow is maintenance-paused). After
	// resume, manually-disabled workflows are irrelevant to maintenance status.
	overallStatus := "running"
	if maintenanceMode {
		overallStatus = "paused"
	} else if maintenancePausedCount > 0 {
		if effectivelyDownCount == len(workflows) {
			overallStatus = "paused"
		} else {
			overallStatus = "partially_running"
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(maintenanceStatusResponse{ //nolint:errcheck
		Status:          overallStatus,
		MaintenanceMode: maintenanceMode,
		Workflows:       items,
	})
}

func (s *Server) resetBreaker(w http.ResponseWriter, r *http.Request) {
	user := router.UserFromRequest(r)
	scriptName := r.PathValue("script_name")
	workflowName := r.PathValue("workflow_name")

	if scriptName == "" || workflowName == "" {
		s.logger.Error("Missing script or workflow name", "user", user, "script", scriptName, "workflow", workflowName)
		http.Error(w, "Script name and workflow name are required", http.StatusBadRequest)
		return
	}

	err := s.store.ResetCircuitBreaker(r.Context(), scriptName, workflowName)
	if err != nil {
		s.logger.Error("Failed to reset circuit breaker", "error", err, "user", user, "script", scriptName, "workflow", workflowName)
		http.Error(w, fmt.Sprintf("Failed to reset circuit breaker: %v", err), http.StatusInternalServerError)
		return
	}

	s.logger.Info("Circuit breaker manually reset", "user", user, "script", scriptName, "workflow", workflowName)
	if s.maestro != nil {
		s.maestro.TriggerCircuitBreakerEntrypoints(r.Context(), scriptName, workflowName, "manually_reset", user)
	}
	s.renderTableOnly(w, r)
}

func (s *Server) updateBreakerConfig(w http.ResponseWriter, r *http.Request) {
	user := router.UserFromRequest(r)
	scriptName := r.PathValue("script_name")
	workflowName := r.PathValue("workflow_name")

	if scriptName == "" || workflowName == "" {
		s.logger.Error("Missing script or workflow name", "user", user, "script", scriptName, "workflow", workflowName)
		http.Error(w, "Script name and workflow name are required", http.StatusBadRequest)
		return
	}

	// Parse form data
	if err := r.ParseForm(); err != nil {
		http.Error(w, fmt.Sprintf("Failed to parse form: %v", err), http.StatusBadRequest)
		return
	}

	// Parse threshold
	thresholdStr := r.FormValue("threshold")
	if thresholdStr == "" {
		s.logger.Error("Threshold is required", "user", user, "script", scriptName, "workflow", workflowName)
		http.Error(w, "Threshold is required", http.StatusBadRequest)
		return
	}
	threshold, err := strconv.Atoi(thresholdStr)
	if err != nil || threshold <= 0 {
		s.logger.Error("Invalid threshold value", "user", user, "script", scriptName, "workflow", workflowName, "threshold", thresholdStr)
		http.Error(w, "Threshold must be a positive integer", http.StatusBadRequest)
		return
	}

	// Parse interval
	intervalStr := r.FormValue("interval")
	if intervalStr == "" {
		s.logger.Error("Interval is required", "user", user, "script", scriptName, "workflow", workflowName)
		http.Error(w, "Interval is required", http.StatusBadRequest)
		return
	}
	interval, err := time.ParseDuration(intervalStr)
	if err != nil {
		s.logger.Error("Invalid interval format", "user", user, "script", scriptName, "workflow", workflowName, "interval", intervalStr, "error", err)
		http.Error(w, fmt.Sprintf("Invalid interval format: %s (e.g., '1h', '30m', '15s')", intervalStr), http.StatusBadRequest)
		return
	}

	// Parse reason
	reason := r.FormValue("reason")
	if reason == "" {
		s.logger.Error("Reason is required", "user", user, "script", scriptName, "workflow", workflowName)
		http.Error(w, "Reason is required", http.StatusBadRequest)
		return
	}
	if len(strings.TrimSpace(reason)) < 10 {
		s.logger.Error("Reason must be at least 10 characters", "user", user, "script", scriptName, "workflow", workflowName, "reason_length", len(strings.TrimSpace(reason)))
		http.Error(w, "Reason must be at least 10 characters long", http.StatusBadRequest)
		return
	}

	// Parse auto_reset
	autoResetStr := r.FormValue("auto_reset")
	autoReset := autoResetStr == "true"

	err = s.store.UpdateCircuitBreakerConfig(r.Context(), scriptName, workflowName, &threshold, &interval, autoReset)
	if err != nil {
		s.logger.Error("Failed to update circuit breaker config", "error", err, "user", user, "script", scriptName, "workflow", workflowName, "threshold", threshold, "interval", interval, "auto_reset", autoReset, "reason", reason)
		http.Error(w, fmt.Sprintf("Failed to update circuit breaker config: %v", err), http.StatusInternalServerError)
		return
	}

	s.logger.Info("Circuit breaker config updated", "user", user, "script", scriptName, "workflow", workflowName, "threshold", threshold, "interval", interval, "auto_reset", autoReset, "reason", reason)
	s.renderTableOnly(w, r)
}

func (s *Server) removeBreakerConfig(w http.ResponseWriter, r *http.Request) {
	user := router.UserFromRequest(r)
	scriptName := r.PathValue("script_name")
	workflowName := r.PathValue("workflow_name")

	if scriptName == "" || workflowName == "" {
		s.logger.Error("Missing script or workflow name", "user", user, "script", scriptName, "workflow", workflowName)
		http.Error(w, "Script name and workflow name are required", http.StatusBadRequest)
		return
	}

	// Parse form data
	if err := r.ParseForm(); err != nil {
		http.Error(w, fmt.Sprintf("Failed to parse form: %v", err), http.StatusBadRequest)
		return
	}

	// Parse reason
	reason := r.FormValue("reason")
	if reason == "" {
		s.logger.Error("Reason is required for circuit breaker removal", "user", user, "script", scriptName, "workflow", workflowName, "content_type", r.Header.Get("Content-Type"))
		http.Error(w, "Reason is required for circuit breaker removal", http.StatusBadRequest)
		return
	}
	if len(strings.TrimSpace(reason)) < 10 {
		s.logger.Error("Reason must be at least 10 characters for circuit breaker removal", "user", user, "script", scriptName, "workflow", workflowName, "reason_length", len(strings.TrimSpace(reason)))
		http.Error(w, "Reason must be at least 10 characters long for circuit breaker removal", http.StatusBadRequest)
		return
	}

	err := s.store.RemoveCircuitBreakerConfig(r.Context(), scriptName, workflowName)
	if err != nil {
		s.logger.Error("Failed to remove circuit breaker config", "error", err, "user", user, "script", scriptName, "workflow", workflowName, "reason", reason)
		http.Error(w, fmt.Sprintf("Failed to remove circuit breaker config: %v", err), http.StatusInternalServerError)
		return
	}

	s.logger.Info("Circuit breaker config removed", "user", user, "script", scriptName, "workflow", workflowName, "reason", reason)
	s.renderTableOnly(w, r)
}

func (s *Server) loadWorkflowsWithStatus(ctx context.Context) ([]workflowWithStatus, error) {
	workflows, err := s.store.GetWorkflows(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get workflows: %w", err)
	}

	circuitBreakers, err := s.store.GetAllCircuitBreakers(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get circuit breakers: %w", err)
	}

	breakerMap := make(map[string]*store.CircuitBreakerInfo)
	for i := range circuitBreakers {
		key := fmt.Sprintf("%s:%s", circuitBreakers[i].ScriptName, circuitBreakers[i].WorkflowName)
		breakerMap[key] = &circuitBreakers[i]
	}

	entrypoints, err := s.store.GetAllEntrypoints(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get entrypoints: %w", err)
	}

	// Create a map of workflows to their entrypoint types
	entrypointTypesMap := make(map[string][]string)
	for _, ep := range entrypoints {
		key := fmt.Sprintf("%s:%s", ep.Script.Name, ep.Name)

		if !slices.Contains(entrypointTypesMap[key], string(ep.Type)) {
			entrypointTypesMap[key] = append(entrypointTypesMap[key], string(ep.Type))
		}
	}

	var result []workflowWithStatus
	for _, workflow := range workflows {
		key := fmt.Sprintf("%s:%s", workflow.ScriptName, workflow.WorkflowName)
		breaker := breakerMap[key]
		entrypointTypes := entrypointTypesMap[key]

		item := workflowWithStatus{
			Workflow:        workflow,
			HasBreaker:      breaker != nil,
			IsEnabled:       !workflow.IsDisabled(),
			EntrypointTypes: entrypointTypes,
		}

		if breaker != nil {
			item.CircuitBreaker = breaker
			item.AutoResetEnabled = breaker.AutoReset

			switch breaker.State {
			case store.CircuitBreakerStateClosed:
				item.BreakerStatus = "Closed"
			case store.CircuitBreakerStateTripped:
				item.BreakerStatus = "Tripped"

				// Calculate auto-reset timing if the breaker is tripped
				if breaker.TrippedAt != nil {
					now := time.Now()
					timeSinceTripped := now.Sub(*breaker.TrippedAt)

					if breaker.AutoReset {
						if timeSinceTripped < breaker.Interval {
							// Calculate remaining time until auto-reset
							remaining := breaker.Interval - timeSinceTripped
							item.AutoResetRemaining = &remaining
							item.AutoResetRemainingStr = htmlutil.FormatDuration(remaining)
						} else {
							// Auto-reset time has passed but breaker is still tripped
							// this is generally expected, as the breaker will be reset by the next event
							item.AutoResetOverdue = true
						}
					}
				}
			default:
				item.BreakerStatus = "Unknown"
			}
		}

		result = append(result, item)
	}

	// Sort workflows for stable display order
	// First by script name, then by workflow name
	sort.Slice(result, func(i, j int) bool {
		if result[i].Workflow.ScriptName != result[j].Workflow.ScriptName {
			return result[i].Workflow.ScriptName < result[j].Workflow.ScriptName
		}
		return result[i].Workflow.WorkflowName < result[j].Workflow.WorkflowName
	})

	return result, nil
}

func (s *Server) triggerOnWorkflowToggle(ctx context.Context, user, scriptName, workflowName, action, reason string) {
	if s.maestro == nil {
		return
	}
	args := map[string]any{
		"script_name":   scriptName,
		"workflow_name": workflowName,
		"user":          user,
		"action":        action,
		"reason":        reason,
	}
	s.maestro.TriggerEntrypointsForEvent(ctx, scriptrt.EntrypointTypeOnWorkflowToggled, scriptName, workflowName, args)
}

var errEntrypointNotFound = fmt.Errorf("entrypoint not found")

// getWorkflowSchema returns the argument schema for a workflow's HTTP entrypoint.
func (s *Server) getWorkflowSchema(ctx context.Context, scriptName string, workflowName string) (*scriptrt.ArgTypes, error) {
	entrypoints, err := s.store.GetLatestEntrypoints(ctx, scriptrt.EntrypointTypeHTTP)
	if err != nil {
		return nil, fmt.Errorf("failed to get entrypoints: %w", err)
	}

	for _, e := range entrypoints {
		if e.ScriptName() == scriptName && e.WorkflowName() == workflowName {
			return e.ArgTypes(), nil
		}
	}

	return nil, errEntrypointNotFound
}
