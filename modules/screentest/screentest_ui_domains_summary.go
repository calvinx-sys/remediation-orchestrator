// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/domainnotes"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

// domainSummaryPhaseColumn is one phase column the domain summary and domain
// detail pages render, plus whether it should start collapsed.
type domainSummaryPhaseColumn struct {
	Phase           pipeline.PhaseType
	HiddenByDefault bool
}

// domainSummaryPhaseColumns returns the ordered phase columns the domain
// summary and domain detail pages render, memoized: the underlying registry
// (pipeline.RegisteredPipelines() and each scope's registered phases) is a
// fixed catalog with no runtime inputs, so a lookup failure is a
// program-construction bug -- catalog.go and phases.go disagree -- not a
// condition that can change between calls or resolve itself. Computing it
// once and caching the result (error included) avoids repeating this on
// every request, including the hot table-refresh paths that recompute it on
// every sort/filter/paginate.
var domainSummaryPhaseColumns = sync.OnceValues(computeDomainSummaryPhaseColumns)

func domainSummaryPhaseColumnsForView(view screenTestResultsView) ([]domainSummaryPhaseColumn, error) {
	spec := view.spec()
	if !spec.IncludesPipelineState {
		return domainSummaryPhaseColumns()
	}
	phases, err := registeredPhaseTypes(spec.Scope)
	if err != nil {
		return nil, err
	}
	columns := make([]domainSummaryPhaseColumn, len(phases))
	for i, phase := range phases {
		columns[i] = domainSummaryPhaseColumn{Phase: phase}
	}
	return columns, nil
}

// computeDomainSummaryPhaseColumns builds the ordered phase columns: the
// touchless-live scope's phases first, in their own registered order, never
// hidden by default. Phases from any other registered pipeline are merged
// in -- each one is inserted immediately after the nearest phase from its own
// scope's list that has already been placed, so a scope's internal
// sequencing (e.g. the spec pipeline's FAST_IN_DOMAIN/FAST_CROSS_DOMAIN running
// before WLST) survives the merge instead of collapsing to "append at the
// end". A phase with no placed predecessor yet in its own scope's walk is
// appended -- best effort, since nothing anchors its position. Deriving the
// scope list from pipeline.RegisteredPipelines(), rather than naming each
// scope here, means a future registered pipeline is picked up automatically;
// if two non-touchless scopes disagree about where a shared new phase
// belongs, whichever scope is processed first (catalog order) wins the
// placement. A phase is hidden by default when its pipeline isn't the
// touchless-live one, since that scope is what these pages primarily report
// on -- unless the touchless pipeline isn't in the catalog at all, in which
// case nothing is hidden by default rather than guessing at a partition.
func computeDomainSummaryPhaseColumns() ([]domainSummaryPhaseColumn, error) {
	registeredPipelines := pipeline.RegisteredPipelines()
	touchlessIdx := slices.IndexFunc(registeredPipelines, func(p pipeline.RegisteredPipeline) bool {
		return p.ID == pipeline.PipelineTouchless
	})
	foundTouchless := touchlessIdx >= 0

	var columns []domainSummaryPhaseColumn
	seenAt := make(map[pipeline.PhaseType]int) // phase -> index in columns

	merge := func(scope pipeline.PipelineScope, hidden bool) error {
		phases, err := registeredPhaseTypes(scope)
		if err != nil {
			return err
		}
		lastIdx := -1 // nearest already-placed phase from this scope's own list, walking forward
		for _, p := range phases {
			if idx, ok := seenAt[p]; ok {
				lastIdx = idx
				continue
			}
			insertAt := len(columns) // no anchor yet -- best effort, append
			if lastIdx >= 0 {
				insertAt = lastIdx + 1
			}
			columns = slices.Insert(columns, insertAt, domainSummaryPhaseColumn{Phase: p, HiddenByDefault: hidden})
			for ph, idx := range seenAt {
				if idx >= insertAt {
					seenAt[ph] = idx + 1
				}
			}
			seenAt[p] = insertAt
			lastIdx = insertAt
		}
		return nil
	}

	if foundTouchless {
		if err := merge(registeredPipelines[touchlessIdx].Scope, false); err != nil {
			return nil, err
		}
	}
	for i, registeredPipeline := range registeredPipelines {
		if i == touchlessIdx {
			continue
		}
		if err := merge(registeredPipeline.Scope, foundTouchless); err != nil {
			return nil, err
		}
	}
	return columns, nil
}

// registeredPhaseTypes returns scope's registered phase names, in order.
func registeredPhaseTypes(scope pipeline.PipelineScope) ([]pipeline.PhaseType, error) {
	registered, err := pipeline.RegisteredPhases(scope)
	if err != nil {
		return nil, fmt.Errorf("domain summary: pipeline scope %s/%s is not registered: %w", scope.ScriptName, scope.EntrypointName, err)
	}
	phases := make([]pipeline.PhaseType, len(registered))
	for i, p := range registered {
		phases[i] = p.Name
	}
	return phases, nil
}

// Domain phase severity ranks sort exceptions before passing domains.
const (
	phaseRankFailed = iota
	phaseRankRunning
	phaseRankPartial
	phaseRankRelaunch
	phaseRankNotStarted
	phaseRankPassed
)

