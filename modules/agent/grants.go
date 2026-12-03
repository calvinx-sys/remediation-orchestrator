// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

// Remembered approvals.
//
// A person who is asked about a marked tool call may approve it for more than
// the one call: for the rest of the workflow run, for the workflow on that
// cluster, or for the cluster. The policy, asked first, names the choices a
// question may offer (ApprovalRequest.Offer) and decides whether a remembered
// approval covers a later call; the loop passes the live rows for the tool in
// the policy input (policyInputBuilder.Grants). This file keeps the rows: the
// three activities the loop uses (read the live rows, write one, count a use)
// and the page that lists them and revokes one.

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

const (
	// The choices of an approval, narrowest first. "once" is the one call, as
	// before; the other three are remembered.
	approvalChoiceOnce     = "once"
	approvalChoiceRun      = "run"
	approvalChoiceWorkflow = "workflow"
	approvalChoiceCluster  = "cluster"

	// grantLayerRemembered is the layer name the policy gives a remembered
	// approval in its decision.
	grantLayerRemembered = "remembered"

	// defaultGrantTTL is the life of a remembered approval when the policy
	// names none.
	defaultGrantTTL = 24 * time.Hour
)

// remembers reports whether a choice is kept beyond the one call.
func remembers(choice string) bool {
	return choice == approvalChoiceRun || choice == approvalChoiceWorkflow || choice == approvalChoiceCluster
}

// offeredChoice returns the choice a decision may act on: the one the person
// picked when the question offered it, else the one call. The approve route
// refuses a choice that was not offered; this is the workflow's own guard.
func offeredChoice(choice string, offer []string) string {
	if remembers(choice) && slices.Contains(offer, choice) {
		return choice
	}
	return approvalChoiceOnce
}

// ApprovalGrantRow is one remembered approval.
type ApprovalGrantRow struct {
	ID                 int64      `db:"id"`
	Scope              string     `db:"scope"`
	ToolName           string     `db:"tool_name"`
	Cluster            string     `db:"cluster"`
	WorkflowName       string     `db:"workflow_name"`
	RunWorkflowID      string     `db:"run_workflow_id"`
	RunRunID           string     `db:"run_run_id"`
	CodeHash           string     `db:"code_hash"`
	GrantedBy          string     `db:"granted_by"`
	GrantedAt          time.Time  `db:"granted_at"`
	ExpiresAt          time.Time  `db:"expires_at"`
	OriginWorkflowID   string     `db:"origin_workflow_id"`
	OriginRunID        string     `db:"origin_run_id"`
	OriginCallID       string     `db:"origin_call_id"`
	UseCount           int        `db:"use_count"`
	LastUsedAt         *time.Time `db:"last_used_at"`
	LastUsedWorkflowID *string    `db:"last_used_workflow_id"`
	RevokedAt          *time.Time `db:"revoked_at"`
	RevokedBy          *string    `db:"revoked_by"`
}

const approvalGrantColumns = `id, scope, tool_name, cluster, workflow_name, run_workflow_id, run_run_id, code_hash,
       granted_by, granted_at, expires_at, origin_workflow_id, origin_run_id, origin_call_id,
       use_count, last_used_at, last_used_workflow_id, revoked_at, revoked_by`

// policyGrant is a remembered approval as the policy sees it.
type policyGrant struct {
	ID            string `json:"id"`
	Scope         string `json:"scope"`
	Tool          string `json:"tool"`
	Cluster       string `json:"cluster"`
	Workflow      string `json:"workflow"`
	RunWorkflowID string `json:"run_workflow_id"`
	RunRunID      string `json:"run_run_id"`
	CodeHash      string `json:"code_hash"`
	GrantedBy     string `json:"granted_by"`
	GrantedAt     string `json:"granted_at"`
	ExpiresAt     string `json:"expires_at"`
}

