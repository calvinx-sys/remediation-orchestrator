// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptindexer

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/indexer"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

const defaultEventPageSize = 100

//go:embed templates/*
var templateFS embed.FS

// Server provides the HTTP layer for the script indexer dashboard and APIs.
// temporalindexer/server.go mirrors this structure -- if you change shared patterns
// (bulk reindex, analysis status, pagination) consider updating both.
type Server struct {
	store                  *ScriptStore
	taskQueue              string
	authorizer             authz.Authorizer
	tenantWorkflowExecutor *workflowexec.TenantExecutor
}

func NewServer(store *ScriptStore, taskQueue string, authorizer authz.Authorizer, tenantWorkflowExecutor *workflowexec.TenantExecutor) *Server {
	return &Server{
		store:                  store,
		taskQueue:              taskQueue,
		authorizer:             authorizer,
		tenantWorkflowExecutor: workflowexec.MustTenantExecutor(tenantWorkflowExecutor),
	}
}

func (s *Server) RegisterRoutes(sm *authz.AuthorizedMux) {
	sm.HandlePublic("GET /indexer", http.RedirectHandler("/indexer/workflow_runs", http.StatusTemporaryRedirect))
	sm.HandleFunc("GET /indexer/workflow_runs", rbac.ScopeIndexerRead, s.getWorkflowRuns)

	sm.HandleFunc("GET /api/v1/indexer/workflows", rbac.ScopeIndexerRead, s.getWorkflowsAPI)
	sm.HandleFunc("GET /api/v1/indexer/events", rbac.ScopeIndexerRead, s.getWorkflowEventsAPI)
	sm.HandleFunc("GET /api/v1/indexer/function_stats", rbac.ScopeIndexerRead, s.getModuleFunctionStats)
	sm.HandleFunc("GET /api/v1/indexer/function_errors", rbac.ScopeIndexerRead, s.getFunctionErrors)
	sm.HandleFunc("POST /api/v1/indexer/bulk_reindex", rbac.ScopeIndexerWrite, s.startBulkReindexWorkflow)
	sm.HandleFunc("GET /api/v1/indexer/bulk_reindex/{workflow_id}", rbac.ScopeIndexerWrite,
		indexer.QueryBulkReindexHandler(temporalutil.ClientFromContext))
	sm.HandleFunc("POST /api/v1/indexer/bulk_skip_indexing", rbac.ScopeIndexerWrite, s.bulkSkipIndexing)
}

// startBulkReindexWorkflow validates that exactly one tenant is selected, injects
// it into the request context, and delegates to the shared bulk-reindex handler.
func (s *Server) startBulkReindexWorkflow(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tc := tenant.FromContext(ctx)
	if tc == nil || len(tc.SelectedTenants) != 1 {
		http.Error(w, "Bulk reindex requires exactly one selected tenant", http.StatusBadRequest)
		return
	}
	ctx = tenantcontext.WithTenantUUIDInContext(ctx, tc.SelectedTenants[0].String())
	handler := indexer.StartBulkReindexHandler(s.tenantWorkflowExecutor, temporalutil.ClientFromContext, s.taskQueue, "bulk-reindex-", indexer.BulkReindexWorkflowName)
	handler(w, r.WithContext(ctx))
}

type bulkSkipIndexingRequest struct {
	Workflows []indexer.WorkflowIdentifier `json:"workflows"`
}

type bulkSkipIndexingResponse struct {
	TotalCount   int `json:"total_count"`
	UpdatedCount int `json:"updated_count"`
	NotFound     int `json:"not_found"`
}

// bulkSkipIndexing marks selected workflow runs as skip_indexing=true.
func (s *Server) bulkSkipIndexing(w http.ResponseWriter, r *http.Request) {
	var req bulkSkipIndexingRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("Invalid JSON: %v", err), http.StatusBadRequest)
		return
	}
	if len(req.Workflows) == 0 {
		http.Error(w, "No workflows specified", http.StatusBadRequest)
		return
	}

	updatedCount, notFound, err := s.store.BulkSkipIndexing(r.Context(), req.Workflows)
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to update skip_indexing: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(bulkSkipIndexingResponse{
		TotalCount:   len(req.Workflows),
		UpdatedCount: updatedCount,
		NotFound:     notFound,
	})
}