// prodReadyNotStarted is the cell value for a node or domain the touchless
// pipeline has never recorded a transition for. It is not a pipeline.
// ProdReadiness because the pipeline has reached no verdict at all — the
// distinction matters during rollout, when coverage grows rack by rack.
const prodReadyNotStarted = "NOT_STARTED"

const pipelineStatusHeader = "Pipeline Status"

// Prod-ready ranks sort exceptions first, matching the phase columns, and double
// as the domain roll-up order: the worst known node state wins, because a domain
// is ready only when every node the pipeline has seen is ready.
var prodReadyRanks = map[string]int{
	string(pipeline.ProdReadinessNotReady): 0,
	string(pipeline.ProdReadinessTesting):  1,
	string(pipeline.ProdReadinessReady):    2,
	prodReadyNotStarted:                    3,
}

var prodReadyBadges = map[string]struct{ status, label string }{
	string(pipeline.ProdReadinessReady):    {"finished", "ready"},
	string(pipeline.ProdReadinessTesting):  {"running", "testing"},
	string(pipeline.ProdReadinessNotReady): {"failed", "not ready"},
}

// formatProdReadyBadge renders a prod-ready state as a badge. A state the
// pipeline has not reached renders as the table's usual "-" placeholder.
func formatProdReadyBadge(state string) string {
	badge, ok := prodReadyBadges[state]
	if !ok {
		return "-"
	}
	return fmt.Sprintf(`<nve-badge status="%s">%s</nve-badge>`, badge.status, badge.label)
}

func formatDomainProdReadyCell(value any) template.HTML {
	state, ok := value.(string)
	if !ok {
		return template.HTML("-")
	}
	return template.HTML(formatProdReadyBadge(state))
}

// rollUpDomainProdReadiness reduces a domain's node verdicts to one. Nodes the
// pipeline has never seen do not drag the domain down — a half-onboarded domain
// reports on the half it knows about — but a domain with no state at all has
// not started.
func rollUpDomainProdReadiness(hostnames []string, readinessByHostname map[string]pipeline.ProdReadiness) string {
	worst := ""
	for _, hostname := range hostnames {
		readiness, ok := readinessByHostname[hostname]
		if !ok {
			continue
		}
		if worst == "" || prodReadyRanks[string(readiness)] < prodReadyRanks[worst] {
			worst = string(readiness)
		}
	}
	if worst == "" {
		return prodReadyNotStarted
	}
	return worst
}

// screenTestPhaseAliases is the single alias-to-phase table for the summary:
// it covers workflow names recorded as test kinds, the
// phase_name values multi-phase sequence runs record, and the bare test-type
// names in seeded local data (results/seed.go).
var screenTestPhaseAliases = map[string]pipeline.PhaseType{
	"snst_phase":                     pipeline.PhaseSNST,
	"screen_snst_phase":              pipeline.PhaseSNST,
	string(pipeline.PhaseSNST):       pipeline.PhaseSNST,
	"mnst_phase":                     pipeline.PhaseMNST,
	"fast_in_domain_phase":           pipeline.PhaseFastInDomain,
	"screen_fast_in_domain_phase":    pipeline.PhaseFastInDomain,
	"FAST_IN_DOMAIN":                 pipeline.PhaseFastInDomain,
	string(pipeline.PhaseMNST):       pipeline.PhaseMNST,
	"multi_rack_screen_test":         pipeline.PhaseMRST,
	"fast_cross_domain_phase":        pipeline.PhaseFastCrossDomain,
	"screen_fast_cross_domain_phase": pipeline.PhaseFastCrossDomain,
	"FAST_CROSS_DOMAIN":              pipeline.PhaseFastCrossDomain,
	string(pipeline.PhaseMRST):       pipeline.PhaseMRST,
	"wlst_phase":                     pipeline.PhaseWLST,
	"screen_wlst_phase":              pipeline.PhaseWLST,
	string(pipeline.PhaseWLST):       pipeline.PhaseWLST,
}

// equivalentPhases pairs a spec's phase name with the screen.star test it
// runs under another name: NVL72 specs call the fast in-domain and cross-domain
// suites MNST and MRST
var equivalentPhases = map[pipeline.PhaseType]pipeline.PhaseType{
	pipeline.PhaseMNST: pipeline.PhaseFastInDomain,
	pipeline.PhaseMRST: pipeline.PhaseFastCrossDomain,
}

// phaseValueForColumn returns get(phase), falling back to the equivalent
// phase only when the view has no column for it, so a view showing both
// never counts a result twice
func phaseValueForColumn[V any](phase pipeline.PhaseType, columns []domainSummaryPhaseColumn, get func(pipeline.PhaseType) (V, bool)) (V, bool) {
	if v, ok := get(phase); ok {
		return v, true
	}
	equivalent, ok := equivalentPhases[phase]
	if !ok || slices.ContainsFunc(columns, func(c domainSummaryPhaseColumn) bool { return c.Phase == equivalent }) {
		var zero V
		return zero, false
	}
	return get(equivalent)
}