func (g ApprovalGrantRow) forPolicy() policyGrant {
	return policyGrant{
		ID: strconv.FormatInt(g.ID, 10), Scope: g.Scope, Tool: g.ToolName, Cluster: g.Cluster,
		Workflow: g.WorkflowName, RunWorkflowID: g.RunWorkflowID, RunRunID: g.RunRunID, CodeHash: g.CodeHash,
		GrantedBy: g.GrantedBy, GrantedAt: g.GrantedAt.UTC().Format(time.RFC3339), ExpiresAt: g.ExpiresAt.UTC().Format(time.RFC3339),
	}
}

// grantEndOf returns the end of the remembered approval with the given id among
// the rows the policy was given, or the zero time when the row is not among
// them or its end does not parse.
func grantEndOf(grants []policyGrant, id string) time.Time {
	for _, g := range grants {
		if g.ID != id {
			continue
		}
		if end, err := time.Parse(time.RFC3339, g.ExpiresAt); err == nil {
			return end
		}
		break
	}
	return time.Time{}
}

// unknownGrantReason says why a call does not run on the remembered approval a
// policy named: there is no end to compare with the clock before the call.
func unknownGrantReason(id string) string {
	return "the policy named remembered approval " + strconv.Quote(id) + ", which is not among the rows it was given or has an end that cannot be read"
}

// grantsUnreadReason says why a call is refused when the remembered approvals
// could not be read: the policy cannot be asked without them.
func grantsUnreadReason(err error) string {
	return "the remembered approvals could not be read: " + err.Error()
}

// grantUncountedReason says why a call does not run on the remembered approval
// a policy named when its use could not be counted.
func grantUncountedReason(id string, err error) string {
	return "the use of remembered approval " + strconv.Quote(id) + " could not be counted: " + err.Error()
}

// LiveGrants returns the tenant's remembered approvals for a tool that are
// neither revoked nor past their life. Whether one covers a call is the
// policy's decision.
func (s *AgentIndexStore) LiveGrants(ctx context.Context, tool string) ([]ApprovalGrantRow, error) {
	if s.pool == nil {
		return nil, errors.New("agent index store not configured")
	}
	rows, err := s.pool.Query(ctx, `
SELECT `+approvalGrantColumns+`
FROM agent_approval_grants
WHERE tenant_uuid = @tenant_uuid AND tool_name = @tool_name AND revoked_at IS NULL AND expires_at > now()
ORDER BY id`, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"tool_name":   tool,
	})
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[ApprovalGrantRow])
}

// InsertGrant writes one remembered approval and returns its id. The approval
// that created it identifies the row, so a retried write returns the first id.
func (s *AgentIndexStore) InsertGrant(ctx context.Context, g ApprovalGrantRow) (int64, error) {
	if s.pool == nil {
		return 0, errors.New("agent index store not configured")
	}
	var id int64
	err := s.pool.QueryRow(ctx, `
INSERT INTO agent_approval_grants (tenant_uuid, scope, tool_name, cluster, workflow_name, run_workflow_id, run_run_id,
    code_hash, granted_by, granted_at, expires_at, origin_workflow_id, origin_run_id, origin_call_id)
VALUES (@tenant_uuid, @scope, @tool_name, @cluster, @workflow_name, @run_workflow_id, @run_run_id,
    @code_hash, @granted_by, @granted_at, @expires_at, @origin_workflow_id, @origin_run_id, @origin_call_id)
ON CONFLICT (tenant_uuid, origin_workflow_id, origin_run_id, origin_call_id)
    DO UPDATE SET origin_call_id = EXCLUDED.origin_call_id
RETURNING id`, pgx.NamedArgs{
		"tenant_uuid":        tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"scope":              g.Scope,
		"tool_name":          g.ToolName,
		"cluster":            g.Cluster,
		"workflow_name":      g.WorkflowName,
		"run_workflow_id":    g.RunWorkflowID,
		"run_run_id":         g.RunRunID,
		"code_hash":          g.CodeHash,
		"granted_by":         g.GrantedBy,
		"granted_at":         g.GrantedAt,
		"expires_at":         g.ExpiresAt,
		"origin_workflow_id": g.OriginWorkflowID,
		"origin_run_id":      g.OriginRunID,
		"origin_call_id":     g.OriginCallID,
	}).Scan(&id)
	return id, err
}