// WorkflowsResponse represents the JSON API response format
type WorkflowsResponse struct {
	Workflows []WorkflowSummary `json:"workflows"`
	Page      int               `json:"page"`
	PageSize  int               `json:"page_size"`
	Total     int               `json:"total"`
}

// WorkflowSummary represents a workflow in the API response
type WorkflowSummary struct {
	ID               int64      `json:"id"`
	WorkflowID       string     `json:"workflow_id"`
	RunID            string     `json:"run_id"`
	ScriptName       string     `json:"script_name"`
	Status           string     `json:"status"`
	StartedAt        time.Time  `json:"started_at"`
	CompletedAt      *time.Time `json:"completed_at,omitempty"`
	AnalysisStatus   string     `json:"analysis_status"`
	LastAnalyzedAt   *time.Time `json:"last_analyzed_at,omitempty"`
	IndexedByVersion int        `json:"indexed_by_version"`
	WillReindex      bool       `json:"will_reindex"`
	IndexingError    *string    `json:"indexing_error,omitempty"`
	IndexingRetries  int        `json:"indexing_retries"`
	CreatedBy        *string    `json:"created_by,omitempty"`
}

// getWorkflowsAPI provides JSON API for workflow data with query parameter filtering
//
// @Summary Get workflow runs with filtering
// @Description Returns paginated workflow runs with optional filtering and enhanced indexing metadata
// @Tags indexer
// @Produce json
// @Param script_name query string false "Filter by script name (partial match)"
// @Param status query string false "Filter by workflow status (RUNNING, COMPLETED, FAILED, etc.)"
// @Param workflow_id query string false "Filter by workflow ID (partial match)"
// @Param analysis_status query string false "Filter by analysis status (analyzed, pending, error)"
// @Param filter_tag query []string false "Filter by script tags (AND match, repeat for multiple)"
// @Param created_by query string false "Filter by workflow creator (exact match)"
// @Param sort_by query string false "Sort field: workflow_id, script_name, status, started_at, completed_at, created_by" default(started_at)
// @Param sort_order query string false "Sort order: asc, desc" default(desc)
// @Param page query int false "Page number (1-based)" default(1)
// @Param page_size query int false "Items per page (1-1000)" default(50)
// @Success 200 {object} WorkflowsResponse
// @Failure 400 {string} string "Bad Request"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/indexer/workflows [get]
func (s *Server) getWorkflowsAPI(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	query := r.URL.Query()

	page, pageSize := indexer.ParsePagination(r, indexer.DefaultPageSize)

	params := WorkflowQueryParams{
		ScriptName:     query.Get("script_name"),
		Status:         query.Get("status"),
		WorkflowID:     query.Get("workflow_id"),
		AnalysisStatus: query.Get("analysis_status"),
		ScriptTags:     query["filter_tag"],
		CreatedBy:      query.Get("created_by"),
		SortBy:         query.Get("sort_by"),
		SortOrder:      query.Get("sort_order"),
		Page:           page,
		PageSize:       pageSize,
	}

	validSortColumns := map[string]bool{
		"workflow_id":  true,
		"script_name":  true,
		"status":       true,
		"started_at":   true,
		"completed_at": true,
	}

	if params.SortBy == "" || !validSortColumns[params.SortBy] {
		params.SortBy = "started_at"
	}
	if params.SortOrder != "asc" && params.SortOrder != "desc" {
		params.SortOrder = "desc"
	}

	// Query workflows
	workflows, total, err := s.queryWorkflows(ctx, params)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to query workflows: %v", err), http.StatusInternalServerError)
		return
	}

	summaries := make([]WorkflowSummary, len(workflows))
	for i, wf := range workflows {
		summaries[i] = WorkflowSummary{
			ID:               wf.ID,
			WorkflowID:       wf.WorkflowID,
			RunID:            wf.RunID,
			ScriptName:       wf.ScriptName,
			Status:           wf.Status,
			StartedAt:        wf.StartedAt,
			CompletedAt:      wf.CompletedAt,
			AnalysisStatus:   indexer.GetAnalysisStatus(wf),
			LastAnalyzedAt:   wf.LastAnalyzedAt,
			IndexedByVersion: wf.IndexedByVersion,
			WillReindex:      indexer.ShouldReindex(wf),
			IndexingError:    wf.IndexingError,
			IndexingRetries:  wf.IndexingRetries,
			CreatedBy:        wf.CreatedBy,
		}
	}

	response := WorkflowsResponse{
		Workflows: summaries,
		Page:      params.Page,
		PageSize:  params.PageSize,
		Total:     total,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// WorkflowEventWithRun represents a workflow event with its associated run information
type WorkflowEventWithRun struct {
	WorkflowEvent
	WorkflowID string `db:"workflow_id"`
	RunID      string `db:"run_id"`
}

func (s *Server) queryWorkflowEvents(ctx context.Context, params EventQueryParams) ([]*WorkflowEventWithRun, int, error) {
	tenantFilter := "r.tenant_uuid = @tenant_uuid"
	baseQuery := `
		SELECT e.*, r.workflow_id, r.run_id
		FROM script_workflow_events e
		JOIN script_workflow_runs r ON r.id = e.workflow_run_id
		WHERE ` + tenantFilter
	countQuery := `
		SELECT COUNT(*) FROM script_workflow_events e
		JOIN script_workflow_runs r ON r.id = e.workflow_run_id
		WHERE ` + tenantFilter

	var conditions []string
	args := pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	}

	// Build filter conditions
	if params.WorkflowID != "" {
		conditions = append(conditions, "r.workflow_id = @workflow_id")
		args["workflow_id"] = params.WorkflowID
	}

	if params.RunID != "" {
		conditions = append(conditions, "r.run_id = @run_id")
		args["run_id"] = params.RunID
	}

	if params.EventType != "" {
		conditions = append(conditions, "e.event_type = @event_type")
		args["event_type"] = params.EventType
	}

	if params.FunctionName != "" {
		conditions = append(conditions, "e.function_name = @function_name")
		args["function_name"] = params.FunctionName
	}

	if !params.StartTime.IsZero() {
		conditions = append(conditions, "e.created_at >= @start_time")
		args["start_time"] = params.StartTime
	}

	if !params.EndTime.IsZero() {
		conditions = append(conditions, "e.created_at <= @end_time")
		args["end_time"] = params.EndTime
	}

	// Add conditions to queries
	whereClause := ""
	if len(conditions) > 0 {
		whereClause = " AND " + strings.Join(conditions, " AND ")
		baseQuery += whereClause
		countQuery += whereClause
	}

	// Add sorting
	orderBy := indexer.BuildSafeOrderByClause("e.", params.SortBy, params.SortOrder, map[string]bool{
		"created_at":      true,
		"event_timestamp": true,
		"sequence_id":     true,
	})
	baseQuery += orderBy

	// Add pagination
	args["limit"] = params.PageSize
	args["offset"] = (params.Page - 1) * params.PageSize
	baseQuery += " LIMIT @limit OFFSET @offset"

	// Get total count
	var total int
	if err := s.store.pool.QueryRow(ctx, countQuery, args).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to get event count: %w", err)
	}

	// Get events
	rows, err := s.store.pool.Query(ctx, baseQuery, args)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query events: %w", err)
	}

	events, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[WorkflowEventWithRun])
	if err != nil {
		return nil, 0, fmt.Errorf("failed to collect events: %w", err)
	}

	return events, total, nil
}

