// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

const touchlessLogBasePath = "/screen-test/pipeline/touchless/log"

// Domain Status filter values. "all" is an explicit value (not the blank option) because a
// cleared filter re-applies the server-side default.
const (
	touchlessLogDomainStatusActive   = "active"
	touchlessLogDomainStatusDeparted = "departed"
	touchlessLogDomainStatusAll      = "all"
)

var touchlessLogDomainStatusOptions = map[string]string{
	touchlessLogDomainStatusActive:   "Active",
	touchlessLogDomainStatusDeparted: "Departed",
	touchlessLogDomainStatusAll:      "All",
}

// touchlessLogDefaultVisibilityDays bounds the default "active" view: a row is active when it
// is newer than this, its node is still current in the registry, or its domain has activity
// within it. This is a display default, not retention — nothing is deleted, and the Domain
// Status filter's "all" value shows everything.
const touchlessLogDefaultVisibilityDays = pipeline.NodeActivityWindowDays

// touchlessLogActivityPredicate is the SQL for that activity test, shared by the WHERE filter
// and the domain_status display column -- same definition of "active" as node_live in the
// overview stats (pipeline.NodeActivityPredicateSQL), just evaluated per transition row
// instead of per node_state row.
var touchlessLogActivityPredicate = pipeline.NodeActivityPredicateSQL("t.hostname", "t.domain_name", "t.created_at")

type touchlessLogProvider struct {
	module *Module
}

type touchlessLogRow struct {
	TransitionID   int64     `db:"transition_id"`
	TransitionAt   time.Time `db:"transition_at"`
	Hostname       string    `db:"hostname"`
	DomainName     string    `db:"domain_name"`
	Phase          string    `db:"phase"`
	TransitionType string    `db:"transition_type"`
	ReasonCode     string    `db:"reason_code"`
	Reason         string    `db:"reason"`
	PipelineRunID  string    `db:"pipeline_run_id"`
	DomainStatus   string    `db:"domain_status"`
	IsMissing      bool      `db:"is_missing"`
}

func (r touchlessLogRow) tableRow() map[string]any {
	return map[string]any{
		"transition_id":   r.TransitionID,
		"transition_at":   r.TransitionAt,
		"hostname":        r.Hostname,
		"domain_name":     r.DomainName,
		"phase":           r.Phase,
		"transition_type": r.TransitionType,
		"reason_code":     r.ReasonCode,
		"reason":          r.Reason,
		"pipeline_run_id": r.PipelineRunID,
		"domain_status":   r.DomainStatus,
		"is_missing":      r.IsMissing,
	}
}

type touchlessLogSQLParts struct {
	whereSQL string
	args     pgx.NamedArgs
	orderSQL string
	groupSQL string
	// latestOnly collapses to one row per hostname (the most recent transition) instead of
	// every matching row -- a hostname can accumulate hundreds of transitions over its history.
	latestOnly bool
	// domainStatusSQL is the SELECT expression for the domain_status column. When the Domain
	// Status filter is active/departed the label of every matching row is implied by the WHERE
	// clause, so it is projected as a constant and the activity predicate is evaluated exactly
	// once per row; the CASE form only runs in the unfiltered shapes, and only on page rows.
	domainStatusSQL string
	// isMissingSQL is the SELECT expression for the is_missing column: whether the hostname is
	// in the live-computed missing set (see pipeline.GetPhaseActivityInfo).
	isMissingSQL string
}

type touchlessLogEnumMetadata struct {
	optionLabel string
	badgeColor  string
}

var touchlessLogColumnExpressions = map[string]string{
	"transition_id":   "t.id",
	"transition_at":   "t.created_at",
	"hostname":        "COALESCE(t.hostname, '')",
	"domain_name":     "COALESCE(t.domain_name, '')",
	"phase":           "t.phase::text",
	"transition_type": "t.transition_type::text",
	"reason_code":     "t.reason_code::text",
	"reason":          "COALESCE(t.reason, '')",
	"pipeline_run_id": "COALESCE(t.pipeline_run_id::text, '')",
}

