// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func testGrant(scope, call string, life time.Duration) ApprovalGrantRow {
	now := time.Now().UTC()
	return ApprovalGrantRow{
		Scope: scope, ToolName: "start_repair", Cluster: "test-rig", WorkflowName: "cdc_recovery",
		RunWorkflowID: "parent-wf", RunRunID: "parent-run", CodeHash: "sha256:abc",
		GrantedBy: "operator", GrantedAt: now, ExpiresAt: now.Add(life),
		OriginWorkflowID: "agent-wf", OriginRunID: "agent-run", OriginCallID: call,
	}
}

// One row per approval, live until it ends or is revoked, counted per use, and
// seen only by its tenant.
func TestGrantStoreKeepsCountsAndRevokesRememberedApprovals(t *testing.T) {
	store := NewAgentIndexStore(dbtest.NewMaestroTestDB(t))
	ctx := t.Context()

	id, err := store.InsertGrant(ctx, testGrant(approvalChoiceWorkflow, "call-1", time.Hour))
	if err != nil {
		t.Fatalf("InsertGrant: %v", err)
	}
	again, err := store.InsertGrant(ctx, testGrant(approvalChoiceWorkflow, "call-1", time.Hour))
	if err != nil || again != id {
		t.Fatalf("a retried write gave id %d, %v; want the first id %d", again, err, id)
	}
	if _, err = store.InsertGrant(ctx, testGrant(approvalChoiceCluster, "call-ended", -time.Minute)); err != nil {
		t.Fatalf("InsertGrant of an ended row: %v", err)
	}

	live, err := store.LiveGrants(ctx, "start_repair")
	if err != nil {
		t.Fatalf("LiveGrants: %v", err)
	}
	if len(live) != 1 || live[0].ID != id {
		t.Fatalf("live rows = %+v, want only row %d", live, id)
	}
	seen := live[0].forPolicy()
	if seen.Scope != approvalChoiceWorkflow || seen.Tool != "start_repair" || seen.Cluster != "test-rig" || seen.Workflow != "cdc_recovery" ||
		seen.RunWorkflowID != "parent-wf" || seen.RunRunID != "parent-run" || seen.CodeHash != "sha256:abc" || seen.GrantedBy != "operator" {
		t.Fatalf("row as the policy sees it = %+v", seen)
	}
	other, err := store.LiveGrants(ctx, "resume_pipeline")
	if err != nil || len(other) != 0 {
		t.Fatalf("rows for another tool = %+v, %v", other, err)
	}
	elsewhere := tenant.NewContext(ctx, &tenant.TenantContext{SelectedTenants: []uuid.UUID{uuid.MustParse("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")}})
	other, err = store.LiveGrants(elsewhere, "start_repair")
	if err != nil || len(other) != 0 {
		t.Fatalf("rows seen by another tenant = %+v, %v", other, err)
	}
	used, err := store.ClaimGrantUse(elsewhere, id, "wf")
	if err != nil || used {
		t.Fatalf("another tenant used the row: %v, %v", used, err)
	}

	for use := 1; use <= 2; use++ {
		used, err = store.ClaimGrantUse(ctx, id, "wf-"+strconv.Itoa(use))
		if err != nil || !used {
			t.Fatalf("use %d: %v, %v", use, used, err)
		}
	}
	listed, err := store.ListGrants(ctx, 10)
	if err != nil || len(listed) != 2 {
		t.Fatalf("ListGrants = %+v, %v", listed, err)
	}
	// The row in force comes before the newer row that has ended.
	if listed[0].ID != id || listed[0].UseCount != 2 || listed[0].LastUsedWorkflowID == nil || *listed[0].LastUsedWorkflowID != "wf-2" {
		t.Fatalf("row after two uses = %+v", listed[0])
	}
	// Under a limit the ended row gives way, not the one in force.
	first, err := store.ListGrants(ctx, 1)
	if err != nil || len(first) != 1 || first[0].ID != id {
		t.Fatalf("ListGrants with a limit of one = %+v, %v; want only row %d", first, err, id)
	}

	revoked, err := store.RevokeGrant(ctx, id, "second-operator")
	if err != nil || !revoked {
		t.Fatalf("RevokeGrant: %v, %v", revoked, err)
	}
	revoked, err = store.RevokeGrant(ctx, id, "second-operator")
	if err != nil || revoked {
		t.Fatalf("a second revoke reported a live row: %v, %v", revoked, err)
	}
	used, err = store.ClaimGrantUse(ctx, id, "wf-3")
	if err != nil || used {
		t.Fatalf("a revoked row was used: %v, %v", used, err)
	}
	live, err = store.LiveGrants(ctx, "start_repair")
	if err != nil || len(live) != 0 {
		t.Fatalf("live rows after the revoke = %+v, %v", live, err)
	}
	ui := grantsForUI(listed, time.Now())
	if ui[0].State != "live" || !ui[0].Live || ui[0].Reach != "the workflow cdc_recovery on test-rig" || ui[1].State != "ended" || ui[1].Live {
		t.Fatalf("rows for the page = %+v", ui)
	}
	// Ended rows stay listed, newest first.
	kept, err := store.ListGrants(ctx, 10)
	if err != nil || len(kept) != 2 || kept[1].ID != id {
		t.Fatalf("ListGrants after the revoke = %+v, %v", kept, err)
	}
}