// ClaimGrantUse counts one use of a remembered approval and reports whether the
// row was still live: a row revoked or ended since it was read is not used.
func (s *AgentIndexStore) ClaimGrantUse(ctx context.Context, id int64, workflowID string) (bool, error) {
	if s.pool == nil {
		return false, errors.New("agent index store not configured")
	}
	tag, err := s.pool.Exec(ctx, `
UPDATE agent_approval_grants
SET use_count = use_count + 1, last_used_at = now(), last_used_workflow_id = @workflow_id
WHERE tenant_uuid = @tenant_uuid AND id = @id AND revoked_at IS NULL AND expires_at > now()`, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"id":          id,
		"workflow_id": workflowID,
	})
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ListGrants returns the tenant's remembered approvals up to the limit: the ones
// still in force first, then the ended and the revoked ones, each newest first.
// An ended row never takes the place of one in force, so every approval that can
// still be revoked is listed while no more than the limit are in force.
func (s *AgentIndexStore) ListGrants(ctx context.Context, limit int) ([]ApprovalGrantRow, error) {
	if s.pool == nil {
		return nil, errors.New("agent index store not configured")
	}
	rows, err := s.pool.Query(ctx, `
SELECT `+approvalGrantColumns+`
FROM agent_approval_grants
WHERE tenant_uuid = @tenant_uuid
ORDER BY (revoked_at IS NULL AND expires_at > now()) DESC, id DESC
LIMIT @limit`, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"limit":       limit,
	})
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[ApprovalGrantRow])
}

// RevokeGrant ends a remembered approval and reports whether a live row was
// revoked. The row stays as a record.
func (s *AgentIndexStore) RevokeGrant(ctx context.Context, id int64, by string) (bool, error) {
	if s.pool == nil {
		return false, errors.New("agent index store not configured")
	}
	tag, err := s.pool.Exec(ctx, `
UPDATE agent_approval_grants
SET revoked_at = now(), revoked_by = @by
WHERE tenant_uuid = @tenant_uuid AND id = @id AND revoked_at IS NULL`, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"id":          id,
		"by":          by,
	})
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// --- the activities of the loop ------------------------------------------------

type loadGrantsArgs struct {
	Tool string `json:"tool"`
}

type loadGrantsResult struct {
	Grants []policyGrant `json:"grants,omitempty"`
}

func (mod *Module) loadApprovalGrantsActivity(ctx context.Context, args loadGrantsArgs) (*loadGrantsResult, error) {
	if mod.indexStore == nil {
		return nil, errors.New("index store not configured")
	}
	rows, err := mod.indexStore.LiveGrants(ctx, args.Tool)
	if err != nil {
		return nil, fmt.Errorf("read remembered approvals: %w", err)
	}
	out := &loadGrantsResult{}
	for _, row := range rows {
		out.Grants = append(out.Grants, row.forPolicy())
	}
	return out, nil
}

type saveGrantArgs struct {
	Scope            string    `json:"scope"`
	Tool             string    `json:"tool"`
	Cluster          string    `json:"cluster"`
	Workflow         string    `json:"workflow"`
	RunWorkflowID    string    `json:"run_workflow_id"`
	RunRunID         string    `json:"run_run_id"`
	CodeHash         string    `json:"code_hash"`
	GrantedBy        string    `json:"granted_by"`
	GrantedAt        time.Time `json:"granted_at"`
	ExpiresAt        time.Time `json:"expires_at"`
	OriginWorkflowID string    `json:"origin_workflow_id"`
	OriginRunID      string    `json:"origin_run_id"`
	OriginCallID     string    `json:"origin_call_id"`
}

type saveGrantResult struct {
	ID int64 `json:"id"`
}