// WorkflowQueryParams represents query parameters for filtering workflows
type WorkflowQueryParams struct {
	ScriptName     string   `json:"script_name"`
	Status         string   `json:"status"`
	WorkflowID     string   `json:"workflow_id"`
	AnalysisStatus string   `json:"analysis_status"` // analyzed, pending, error
	ScriptTags     []string `json:"script_tags"`     // filter by tags on the associated script (AND semantics)
	CreatedBy      string   `json:"created_by"`      // filter by workflow creator (exact match)
	SortBy         string   `json:"sort_by"`         // workflow_id, script_name, status, started_at, completed_at, created_by
	SortOrder      string   `json:"sort_order"`      // asc, desc
	Page           int      `json:"page"`
	PageSize       int      `json:"page_size"`
}

// queryWorkflows executes workflow query with filtering and pagination
func (s *Server) queryWorkflows(ctx context.Context, params WorkflowQueryParams) ([]*store.WorkflowRun, int, error) {
	tenantFilter := "tenant_uuid = @tenant_uuid"
	baseQuery := `
		SELECT id, tenant_uuid, workflow_id, run_id, previous_run_id, script_id, script_name, script_sha256, workflow_name,
		       execution_metadata, started_at, completed_at, status, indexed_by_version,
		       script_workflow_indexed_at, last_analyzed_at, indexing_error, indexing_retries,
		       created_at, updated_at, skip_indexing, history_length, created_by
		FROM script_workflow_runs
		WHERE ` + tenantFilter
	countQuery := `SELECT COUNT(*) FROM script_workflow_runs WHERE ` + tenantFilter
	var conditions []string
	args := pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	}

	// Build filter conditions
	if params.ScriptName != "" {
		conditions = append(conditions, "script_name ILIKE @script_name")
		args["script_name"] = "%" + params.ScriptName + "%"
	}

	if params.Status != "" {
		conditions = append(conditions, "status = @status")
		args["status"] = params.Status
	}

	if params.WorkflowID != "" {
		conditions = append(conditions, "workflow_id ILIKE @workflow_id")
		args["workflow_id"] = "%" + params.WorkflowID + "%"
	}

	conditions = indexer.AppendAnalysisStatusCondition(conditions, params.AnalysisStatus)

	if params.CreatedBy != "" {
		conditions = append(conditions, "created_by = @created_by")
		args["created_by"] = params.CreatedBy
	}

	if len(params.ScriptTags) > 0 {
		conditions = append(conditions, "script_id IN (SELECT id FROM scripts WHERE tags @> @script_tags)")
		args["script_tags"] = params.ScriptTags
	}

	// Add conditions to queries
	whereClause := ""
	if len(conditions) > 0 {
		whereClause = " AND " + strings.Join(conditions, " AND ")
		baseQuery += whereClause
		countQuery += whereClause
	}

	// Add sorting
	orderBy := indexer.BuildSafeOrderByClause("", params.SortBy, params.SortOrder, map[string]bool{
		"workflow_id":  true,
		"script_name":  true,
		"status":       true,
		"started_at":   true,
		"completed_at": true,
		"created_by":   true,
	})
	baseQuery += orderBy

	// Add pagination
	args["limit"] = params.PageSize
	args["offset"] = (params.Page - 1) * params.PageSize
	baseQuery += " LIMIT @limit OFFSET @offset"

	// Get total count
	var total int
	if err := s.store.pool.QueryRow(ctx, countQuery, args).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to get total count: %w", err)
	}

	// Get workflows
	rows, err := s.store.pool.Query(ctx, baseQuery, args)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query workflows: %w", err)
	}

	workflows, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[store.WorkflowRun])
	if err != nil {
		return nil, 0, fmt.Errorf("failed to collect workflows: %w", err)
	}

	return workflows, total, nil
}