func TestOfferedChoiceFallsBackToTheOneCall(t *testing.T) {
	offer := []string{approvalChoiceOnce, approvalChoiceRun, approvalChoiceWorkflow}
	for choice, want := range map[string]string{
		"": approvalChoiceOnce, approvalChoiceOnce: approvalChoiceOnce, approvalChoiceRun: approvalChoiceRun,
		approvalChoiceWorkflow: approvalChoiceWorkflow, approvalChoiceCluster: approvalChoiceOnce, "forever": approvalChoiceOnce,
	} {
		if got := offeredChoice(choice, offer); got != want {
			t.Errorf("offeredChoice(%q) = %q, want %q", choice, got, want)
		}
	}
	if got := offeredChoice(approvalChoiceRun, nil); got != approvalChoiceOnce {
		t.Errorf("a choice with nothing offered = %q", got)
	}
}

func TestApprovalChoicesForUISayWhatEachChoiceHoldsFor(t *testing.T) {
	if got := approvalChoicesForUI(&ApprovalRequest{Offer: []string{approvalChoiceOnce}}); got != nil {
		t.Fatalf("a question that offers the one call lists %+v", got)
	}
	got := approvalChoicesForUI(&ApprovalRequest{Offer: []string{"once", "run", "workflow", "cluster"}, Cluster: "test-rig", Workflow: "cdc_recovery"})
	want := []ChoiceForUI{
		{Value: "once", Label: "this call only"},
		{Value: "run", Label: "the rest of this workflow run"},
		{Value: "workflow", Label: "the workflow cdc_recovery on test-rig"},
		{Value: "cluster", Label: "every workflow on test-rig"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("choices = %+v, want %+v", got, want)
	}
}

// The policy input carries the workflow, the run and the live rows only when
// the loop has them, so an input without them is the document it always was.
func TestPolicyInputCarriesTheRememberedApprovals(t *testing.T) {
	base := policyInputBuilder{Tenant: "default", Tool: "start_repair", Now: time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)}
	plain, _ := base.build()
	for _, key := range []string{"workflow", "run_scope", "grants"} {
		if _, ok := plain[key]; ok {
			t.Errorf("an input without them carries %q", key)
		}
	}
	base.Workflow = "cdc_recovery"
	base.RunScope = runScope{WorkflowID: "parent-wf", RunID: "parent-run"}
	base.Grants = []policyGrant{{ID: "41", Scope: approvalChoiceCluster, Tool: "start_repair", Cluster: "test-rig"}}
	_, doc, _, err := policyInputJSON(base)
	if err != nil {
		t.Fatal(err)
	}
	scope, _ := doc["run_scope"].(map[string]any)
	rows, _ := doc["grants"].([]any)
	if doc["workflow"] != "cdc_recovery" || scope["workflow_id"] != "parent-wf" || scope["run_id"] != "parent-run" || len(rows) != 1 {
		t.Fatalf("input = %v", doc)
	}
	if row, _ := rows[0].(map[string]any); row["id"] != "41" || row["scope"] != "cluster" || row["cluster"] != "test-rig" {
		t.Fatalf("row in the input = %v", rows[0])
	}
}

