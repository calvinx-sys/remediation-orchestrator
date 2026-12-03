// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

type reportOverviewResponse struct {
	WorkflowID    string                         `json:"workflow_id"`
	RunID         string                         `json:"run_id"`
	Status        ScreenTestRunStatus            `json:"status"`
	StartedAt     *time.Time                     `json:"started_at" extensions:"x-nullable"`
	CompletedAt   *time.Time                     `json:"completed_at" extensions:"x-nullable"`
	Configuration reportConfigurationResponse    `json:"configuration"`
	Warnings      []string                       `json:"warnings"`
	Phases        []*reportPhaseResponse         `json:"phases"`
	Sources       []reportSourceResponse         `json:"sources"`
	Artifacts     []runArtifactResponse          `json:"artifacts"`
	Categories    []ClassificationCategoryOption `json:"categories"`
}

// The run does not record its lock mode. Omit it instead of publishing the
// empty option value, which means all_or_nothing.
type reportConfigurationResponse struct {
	*ScreenTestOptions
	NodeLockMode *NodeLockMode `json:"node_lock_mode,omitempty"`
}

type reportPhaseResponse struct {
	Key    string                 `json:"key"`
	Name   string                 `json:"name"`
	Number int                    `json:"number"`
	Groups []*reportGroupResponse `json:"groups"`
}

type reportGroupResponse struct {
	Key       string   `json:"key"`
	Hostnames []string `json:"hostnames"`
}

type reportSourceResponse struct {
	SummaryID      int64                         `json:"summary_id"`
	UpdatedAt      time.Time                     `json:"updated_at"`
	ChildRunID     string                        `json:"child_run_id"`
	Name           string                        `json:"name"`
	PhaseKey       *string                       `json:"phase_key" extensions:"x-nullable"`
	GroupKey       *string                       `json:"group_key" extensions:"x-nullable"`
	TestType       string                        `json:"test_type"`
	SchemaVersion  string                        `json:"schema_version"`
	OverallPassed  bool                          `json:"overall_passed"`
	TotalTests     int                           `json:"total_tests"`
	PassedTests    int                           `json:"passed_tests"`
	FlaggedResults []reportFlaggedResultResponse `json:"flagged_results"` // Results whose stored status is neither PASSED nor SKIPPED.
}

type reportFlaggedResultResponse struct {
	// Position is the zero-based index into this summary's report-data results.
	Position int    `json:"position"`
	TestName string `json:"test_name"`
}

// Unpaged reads span an entire execution, so a request needs a deadline.
const reportOverviewTimeout = 30 * time.Second

var reportAnchors, reportAnchorsErr = htmlutil.NewAnchorNamespace("screen-test-report")

// @Summary Read screen-test execution overview
// @Description Returns the screentest report overview of one exact workflow run. Sources follow stored summary order.
// @Description Includes results that require investigation.
// @Description Absent phase/group association is null. A run outside the requested workflow returns 404.
// @Tags screen-test
// @Produce json
// @Param workflowID path string true "Workflow ID"
// @Param run_id query string true "Execution run ID"
// @Success 200 {object} reportOverviewResponse
// @Failure 400 {string} string "Bad Request"
// @Failure 404 {string} string "Not Found"
// @Failure 500 {string} string "Internal Server Error"
// @Failure 503 {string} string "Service Unavailable"
// @Router /api/v1/screen-test/runs/{workflowID}/report-overview [get]
func (m *Module) apiReportOverview(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Cache-Control", "private, no-store")
	query := r.URL.Query()
	if err := validateQueryParams(query, "run_id"); err != nil {
		return &apiError{httpStatus: http.StatusBadRequest, message: err.Error()}
	}
	if !query.Has("run_id") {
		return &apiError{httpStatus: http.StatusBadRequest, message: "run_id is required"}
	}
	if m.resultsStore == nil {
		return &apiError{httpStatus: http.StatusServiceUnavailable, message: "results store not configured"}
	}
	ctx, cancel := context.WithTimeout(r.Context(), reportOverviewTimeout)
	defer cancel()
	workflowID, runID := r.PathValue("workflowID"), query.Get("run_id")
	run, err := m.screenTestRunInWorkflow(ctx, workflowID, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return &apiError{httpStatus: http.StatusNotFound, message: "no such screen test execution"}
	}
	var overview *reportOverviewResponse
	if err == nil {
		overview, err = m.buildReportOverview(ctx, run)
	}
	if err != nil {
		return &apiError{
			httpStatus: http.StatusInternalServerError,
			message:    "failed to read screentest report overview",
			cause:      err,
			logMessage: "failed to read screentest report overview",
			logAttrs:   []any{"workflow_id", workflowID, "run_id", runID},
		}
	}
	m.writeJSON(w, r, overview)
	return nil
}

