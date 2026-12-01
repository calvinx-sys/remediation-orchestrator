// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"cmp"
	"context"
	"fmt"
	"html/template"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// domainHostRun is one run of a phase on one host. WorkflowID is the
// phase-runner child workflow (it names the producing script in run labels);
// StatusWorkflowID is the orchestration workflow the status page resolves,
// empty when the run's orchestration recorded no events of its own (v2-era
// scripts).
type domainHostRun struct {
	Status           history.EventType
	WorkflowID       string
	StatusWorkflowID string
	TestKind         string
	OccurredAt       time.Time
}

// domainDetailProdReady is the Pipeline Status column's cell. LastPipelineTransition
// is nil when the pipeline has never seen the node; otherwise it classifies the
// node and supplies the badge's popup. Hostname keys that popup's toggletip ID.
type domainDetailProdReady struct {
	Hostname string
	// PipelineName is the selected pipeline the transition was recorded by
	PipelineName           string
	LastPipelineTransition *pipeline.NodeLastTransition
}

// domainDetailPhaseCell carries one node's runs for one phase into the phase
// column formatter. Hostname and phase key the cell's toggletip ID; runs are
// newest-first.
type domainDetailPhaseCell struct {
	hostname string
	phase    pipeline.PhaseType
	runs     []domainHostRun
}

func (m *Module) newDomainNodesTable(domain string, hostnames []string, resultsView screenTestResultsView, phaseColumns []domainSummaryPhaseColumn) (*htmlutil.Table, error) {
	return m.newTopologyNodesTable(topologyNodesTableOptions{
		ID:           "screentest-domain-detail-table",
		Title:        domain,
		BasePath:     "/screen-test/domain/" + url.PathEscape(domain),
		ScopeType:    "domain",
		ScopeName:    domain,
		Hostnames:    hostnames,
		ResultsView:  resultsView,
		PhaseColumns: phaseColumns,
	})
}

type topologyNodesTableOptions struct {
	ID          string
	Title       string
	Subtitle    string
	BasePath    string
	ScopeType   string
	ScopeName   string
	Hostnames   []string
	ResultsView screenTestResultsView
	// PhaseColumns is ResultsView's phase columns, read once for both the
	// column headers and the rows
	PhaseColumns []domainSummaryPhaseColumn
}

func (m *Module) newTopologyNodesTable(options topologyNodesTableOptions) (*htmlutil.Table, error) {
	fieldFormatters := map[string]htmlutil.FieldFormatter{
		"dcn":        formatDomainDetailDCNCell,
		"prod_ready": formatDomainDetailProdReadyCell,
	}
	columns := []htmlutil.Column{
		{
			ID: "node", Header: "Node", Filterable: true, Sortable: true, MinWidth: "24ch",
			Href: func(row any) string {
				fields, ok := row.(map[string]any)
				if !ok {
					return ""
				}
				hostname, ok := fields["node"].(string)
				if !ok || hostname == "" {
					return ""
				}
				return "/screen-test/node/" + url.PathEscape(shortHostname(hostname))
			},
		},
		// The datacenter node ID is what runbooks.* and the REPL take as their
		// node argument, so it earns its own column instead of crowding the
		// hostname's.
		{ID: "dcn", Header: "DCN", MinWidth: "20ch"},
	}
	if _, includePipelineState := options.ResultsView.pipelineScope(); includePipelineState {
		// Pipeline Status owns the popup: sharing the Node column with it
		// would nest the popup trigger inside that column's Href anchor.
		columns = append(columns, htmlutil.Column{ID: "prod_ready", Header: pipelineStatusHeader, Width: "160px"})
	}
	for _, col := range options.PhaseColumns {
		columns = append(columns, htmlutil.Column{ID: col.ID, Header: string(col.Phase), Width: "160px"})
		fieldFormatters[col.ID] = formatDomainDetailPhaseCell
	}

	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:                options.ID,
		Title:             options.Title,
		Subtitle:          options.Subtitle,
		BasePath:          options.BasePath,
		Columns:           columns,
		FieldFormatters:   fieldFormatters,
		DefaultSort:       &htmlutil.SortOption{Column: "node", Direction: htmlutil.SortAsc},
		ExtraQueryParams:  []string{tenant.QueryParam, "tab"},
		ExtraFilterParams: []string{screenTestPipelineQueryParam, screenTestResultsViewParam, showPreResetRunsParam},
	}, htmlutil.FuncDataProvider(func(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
		return m.getTopologyNodeDetailData(ctx, options.ScopeType, options.ScopeName, options.Hostnames, options.ResultsView, options.PhaseColumns, req)
	}))
}