// The route passes a choice on only when the pending question offered it.
func TestSendApprovalHandlerAcceptsOnlyAnOfferedChoice(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	mod := &Module{indexStore: NewAgentIndexStore(pool), logger: slogt.New(t)}
	tenantA := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	startedAt := time.Now().UTC()
	insertAgentRun(t, pool, tenantA, AgentRunRow{
		WorkflowID: "wf", RunID: "run", AgentLabel: "test-agent", InitialPrompt: "p", Choices: []byte("{}"), Tools: []byte("[]"),
		Status: "RUNNING", WaitingForApproval: true, StartedAt: startedAt, IndexedByVersion: AgentIndexerVersion, CreatedAt: startedAt,
	})
	const offering = `{"protocol_version":1,"pending":{"call_id":"pending-call","tool_name":"start_repair","code":"start_repair()","offer":["once","run","workflow"],"cluster":"test-rig","workflow":"cdc_recovery"}}`
	const plain = `{"protocol_version":1,"pending":{"call_id":"pending-call","tool_name":"start_repair","code":"start_repair()"}}`

	send := func(state string, values url.Values) (*httptest.ResponseRecorder, *recordingApprovalClient) {
		temporalClient := &recordingApprovalClient{state: state}
		ctx := temporalutil.WithClient(tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantA}}), temporalClient)
		values.Set("run_id", "run")
		values.Set("call_id", "pending-call")
		req := httptest.NewRequest(http.MethodPost, "/system/agents/wf/approve", strings.NewReader(values.Encode())).WithContext(ctx)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("workflowID", "wf")
		response := httptest.NewRecorder()
		mod.sendApprovalHandler(response, req)
		return response, temporalClient
	}
	choiceSent := func(c *recordingApprovalClient) string {
		t.Helper()
		if len(c.signals) != 1 {
			t.Fatalf("SignalWorkflow calls = %d, want 1", len(c.signals))
		}
		payload, err := json.Marshal(c.signals[0].arg)
		if err != nil {
			t.Fatal(err)
		}
		var decision map[string]any
		if err = json.Unmarshal(payload, &decision); err != nil {
			t.Fatal(err)
		}
		choice, _ := decision["choice"].(string)
		return choice
	}

	for _, test := range []struct {
		name, state, decision, choice string
		wantStatus                    int
		wantChoice                    string
	}{
		{"no choice is the one call", offering, "approve", "", http.StatusOK, approvalChoiceOnce},
		{"an offered choice goes with the approval", offering, "approve", approvalChoiceWorkflow, http.StatusOK, approvalChoiceWorkflow},
		{"a choice that was not offered is refused", offering, "approve", approvalChoiceCluster, http.StatusConflict, ""},
		{"a question that offers nothing takes the one call only", plain, "approve", approvalChoiceRun, http.StatusConflict, ""},
		{"a denial takes no choice", offering, "deny", approvalChoiceRun, http.StatusConflict, ""},
		{"a denial without a choice goes through", offering, "deny", "", http.StatusOK, approvalChoiceOnce},
	} {
		t.Run(test.name, func(t *testing.T) {
			values := url.Values{"decision": {test.decision}}
			if test.choice != "" {
				values.Set("choice", test.choice)
			}
			response, temporalClient := send(test.state, values)
			if response.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d: %s", response.Code, test.wantStatus, response.Body.String())
			}
			if test.wantStatus != http.StatusOK {
				if len(temporalClient.signals) != 0 {
					t.Fatalf("a refused request signalled the workflow: %+v", temporalClient.signals)
				}
				return
			}
			if got := choiceSent(temporalClient); got != test.wantChoice {
				t.Fatalf("choice sent = %q, want %q", got, test.wantChoice)
			}
		})
	}
}