// Labels and badge colors stay in the UI layer because they are presentation
// choices for this table; pipeline owns durable enum values and validation.
var touchlessLogPhaseMetadata = map[string]touchlessLogEnumMetadata{
	string(pipeline.PhaseSNST): {optionLabel: "SNST", badgeColor: "blue-cobalt"},
	string(pipeline.PhaseMNST): {optionLabel: "MNST", badgeColor: "purple-violet"},
	string(pipeline.PhaseMRST): {optionLabel: "MRST", badgeColor: "teal-cyan"},
	string(pipeline.PhaseWLST): {optionLabel: "WLST", badgeColor: "green-grass"},
	string(pipeline.PhaseNone): {optionLabel: "None", badgeColor: "gray-slate"},
}

var touchlessLogTransitionMetadata = map[string]touchlessLogEnumMetadata{
	string(pipeline.NodeTransitionMovedToNextPhaseReservation): {optionLabel: "Moved to Phase Reservation", badgeColor: "teal-cyan"},
	string(pipeline.NodeTransitionPhaseStarted):                {optionLabel: "Phase Started", badgeColor: "blue-cobalt"},
	string(pipeline.NodeTransitionPhasePassed):                 {optionLabel: "Phase Passed", badgeColor: "green-grass"},
	string(pipeline.NodeTransitionPhaseFailed):                 {optionLabel: "Phase Failed", badgeColor: "red-cardinal"},
	string(pipeline.NodeTransitionPhaseErrored):                {optionLabel: "Phase Errored", badgeColor: "orange-pumpkin"},
	string(pipeline.NodeTransitionPhaseSkipped):                {optionLabel: "Phase Skipped", badgeColor: "yellow-amber"},
	string(pipeline.NodeTransitionPhaseCanceled):               {optionLabel: "Phase Canceled", badgeColor: "gray-slate"},
	string(pipeline.NodeTransitionExcluded):                    {optionLabel: "Excluded", badgeColor: "yellow-amber"},
	string(pipeline.NodeTransitionRoutedToBreakfix):            {optionLabel: "Routed to Breakfix", badgeColor: "orange-pumpkin"},
	string(pipeline.NodeTransitionRoutedToUnhealthy):           {optionLabel: "Routed to Unhealthy", badgeColor: "red-cardinal"},
	string(pipeline.NodeTransitionMovedToHealthy):              {optionLabel: "Moved to Healthy", badgeColor: "green-grass"},
	string(pipeline.NodeTransitionReset):                       {optionLabel: "Reset", badgeColor: "purple-plum"},
}

var touchlessLogReasonCodeMetadata = map[string]touchlessLogEnumMetadata{
	string(pipeline.ReasonCodeNone):               {optionLabel: "None", badgeColor: "gray-slate"},
	string(pipeline.ReasonCodeSlurmUnhealthy):     {optionLabel: "Slurm Unhealthy", badgeColor: "red-cardinal"},
	string(pipeline.ReasonCodeNodeLocked):         {optionLabel: "Node Locked", badgeColor: "purple-plum"},
	string(pipeline.ReasonCodeNodeNotEligible):    {optionLabel: "Node Not Eligible", badgeColor: "yellow-amber"},
	string(pipeline.ReasonCodeFailureCapExceeded): {optionLabel: "Failure Cap Exceeded", badgeColor: "orange-pumpkin"},
}

var (
	touchlessLogTransitionOptions = touchlessLogEnumOptions(touchlessLogTransitionMetadata)
	touchlessLogReasonCodeOptions = touchlessLogEnumOptions(touchlessLogReasonCodeMetadata)
)

var touchlessLogIsMissingOptions = map[string]string{"true": "Yes"}

func touchlessLogIsMissingBadge(value any) template.HTML {
	if missing, _ := value.(bool); missing {
		return template.HTML(`<nve-badge color="red-cardinal">Yes</nve-badge>`)
	}
	return template.HTML("-")
}

// touchlessLogLatestOnlyKey carries the latest_only query param through context -- it's a view
// mode, not a filter, so it doesn't belong in htmlutil.TableRequest's generic filter/group-by
// machinery. DataProvider methods only receive (ctx, TableRequest), not the raw *http.Request.
type touchlessLogLatestOnlyKey struct{}

