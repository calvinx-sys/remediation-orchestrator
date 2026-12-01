// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

const (
	showPreResetRunsParam        = "show_pre_reset_runs"
	screenTestPipelineQueryParam = "pipeline"
	// screenTestResultsViewParam selects the manual view in a param of its own:
	// pipeline names are free-form, so no pipeline value can be reserved for it
	screenTestResultsViewParam  = "view"
	screenTestResultsViewOthers = "others"
)

// errUnknownResultsView marks a results view query no registered pipeline or
// manual view answers to, the caller's mistake rather than a failed read
var errUnknownResultsView = errors.New("invalid ScreenTest results view")

// screenTestResultsView is the results view a request resolved: one
// registered pipeline, or the manual view of every run no pipeline selects.
// It is resolved once per request because the registry is per tenant and
// changes whenever a tick registers a pipeline
type screenTestResultsView struct {
	// Name is the pipeline's name, empty for the manual view
	Name string
	// selected is nil for the manual view
	selected *pipeline.PipelineRegistration
	// registered is every pipeline of the tenant: the selector offers them
	// and the manual view leaves out their runs
	registered []pipeline.PipelineRegistration
	// specColumns is the selected pipeline's phases in spec order, nil for
	// the manual view
	specColumns []domainSummaryPhaseColumn
	// specRunPhases is the selected pipeline's spec phase for each run its
	// suites record, nil for the manual view
	specRunPhases map[pipeline.SpecRun]pipeline.PhaseType
}

type screenTestResultsViewChoice struct {
	// URL opens the choice's view; the select requests it in place of its own
	// value because the manual view and a pipeline use different params
	URL      string
	Label    string
	Help     string
	Selected bool
	Manual   bool
}

type screenTestResultsViewSelector struct {
	Choices []screenTestResultsViewChoice
	URL     string
	// QueryParam and QueryValue name the selected view. The selector renders
	// them as a filter input so table requests, which include every filter
	// input on the page, stay in the view
	QueryParam           string
	QueryValue           string
	Description          string
	SupportsResetHistory bool
}

// Render shares the selector across pages without changing the page renderer.
func (s screenTestResultsViewSelector) Render() (template.HTML, error) {
	selectorTemplate, err := template.ParseFS(templateFS, "templates/screen_test_results_view_selector.html")
	if err != nil {
		return "", fmt.Errorf("parse results view selector: %w", err)
	}
	var rendered bytes.Buffer
	if err := selectorTemplate.ExecuteTemplate(&rendered, "screen-test-results-view-selector", s); err != nil {
		return "", fmt.Errorf("render results view selector: %w", err)
	}
	return template.HTML(rendered.String()), nil
}

// resolveScreenTestResultsView resolves the pipeline and view query values
// against the tenant's registry: view=others opens the manual view and
// pipeline names a registered pipeline. Omitting both opens the first
// pipeline, or the manual view for a tenant that has none, so such a tenant's
// pages render without pipeline columns instead of failing
func (m *Module) resolveScreenTestResultsView(ctx context.Context, pipelineName, viewValue string) (screenTestResultsView, error) {
	switch {
	case pipelineName != "" && viewValue != "":
		return screenTestResultsView{}, fmt.Errorf("%w: choose a pipeline or view=%s, not both", errUnknownResultsView, screenTestResultsViewOthers)
	case viewValue != "" && viewValue != screenTestResultsViewOthers:
		return screenTestResultsView{}, fmt.Errorf("%w %q", errUnknownResultsView, viewValue)
	}
	registered, err := pipeline.ListPipelineRegistrations(ctx, m.pool)
	if err != nil {
		return screenTestResultsView{}, err
	}
	view := screenTestResultsView{Name: pipelineName, registered: registered}
	if view.Name == "" && viewValue == "" && len(registered) > 0 {
		view.Name = registered[0].Name
	}
	if view.Name != "" {
		i := slices.IndexFunc(registered, func(r pipeline.PipelineRegistration) bool { return r.Name == view.Name })
		if i < 0 {
			return screenTestResultsView{}, fmt.Errorf("%w: unknown pipeline %q", errUnknownResultsView, pipelineName)
		}
		view.selected = &registered[i]
		var phases []pipeline.SpecPhase
		phases, err = m.registeredSpecPhases(ctx, view.selected.Scope)
		if err != nil {
			return screenTestResultsView{}, err
		}
		view.specColumns, view.specRunPhases = specViewPhases(phases)
	}
	return view, nil
}