// Revoking ends a live row once; the row of another tenant is out of reach.
func TestRevokeGrantHandlerEndsALiveRowOnce(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewAgentIndexStore(pool)
	mod := &Module{indexStore: store, logger: slogt.New(t)}
	id, err := store.InsertGrant(t.Context(), testGrant(approvalChoiceCluster, "call-1", time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	revoke := func(path string, ctxTenant *uuid.UUID) int {
		ctx := t.Context()
		if ctxTenant != nil {
			ctx = tenant.NewContext(ctx, &tenant.TenantContext{SelectedTenants: []uuid.UUID{*ctxTenant}})
		}
		req := httptest.NewRequest(http.MethodPost, "/system/agent-approvals/"+path+"/revoke", nil).WithContext(ctx)
		req.SetPathValue("id", path)
		response := httptest.NewRecorder()
		mod.revokeGrantHandler(response, req)
		return response.Code
	}
	other := uuid.MustParse("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
	row := strconv.FormatInt(id, 10)
	if got := revoke("not-a-number", nil); got != http.StatusBadRequest {
		t.Fatalf("a bad id gave %d", got)
	}
	if got := revoke(row, &other); got != http.StatusConflict {
		t.Fatalf("another tenant's revoke gave %d", got)
	}
	if got := revoke(row, nil); got != http.StatusOK {
		t.Fatalf("the revoke gave %d", got)
	}
	if got := revoke(row, nil); got != http.StatusConflict {
		t.Fatalf("a second revoke gave %d", got)
	}
	var by string
	if err = pool.QueryRow(t.Context(), "SELECT revoked_by FROM agent_approval_grants WHERE id = $1", id).Scan(&by); err != nil || by != "anonymous" {
		t.Fatalf("revoked_by = %q, %v", by, err)
	}
}

// The page lists the remembered approvals in the shared table. The run an
// approval was given in is a link to its run page. Revoke is offered on a live
// row to a viewer who may revoke, and on no row to anyone else.
func TestGrantsPageLinksTheOriginRunAndOffersRevokeOnlyToAnAdmin(t *testing.T) {
	store := NewAgentIndexStore(dbtest.NewMaestroTestDB(t))
	mod := &Module{indexStore: store, logger: slogt.New(t)}
	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID}})
	live, err := store.InsertGrant(ctx, testGrant(approvalChoiceCluster, "call-live", time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	ended, err := store.InsertGrant(ctx, testGrant(approvalChoiceWorkflow, "call-ended", -time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	revokeLive := "revokeGrant(" + strconv.FormatInt(live, 10) + ")"
	revokeEnded := "revokeGrant(" + strconv.FormatInt(ended, 10) + ")"
	const actionsButton = `id="row-actions-btn-` + agentGrantsTableID

	page := func(canRevoke bool) string {
		reqCtx := rbac.ContextWithScopeChecker(ctx, func(_ context.Context, scope string) bool {
			return scope == rbac.ScopeWorkflowView || canRevoke && scope == rbac.ScopeWorkflowAdmin
		})
		req := httptest.NewRequest(http.MethodGet, "/system/agent-approvals", nil).WithContext(reqCtx)
		response := httptest.NewRecorder()
		mod.getGrantsHandler(response, req)
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
		}
		return response.Body.String()
	}

	admin := page(true)
	for _, want := range []string{
		`href="/system/agents/agent-wf?run_id=agent-run"`,
		"every workflow on test-rig",
		"the workflow cdc_recovery on test-rig",
		"start_repair",
		actionsButton,
		revokeLive,
	} {
		if !strings.Contains(admin, want) {
			t.Errorf("the page of a viewer who may revoke lacks %q", want)
		}
	}
	if strings.Contains(admin, revokeEnded) {
		t.Error("an approval that has ended offers Revoke")
	}

	viewer := page(false)
	if !strings.Contains(viewer, "every workflow on test-rig") {
		t.Error("the page of a viewer who may not revoke lacks the approvals")
	}
	for _, unwanted := range []string{actionsButton, revokeLive} {
		if strings.Contains(viewer, unwanted) {
			t.Errorf("the page of a viewer who may not revoke contains %q", unwanted)
		}
	}
}