func withTouchlessLogLatestOnly(ctx context.Context, latestOnly bool) context.Context {
	return context.WithValue(ctx, touchlessLogLatestOnlyKey{}, latestOnly)
}

func touchlessLogLatestOnlyFromContext(ctx context.Context) bool {
	latestOnly, _ := ctx.Value(touchlessLogLatestOnlyKey{}).(bool)
	return latestOnly
}

func (m *Module) handleTouchlessPipelineLog(w http.ResponseWriter, r *http.Request) {
	// the page and its table requests share this route. Only a pipeline records
	// transitions, so a manual view would show an empty log under a selector
	// naming a pipeline, which reads as that pipeline having none
	if view := r.URL.Query().Get(screenTestResultsViewParam); view != "" {
		http.Error(w, fmt.Sprintf("%s: the touchless log shows one pipeline's transitions and has no %s=%s view; choose a pipeline", errUnknownResultsView, screenTestResultsViewParam, view), http.StatusBadRequest)
		return
	}
	// resolved here to refuse an unknown pipeline before the page renders and
	// to build the selector; the table resolves it again per data request
	resultsView, ok := m.screenTestResultsViewFromRequest(w, r)
	if !ok {
		return
	}
	table, err := m.createTouchlessPipelineLogTable(touchlessLogPhaseOptions(resultsView))
	if err != nil {
		m.logger.Error("failed to create touchless log table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "failed to create touchless log table")
		return
	}
	r = r.WithContext(withTouchlessLogLatestOnly(r.Context(), r.URL.Query().Get("latest_only") == "true"))

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/screen_test_touchless_log.html", htmlutil.MapPage{
			"Title":           "Touchless Log",
			"PageDescription": "Pipeline transition history",
			"Table":           tableHTML,
			"ResultsView":     newTouchlessLogViewSelector(r, resultsView),
		})
	}
	m.serveScreenTestResultsPage(w, r, table, pageRenderer)
}

// newTouchlessLogViewSelector is the results view selector worded for
// transitions. It leaves out the manual view, which never has any because only
// a pipeline records transitions, and a pipeline's transitions have no resets
// to hide
func newTouchlessLogViewSelector(r *http.Request, view screenTestResultsView) screenTestResultsViewSelector {
	selector := newScreenTestResultsViewSelector(r, view)
	selector.Choices = slices.DeleteFunc(selector.Choices, func(choice screenTestResultsViewChoice) bool {
		return choice.Manual
	})
	for i := range selector.Choices {
		selector.Choices[i].Help = fmt.Sprintf("Node transitions the %s pipeline recorded.", selector.Choices[i].Label)
	}
	selector.Description = "No pipeline is registered for this tenant, and only a pipeline records transitions."
	if view.selected != nil {
		selector.Description = fmt.Sprintf("Showing %s pipeline transitions.", view.selected.Name)
	}
	selector.SupportsResetHistory = false
	return selector
}

// touchlessLogPhaseOptions offers the phases of the selected pipeline's
// registered spec, which the view read when it resolved, and None, the phase a
// reset records. A phase the metadata labels keeps that label; any other spec
// phase is offered by its name
func touchlessLogPhaseOptions(view screenTestResultsView) map[string]string {
	none := string(pipeline.PhaseNone)
	options := map[string]string{none: touchlessLogPhaseMetadata[none].optionLabel}
	for _, column := range view.specColumns {
		phase := string(column.Phase)
		options[phase] = phase
		if metadata, ok := touchlessLogPhaseMetadata[phase]; ok {
			options[phase] = metadata.optionLabel
		}
	}
	return options
}