// WorkflowEventsResponse represents the JSON API response for events
type WorkflowEventsResponse struct {
	Events   []WorkflowEventSummary `json:"events"`
	Page     int                    `json:"page"`
	PageSize int                    `json:"page_size"`
	Total    int                    `json:"total"`
}

// WorkflowEventSummary represents a workflow event in the API response
type WorkflowEventSummary struct {
	ID               int64           `json:"id"`
	WorkflowID       string          `json:"workflow_id"`
	RunID            string          `json:"run_id"`
	SequenceID       int             `json:"sequence_id"`
	EventType        string          `json:"event_type"`
	EventData        json.RawMessage `json:"event_data" swaggertype:"object"`
	FunctionName     *string         `json:"function_name,omitempty"`
	ActivityType     *string         `json:"activity_type,omitempty"`
	Position         *string         `json:"position,omitempty"`
	ParentSequenceID *int            `json:"parent_sequence_id,omitempty"`
	EventTimestamp   *time.Time      `json:"event_timestamp,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
}

// EventQueryParams represents query parameters for filtering workflow events
type EventQueryParams struct {
	WorkflowID   string    `json:"workflow_id"`
	RunID        string    `json:"run_id"`
	EventType    string    `json:"event_type"`
	FunctionName string    `json:"function_name"`
	StartTime    time.Time `json:"start_time"`
	EndTime      time.Time `json:"end_time"`
	SortBy       string    `json:"sort_by"`    // created_at, event_timestamp, sequence_id
	SortOrder    string    `json:"sort_order"` // asc, desc
	Page         int       `json:"page"`
	PageSize     int       `json:"page_size"`
}

// getWorkflowEventsAPI provides JSON API for workflow events with filtering
//
// @Summary Get workflow events with filtering
// @Description Returns paginated workflow events with optional filtering by workflow ID, run ID, event type, and time range
// @Tags indexer
// @Produce json
// @Param workflow_id query string false "Filter by workflow ID"
// @Param run_id query string false "Filter by run ID"
// @Param event_type query string false "Filter by event type (FunctionCall, FunctionReturn, ActivityStart, etc.)"
// @Param function_name query string false "Filter by function name"
// @Param start_time query string false "Filter events after this time (RFC3339 format)"
// @Param end_time query string false "Filter events before this time (RFC3339 format)"
// @Param sort_by query string false "Sort field: created_at, event_timestamp, sequence_id" default(created_at)
// @Param sort_order query string false "Sort order: asc, desc" default(desc)
// @Param page query int false "Page number (1-based)" default(1)
// @Param page_size query int false "Items per page (1-1000)" default(100)
// @Success 200 {object} WorkflowEventsResponse
// @Failure 400 {string} string "Bad Request"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/indexer/events [get]
func (s *Server) getWorkflowEventsAPI(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	query := r.URL.Query()

	page, pageSize := indexer.ParsePagination(r, defaultEventPageSize)

	params := EventQueryParams{
		WorkflowID:   query.Get("workflow_id"),
		RunID:        query.Get("run_id"),
		EventType:    query.Get("event_type"),
		FunctionName: query.Get("function_name"),
		SortBy:       query.Get("sort_by"),
		SortOrder:    query.Get("sort_order"),
		Page:         page,
		PageSize:     pageSize,
	}

	// Parse time range filters with 24-hour default window
	now := time.Now()
	usingDefaultTimeRange := true

	if startTimeStr := query.Get("start_time"); startTimeStr != "" {
		if t, err := time.Parse(time.RFC3339, startTimeStr); err == nil {
			params.StartTime = t
			usingDefaultTimeRange = false
		} else {
			http.Error(w, fmt.Sprintf("Invalid start_time format. Expected RFC3339 format (e.g., 2024-01-01T00:00:00Z), got: %s", startTimeStr), http.StatusBadRequest)
			return
		}
	} else {
		// Default to 24 hours ago if no start time specified
		params.StartTime = now.Add(-24 * time.Hour)
	}

	if endTimeStr := query.Get("end_time"); endTimeStr != "" {
		if t, err := time.Parse(time.RFC3339, endTimeStr); err == nil {
			params.EndTime = t
			usingDefaultTimeRange = false
		} else {
			http.Error(w, fmt.Sprintf("Invalid end_time format. Expected RFC3339 format (e.g., 2024-01-01T23:59:59Z), got: %s", endTimeStr), http.StatusBadRequest)
			return
		}
	} else if usingDefaultTimeRange {
		// Only set default end time if we're using the default start time
		params.EndTime = now
	}

	// Validate sort parameters
	validEventSortColumns := map[string]bool{
		"created_at":      true,
		"event_timestamp": true,
		"sequence_id":     true,
	}

	if params.SortBy == "" || !validEventSortColumns[params.SortBy] {
		params.SortBy = "created_at"
	}
	if params.SortOrder != "asc" && params.SortOrder != "desc" {
		params.SortOrder = "desc"
	}

	// Query events
	events, total, err := s.queryWorkflowEvents(ctx, params)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to query events: %v", err), http.StatusInternalServerError)
		return
	}

	summaries := make([]WorkflowEventSummary, len(events))
	for i, event := range events {
		summaries[i] = WorkflowEventSummary{
			ID:               event.ID,
			WorkflowID:       event.WorkflowID,
			RunID:            event.RunID,
			SequenceID:       event.SequenceID,
			EventType:        event.EventType,
			EventData:        event.EventData,
			FunctionName:     event.FunctionName,
			ActivityType:     event.ActivityType,
			Position:         event.Position,
			ParentSequenceID: event.ParentSequenceID,
			EventTimestamp:   event.EventTimestamp,
			CreatedAt:        event.CreatedAt,
		}
	}

	response := WorkflowEventsResponse{
		Events:   summaries,
		Page:     params.Page,
		PageSize: params.PageSize,
		Total:    total,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// RunsData represents the data structure for the running workflows monitor
type RunsData struct {
	Title          string
	Workflows      []*RunningWorkflowStatus
	TotalItems     int64
	Page           int64
	PageSize       int64
	TotalPages     int64
	FirstItemIndex int64
	LastItemIndex  int64
	Filters        WorkflowRunsFilters
}

// WorkflowRunsFilters represents the filter options for the monitor
type WorkflowRunsFilters struct {
	WorkflowID     string
	ScriptName     string
	WorkflowName   string
	VersionStatus  string
	WorkflowStatus string
}

// getWorkflowRuns handles the workflow runs page using the table component
func (s *Server) getWorkflowRuns(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	temporalUIBaseURL := htmlutil.AuthorizedTemporalUIBaseURL(ctx)

	table, err := s.createWorkflowRunsTable(ctx, temporalUIBaseURL)
	if err != nil {
		slog.ErrorContext(ctx, "failed to create workflow runs table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to create workflow runs table")
		return
	}

	handler := table.CreateHandler(func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		data := htmlutil.MapPage{
			"Title":        "Workflow Runs",
			"TableHTML":    tableHTML,
			"AuthEnforced": authz.Enforced(s.authorizer),
		}

		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/workflow-runs.html", data)
	})

	handler(w, r)
}

// createWorkflowRunsTable creates the workflow runs table with multiselect support
func (s *Server) createWorkflowRunsTable(ctx context.Context, temporalUIBaseURL string) (*htmlutil.Table, error) {
	scriptTags, err := s.store.GetScriptTagOptions(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get script tag options: %w", err)
	}

	opts := htmlutil.TableOptions{
		ID:                    "workflow-runs-table",
		BasePath:              "/indexer/workflow_runs",
		Columns:               createWorkflowRunsTableColumns(scriptTags),
		PageSizes:             []int{25, 50, 100, 200},
		FitViewport:           true,
		DefaultSort:           &htmlutil.SortOption{Column: "started_at", Direction: htmlutil.SortDesc},
		FieldFormatters:       createWorkflowRunsTableFormatters(temporalUIBaseURL),
		RowActions:            createWorkflowRunsInlineActions(temporalUIBaseURL, tenant.IdentifierFromContext(ctx)),
		RowContextMenuActions: createWorkflowRunsContextMenuActions(tenant.IdentifierFromContext(ctx)),
		MultiSelect: &htmlutil.MultiSelectConfig{
			Enabled:        rbac.Allowed(ctx, rbac.ScopeWorkflowOperate) || rbac.Allowed(ctx, rbac.ScopeIndexerWrite),
			IDField:        "workflow_id",
			SecondaryField: "run_id",
			ReasonRequired: false, // Reason is collected in the modal
			BulkActions: []htmlutil.BulkAction{
				{
					ID:      "restart",
					Label:   "Restart Workflow",
					Hidden:  !rbac.Allowed(ctx, rbac.ScopeWorkflowOperate),
					OnClick: template.JS(`showBulkOperationModal('restart', selectedRows)`),
				},
				{
					ID:      "cancel",
					Label:   "Cancel Workflow",
					Hidden:  !rbac.Allowed(ctx, rbac.ScopeWorkflowOperate),
					OnClick: template.JS(`showBulkOperationModal('cancel', selectedRows)`),
				},
				{
					ID:      "terminate",
					Label:   "Terminate Workflow",
					Hidden:  !authz.Enforced(s.authorizer) || !rbac.Allowed(ctx, rbac.ScopeWorkflowTerminate),
					OnClick: template.JS(`showBulkOperationModal('terminate', selectedRows)`),
				},
				{
					ID:      "reindex",
					Label:   "Reindex Workflow",
					Hidden:  !rbac.Allowed(ctx, rbac.ScopeIndexerWrite),
					OnClick: template.JS(`showBulkOperationModal('reindex', selectedRows)`),
				},
				{
					ID:      "skip",
					Label:   "Skip Indexing",
					Hidden:  !rbac.Allowed(ctx, rbac.ScopeIndexerWrite),
					OnClick: template.JS(`showBulkOperationModal('skip', selectedRows)`),
				},
			},
		},
	}

	dataProvider := htmlutil.FuncDataProvider(func(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
		return s.getWorkflowRunsTableData(ctx, req, temporalUIBaseURL)
	})

	return htmlutil.NewTable(opts, dataProvider)
}

// getWorkflowRunsTableData provides data for the workflow runs table
func (s *Server) getWorkflowRunsTableData(ctx context.Context, req htmlutil.TableRequest, temporalUIBaseURL string) (htmlutil.TableData, error) {
	// Map table filter names to store options
	opts := WorkflowRunsOptions{
		WorkflowID:          req.Filters["workflow_id"],
		ScriptName:          req.Filters["script_name"],
		WorkflowName:        req.Filters["workflow_name"],
		CreatedBy:           req.Filters["created_by"],
		ScriptTags:          splitWorkflowRunTagFilter(req.Filters["script_tags"]),
		WorkflowStatus:      req.Filters["status"],
		VersionStatus:       req.Filters["version_status"],
		IndexingErrorFilter: req.Filters["indexing_error"],
		LatestFunction:      req.Filters["latest_function"],
		Page:                req.Page,
		PageSize:            req.PageSize,
		SortColumn:          req.SortColumn,
		SortDir:             string(req.SortDir),
	}

	result, err := s.store.GetWorkflowRuns(ctx, opts)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to get workflow runs: %w", err)
	}

	// Convert to table rows
	tableRows := make([]any, len(result.Workflows))
	for i, wf := range result.Workflows {
		// Determine version status string
		var versionStatus string
		if wf.IsCurrentVersion() {
			versionStatus = "current"
		} else if wf.IsBehindLatest() {
			versionStatus = "behind"
		} else {
			versionStatus = "unknown"
		}

		row := map[string]any{
			"workflow_id":   wf.WorkflowID,
			"run_id":        wf.RunID,
			"script_name":   wf.ScriptName,
			"workflow_name": wf.WorkflowName,
			"status":        wf.Status,
			"indexing_error": map[string]any{
				"error":       wf.IndexingError,
				"retries":     wf.IndexingRetries,
				"workflow_id": wf.WorkflowID,
			},
			"version_status": map[string]any{
				"status":          versionStatus,
				"versions_behind": wf.VersionsBehind,
				"workflow_id":     wf.WorkflowID,
			},
			"created_by":      wf.CreatedBy,
			"script_tags":     wf.ScriptTags,
			"latest_function": wf.LatestFunctionCall(),
			"started_at":      wf.StartedAt,
			"runtime":         wf.RuntimeDisplay(),
		}
		tableRows[i] = row
	}

	return htmlutil.TableData{
		Rows:       tableRows,
		TotalItems: result.TotalCount,
	}, nil
}

// splitWorkflowRunTagFilter returns the set of script tags to filter workflow runs by
func splitWorkflowRunTagFilter(value string) []string {
	seen := make(map[string]struct{})
	var tags []string
	for _, tag := range strings.Split(value, ",") {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		tags = append(tags, tag)
	}
	return tags
}

// getModuleFunctionStats provides JSON API for module function success rate statistics
//
// @Summary Get module function success rate statistics
// @Description Returns success rate statistics for all module functions with time series data
// @Tags indexer
// @Produce json
// @Param time_window query string false "Time window (e.g., '168h', '24h')" default(168h)
// @Param bucket_size query string false "Time bucket size: hour or day" default(hour)
// @Param script_name query string false "Filter by script name (exact match)"
// @Param workflow_name query string false "Filter by workflow name (exact match)"
// @Success 200 {array} ModuleFunctionStats
// @Failure 400 {string} string "Bad Request"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/indexer/function_stats [get]
func (s *Server) getModuleFunctionStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	query := r.URL.Query()

	// Parse time window (default 7 days)
	timeWindowStr := query.Get("time_window")
	if timeWindowStr == "" {
		timeWindowStr = "168h"
	}
	timeWindow, err := time.ParseDuration(timeWindowStr)
	if err != nil {
		http.Error(w, fmt.Sprintf("Invalid time_window format: %s (e.g., '168h', '24h')", timeWindowStr), http.StatusBadRequest)
		return
	}

	// Parse bucket size (default hour)
	bucketSize := query.Get("bucket_size")
	if bucketSize == "" {
		bucketSize = "hour"
	}
	if bucketSize != "hour" && bucketSize != "day" {
		http.Error(w, "bucket_size must be 'hour' or 'day'", http.StatusBadRequest)
		return
	}

	scriptName := strings.TrimSpace(query.Get("script_name"))
	workflowName := strings.TrimSpace(query.Get("workflow_name"))

	stats, err := s.store.GetModuleFunctionStats(ctx, timeWindow, bucketSize, scriptName, workflowName)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to query module function stats: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(stats)
}

// getFunctionErrors provides JSON API for detailed error statistics for a specific function
//
// @Summary Get function error details
// @Description Returns detailed error information for a specific function including unique errors and occurrences
// @Tags indexer
// @Produce json
// @Param function_name query string true "Function name (e.g., 'slurm.drain_node')"
// @Param time_window query string false "Time window (e.g., '168h', '24h')" default(168h)
// @Param bucket_size query string false "Time bucket size: hour or day" default(hour)
// @Param script_name query string false "Filter by script name (exact match)"
// @Param workflow_name query string false "Filter by workflow name (exact match)"
// @Success 200 {array} FunctionError
// @Failure 400 {string} string "Bad Request"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/indexer/function_errors [get]
func (s *Server) getFunctionErrors(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	query := r.URL.Query()

	// Parse function name (required)
	functionName := query.Get("function_name")
	if functionName == "" {
		http.Error(w, "function_name query parameter is required", http.StatusBadRequest)
		return
	}

	// Parse time window (default 7 days)
	timeWindowStr := query.Get("time_window")
	if timeWindowStr == "" {
		timeWindowStr = "168h"
	}
	timeWindow, err := time.ParseDuration(timeWindowStr)
	if err != nil {
		http.Error(w, fmt.Sprintf("Invalid time_window format: %s (e.g., '168h', '24h')", timeWindowStr), http.StatusBadRequest)
		return
	}

	// Parse bucket size (default hour)
	bucketSize := query.Get("bucket_size")
	if bucketSize == "" {
		bucketSize = "hour"
	}
	if bucketSize != "hour" && bucketSize != "day" {
		http.Error(w, "bucket_size must be 'hour' or 'day'", http.StatusBadRequest)
		return
	}

	scriptName := strings.TrimSpace(query.Get("script_name"))
	workflowName := strings.TrimSpace(query.Get("workflow_name"))

	errors, err := s.store.GetFunctionErrors(ctx, functionName, timeWindow, bucketSize, scriptName, workflowName)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to query function errors: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(errors)
}