// Dedicated workflows identify their phase by test_kind; multi-phase sequence
// workflows carry it in phase_name. Bookkeeping and unknown phases map to none.
func phaseForEvent(testKind, phaseName string) pipeline.PhaseType {
	workflowName := strings.TrimPrefix(testKind, ScreenTestEntrypointPrefix)
	if phase, ok := screenTestPhaseAliases[workflowName]; ok {
		return phase
	}
	if strings.HasPrefix(workflowName, "workload_screen_test_") {
		return pipeline.PhaseWLST
	}
	if phase, ok := screenTestPhaseAliases[phaseName]; ok {
		return phase
	}
	return pipeline.PhaseNone
}

const (
	phaseCellFail = "fail"
	phaseCellRun  = "run"
	phaseCellPass = "pass"
	phaseCellPart = "part"
	phaseCellCxl  = "cxl"
	phaseCellSkip = "skip"
	phaseCellUnk  = "unk"
	phaseCellNone = "-"
)

// Statuses absent here (part, -) render as plain text.
var phaseCellBadges = map[string]string{
	phaseCellFail: StatusFailed.BadgeStatus,
	phaseCellRun:  StatusRunning.BadgeStatus,
	phaseCellPass: StatusPassed.BadgeStatus,
	phaseCellCxl:  StatusCanceled.BadgeStatus,
	phaseCellSkip: StatusSkipped.BadgeStatus,
	phaseCellUnk:  StatusUnknown.BadgeStatus,
}

// domainPhaseCell is one domain's roll-up for one phase. It keeps the status,
// the counts behind it, and the severity rank the column sorts on, so nothing
// downstream has to read them back out of the display text.
type domainPhaseCell struct {
	Status string
	Count  int
	Total  int
	Rank   int
}

// String renders the cell as display text. The shared table uses it for CSV
// export, so it is the one place the cell's wording is decided.
func (c domainPhaseCell) String() string {
	switch c.Status {
	case phaseCellPass, phaseCellNone:
		return c.Status
	case phaseCellPart:
		return fmt.Sprintf("%s %d/%d", c.Status, c.Count, c.Total)
	default:
		return fmt.Sprintf("%s %d", c.Status, c.Count)
	}
}

// A latest event of UNKNOWN means an attempt ended without a per-node result
// (canceled run or validator failure without attribution) — and may have
// burned the phase's rerun budget — so it gets its own cell rather than
// blending into "-": never-launched nodes contribute no counts at all.
func rollUpDomainPhase(counts map[history.EventType]int, total int) domainPhaseCell {
	switch {
	case total == 0:
		return domainPhaseCell{Status: phaseCellNone, Rank: phaseRankNotStarted}
	case counts[history.EventTypeFailed] > 0:
		return domainPhaseCell{Status: phaseCellFail, Count: counts[history.EventTypeFailed], Rank: phaseRankFailed}
	case counts[history.EventTypeRunning] > 0:
		return domainPhaseCell{Status: phaseCellRun, Count: counts[history.EventTypeRunning], Rank: phaseRankRunning}
	case counts[history.EventTypePassed] == total:
		return domainPhaseCell{Status: phaseCellPass, Count: total, Total: total, Rank: phaseRankPassed}
	case counts[history.EventTypePassed] > 0:
		return domainPhaseCell{Status: phaseCellPart, Count: counts[history.EventTypePassed], Total: total, Rank: phaseRankPartial}
	case counts[history.EventTypeCanceled] > 0:
		return domainPhaseCell{Status: phaseCellCxl, Count: counts[history.EventTypeCanceled], Rank: phaseRankRelaunch}
	case counts[history.EventTypeSkipped] > 0:
		return domainPhaseCell{Status: phaseCellSkip, Count: counts[history.EventTypeSkipped], Rank: phaseRankRelaunch}
	case counts[history.EventTypeUnknown] > 0:
		return domainPhaseCell{Status: phaseCellUnk, Count: counts[history.EventTypeUnknown], Rank: phaseRankRelaunch}
	default:
		return domainPhaseCell{Status: phaseCellNone, Rank: phaseRankNotStarted}
	}
}

func formatDomainPhaseCell(value any) template.HTML {
	cell, ok := value.(domainPhaseCell)
	if !ok {
		return template.HTML("-")
	}
	badge := phaseCellBadges[cell.Status]
	if badge == "" {
		return template.HTML(template.HTMLEscapeString(cell.String()))
	}
	return template.HTML(fmt.Sprintf(`<nve-badge status="%s">%s</nve-badge>`, badge, template.HTMLEscapeString(cell.String())))
}

// domainPhaseRank reads a phase column's sort key straight off the row. A cell
// the roll-up never produced sorts with the never-started domains.
func domainPhaseRank(row map[string]any, phase pipeline.PhaseType) int {
	cell, ok := row[strings.ToLower(string(phase))].(domainPhaseCell)
	if !ok {
		return phaseRankNotStarted
	}
	return cell.Rank
}

// formatTimeCell renders an instant, or a dash when there is none. A cell can
// carry no time either by holding a value of another type or by holding the
// zero instant; RenderTime guards neither, and would date a zero to year one.
func formatTimeCell(value any) template.HTML {
	at, ok := value.(time.Time)
	if !ok || at.IsZero() {
		return template.HTML("-")
	}
	return htmlutil.RenderTime(at)
}