// A run of another workflow reads as missing, so a URL cannot pair a workflow
// with an unrelated run.
func (m *Module) screenTestRunInWorkflow(ctx context.Context, workflowID, runID string) (*ScreenTestRun, error) {
	run, err := GetScreenTestRun(ctx, m.pool, runID)
	if err == nil && run.WorkflowID != workflowID {
		return nil, pgx.ErrNoRows
	}
	return run, err
}

func (m *Module) buildReportOverview(ctx context.Context, run *ScreenTestRun) (*reportOverviewResponse, error) {
	if reportAnchorsErr != nil {
		return nil, reportAnchorsErr
	}
	summaries, err := m.resultsStore.GetSummariesForExecution(ctx, run.WorkflowID, run.RunID)
	if err != nil {
		return nil, err
	}
	phases, scopes, err := m.reportPhaseScopes(ctx, run.RunID, summaries)
	if err != nil {
		return nil, fmt.Errorf("reading report phases: %w", err)
	}
	ids := make([]int64, 0, len(summaries))
	for _, s := range summaries {
		ids = append(ids, s.ID)
	}
	rows := make(map[int64][]*results.ScreentestRunResult)
	artifacts := make(map[int64][]*results.ScreentestRunArtifact)
	for batch := range slices.Chunk(ids, results.MaxReadBatchSize) {
		batchRows, err := m.resultsStore.GetResults(ctx, batch)
		if err != nil {
			return nil, fmt.Errorf("reading stored results: %w", err)
		}
		batchArtifacts, err := m.resultsStore.GetArtifactsForSummaries(ctx, batch)
		if err != nil {
			return nil, err
		}
		maps.Copy(rows, batchRows)
		maps.Copy(artifacts, batchArtifacts)
	}
	overview := &reportOverviewResponse{
		WorkflowID:    run.WorkflowID,
		RunID:         run.RunID,
		Status:        run.Status,
		StartedAt:     run.StartedAt,
		CompletedAt:   run.CompletedAt,
		Configuration: reportConfigurationResponse{ScreenTestOptions: run.toScreenTestOptions()},
		Warnings:      []string{},
		Phases:        phases,
		Sources:       []reportSourceResponse{},
		Artifacts:     []runArtifactResponse{},
		Categories:    classificationCategoryOptions,
	}
	switch {
	case run.Status == ScreenTestRunStatusCompleted:
	case run.Status.IsPending():
		overview.Warnings = append(overview.Warnings, "This execution is not finished. Results and counts may change.")
	default:
		overview.Warnings = append(overview.Warnings, "This execution did not complete. Recorded results may be partial.")
	}
	for _, s := range summaries {
		source := reportSourceResponse{
			SummaryID:      s.ID,
			UpdatedAt:      s.UpdatedAt.UTC(),
			ChildRunID:     s.RunID,
			Name:           path.Base(s.ResultPath),
			TestType:       s.TestType,
			SchemaVersion:  s.SchemaVersion,
			OverallPassed:  s.OverallPassed,
			TotalTests:     s.TotalTests,
			PassedTests:    s.PassedTests,
			FlaggedResults: []reportFlaggedResultResponse{},
		}
		if scope := scopes[s.RunID]; scope.phase != nil {
			source.PhaseKey = &scope.phase.Key
			if scope.group != nil {
				source.GroupKey = &scope.group.Key
			}
		}
		testNames := make(map[int64]*string, len(rows[s.ID]))
		for position, row := range rows[s.ID] {
			testNames[row.ID] = &row.TestName
			if row.Status != parser.StatusPassed && row.Status != parser.StatusSkipped {
				source.FlaggedResults = append(source.FlaggedResults, reportFlaggedResultResponse{Position: position, TestName: row.TestName})
			}
		}
		overview.Sources = append(overview.Sources, source)
		for _, a := range artifacts[s.ID] {
			var testName *string
			if a.ResultID != nil {
				testName = testNames[*a.ResultID]
			}
			overview.Artifacts = append(overview.Artifacts, runArtifactResponse{
				ArtifactID:         a.ID,
				ProducerArtifactID: a.ArtifactID,
				SummaryID:          s.ID,
				ResultID:           a.ResultID,
				ChildRunID:         s.RunID,
				TestName:           testName,
				Name:               artifactFilename(a.Name, a.ID),
				Type:               a.Type,
				Downloadable:       hasS3Location(a.Location),
				CreatedAt:          a.CreatedAt,
			})
		}
	}
	return overview, nil
}