func (m *Module) getTopologyNodeDetailData(ctx context.Context, scopeType, scopeName string, scopeHostnames []string, resultsView screenTestResultsView, phaseColumns []domainSummaryPhaseColumn, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	hostnames := slices.Clone(scopeHostnames)
	// Filter before resolving so the registry and history queries shrink with
	// the filter instead of always paying for the whole topology scope.
	if nodeFilter := strings.ToLower(req.Filters["node"]); nodeFilter != "" {
		hostnames = slices.DeleteFunc(hostnames, func(hostname string) bool {
			return !strings.Contains(strings.ToLower(hostname), nodeFilter)
		})
	}
	if len(hostnames) == 0 {
		return htmlutil.TableData{Rows: []any{}, TotalItems: 0}, nil
	}

	// Statuses are matched strictly by datacenter_node_id so hostnames reused
	// by swapped hardware never inherit the previous node's results. The node
	// registry provides the hostname -> current DCN ID mapping.
	if m.nodeRegistryProvider == nil {
		return htmlutil.TableData{}, fmt.Errorf("%s detail requires a node registry", scopeType)
	}
	nodeIDByHostname, err := m.resolveDatacenterNodeIDsForHistory(ctx, hostnames)
	if err != nil {
		m.logger.Error("failed to resolve hostnames in node registry for topology scope detail", "error", err, "scope_type", scopeType, "scope_name", scopeName)
		return htmlutil.TableData{}, fmt.Errorf("failed to resolve hostnames in node registry")
	}
	hostnameByNodeID := make(map[string]string, len(nodeIDByHostname))
	nodeIDs := make([]string, 0, len(nodeIDByHostname))
	for hostname, nodeID := range nodeIDByHostname {
		hostnameByNodeID[nodeID] = hostname
		nodeIDs = append(nodeIDs, nodeID)
	}

	showPreResetRuns := req.Filters[showPreResetRunsParam] == "true"
	statuses, err := history.GetLatestStatusesPerRun(ctx, m.pool, nodeIDs, topologyHistoryOptions(resultsView, showPreResetRuns))
	if err != nil {
		m.logger.Error("failed to get screen test statuses for topology scope detail", "error", err, "scope_type", scopeType, "scope_name", scopeName)
		return htmlutil.TableData{}, fmt.Errorf("failed to get screen test statuses")
	}

	// A run's "view run" link points at its orchestration's status page. Every
	// run in an orchestration shares that link, so resolve it once per
	// orchestration_id rather than per run.
	orchestrationIDSet := make(map[int64]struct{})
	for _, s := range statuses {
		orchestrationIDSet[s.OrchestrationID] = struct{}{}
	}
	orchestrationIDs := make([]int64, 0, len(orchestrationIDSet))
	for id := range orchestrationIDSet {
		orchestrationIDs = append(orchestrationIDs, id)
	}
	orchestrationWorkflowByID, err := history.OrchestrationWorkflowIDs(ctx, m.pool, orchestrationIDs)
	if err != nil {
		m.logger.Error("failed to resolve orchestration workflows for topology scope detail", "error", err, "scope_type", scopeType, "scope_name", scopeName)
		return htmlutil.TableData{}, fmt.Errorf("failed to resolve orchestration workflows")
	}

	// Several suites can run at one phase.
	type hostPhaseKey struct {
		hostname string
		phase    pipeline.PhaseType
	}
	runsByHostPhase := make(map[hostPhaseKey][]domainHostRun)
	for _, s := range statuses {
		phase := resultsView.phaseForRun(s.TestKind, *s.PhaseName)
		if phase == "" {
			continue
		}
		key := hostPhaseKey{hostname: hostnameByNodeID[*s.DatacenterNodeID], phase: phase}
		runsByHostPhase[key] = append(runsByHostPhase[key], domainHostRun{
			Status:           s.EventType,
			WorkflowID:       s.WorkflowID,
			StatusWorkflowID: orchestrationWorkflowByID[s.OrchestrationID],
			TestKind:         s.TestKind,
			OccurredAt:       s.OccurredAt,
		})
	}
	// The query orders newest-first within each test kind, but a phase can pool
	// several kinds, so restore newest-first per phase.
	for _, runs := range runsByHostPhase {
		slices.SortStableFunc(runs, func(a, b domainHostRun) int {
			return b.OccurredAt.Compare(a.OccurredAt)
		})
	}

	lastTransitionsByHostname := make(map[string]pipeline.NodeLastTransition)
	if pipelineScope, ok := resultsView.pipelineScope(); ok {
		lastTransitionsByHostname, err = m.pipelineLastTransitionsByHostname(ctx, pipelineScope, nodeIDs, hostnameByNodeID)
		if err != nil {
			m.logger.Error("failed to get node health for topology scope detail", "error", err, "scope_type", scopeType, "scope_name", scopeName)
			return htmlutil.TableData{}, fmt.Errorf("failed to get node health")
		}
	}

	dir := 1
	if req.SortDir == htmlutil.SortDesc {
		dir = -1
	}
	slices.SortFunc(hostnames, func(a, b string) int {
		return cmp.Compare(a, b) * dir
	})
	rows := make([]any, 0, len(hostnames))
	for _, hostname := range hostnames {
		prodReady := domainDetailProdReady{Hostname: hostname}
		// Per node, unlike the summary's domain-level roll-up: a node the
		// pipeline has never seen gets no verdict either way.
		if lastTransition, ok := lastTransitionsByHostname[hostname]; ok {
			prodReady.LastPipelineTransition = &lastTransition
		}
		row := map[string]any{
			"node": hostname,
			"dcn":  nodeIDByHostname[hostname],
		}
		if _, includePipelineState := resultsView.pipelineScope(); includePipelineState {
			prodReady.PipelineName = resultsView.selected.Name
			row["prod_ready"] = prodReady
		}
		for _, col := range phaseColumns {
			row[col.ID] = domainDetailPhaseCell{
				hostname: hostname,
				phase:    col.Phase,
				runs:     runsByHostPhase[hostPhaseKey{hostname: hostname, phase: col.Phase}],
			}
		}
		rows = append(rows, row)
	}
	paged, total := paginateRows(rows, req.Page, req.PageSize)

	return htmlutil.TableData{
		Rows:       paged,
		TotalItems: total,
	}, nil
}