type domainIndicatorsCell struct {
	Notifications     pipelineNotificationSummary
	Overrides         []pipeline.PipelineDomainThresholdOverride
	NotificationsPath string
	RackActionsPath   string
	OverridesPath     string
}

func (c domainIndicatorsCell) String() string {
	parts := make([]string, 0, len(c.Overrides)+1)
	for _, indicator := range notificationSummaryIndicators(c.Notifications) {
		parts = append(parts, fmt.Sprintf("%s: %d", indicator.Label, indicator.Count))
	}
	for _, override := range c.Overrides {
		parts = append(parts, fmt.Sprintf("%s override (min %d)", override.Phase, override.MinNodes))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, "; ")
}

func formatDomainIndicatorsCell(value any) template.HTML {
	cell, ok := value.(domainIndicatorsCell)
	if !ok || (cell.Notifications.totalOpen() == 0 && len(cell.Overrides) == 0) {
		return template.HTML("-")
	}

	var b strings.Builder
	b.WriteString(`<span nve-layout="row gap:xs align:wrap" style="padding: 4px 0">`)
	for _, indicator := range notificationSummaryIndicators(cell.Notifications) {
		path := cell.NotificationsPath
		if indicator.Label == "Rack actions" {
			path = cell.RackActionsPath
		}
		content := template.HTML(fmt.Sprintf(`<nve-badge color="%s"><nve-icon slot="prefix-icon" name="exclamation-triangle" aria-hidden="true"></nve-icon>%s: %d</nve-badge>`, indicator.Color, indicator.Label, indicator.Count))
		b.WriteString(string(formatTopologyIndicatorAction(path, indicator.Description, content)))
	}
	for _, override := range cell.Overrides {
		title := fmt.Sprintf("%s threshold override: minimum %d nodes", override.Phase, override.MinNodes)
		content := template.HTML(fmt.Sprintf(`<nve-badge color="gray-slate">%s · %d</nve-badge>`,
			template.HTMLEscapeString(string(override.Phase)), override.MinNodes))
		b.WriteString(string(formatTopologyIndicatorAction(cell.OverridesPath, title, content)))
	}
	b.WriteString(`</span>`)
	return template.HTML(b.String())
}

func formatTopologyIndicatorAction(path, title string, content template.HTML) template.HTML {
	// Keep each action's hit area on its badge, and preserve tenant context
	// through the same navigation helper used by other programmatic links.
	return template.HTML(fmt.Sprintf(`<nve-button container="inline" size="sm" type="button" role="button" title="%s" data-topology-indicator-url="%s"><span style="pointer-events: none">%s</span></nve-button>`, template.HTMLEscapeString(title), template.HTMLEscapeString(path), content))
}

func domainIndicatorCount(value any) int {
	cell, ok := value.(domainIndicatorsCell)
	if !ok {
		return 0
	}
	// Overrides are not open notification actions.
	return cell.Notifications.totalOpen()
}

func domainDetailPath(row any) string {
	fields, ok := row.(map[string]any)
	if !ok {
		return ""
	}
	domain, _ := fields["domain"].(string)
	if domain == "" {
		return ""
	}
	return resultsViewPath("/screen-test/domain/"+url.PathEscape(domain), rowResultsView(fields), rowShowsPreResetRuns(fields))
}

// domainDetailHref builds a domain column's link for the tenant the page was
// rendered for, so the detail page opens in that tenant however the link is
// followed. The indicator buttons beside it navigate through the shared JS
// helper, which scopes them at click time instead.
func domainDetailHref(tenantID string) htmlutil.HrefFormatter {
	return func(row any) string {
		path := domainDetailPath(row)
		if path == "" {
			return ""
		}
		return tenantScopedPath(path, tenantID)
	}
}

// domainClearedNodesCell keeps the count and hostlist together because they are
// two representations of the same pipeline-cleared node set.
type domainClearedNodesCell struct {
	Cleared  int
	Total    int
	Hostlist string
}

// formatDomainClearedNodesCell keeps the count visible while the hostlist
// truncates; the shared table exposes the full hostlist through its toggletip.
func formatDomainClearedNodesCell(value any) template.HTML {
	cell, ok := value.(domainClearedNodesCell)
	if !ok {
		return template.HTML("-")
	}
	cleared := strconv.Itoa(cell.Cleared)
	padded := strings.Repeat("&nbsp;", max(0, 2-len(cleared))) + cleared
	fraction := fmt.Sprintf(`<span nve-text="code sm" style="flex: 0 0 auto">%s/%d</span>`, padded, cell.Total)
	if cell.Hostlist == "" {
		return template.HTML(fraction)
	}
	return template.HTML(fmt.Sprintf(
		`<span nve-layout="row gap:sm align:vertical-center" style="min-width: 0">%s<span nve-text="code sm truncate" style="min-width: 0">%s</span></span>`,
		fraction, template.HTMLEscapeString(cell.Hostlist)))
}