// phaseColumns is the view's phase columns. Every page with the selector
// resolves a view, but only pages that render phase columns call this, so the
// manual view's scan of recorded phase names stays off the pages that never
// show them
func (m *Module) phaseColumns(ctx context.Context, view screenTestResultsView) ([]domainSummaryPhaseColumn, error) {
	if view.selected != nil {
		return view.specColumns, nil
	}
	return m.manualPhaseColumns(ctx, view)
}

// specViewPhases is a pipeline view's columns, its spec's phases in order,
// and the spec phase each run its suites record lands in
func specViewPhases(phases []pipeline.SpecPhase) ([]domainSummaryPhaseColumn, map[pipeline.SpecRun]pipeline.PhaseType) {
	columns := make([]domainSummaryPhaseColumn, len(phases))
	runPhases := make(map[pipeline.SpecRun]pipeline.PhaseType)
	for i, phase := range phases {
		columns[i] = specPhaseColumn(phase.Name)
		for _, run := range phase.Runs {
			runPhases[run] = phase.Name
		}
	}
	return columns, runPhases
}

// phaseForRun is the phase column a recorded run lands in. A pipeline view
// files a run only under the spec phase whose suite records it, as the engine
// counts only its current suites' runs; a run the spec does not name lands in
// no column. The manual view has no spec, so a run lands under the phase name
// it recorded, and a run that recorded none lands in no column
func (v screenTestResultsView) phaseForRun(testKind, phaseName string) pipeline.PhaseType {
	if v.selected == nil {
		return pipeline.PhaseType(phaseName)
	}
	if phase, ok := v.specRunPhases[pipeline.SpecRun{TestKind: testKind, PhaseName: phaseName}]; ok {
		return phase
	}
	return v.specRunPhases[pipeline.SpecRun{TestKind: testKind}]
}

// screenTestResultsViewFromRequest resolves the request's view, answering the
// request itself when it cannot
func (m *Module) screenTestResultsViewFromRequest(w http.ResponseWriter, r *http.Request) (screenTestResultsView, bool) {
	query := r.URL.Query()
	view, err := m.resolveScreenTestResultsView(r.Context(), query.Get(screenTestPipelineQueryParam), query.Get(screenTestResultsViewParam))
	if errors.Is(err, errUnknownResultsView) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return screenTestResultsView{}, false
	}
	if err != nil {
		m.logger.ErrorContext(r.Context(), "failed to resolve screentest results view", "error", err)
		htmlutil.WriteInternalServerError(w, r, "failed to read registered pipelines")
		return screenTestResultsView{}, false
	}
	return view, true
}

func (m *Module) screenTestResultsViewFromTableRequest(ctx context.Context, req htmlutil.TableRequest) (screenTestResultsView, error) {
	return m.resolveScreenTestResultsView(ctx, req.Filters[screenTestPipelineQueryParam], req.Filters[screenTestResultsViewParam])
}

func (v screenTestResultsView) pipelineScope() (pipeline.PipelineScope, bool) {
	if v.selected == nil {
		return pipeline.PipelineScope{}, false
	}
	return v.selected.Scope, true
}

func (v screenTestResultsView) label() string {
	if v.selected == nil {
		return "Manual / Other"
	}
	return v.selected.Name
}

func (v screenTestResultsView) showsPreResetRuns(r *http.Request) bool {
	return v.selected != nil && r.FormValue(showPreResetRunsParam) == "true"
}