func (m *Module) createTouchlessPipelineLogTable(phaseOptions map[string]string) (*htmlutil.Table, error) {
	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:       "screentest-touchless-log-table",
		BasePath: touchlessLogBasePath,
		Columns: []htmlutil.Column{
			{ID: "transition_at", Header: "Transition At", Field: "TransitionAt", Sortable: true, Width: htmlutil.TimestampColumnWidth, MinWidth: htmlutil.TimestampColumnWidth},
			{ID: "hostname", Header: "Hostname", Field: "Hostname", Filterable: true, FilterType: "text", FilterDescription: "exact hostname, comma-separated for multiple", Groupable: true, Width: "140px", MinWidth: "140px", WrapContent: true, ShowInlineFilterButton: true},
			{ID: "domain_name", Header: "Domain", Field: "DomainName", Filterable: true, FilterType: "text", FilterDescription: htmlutil.RegexFilterDescription, Groupable: true, Width: "120px", MinWidth: "120px", WrapContent: true, ShowInlineFilterButton: true},
			{ID: "phase", Header: "Phase", Field: "Phase", Sortable: true, Filterable: true, FilterType: "select", EnumOptions: phaseOptions, Groupable: true, Width: "165px", MinWidth: "165px", WrapContent: true},
			{ID: "transition_type", Header: "Type", Field: "TransitionType", Sortable: true, Filterable: true, FilterType: "select", EnumOptions: touchlessLogTransitionOptions, Groupable: true, GroupByLabel: "Type", Width: "240px", MinWidth: "240px", WrapContent: true},
			{ID: "reason_code", Header: "Reason Code", Field: "ReasonCode", Filterable: true, FilterType: "select", EnumOptions: touchlessLogReasonCodeOptions, Groupable: true, Width: "240px", MinWidth: "240px", WrapContent: true},
			{ID: "reason", Header: "Reason", Field: "Reason", Sortable: true, Filterable: true, FilterType: "text", FilterDescription: htmlutil.RegexFilterDescription, MinWidth: "240px", WrapContent: true},
			{ID: "pipeline_run_id", Header: "Pipeline Run", Field: "PipelineRunID", Sortable: true, Filterable: true, FilterType: "text", FilterDescription: htmlutil.RegexFilterDescription, Width: "170px", MinWidth: "170px"},
			{ID: "domain_status", Header: "Domain Status", Field: "DomainStatus", Filterable: true, FilterType: "select", EnumOptions: touchlessLogDomainStatusOptions, DefaultFilterValue: touchlessLogDomainStatusActive, FilterDescription: "default: active — recent activity or node still in the cluster; hostname/domain searches ignore this", HiddenByDefault: true, Width: "120px", MinWidth: "120px"},
			{ID: "is_missing", Header: "Missing", Field: "IsMissing", Filterable: true, FilterType: "select", EnumOptions: touchlessLogIsMissingOptions, FilterDescription: "left its live slurm reservation without the pipeline observing the move", HiddenByDefault: true, Width: "100px", MinWidth: "100px"},
		},
		DefaultSort:       &htmlutil.SortOption{Column: "transition_at", Direction: htmlutil.SortDesc},
		ExtraFilterParams: []string{screenTestPipelineQueryParam},
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			"transition_at":   touchlessLogTime,
			"phase":           func(value any) template.HTML { return touchlessLogBadge(value, touchlessLogPhaseMetadata) },
			"transition_type": func(value any) template.HTML { return touchlessLogBadge(value, touchlessLogTransitionMetadata) },
			"reason_code":     func(value any) template.HTML { return touchlessLogBadge(value, touchlessLogReasonCodeMetadata) },
			"is_missing":      touchlessLogIsMissingBadge,
		},
	}, &touchlessLogProvider{module: m})
}

func touchlessLogEnumOptions(metadataByValue map[string]touchlessLogEnumMetadata) map[string]string {
	options := make(map[string]string, len(metadataByValue))
	for value, metadata := range metadataByValue {
		options[value] = metadata.optionLabel
	}
	return options
}

func touchlessLogTime(value any) template.HTML {
	t, ok := value.(time.Time)
	if !ok {
		return template.HTML(template.HTMLEscapeString(fmt.Sprint(value)))
	}
	return htmlutil.RenderTime(t)
}

func touchlessLogBadge(value any, metadataByValue map[string]touchlessLogEnumMetadata) template.HTML {
	label := strings.TrimSpace(fmt.Sprint(value))
	if label == "" {
		return template.HTML("-")
	}
	color := metadataByValue[label].badgeColor
	if color == "" {
		color = "gray-slate"
	}
	return template.HTML(fmt.Sprintf(
		`<nve-badge color="%s">%s</nve-badge>`,
		template.HTMLEscapeString(color),
		template.HTMLEscapeString(label),
	))
}