func (mod *Module) saveApprovalGrantActivity(ctx context.Context, args saveGrantArgs) (*saveGrantResult, error) {
	if mod.indexStore == nil {
		return nil, errors.New("index store not configured")
	}
	if !remembers(args.Scope) {
		return nil, fmt.Errorf("not a remembered choice: %q", args.Scope)
	}
	id, err := mod.indexStore.InsertGrant(ctx, ApprovalGrantRow{
		Scope: args.Scope, ToolName: args.Tool, Cluster: args.Cluster, WorkflowName: args.Workflow,
		RunWorkflowID: args.RunWorkflowID, RunRunID: args.RunRunID, CodeHash: args.CodeHash,
		GrantedBy: args.GrantedBy, GrantedAt: args.GrantedAt, ExpiresAt: args.ExpiresAt,
		OriginWorkflowID: args.OriginWorkflowID, OriginRunID: args.OriginRunID, OriginCallID: args.OriginCallID,
	})
	if err != nil {
		return nil, fmt.Errorf("write remembered approval: %w", err)
	}
	logger := mod.logger
	if logger != nil {
		logger.InfoContext(ctx, "approval remembered", "id", id, "scope", args.Scope, "tool", args.Tool, "cluster", args.Cluster,
			"workflow", args.Workflow, "granted_by", args.GrantedBy, "expires_at", args.ExpiresAt.UTC().Format(time.RFC3339))
	}
	return &saveGrantResult{ID: id}, nil
}

type useGrantArgs struct {
	ID         string `json:"id"`
	WorkflowID string `json:"workflow_id"`
}

type useGrantResult struct {
	Used bool `json:"used"`
}

func (mod *Module) useApprovalGrantActivity(ctx context.Context, args useGrantArgs) (*useGrantResult, error) {
	if mod.indexStore == nil {
		return nil, errors.New("index store not configured")
	}
	id, err := strconv.ParseInt(args.ID, 10, 64)
	if err != nil {
		// Not a row of this table: nothing to count, and nothing to run on.
		return &useGrantResult{}, nil
	}
	used, err := mod.indexStore.ClaimGrantUse(ctx, id, args.WorkflowID)
	if err != nil {
		return nil, fmt.Errorf("count the use of a remembered approval: %w", err)
	}
	return &useGrantResult{Used: used}, nil
}

// --- the page ------------------------------------------------------------------

// GrantForUI is one remembered approval as the page shows it.
type GrantForUI struct {
	ID        int64
	State     string
	Live      bool
	Scope     string
	Reach     string
	ToolName  string
	CodeHash  string
	GrantedBy string
	GrantedAt string
	ExpiresAt string
	UseCount  int
	LastUsed  string
	Origin    string
	OriginRun string
	Revoked   string
}

const uiTime = "2006-01-02 15:04:05 UTC"

// grantReach says in words what a remembered approval holds for.
func grantReach(scope, cluster, workflow, runWorkflowID string) string {
	switch scope {
	case approvalChoiceRun:
		return "the workflow run " + runWorkflowID
	case approvalChoiceWorkflow:
		return "the workflow " + workflow + " on " + cluster
	case approvalChoiceCluster:
		return "every workflow on " + cluster
	default:
		return scope
	}
}

func grantsForUI(rows []ApprovalGrantRow, now time.Time) []GrantForUI {
	out := make([]GrantForUI, 0, len(rows))
	for _, g := range rows {
		ui := GrantForUI{
			ID: g.ID, Scope: g.Scope, Reach: grantReach(g.Scope, g.Cluster, g.WorkflowName, g.RunWorkflowID),
			ToolName: g.ToolName, CodeHash: g.CodeHash, GrantedBy: g.GrantedBy,
			GrantedAt: g.GrantedAt.UTC().Format(uiTime), ExpiresAt: g.ExpiresAt.UTC().Format(uiTime),
			UseCount: g.UseCount, Origin: g.OriginWorkflowID, OriginRun: g.OriginRunID,
		}
		switch {
		case g.RevokedAt != nil:
			ui.State = "revoked"
			ui.Revoked = g.RevokedAt.UTC().Format(uiTime)
			if g.RevokedBy != nil {
				ui.Revoked += " by " + *g.RevokedBy
			}
		case !g.ExpiresAt.After(now):
			ui.State = "ended"
		default:
			ui.State, ui.Live = "live", true
		}
		if g.LastUsedAt != nil {
			ui.LastUsed = g.LastUsedAt.UTC().Format(uiTime)
		}
		out = append(out, ui)
	}
	return out
}