// clearedNodesCount extracts the cleared count for numeric sorting. A missing
// combined cell returns -1, which sorts before valid counts ascending and after
// them descending.
func clearedNodesCount(row map[string]any) int {
	cell, ok := row["healthy"].(domainClearedNodesCell)
	if !ok {
		return -1
	}
	return cell.Cleared
}

// copyDomainClearedNodesCell exposes only the hostlist to the copy button; the
// fraction remains visible and is not part of a Slurm node list.
func copyDomainClearedNodesCell(value any) string {
	if cell, ok := value.(domainClearedNodesCell); ok {
		return cell.Hostlist
	}
	return ""
}

// domainNoteCell carries a domain's shared note into the table so the Notes
// column can render the current text and open the editor keyed on the domain.
type domainNoteCell struct {
	Domain string
	Note   string
}

// editDomainNoteJS is the click handler that opens the note editor for a domain.
// strconv.Quote yields a safe double-quoted JS string literal; callers placing
// it in raw HTML must additionally HTML-escape it.
func editDomainNoteJS(domain string) string {
	return fmt.Sprintf("editDomainNote(%s)", strconv.Quote(domain))
}

// formatDomainNoteCell renders the Notes column: the full note as clickable,
// wrapping text (line breaks preserved) or an "Add note" affordance when empty.
// Clicking opens the same editor as the row's overflow "Edit note" action, which
// is where the last-edited-by/at attribution is shown.
func formatDomainNoteCell(value any) template.HTML {
	cell, ok := value.(domainNoteCell)
	if !ok {
		return template.HTML("-")
	}
	onclick := template.HTMLEscapeString(editDomainNoteJS(cell.Domain))
	if strings.TrimSpace(cell.Note) == "" {
		return template.HTML(fmt.Sprintf(
			`<a role="button" tabindex="0" style="cursor: pointer" onclick="%s" nve-text="body sm">Add note</a>`,
			onclick))
	}
	return template.HTML(fmt.Sprintf(
		`<a role="button" tabindex="0" style="cursor: pointer; white-space: pre-wrap; overflow-wrap: anywhere" onclick="%s">%s</a>`,
		onclick, template.HTMLEscapeString(cell.Note)))
}

func (m *Module) handleDomainsSummary(w http.ResponseWriter, r *http.Request) {
	tenantCtx := tenant.FromContext(r.Context())
	if tenantCtx != nil && !tenantCtx.TopologyAvailable {
		// Domains come from the topology/rack-naming configuration, so the
		// summary cannot exist without it; mirror the topology page's 404.
		htmlutil.WriteNotFound(w, r, "Topology not available")
		return
	}
	resultsView, err := screenTestResultsViewFromRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	_, includePipelineState := resultsView.pipelineScope()

	fieldFormatters := map[string]htmlutil.FieldFormatter{
		"prod_ready":    formatDomainProdReadyCell,
		"healthy":       formatDomainClearedNodesCell,
		"last_activity": formatTimeCell,
		"notifications": formatDomainIndicatorsCell,
	}
	columns := []htmlutil.Column{
		{
			ID:                "domain",
			Header:            "Domain",
			Filterable:        true,
			FilterDescription: "Supports SLURM syntax, e.g. domain[001-003]",
			Sortable:          true,
			Width:             "120px",
			// The domain detail page holds the per-node drill-down the phase
			// cells roll up.
			Href: domainDetailHref(tenant.IdentifierFromContext(r.Context())),
		},
		{ID: "in_cluster", Header: "In Cluster", Sortable: true, Filterable: true, FilterType: "select", EnumOptions: map[string]string{"yes": "yes", "no": "no"}, Width: "160px"},
	}
	if includePipelineState {
		columns = append(columns,
			htmlutil.Column{ID: "prod_ready", Header: pipelineStatusHeader, Sortable: true, Width: "180px"},
			htmlutil.Column{
				// The count and Slurm hostlist describe the same set; keeping them in
				// one cell preserves numeric sorting and the copyable operator value.
				ID:                                   "healthy",
				Header:                               "Cleared Nodes",
				Sortable:                             true,
				Width:                                "280px",
				ShowCopyButtonWithFullContentTooltip: true,
				CopyValue:                            copyDomainClearedNodesCell,
			},
		)
	}
	phaseColumns, err := domainSummaryPhaseColumnsForView(resultsView)
	if err != nil {
		m.logger.Error("failed to get phase columns for domains summary", "error", err)
		htmlutil.WriteInternalServerError(w, r, "failed to get phase columns")
		return
	}
	for _, col := range phaseColumns {
		id := strings.ToLower(string(col.Phase))
		columns = append(columns, htmlutil.Column{ID: id, Header: string(col.Phase), Sortable: true, Width: "100px", HiddenByDefault: col.HiddenByDefault})
		fieldFormatters[id] = formatDomainPhaseCell
	}
	columns = append(columns, htmlutil.Column{ID: "last_activity", Header: "Last Activity", Sortable: true, Width: htmlutil.TimestampColumnWidth})
	columns = append(columns, htmlutil.Column{
		ID: "notifications", Header: "Indicators", Sortable: true, MinWidth: "180px", WrapContent: true,
	})
	columns = append(columns, htmlutil.Column{ID: "notes", Header: "Notes", MinWidth: "240px", WrapContent: true})
	fieldFormatters["notes"] = formatDomainNoteCell

	table, tblErr := htmlutil.NewTable(htmlutil.TableOptions{
		ID:              "screentest-domains-summary-table",
		BasePath:        "/screen-test/domains-summary",
		Columns:         columns,
		FieldFormatters: fieldFormatters,
		DefaultSort:     &htmlutil.SortOption{Column: "domain", Direction: htmlutil.SortDesc},
		ExtraFilterParams: []string{
			screenTestPipelineQueryParam,
			showPreResetRunsParam,
		},
		RowContextMenuActions: []htmlutil.RowAction{{
			IconName: "edit",
			Label:    "Edit note",
			OnClick: func(row any) template.JS {
				fields, ok := row.(map[string]any)
				if !ok {
					return ""
				}
				domain, _ := fields["domain"].(string)
				if domain == "" {
					return ""
				}
				return template.JS(editDomainNoteJS(domain))
			},
		}},
	}, htmlutil.FuncDataProvider(m.getDomainsSummaryData))
	if tblErr != nil {
		m.logger.ErrorContext(r.Context(), "failed to create domains summary table", "error", tblErr)
		htmlutil.WriteInternalServerError(w, r, "Failed to create domains summary table")
		return
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		showPreResetRuns := resultsView.showsPreResetRuns(r)
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/screen_test_domains_summary.html", htmlutil.MapPage{
			"Table":            tableHTML,
			"Title":            "Screen Test Domains Summary",
			"ResultsView":      newScreenTestResultsViewSelector(r, resultsView),
			"ShowPreResetRuns": showPreResetRuns,
		})
	}
	m.serveScreenTestResultsPage(w, r, table, pageRenderer)
}