type reportScope struct {
	phase *reportPhaseResponse
	group *reportGroupResponse
}

// Checkpoint rows take precedence. History fills only children the checkpoints
// miss, and a child with neither keeps no phase rather than a guessed one.
func (m *Module) reportPhaseScopes(ctx context.Context, runID string, summaries []*results.ScreentestRunSummary) ([]*reportPhaseResponse, map[string]reportScope, error) {
	phases := []*reportPhaseResponse{}
	byNumber := make(map[int]*reportPhaseResponse)
	byGroup := make(map[string]*reportGroupResponse)
	scopes := make(map[string]reportScope)
	phaseFor := func(number int, name string) *reportPhaseResponse {
		if phase := byNumber[number]; phase != nil {
			return phase
		}
		phase := &reportPhaseResponse{
			Key:    htmlutil.AnchorID(reportAnchors, runID, "phase", strconv.Itoa(number)),
			Name:   name,
			Number: number,
			Groups: []*reportGroupResponse{},
		}
		byNumber[number] = phase
		phases = append(phases, phase)
		return phase
	}
	groupFor := func(phase *reportPhaseResponse, id string, hosts []string) *reportGroupResponse {
		key := htmlutil.AnchorID(reportAnchors, runID, "group", strconv.Itoa(phase.Number), id)
		group := byGroup[key]
		if group == nil {
			group = &reportGroupResponse{Key: key, Hostnames: []string{}}
			byGroup[key] = group
			phase.Groups = append(phase.Groups, group)
		}
		group.Hostnames = append(group.Hostnames, hosts...)
		return group
	}
	phaseRuns, err := GetPhaseRunsByScreenTestRunID(ctx, m.pool, runID)
	if err != nil {
		return nil, nil, fmt.Errorf("reading phase runs: %w", err)
	}
	for _, p := range phaseRuns {
		phase := phaseFor(p.PhaseNumber, p.PhaseName)
		groups, err := GetNodeGroupRunsByPhaseID(ctx, m.pool, GetNodeGroupRunsByPhaseIDArgs{PhaseID: p.PhaseID})
		if err != nil {
			return nil, nil, fmt.Errorf("reading node groups of phase %d: %w", p.PhaseNumber, err)
		}
		for _, g := range groups {
			scope := reportScope{phase: phase}
			if g.GroupID != "" {
				scope.group = groupFor(phase, g.GroupID, g.NodeHostnames)
			}
			scopes[g.RunID] = scope
		}
	}
	var unscoped []*results.ScreentestRunSummary
	for _, summary := range summaries {
		if _, found := scopes[summary.RunID]; !found {
			unscoped = append(unscoped, summary)
		}
	}
	contexts := make(map[string]*results.GroupContext)
	for batch := range slices.Chunk(unscoped, results.MaxReadBatchSize) {
		children := make([]string, 0, len(batch))
		for _, summary := range batch {
			children = append(children, summary.RunID)
		}
		batchContexts, err := m.resultsStore.GetSummaryGroupContext(ctx, children)
		if err != nil {
			return nil, nil, fmt.Errorf("reading history group context: %w", err)
		}
		maps.Copy(contexts, batchContexts)
	}
	var grouped []int64
	for _, summary := range unscoped {
		if gc := contexts[summary.RunID]; gc != nil && gc.PhaseNumber > 0 && gc.GroupID != "" {
			grouped = append(grouped, summary.ID)
		}
	}
	nodes := make(map[int64][]*results.NodeWithStatus)
	for batch := range slices.Chunk(grouped, results.MaxReadBatchSize) {
		batchNodes, err := m.resultsStore.GetNodesForSummaries(ctx, batch)
		if err != nil {
			return nil, nil, fmt.Errorf("reading summary nodes: %w", err)
		}
		maps.Copy(nodes, batchNodes)
	}
	for _, summary := range unscoped {
		gc := contexts[summary.RunID]
		if gc == nil || gc.PhaseNumber <= 0 {
			continue
		}
		scope := reportScope{phase: phaseFor(gc.PhaseNumber, gc.PhaseName)}
		if gc.GroupID != "" {
			var hosts []string
			for _, node := range nodes[summary.ID] {
				hosts = append(hosts, node.Hostname)
			}
			scope.group = groupFor(scope.phase, gc.GroupID, hosts)
		}
		scopes[summary.RunID] = scope
	}
	slices.SortStableFunc(phases, func(a, b *reportPhaseResponse) int { return cmp.Compare(a.Number, b.Number) })
	for _, group := range byGroup {
		slices.Sort(group.Hostnames)
		group.Hostnames = slices.Compact(group.Hostnames)
	}
	return phases, scopes, nil
}