// agentGrantsTableID is the id of the table on the remembered-approvals page.
const agentGrantsTableID = "agent-grants-table"

// grantOfRow returns the remembered approval a row of the table was built from.
func grantOfRow(row any) (GrantForUI, bool) {
	fields, ok := row.(map[string]any)
	if !ok {
		return GrantForUI{}, false
	}
	g, ok := fields["grant"].(GrantForUI)
	return g, ok
}

// formatGrantState renders the state of a remembered approval as a badge, and
// for a revoked one when it was revoked and by whom.
func formatGrantState(value any) template.HTML {
	g, ok := value.(GrantForUI)
	if !ok {
		return template.HTML(template.HTMLEscapeString(fmt.Sprint(value)))
	}
	color := "gray-slate"
	switch {
	case g.Live:
		color = "lime-pear"
	case g.State == "revoked":
		color = "pink-rose"
	}
	state := fmt.Sprintf(`<nve-badge color="%s">%s</nve-badge>`, color, template.HTMLEscapeString(g.State))
	if g.Revoked != "" {
		state += fmt.Sprintf(`<span nve-text="body sm muted">%s</span>`, template.HTMLEscapeString(g.Revoked))
	}
	return template.HTML(state)
}

// formatGrantReach renders what a remembered approval holds for: its scope,
// then the reach in words.
func formatGrantReach(value any) template.HTML {
	g, ok := value.(GrantForUI)
	if !ok {
		return template.HTML(template.HTMLEscapeString(fmt.Sprint(value)))
	}
	return template.HTML(fmt.Sprintf(`<strong>%s</strong>: %s`, template.HTMLEscapeString(g.Scope), template.HTMLEscapeString(g.Reach)))
}

// formatGrantTool renders a tool name as code.
func formatGrantTool(value any) template.HTML {
	return template.HTML(fmt.Sprintf(`<code nve-text="code">%s</code>`, template.HTMLEscapeString(fmt.Sprint(value))))
}