func (m *Module) getDomainsSummaryData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	resultsView, err := screenTestResultsViewFromTableRequest(req)
	if err != nil {
		return htmlutil.TableData{}, err
	}
	hierarchy, err := m.topologyProvider.GetTopologyHierarchyCtx(ctx)
	if err != nil {
		m.logger.Error("failed to get topology hierarchy for domains summary", "error", err)
		return htmlutil.TableData{}, fmt.Errorf("failed to get topology hierarchy")
	}
	if hierarchy == nil || hierarchy.Root() == nil {
		return htmlutil.TableData{}, fmt.Errorf("no topology hierarchy available")
	}

	domainFilter, err := slurmutil.NewNodeListFilter(req.Filters["domain"])
	if err != nil {
		return htmlutil.TableData{}, err
	}
	hostnamesByDomain := make(map[string][]string)
	rackNamesByDomain := make(map[string][]string)
	allHostnames := make([]string, 0)
	// Track active hierarchy membership so departed-domain recovery below cannot
	// reintroduce current hostnames and duplicate their status counts.
	seenHostnames := make(map[string]bool)
	for _, domain := range hierarchy.Root().ChildrenOfType(topology.ScopeTypeDomain) {
		if !domainFilter.Matches(domain.Name) {
			continue
		}
		var hostnames []string
		for _, hostname := range domain.DescendantNodeNames() {
			if isSlurmTopologyPlaceholder(hostname) || seenHostnames[hostname] {
				continue
			}
			seenHostnames[hostname] = true
			hostnames = append(hostnames, hostname)
		}
		if len(hostnames) == 0 {
			continue
		}
		hostnamesByDomain[domain.Name] = hostnames
		rackNamesByDomain[domain.Name] = nil
		for _, rack := range domain.ChildrenOfType(topology.ScopeTypeRack) {
			rackNamesByDomain[domain.Name] = append(rackNamesByDomain[domain.Name], rack.Name)
		}
		allHostnames = append(allHostnames, hostnames...)
	}

	showPreResetRuns := req.Filters[showPreResetRunsParam] == "true"
	historyOptions := topologyHistoryOptions(resultsView, showPreResetRuns)
	inClusterFilter := req.Filters["in_cluster"]
	var departedHostnamesByDomain map[string][]string
	if inClusterFilter != "yes" {
		departedHostnamesByDomain, err = m.departedDomainHostnames(ctx, historyOptions, hostnamesByDomain, seenHostnames, func(domainName string) bool {
			return domainFilter.Matches(domainName)
		})
		if err != nil {
			m.logger.Error("failed to get departed domains for domains summary", "error", err)
			return htmlutil.TableData{}, fmt.Errorf("failed to get departed domains")
		}
	}
	departedDomains := make(map[string]bool, len(departedHostnamesByDomain))
	for domainName, hostnames := range departedHostnamesByDomain {
		departedDomains[domainName] = true
		hostnamesByDomain[domainName] = hostnames
		rackNamesByDomain[domainName] = nil
		allHostnames = append(allHostnames, hostnames...)
	}

	if len(allHostnames) == 0 {
		return htmlutil.TableData{Rows: []any{}, TotalItems: 0}, nil
	}

	rollup, err := m.loadTopologySummaryRollup(ctx, allHostnames, resultsView, historyOptions)
	if err != nil {
		m.logger.Error("failed to load topology rollup for domains summary", "error", err)
		return htmlutil.TableData{}, fmt.Errorf("failed to load domain summary status")
	}

	domainNames := make([]string, 0, len(hostnamesByDomain))
	for domainName := range hostnamesByDomain {
		domainNames = append(domainNames, domainName)
	}
	var notificationCountsByDomain map[string]pipelineNotificationSummary
	if scope, includePipelineState := resultsView.pipelineScope(); includePipelineState {
		notificationCountsByDomain, err = getActivePipelineNotificationSummariesByDomains(ctx, m.pool, scope, rackNamesByDomain)
		if err != nil {
			m.logger.Error("failed to get notification counts for domains summary", "error", err)
			return htmlutil.TableData{}, fmt.Errorf("failed to get domain notification counts")
		}
	}
	overridesByDomain := make(map[string][]pipeline.PipelineDomainThresholdOverride)
	if scope, isPipeline := resultsView.pipelineScope(); isPipeline {
		activeOverrides, overrideErr := pipeline.GetActivePipelineDomainThresholdOverrides(ctx, m.pool, pipeline.GetActivePipelineDomainThresholdOverridesArgs{
			Scope: scope,
		})
		if overrideErr != nil {
			m.logger.Error("failed to get active threshold overrides for domains summary", "error", overrideErr)
			return htmlutil.TableData{}, fmt.Errorf("failed to get active threshold overrides")
		}
		for _, override := range activeOverrides.Overrides {
			overridesByDomain[override.DomainName] = append(overridesByDomain[override.DomainName], override)
		}
	}
	notesByDomain, err := domainnotes.GetForDomains(ctx, m.pool, domainNames)
	if err != nil {
		m.logger.Error("failed to get domain notes for domains summary", "error", err)
		return htmlutil.TableData{}, fmt.Errorf("failed to get domain notes")
	}

	type domainRow struct {
		name         string
		lastActivity time.Time
		row          map[string]any
	}
	// The exact-match select is applied per domain as rows are built so
	// pagination counts only what survives it.
	domainRows := make([]domainRow, 0, len(hostnamesByDomain))
	summaryPhaseColumns, err := domainSummaryPhaseColumnsForView(resultsView)
	if err != nil {
		m.logger.Error("failed to get phase columns for domains summary", "error", err)
		return htmlutil.TableData{}, fmt.Errorf("failed to get phase columns")
	}
	for domainName, hostnames := range hostnamesByDomain {
		inCluster := "yes"
		if departedDomains[domainName] {
			inCluster = "no"
		}
		if inClusterFilter != "" && inCluster != inClusterFilter {
			continue
		}
		row := map[string]any{
			"domain":                     domainName,
			"in_cluster":                 inCluster,
			screenTestPipelineQueryParam: string(resultsView),
			showPreResetRunsParam:        showPreResetRuns,
		}
		row["notifications"] = domainIndicatorsCell{
			Notifications:     notificationCountsByDomain[domainName],
			Overrides:         overridesByDomain[domainName],
			NotificationsPath: domainDetailPath(row) + "&tab=action-notifications",
			// Domain notifications stay domain-only; the rack aggregate opens
			// the rack list, where each rack has its own notification action.
			RackActionsPath: domainDetailPath(row) + "&tab=topology-status",
			OverridesPath:   domainDetailPath(row) + "&tab=threshold-overrides",
		}
		noteCell := domainNoteCell{Domain: domainName}
		if n := notesByDomain[domainName]; n != nil {
			noteCell.Note = n.Note
		}
		row["notes"] = noteCell

		cells := rollup.cells(hostnames, summaryPhaseColumns)
		for _, col := range summaryPhaseColumns {
			row[strings.ToLower(string(col.Phase))] = cells.Phases[col.Phase]
		}
		if _, includePipelineState := resultsView.pipelineScope(); includePipelineState {
			row["prod_ready"] = cells.ProdReady
			row["healthy"] = cells.Healthy
		}
		if !cells.LastActivity.IsZero() {
			row["last_activity"] = cells.LastActivity
		}

		domainRows = append(domainRows, domainRow{name: domainName, lastActivity: cells.LastActivity, row: row})
	}

	dir := 1
	if req.SortDir == htmlutil.SortDesc {
		dir = -1
	}
	slices.SortFunc(domainRows, func(a, b domainRow) int {
		var c int
		switch req.SortColumn {
		case "domain":
			c = cmp.Compare(a.name, b.name)
		case "in_cluster":
			aCell, _ := a.row["in_cluster"].(string)
			bCell, _ := b.row["in_cluster"].(string)
			c = cmp.Compare(aCell, bCell)
		case "prod_ready":
			aState, _ := a.row["prod_ready"].(string)
			bState, _ := b.row["prod_ready"].(string)
			c = cmp.Compare(prodReadyRanks[aState], prodReadyRanks[bState])
		case "healthy":
			c = cmp.Compare(clearedNodesCount(a.row), clearedNodesCount(b.row))
		case "last_activity":
			c = a.lastActivity.Compare(b.lastActivity)
		case "notifications":
			c = cmp.Compare(domainIndicatorCount(a.row[req.SortColumn]), domainIndicatorCount(b.row[req.SortColumn]))
		default:
			phase := pipeline.PhaseType(strings.ToUpper(req.SortColumn))
			c = cmp.Compare(domainPhaseRank(a.row, phase), domainPhaseRank(b.row, phase))
		}
		if c != 0 {
			return c * dir
		}
		return cmp.Compare(a.name, b.name)
	})

	rows := make([]any, len(domainRows))
	for i, dr := range domainRows {
		rows[i] = dr.row
	}
	paged, total := paginateRows(rows, req.Page, req.PageSize)

	return htmlutil.TableData{
		Rows:       paged,
		TotalItems: total,
	}, nil
}