// pipelineScope is the scope of the pipeline whose transitions the request
// asks for, by the same rule the results views resolve theirs. A tenant with no
// registered pipeline has none: only a pipeline records transitions
func (p *touchlessLogProvider) pipelineScope(ctx context.Context, req htmlutil.TableRequest) (pipeline.PipelineScope, bool, error) {
	view, err := p.module.resolveScreenTestResultsView(ctx, req.Filters[screenTestPipelineQueryParam], "")
	if err != nil {
		return pipeline.PipelineScope{}, false, err
	}
	scope, ok := view.pipelineScope()
	return scope, ok, nil
}

func (p *touchlessLogProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	scope, ok, err := p.pipelineScope(ctx, req)
	if err != nil || !ok {
		return htmlutil.TableData{}, err
	}
	parts, err := touchlessLogSQL(ctx, req, p.module, scope)
	if err != nil {
		return htmlutil.TableData{}, err
	}

	countExpr := "COUNT(*)"
	if parts.latestOnly {
		countExpr = "COUNT(DISTINCT t.hostname)"
	}
	var total int
	countErr := p.module.pool.QueryRow(ctx, "SELECT "+countExpr+" FROM screentest_pipeline_node_transitions AS t "+parts.whereSQL, parts.args).Scan(&total)
	if countErr != nil {
		return htmlutil.TableData{}, fmt.Errorf("count touchless log rows: %w", countErr)
	}

	rows, err := p.queryRows(ctx, req, parts)
	if err != nil {
		return htmlutil.TableData{}, err
	}
	tableRows := make([]any, len(rows))
	for i := range rows {
		tableRows[i] = rows[i].tableRow()
	}
	return htmlutil.TableData{Rows: tableRows, TotalItems: total}, nil
}

func (p *touchlessLogProvider) GetGroupedData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.GroupedTableData, error) {
	if strings.TrimSpace(req.GroupBy) == "" {
		return htmlutil.GroupedTableData{}, fmt.Errorf("touchless log group_by is required")
	}

	scope, ok, err := p.pipelineScope(ctx, req)
	if err != nil || !ok {
		return htmlutil.GroupedTableData{}, err
	}
	parts, err := touchlessLogSQL(ctx, req, p.module, scope)
	if err != nil {
		return htmlutil.GroupedTableData{}, err
	}

	summaryRows, queryErr := p.module.pool.Query(ctx, fmt.Sprintf(`
		SELECT %s, COUNT(*)
		FROM screentest_pipeline_node_transitions AS t
		%s
		GROUP BY %s
		ORDER BY %s ASC
	`, parts.groupSQL, parts.whereSQL, parts.groupSQL, parts.groupSQL), parts.args)
	if queryErr != nil {
		return htmlutil.GroupedTableData{}, fmt.Errorf("query touchless log groups: %w", queryErr)
	}
	summaries, collectErr := pgx.CollectRows(summaryRows, pgx.RowToStructByPos[htmlutil.GroupSummary])
	if collectErr != nil {
		return htmlutil.GroupedTableData{}, fmt.Errorf("collect touchless log groups: %w", collectErr)
	}

	rows, rowErr := p.queryRows(ctx, req, parts)
	if rowErr != nil {
		return htmlutil.GroupedTableData{}, rowErr
	}
	tableRows := make([]any, len(rows))
	for i := range rows {
		tableRows[i] = rows[i].tableRow()
	}
	return htmlutil.GroupedTableData{GroupSummaries: summaries, Rows: tableRows}, nil
}