// newGrantsTable builds the table of remembered approvals. The run an approval
// was given in is a linked cell. Revoke is a row action of a live row, built
// only for a viewer who may revoke; the revoke route checks the same scope.
func newGrantsTable(ctx context.Context, grants []GrantForUI) (*htmlutil.Table, error) {
	rows := make([]any, len(grants))
	for i, g := range grants {
		rows[i] = map[string]any{
			"grant":      g,
			"id":         g.ID,
			"tool":       g.ToolName,
			"origin":     g.Origin,
			"granted_by": g.GrantedBy,
			"granted_at": g.GrantedAt,
			"expires_at": g.ExpiresAt,
			"use_count":  g.UseCount,
			"last_used":  g.LastUsed,
		}
	}
	var rowActions []htmlutil.RowAction
	if rbac.Allowed(ctx, rbac.ScopeWorkflowAdmin) {
		rowActions = []htmlutil.RowAction{{
			IconName: "cancel",
			Label:    "Revoke",
			Status:   htmlutil.RowActionStatusDanger,
			Hidden: func(row any) bool {
				g, ok := grantOfRow(row)
				return !ok || !g.Live
			},
			// revokeGrant is the page's function that posts to the revoke route.
			OnClick: func(row any) template.JS {
				g, ok := grantOfRow(row)
				if !ok {
					return ""
				}
				return template.JS("revokeGrant(" + strconv.FormatInt(g.ID, 10) + ")")
			},
		}}
	}
	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:               agentGrantsTableID,
		BasePath:         "/system/agent-approvals",
		HidePagination:   true,
		Compact:          true,
		EmptyPlaceholder: "No approval has been remembered.",
		Columns: []htmlutil.Column{
			{ID: "id", Header: "Id", Field: "id", Width: "80px"},
			// The state and the reach are each made of several fields of the row.
			{ID: "state", Header: "State", Field: "grant", MinWidth: "200px", WrapContent: true},
			{ID: "tool", Header: "Tool", Field: "tool", MinWidth: "160px"},
			{ID: "holds_for", Header: "Holds for", Field: "grant", MinWidth: "260px", WrapContent: true},
			{
				ID: "origin", Header: "Given in", Field: "origin", MinWidth: "200px",
				Href: func(row any) string {
					g, ok := grantOfRow(row)
					if !ok || g.Origin == "" {
						return ""
					}
					return agentDetailBasePath + "/" + url.PathEscape(g.Origin) + "?run_id=" + url.QueryEscape(g.OriginRun)
				},
			},
			{ID: "granted_by", Header: "Given by", Field: "granted_by", MinWidth: "140px"},
			{ID: "granted_at", Header: "Given", Field: "granted_at", MinWidth: "200px"},
			{ID: "expires_at", Header: "Ends", Field: "expires_at", MinWidth: "200px"},
			{ID: "use_count", Header: "Uses", Field: "use_count", Width: "80px"},
			{ID: "last_used", Header: "Last used", Field: "last_used", MinWidth: "200px"},
		},
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			"state":     formatGrantState,
			"tool":      formatGrantTool,
			"holds_for": formatGrantReach,
		},
		RowContextMenuActions: rowActions,
	}, htmlutil.FuncDataProvider(func(_ context.Context, _ htmlutil.TableRequest) (htmlutil.TableData, error) {
		return htmlutil.TableData{Rows: rows, TotalItems: len(rows)}, nil
	}))
}

// getGrantsHandler lists the tenant's remembered approvals.
func (mod *Module) getGrantsHandler(w http.ResponseWriter, r *http.Request) {
	if mod.indexStore == nil {
		htmlutil.WriteServiceUnavailable(w, r, "Agent index store is not configured")
		return
	}
	rows, err := mod.indexStore.ListGrants(r.Context(), 200)
	if err != nil {
		mod.logger.ErrorContext(r.Context(), "failed to list remembered approvals", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to list remembered approvals")
		return
	}
	table, err := newGrantsTable(r.Context(), grantsForUI(rows, time.Now()))
	if err != nil {
		mod.logger.ErrorContext(r.Context(), "failed to create the remembered approvals table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to list remembered approvals")
		return
	}
	table.CreateHandler(func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/agent_grants.html", htmlutil.MapPage{
			"Title":     "Remembered approvals",
			"TableHTML": tableHTML,
		})
	})(w, r)
}

// revokeGrantHandler ends one remembered approval.
func (mod *Module) revokeGrantHandler(w http.ResponseWriter, r *http.Request) {
	if mod.indexStore == nil {
		http.Error(w, "agent index store not configured", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid approval id", http.StatusBadRequest)
		return
	}
	by := auth.UserIDFromContext(r.Context())
	if by == "" {
		by = "anonymous"
	}
	revoked, err := mod.indexStore.RevokeGrant(r.Context(), id, by)
	if err != nil {
		mod.logger.ErrorContext(r.Context(), "failed to revoke a remembered approval", "error", err, "id", id)
		http.Error(w, "Failed to revoke the approval", http.StatusServiceUnavailable)
		return
	}
	if !revoked {
		http.Error(w, "The approval is not live", http.StatusConflict)
		return
	}
	mod.logger.InfoContext(r.Context(), "remembered approval revoked", "id", id, "by", by)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"success"}`))
}