// departedDomainHostnames groups, by domain, the hostnames whose screen test
// history matches options but whose domain has no blocks in the current
// topology. There is no age limit on purpose: on a validation cluster most
// tested domains have already departed, and the In Cluster filter hides them.
func (m *Module) departedDomainHostnames(ctx context.Context, options history.HistoryQueryOptions, hostnamesByDomain map[string][]string, seenHostnames map[string]bool, includeDomain func(domainName string) bool) (map[string][]string, error) {
	hostnameActivities, err := history.GetHostnameLastActivities(ctx, m.pool, options)
	if err != nil {
		return nil, fmt.Errorf("failed to get screen test hostname activity: %w", err)
	}

	departed := make(map[string][]string)
	for _, activity := range hostnameActivities {
		hostname := activity.Hostname
		if seenHostnames[hostname] || isSlurmTopologyPlaceholder(hostname) {
			continue
		}
		domainName, nameErr := m.topologyProvider.GetDomainName(ctx, hostname)
		if nameErr != nil {
			if errors.Is(nameErr, topology.ErrRackNamingNotConfigured) {
				return map[string][]string{}, nil
			}
			// not a miss: the provider failed to answer, so fail the page
			if !errors.Is(nameErr, topology.ErrNoDomainForHostname) {
				return nil, fmt.Errorf("failed to resolve domain for %s: %w", hostname, nameErr)
			}
			// Expected for hosts outside the provider's scheme (mgmt, login).
			continue
		}
		if !includeDomain(domainName) {
			continue
		}
		if _, inTopology := hostnamesByDomain[domainName]; inTopology {
			// stale or reused identity; adding it would inflate the live domain's node total
			continue
		}
		departed[domainName] = append(departed[domainName], hostname)
	}
	for _, hostnames := range departed {
		slices.Sort(hostnames)
	}
	return departed, nil
}