func newScreenTestResultsViewSelector(r *http.Request, selected screenTestResultsView) screenTestResultsViewSelector {
	viewURL := *r.URL
	query := viewURL.Query()
	query.Del("page")
	query.Del("sort")
	query.Del("dir")
	query.Del(screenTestPipelineQueryParam)
	query.Del(screenTestResultsViewParam)
	query.Del(showPreResetRunsParam)
	viewURL.RawQuery = query.Encode()
	baseURL := viewURL.String()

	choices := make([]screenTestResultsViewChoice, 0, len(selected.registered)+1)
	for _, registered := range selected.registered {
		choices = append(choices, screenTestResultsViewChoice{
			URL:      resultsViewPath(baseURL, registered.Name, false),
			Label:    registered.Name,
			Help:     fmt.Sprintf("Runs the %s pipeline launched, using only its pipeline resets.", registered.Name),
			Selected: registered.Name == selected.Name,
		})
	}
	choices = append(choices, screenTestResultsViewChoice{
		URL:      resultsViewPath(baseURL, "", false),
		Label:    "Manual / Other",
		Help:     "Runs without a complete tag match for any registered pipeline, including untagged runs. Pipeline resets do not apply.",
		Selected: selected.selected == nil,
		Manual:   true,
	})

	description := "Showing runs that do not match any registered pipeline."
	queryParam, queryValue := screenTestResultsViewParam, screenTestResultsViewOthers
	if selected.selected != nil {
		description = fmt.Sprintf("Showing %s pipeline runs.", selected.selected.Name)
		queryParam, queryValue = screenTestPipelineQueryParam, selected.Name
	}
	return screenTestResultsViewSelector{
		Choices:              choices,
		URL:                  baseURL,
		QueryParam:           queryParam,
		QueryValue:           queryValue,
		Description:          description,
		SupportsResetHistory: selected.selected != nil,
	}
}

func topologyHistoryOptions(resultsView screenTestResultsView, showPreResetRuns bool) history.HistoryQueryOptions {
	if resultsView.selected == nil {
		// Exclude complete pipeline selections so partially tagged runs remain visible.
		options := history.HistoryQueryOptions{}
		for _, registered := range resultsView.registered {
			options.ExcludedTagGroups = append(options.ExcludedTagGroups, []string{registered.Name})
		}
		return options
	}
	// a pipeline's name is the one tag every run it launches carries
	tags := []string{resultsView.selected.Name}
	options := history.HistoryQueryOptions{Tags: tags}
	if showPreResetRuns {
		return options
	}
	options.ApplyResets = true
	options.ResetScopes = []history.PipelineResetScope{{
		Tags:                   tags,
		PipelineScriptName:     resultsView.selected.Scope.ScriptName,
		PipelineEntrypointName: resultsView.selected.Scope.EntrypointName,
	}}
	return options
}

// resultsViewPath links path in the pipeline named pipelineName, or in the
// manual view when it is empty; only a pipeline has reset history
func resultsViewPath(path, pipelineName string, showPreResetRuns bool) string {
	parsed, err := url.Parse(path)
	if err != nil {
		panic(fmt.Sprintf("parse ScreenTest results path %q: %v", path, err))
	}
	query := parsed.Query()
	if pipelineName == "" {
		query.Del(screenTestPipelineQueryParam)
		query.Set(screenTestResultsViewParam, screenTestResultsViewOthers)
		query.Del(showPreResetRunsParam)
	} else {
		query.Set(screenTestPipelineQueryParam, pipelineName)
		query.Del(screenTestResultsViewParam)
		if showPreResetRuns {
			query.Set(showPreResetRunsParam, "true")
		} else {
			query.Del(showPreResetRunsParam)
		}
	}
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// tenantScopedPath carries the tenant in the link itself. Copied links, browser
// context-menu navigation, and opening a link in a new tab never reach the
// layout's click handler, which is what otherwise appends the tenant, so a
// server-rendered href has to be scoped before it is written.
func tenantScopedPath(path, tenantID string) string {
	if tenantID == "" {
		return path
	}
	parsed, err := url.Parse(path)
	if err != nil {
		panic(fmt.Sprintf("parse ScreenTest tenant path %q: %v", path, err))
	}
	query := parsed.Query()
	if query.Has(tenant.QueryParam) {
		return path
	}
	query.Set(tenant.QueryParam, tenantID)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// rowResultsView is the pipeline name of the view a row was built in, empty
// for the manual view, which the request resolved before building it
func rowResultsView(row map[string]any) string {
	value, _ := row[screenTestPipelineQueryParam].(string)
	return value
}

func rowShowsPreResetRuns(row map[string]any) bool {
	showPreResetRuns, _ := row[showPreResetRunsParam].(bool)
	return showPreResetRuns
}