// formatDomainDetailDCNCell renders the datacenter node ID as code. In OCI
// these are opaque strings, so the title spells out what the value is for.
func formatDomainDetailDCNCell(value any) template.HTML {
	nodeID, ok := value.(string)
	if !ok || nodeID == "" {
		return template.HTML("-")
	}
	return template.HTML(fmt.Sprintf(`<span nve-text="code sm" title="Datacenter node ID (the node argument for runbooks/REPL commands)">%s</span>`,
		template.HTMLEscapeString(nodeID)))
}

// formatDomainDetailProdReadyCell says whether the selected pipeline has
// cleared a node for production, is still testing it, or has stopped it; a dash
// means the pipeline has never seen the node.
func formatDomainDetailProdReadyCell(value any) template.HTML {
	cell, ok := value.(domainDetailProdReady)
	if !ok || cell.LastPipelineTransition == nil {
		return template.HTML("-")
	}
	return template.HTML(domainDetailProdReadyBadge(cell.Hostname, cell.PipelineName, *cell.LastPipelineTransition))
}

// domainDetailProdReadyBadge renders the verdict and the toggletip explaining
// how the pipeline reached it. Every verdict opens it: "what cleared this
// node?" is as reasonable a question as "why is this one held back?", and a
// graduated node's handoff is the audit trail for returning it to production.
func domainDetailProdReadyBadge(hostname, pipelineName string, transition pipeline.NodeLastTransition) string {
	badge := formatProdReadyBadge(string(transition.ProdReadiness()))
	tipID := template.HTMLEscapeString("domain-node-pipeline-" + hostname)
	transitionLabel := domainPipelineLabel(string(transition.TransitionType), touchlessLogTransitionMetadata)
	phaseLabel := domainPipelineLabel(string(transition.CurrentPhase), touchlessLogPhaseMetadata)
	reasonCodeLabel := domainPipelineLabel(string(transition.ReasonCode), touchlessLogReasonCodeMetadata)
	reason := "No additional reason recorded"
	if transition.Reason != nil && strings.TrimSpace(*transition.Reason) != "" {
		reason = *transition.Reason
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<nve-toggletip id="%s" position="bottom" closable arrow style="--width: 420px; --padding: var(--nve-ref-space-md)"><div nve-layout="column gap:sm">`, tipID)
	fmt.Fprintf(&b, `<span nve-text="body sm medium" style="padding-right: var(--nve-ref-space-xl)">Node status in the %s pipeline</span>`, template.HTMLEscapeString(pipelineName))
	b.WriteString(`<div nve-layout="column gap:xs">`)
	b.WriteString(domainDetailPipelineDetailRow("Last transition", transitionLabel))
	b.WriteString(domainDetailPipelineDetailRow("Current state", phaseLabel+" · "+pipelinePhaseStatusLabel(transition.CurrentPhaseStatus)))
	b.WriteString(domainDetailPipelineDetailRow("Reason code", reasonCodeLabel))
	b.WriteString(domainDetailPipelineDetailRow("Reason", reason))
	b.WriteString(`<span nve-layout="row gap:sm" style="align-items: baseline"><span nve-text="label sm" style="min-width: 112px">Recorded</span>`)
	if transition.CreatedAt.IsZero() {
		b.WriteString(`<span nve-text="body sm">Unknown</span>`)
	} else {
		b.WriteString(string(htmlutil.RenderTime(transition.CreatedAt)))
	}
	b.WriteString(`</span></div></div></nve-toggletip>`)
	fmt.Fprintf(&b, `<nve-button popovertarget="%s" aria-label="Show %s pipeline status for %s" container="flat" size="sm" nve-layout="align:left"><span nve-layout="row gap:xs" style="align-items: center; cursor: pointer">%s<nve-icon name="caret" direction="down" size="sm"></nve-icon></span></nve-button>`,
		tipID, template.HTMLEscapeString(pipelineName), template.HTMLEscapeString(hostname), badge)
	return b.String()
}

func domainDetailPipelineDetailRow(label, value string) string {
	return fmt.Sprintf(`<span nve-layout="row gap:sm" style="align-items: baseline"><span nve-text="label sm" style="min-width: 112px">%s</span><span nve-text="body sm">%s</span></span>`,
		template.HTMLEscapeString(label), template.HTMLEscapeString(value))
}

func domainPipelineLabel(value string, metadataByValue map[string]touchlessLogEnumMetadata) string {
	if metadata, ok := metadataByValue[value]; ok {
		return metadata.optionLabel
	}
	if value == "" {
		return "Unknown"
	}
	return value
}

func pipelinePhaseStatusLabel(status pipeline.PhaseStatusType) string {
	return strings.ToLower(strings.ReplaceAll(string(status), "_", " "))
}

// formatDomainDetailPhaseCell renders one node's runs for a phase. No runs is
// a plain dash. Every cell with runs uses the same trigger — latest status
// badge, attempt count, caret — opening a toggletip that lists each attempt
// with its date and run link; single-run cells keep the identical trigger
// (just ×1) so every cell reads and aligns the same way. The count turns
// failure-colored when an earlier attempt failed, flagging churn on
// otherwise-green cells.
func formatDomainDetailPhaseCell(value any) template.HTML {
	cell, ok := value.(domainDetailPhaseCell)
	if !ok {
		return template.HTML("-")
	}
	if len(cell.runs) == 0 {
		return template.HTML(phaseCellNone)
	}
	latest := cell.runs[0]

	// Unique per page: after topology dedup a hostname belongs to exactly one
	// domain, so host+phase identifies the cell.
	// The phase is escaped: a manual view's phase is a recorded name, which may
	// hold a space an element ID cannot
	tipID := template.HTMLEscapeString(fmt.Sprintf("domain-phase-runs-%s-%s", cell.hostname, url.PathEscape(string(cell.phase))))
	var b strings.Builder
	fmt.Fprintf(&b, `<nve-toggletip id="%s" position="bottom" closable arrow style="--width: 340px; --padding: var(--nve-ref-space-md)"><div nve-layout="column gap:sm">`, tipID)
	// Title row keeps the top-right clear for the toggletip's close button.
	plural := "s"
	if len(cell.runs) == 1 {
		plural = ""
	}
	fmt.Fprintf(&b, `<span nve-text="body sm medium" style="padding-right: var(--nve-ref-space-xl)">%d %s run%s</span>`, len(cell.runs), template.HTMLEscapeString(string(cell.phase)), plural)
	b.WriteString(`<div nve-layout="column gap:sm">`)
	for _, run := range cell.runs {
		b.WriteString(`<span nve-layout="row gap:lg" style="align-items: center; justify-content: space-between">`)
		b.WriteString(domainRunBadge(run))
		b.WriteString(`<span nve-layout="row gap:sm" style="align-items: center">`)
		fmt.Fprintf(&b, `<span nve-text="body sm">%s</span>`,
			template.HTMLEscapeString(domainRunLabel(run)))
		b.WriteString(domainRunAge(run))
		b.WriteString(domainRunLink(run, "view run"))
		b.WriteString(`</span></span>`)
	}
	b.WriteString(`</div></div></nve-toggletip>`)

	countStyle := ""
	if slices.ContainsFunc(cell.runs[1:], func(r domainHostRun) bool { return r.Status == history.EventTypeFailed }) {
		// A pass that took failed attempts to get there is churn worth spotting
		// at a glance, not just inside the toggletip.
		countStyle = ` style="color: var(--nve-sys-status-failed-color)"`
	}
	// align:left flushes the trigger's content to the column's left edge; a
	// flat button otherwise centers it. cursor:pointer sits on this wrapper so
	// the badge, count, and caret inherit it — nve-button only sets the cursor
	// on its internal shadow element, which slotted content does not inherit.
	fmt.Fprintf(&b, `<nve-button popovertarget="%s" container="flat" size="sm" nve-layout="align:left"><span nve-layout="row gap:xs" style="align-items: center; cursor: pointer">`, tipID)
	fmt.Fprintf(&b, `<nve-badge status="%s">%s</nve-badge>`,
		statusForEventType(latest.Status).BadgeStatus, template.HTMLEscapeString(statusForEventType(latest.Status).Name))
	fmt.Fprintf(&b, `<span nve-text="body sm medium"%s>×%d</span>`, countStyle, len(cell.runs))
	b.WriteString(`<nve-icon name="caret" direction="down" size="sm"></nve-icon></span></nve-button>`)
	return template.HTML(b.String())
}

// domainRunLabel names a run in the toggletip list so attempts that rolled up
// into one phase stay tellable apart. The test kind alone cannot do that: v2
// and v3 sequence runs share a kind and differ only by script, while WLST
// workloads share a script and differ only by kind — so the label carries
// both, dropping whichever half is missing or boilerplate.
func domainRunLabel(run domainHostRun) string {
	script := domainRunScript(run.WorkflowID)
	kind := strings.TrimPrefix(run.TestKind, ScreenTestEntrypointPrefix)
	// Boilerplate kinds: "screentest_sequence" repeats what the script name
	// says, and the workload prefix repeats the phase.
	kind = strings.TrimPrefix(kind, "workload_screen_test_")
	if kind == "screentest_sequence" {
		kind = "sequence"
	}
	if script == "" {
		return kind
	}
	return script + " · " + kind
}

// domainRunScript extracts the producing script from a phase-runner workflow
// ID (screentest-validation-<script>.star-<entrypoint>-...; see
// computePhaseWorkflowId). IDs that were length-capped into a hash, or minted
// by other orchestrators, do not carry the script and yield "".
func domainRunScript(workflowID string) string {
	rest, ok := strings.CutPrefix(workflowID, "screentest-validation-")
	if !ok {
		return ""
	}
	script, _, ok := strings.Cut(rest, ".star-")
	if !ok {
		return ""
	}
	return script
}

// domainRunBadge renders a run's status as a plain badge. The evidence link is
// a separate labeled text link (domainRunLink) — a badge does not read as
// clickable, so making it the link hides the way out to the run.
func domainRunBadge(run domainHostRun) string {
	return fmt.Sprintf(`<nve-badge status="%s">%s</nve-badge>`,
		statusForEventType(run.Status).BadgeStatus, template.HTMLEscapeString(statusForEventType(run.Status).Name))
}

// domainRunLink is the explicit link out to the run's status page, keyed on
// the orchestration workflow — the only ID that page resolves. No link when
// the run's orchestration recorded no events (a phase-runner ID would 404).
func domainRunLink(run domainHostRun, label string) string {
	if run.StatusWorkflowID == "" {
		return ""
	}
	return fmt.Sprintf(`<a nve-text="link" href="/screen-test/status/%s">%s</a>`,
		url.PathEscape(run.StatusWorkflowID), template.HTMLEscapeString(label))
}

// domainRunAge renders when a run happened, in the same time widget as the
// summary's Last Activity column so the two read consistently.
func domainRunAge(run domainHostRun) string {
	if run.OccurredAt.IsZero() {
		return ""
	}
	return fmt.Sprintf(`<span nve-text="body sm">%s</span>`, htmlutil.RenderTime(run.OccurredAt))
}