// Slurm pads partially populated topology blocks with synthetic fakeNNNNN
// hostnames. They are topology placeholders, not nodes in the domain.
func isSlurmTopologyPlaceholder(hostname string) bool {
	suffix, ok := strings.CutPrefix(hostname, "fake")
	if !ok || suffix == "" {
		return false
	}
	_, err := strconv.Atoi(suffix)
	return err == nil
}

// pipelineLastTransitionsByHostname resolves the touchless state projection's
// last transition for each supplied node. A missing entry means the pipeline
// has never seen the node (or its state was reset), rather than that it is
// unhealthy.
func (m *Module) pipelineLastTransitionsByHostname(ctx context.Context, scope pipeline.PipelineScope, nodeIDs []string, hostnameByNodeID map[string]string) (map[string]pipeline.NodeLastTransition, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}

	lastTransitions, err := pipeline.GetNodeLastTransitions(ctx, m.pool, pipeline.GetNodeLastTransitionsArgs{
		Scope:             scope,
		DatacenterNodeIDs: nodeIDs,
		// stays false to match the summary's Pipeline Status contract: that
		// column reflects current pipeline state rather than the reset-filtered
		// history view, so hiding pre-reset transitions here would disagree
		// with it
		ApplyResets: false,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get pipeline node states: %w", err)
	}
	lastTransitionByHostname := make(map[string]pipeline.NodeLastTransition, len(lastTransitions))
	for _, nodeTransition := range lastTransitions {
		hostname := hostnameByNodeID[nodeTransition.DatacenterNodeID]
		if hostname == "" {
			continue
		}
		lastTransitionByHostname[hostname] = nodeTransition
	}
	return lastTransitionByHostname, nil
}

// pipelineNodeReadiness reports each node's prod-ready verdict. A hostname
// absent from the result has no pipeline state at all (never seen, or reset),
// which callers distinguish from a verdict: it is what separates "0/N ready"
// from "the pipeline has never seen this domain".
func (m *Module) pipelineNodeReadiness(ctx context.Context, scope pipeline.PipelineScope, nodeIDs []string, hostnameByNodeID map[string]string) (map[string]pipeline.ProdReadiness, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	lastTransitionsByHostname, err := m.pipelineLastTransitionsByHostname(ctx, scope, nodeIDs, hostnameByNodeID)
	if err != nil {
		return nil, err
	}
	readiness := make(map[string]pipeline.ProdReadiness, len(lastTransitionsByHostname))
	for hostname, nodeTransition := range lastTransitionsByHostname {
		readiness[hostname] = nodeTransition.ProdReadiness()
	}
	return readiness, nil
}