func touchlessLogSQL(ctx context.Context, req htmlutil.TableRequest, module *Module, scope pipeline.PipelineScope) (touchlessLogSQLParts, error) {
	if err := req.ValidateRegexFilters("domain_name", "reason", "pipeline_run_id"); err != nil {
		return touchlessLogSQLParts{}, err
	}

	args := pgx.NamedArgs{
		"tenant_uuid":     tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"script_name":     scope.ScriptName,
		"entrypoint_name": scope.EntrypointName,
	}
	where := []string{
		"t.tenant_uuid = @tenant_uuid",
		"t.script_name = @script_name",
		"t.entrypoint_name = @entrypoint_name",
	}

	// The reservations are the touchless pipeline's own. Checked against them, a
	// node of another pipeline would read as missing from a reservation it was
	// never meant to sit in, so another pipeline's nodes are never missing here
	var reservations pipeline.PhaseReservations
	if scope == pipeline.TouchlessPipelineScope() {
		reservations = module.touchlessPhaseReservations(ctx)
	}

	// is_missing is computed live off the same reconciliation the pipeline page's Missing tile
	// uses (pipeline.GetPhaseActivityInfo), rather than the caller enumerating a capped,
	// combined hostname list -- the log page owns the concept and always reflects the current
	// set, flattened across every tracked phase.
	phaseInfo, missingErr := pipeline.GetPhaseActivityInfo(ctx, module.pool, scope, reservations)
	if missingErr != nil {
		return touchlessLogSQLParts{}, fmt.Errorf("get phase activity info: %w", missingErr)
	}
	missingHostnames := make([]string, 0)
	for _, info := range phaseInfo {
		missingHostnames = append(missingHostnames, info.MissingHostnames...)
	}
	args["missing_hostnames"] = missingHostnames
	isMissingSQL := "(t.hostname = ANY(@missing_hostnames))"
	if strings.TrimSpace(req.Filters["is_missing"]) == "true" {
		where = append(where, isMissingSQL)
	}
	// Domains rotate through the cluster but their transitions stay forever, so the default
	// view (especially the one-group-per-domain view) would grow without bound. The Domain
	// Status filter defaults to "active" server-side, so bare URLs stay bounded; it renders as
	// a normal filter the user can flip to "all" or "departed". Explicit hostname/domain
	// searches bypass it — "show me what I named" should not require also flipping a toggle.
	args["node_activity_window_days"] = touchlessLogDefaultVisibilityDays
	domainStatusSQL := "CASE WHEN " + touchlessLogActivityPredicate + " THEN 'active' ELSE 'departed' END"
	hostnameOrDomainSearch := strings.TrimSpace(req.Filters["hostname"]) != "" || strings.TrimSpace(req.Filters["domain_name"]) != ""
	switch domainStatus := strings.TrimSpace(req.Filters["domain_status"]); {
	case hostnameOrDomainSearch:
		// no visibility clause; the CASE labels page rows
	case domainStatus == touchlessLogDomainStatusActive:
		where = append(where, touchlessLogActivityPredicate)
		domainStatusSQL = "'active'"
	case domainStatus == touchlessLogDomainStatusDeparted:
		where = append(where, "NOT "+touchlessLogActivityPredicate)
		domainStatusSQL = "'departed'"
	}
	if value := strings.TrimSpace(req.Filters["hostname"]); value != "" {
		where = append(where, touchlessLogColumnExpressions["hostname"]+" = ANY(@filter_hostname)")
		args["filter_hostname"] = splitTouchlessLogHostnameFilter(value)
	}
	for _, id := range []string{"domain_name", "reason", "pipeline_run_id"} {
		if value := strings.TrimSpace(req.Filters[id]); value != "" {
			where = append(where, touchlessLogColumnExpressions[id]+" ~* @filter_"+id)
			args["filter_"+id] = value
		}
	}
	for _, id := range []string{"phase", "transition_type", "reason_code"} {
		if value := strings.TrimSpace(req.Filters[id]); value != "" {
			where = append(where, touchlessLogColumnExpressions[id]+" = @filter_"+id)
			args["filter_"+id] = value
		}
	}

	sortSQL := touchlessLogColumnExpressions["transition_at"]
	if req.SortColumn != "" {
		var ok bool
		sortSQL, ok = touchlessLogColumnExpressions[req.SortColumn]
		if !ok {
			return touchlessLogSQLParts{}, fmt.Errorf("invalid touchless log sort column: %s", req.SortColumn)
		}
	}
	sortDir := "DESC"
	if req.SortDir == htmlutil.SortAsc {
		sortDir = "ASC"
	}
	orderSQL := fmt.Sprintf("ORDER BY %s %s, t.id %s", sortSQL, sortDir, sortDir)
	groupSQL := ""
	if req.GroupBy != "" {
		var ok bool
		groupSQL, ok = touchlessLogColumnExpressions[req.GroupBy]
		if !ok {
			return touchlessLogSQLParts{}, fmt.Errorf("invalid touchless log group column: %s", req.GroupBy)
		}
		orderSQL = fmt.Sprintf("ORDER BY %s ASC, %s %s, t.id %s", groupSQL, sortSQL, sortDir, sortDir)
	}

	// latestOnly is a view mode, not a sort/group preference -- DISTINCT ON requires its leading
	// ORDER BY columns to match exactly, so it overrides whatever sort/group the request asked for.
	latestOnly := touchlessLogLatestOnlyFromContext(ctx)
	if latestOnly {
		orderSQL = "ORDER BY t.hostname ASC, t.created_at DESC"
	}

	return touchlessLogSQLParts{
		whereSQL:        "WHERE " + strings.Join(where, " AND "),
		args:            args,
		orderSQL:        orderSQL,
		groupSQL:        groupSQL,
		domainStatusSQL: domainStatusSQL,
		isMissingSQL:    isMissingSQL,
		latestOnly:      latestOnly,
	}, nil
}

