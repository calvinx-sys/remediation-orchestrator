// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"
	"net/url"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

const (
	showPreResetRunsParam        = "show_pre_reset_runs"
	screenTestPipelineQueryParam = "pipeline"
)

type screenTestResultsView pipeline.PipelineID

const (
	screenTestResultsViewTouchless screenTestResultsView = screenTestResultsView(pipeline.PipelineTouchless)
	screenTestResultsViewManual    screenTestResultsView = "none"

	defaultScreenTestResultsView = screenTestResultsViewTouchless
)

type screenTestResultsViewChoice struct {
	Value    screenTestResultsView
	Label    string
	Help     string
	Selected bool
}

type screenTestResultsViewSelector struct {
	Choices              []screenTestResultsViewChoice
	URL                  string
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

func screenTestResultsViews() []pipeline.RegisteredPipeline {
	// Manual / Other shares the presentation metadata but is not a registered
	// pipeline, so it is appended only for the UI and has no state/reset scope.
	return append(pipeline.RegisteredPipelines(), pipeline.RegisteredPipeline{
		ID:          pipeline.PipelineID(screenTestResultsViewManual),
		Label:       "Manual / Other",
		Description: "Showing runs that do not match any registered pipeline.",
		Help:        "Runs without a complete tag match for any registered pipeline, including untagged runs. Pipeline resets do not apply.",
	})
}

func parseScreenTestResultsView(value string) (screenTestResultsView, error) {
	if value == "" {
		return defaultScreenTestResultsView, nil
	}
	for _, spec := range screenTestResultsViews() {
		if spec.ID == pipeline.PipelineID(value) {
			return screenTestResultsView(spec.ID), nil
		}
	}
	return "", fmt.Errorf("invalid ScreenTest results view %q", value)
}

func screenTestResultsViewFromRequest(r *http.Request) (screenTestResultsView, error) {
	return parseScreenTestResultsView(r.URL.Query().Get(screenTestPipelineQueryParam))
}

func screenTestResultsViewFromTableRequest(req htmlutil.TableRequest) (screenTestResultsView, error) {
	return parseScreenTestResultsView(req.Filters[screenTestPipelineQueryParam])
}

func (v screenTestResultsView) pipelineScope() (pipeline.PipelineScope, bool) {
	spec := v.spec()
	return spec.Scope, spec.IncludesPipelineState
}

func (v screenTestResultsView) supportsResetHistory() bool {
	return v.spec().SupportsResetHistory
}

func (v screenTestResultsView) spec() pipeline.RegisteredPipeline {
	// An omitted view must use the same default as an omitted URL parameter.
	if v == "" {
		v = defaultScreenTestResultsView
	}
	for _, spec := range screenTestResultsViews() {
		if spec.ID == pipeline.PipelineID(v) {
			return spec
		}
	}
	panic(fmt.Sprintf("unsupported ScreenTest results view %q", v))
}

func (v screenTestResultsView) showsPreResetRuns(r *http.Request) bool {
	return v.supportsResetHistory() && r.FormValue(showPreResetRunsParam) == "true"
}

func newScreenTestResultsViewSelector(r *http.Request, selected screenTestResultsView) screenTestResultsViewSelector {
	viewURL := *r.URL
	query := viewURL.Query()
	query.Del("page")
	query.Del("sort")
	query.Del("dir")
	query.Del(screenTestPipelineQueryParam)
	query.Del(showPreResetRunsParam)
	viewURL.RawQuery = query.Encode()

	specs := screenTestResultsViews()
	choices := make([]screenTestResultsViewChoice, 0, len(specs))
	for _, choice := range specs {
		choices = append(choices, screenTestResultsViewChoice{
			Value:    screenTestResultsView(choice.ID),
			Label:    choice.Label,
			Help:     choice.Help,
			Selected: choice.ID == pipeline.PipelineID(selected),
		})
	}

	selectedSpec := selected.spec()
	return screenTestResultsViewSelector{
		Choices:              choices,
		URL:                  viewURL.String(),
		Description:          selectedSpec.Description,
		SupportsResetHistory: selectedSpec.SupportsResetHistory,
	}
}

func topologyHistoryOptions(resultsView screenTestResultsView, showPreResetRuns bool) history.HistoryQueryOptions {
	if resultsView == screenTestResultsViewManual {
		// Exclude complete pipeline selections so partially tagged runs remain visible.
		options := history.HistoryQueryOptions{}
		for _, registered := range pipeline.RegisteredPipelines() {
			options.ExcludedTagGroups = append(options.ExcludedTagGroups, registered.RunSelectionTags)
		}
		return options
	}
	spec := resultsView.spec()
	options := history.HistoryQueryOptions{
		Tags: spec.RunSelectionTags,
	}
	if showPreResetRuns {
		return options
	}
	if spec.SupportsResetHistory {
		options.ApplyResets = true
		options.ResetScopes = []history.PipelineResetScope{{
			Tags:                   spec.RunSelectionTags,
			PipelineScriptName:     spec.Scope.ScriptName,
			PipelineEntrypointName: spec.Scope.EntrypointName,
		}}
	}
	return options
}

func resultsViewPath(path string, resultsView screenTestResultsView, showPreResetRuns bool) string {
	parsed, err := url.Parse(path)
	if err != nil {
		panic(fmt.Sprintf("parse ScreenTest results path %q: %v", path, err))
	}
	query := parsed.Query()
	query.Set(screenTestPipelineQueryParam, string(resultsView))
	if showPreResetRuns && resultsView.supportsResetHistory() {
		query.Set(showPreResetRunsParam, "true")
	} else {
		query.Del(showPreResetRunsParam)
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

func rowResultsView(row map[string]any) screenTestResultsView {
	value, _ := row[screenTestPipelineQueryParam].(string)
	resultsView, err := parseScreenTestResultsView(value)
	if err != nil {
		// Href callbacks cannot return errors; invalid internal state must not
		// silently navigate to a different pipeline.
		panic(fmt.Errorf("invalid ScreenTest table row pipeline: %w", err))
	}
	return resultsView
}

func rowShowsPreResetRuns(row map[string]any) bool {
	showPreResetRuns, _ := row[showPreResetRunsParam].(bool)
	return showPreResetRuns
}