// splitTouchlessLogHostnameFilter parses the hostname filter as a comma-separated list, so a
// caller can filter to a specific set of hostnames in one request instead of one at a time.
func splitTouchlessLogHostnameFilter(value string) []string {
	parts := strings.Split(value, ",")
	hostnames := make([]string, 0, len(parts))
	for _, part := range parts {
		if hostname := strings.TrimSpace(part); hostname != "" {
			hostnames = append(hostnames, hostname)
		}
	}
	return hostnames
}

func (p *touchlessLogProvider) queryRows(ctx context.Context, req htmlutil.TableRequest, parts touchlessLogSQLParts) ([]touchlessLogRow, error) {
	selectClause := "SELECT"
	if parts.latestOnly {
		// DISTINCT ON keeps the first row per hostname under parts.orderSQL's fixed
		// (hostname, created_at DESC) order -- i.e. the hostname's latest transition.
		selectClause = "SELECT DISTINCT ON (t.hostname)"
	}
	query := `
		` + selectClause + `
			t.id AS transition_id,
			t.created_at AS transition_at,
			COALESCE(t.hostname, '') AS hostname,
			COALESCE(t.domain_name, '') AS domain_name,
			t.phase::text AS phase,
			t.transition_type::text AS transition_type,
			t.reason_code::text AS reason_code,
			COALESCE(t.reason, '') AS reason,
			COALESCE(t.pipeline_run_id::text, '') AS pipeline_run_id,
			` + parts.domainStatusSQL + ` AS domain_status,
			` + parts.isMissingSQL + ` AS is_missing
		FROM screentest_pipeline_node_transitions AS t
		` + parts.whereSQL + `
		` + parts.orderSQL + `
	`
	if parts.latestOnly {
		// Re-sort by recency once collapsed to one row per hostname -- pagination has to
		// happen after the collapse, not before, or LIMIT would cut off transitions before
		// DISTINCT ON gets to reduce them.
		query = `SELECT * FROM (` + query + `) AS latest ORDER BY transition_at DESC LIMIT @limit OFFSET @offset`
	} else {
		query += `LIMIT @limit OFFSET @offset`
	}
	parts.args["limit"] = req.PageSize
	parts.args["offset"] = (req.Page - 1) * req.PageSize
	rows, err := p.module.pool.Query(ctx, query, parts.args)
	if err != nil {
		return nil, fmt.Errorf("query touchless log rows: %w", err)
	}
	results, err := pgx.CollectRows(rows, pgx.RowToStructByName[touchlessLogRow])
	if err != nil {
		return nil, fmt.Errorf("collect touchless log rows: %w", err)
	}
	return results, nil
}
