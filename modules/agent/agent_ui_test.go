// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	enumspb "go.temporal.io/api/enums/v1"
	querypb "go.temporal.io/api/query/v1"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

type recordingAuthorizer struct {
	scopes []string
}

func TestUIServiceUnavailablePreservesAPIResponses(t *testing.T) {
	mux := http.NewServeMux()
	(&Module{}).RegisterAuthorizedRoutes(authz.NewAuthorizedMux(mux, authz.NewAllowAllAuthorizer()))
	for _, test := range []struct {
		name   string
		path   string
		header string
		value  string
		page   bool
	}{
		{name: "agent list", path: "/system/agents", page: true},
		{name: "agent detail", path: "/system/agents/example", page: true},
		{name: "dashboard", path: "/dashboards/agents", page: true},
		{name: "duration JSON API", path: "/dashboards/agents/duration_stats"},
		{name: "choice JSON API", path: "/dashboards/agents/choice_stats"},
		{name: "choice history JSON API", path: "/dashboards/agents/choice_over_time_stats"},
		{name: "HTMX", path: "/system/agents", header: "HX-Request", value: "true"},
		{name: "background fetch", path: "/system/agents", header: "Sec-Fetch-Dest", value: "empty"},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, test.path, nil)
			r.Header.Set("Accept", "text/html")
			r.Header.Set("Sec-Fetch-Dest", "document")
			if test.header != "" {
				r.Header.Set(test.header, test.value)
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503", w.Code)
			}
			if test.page {
				if w.Header().Get("Content-Type") != "text/html; charset=utf-8" || !strings.Contains(w.Body.String(), "Service unavailable.") || !strings.Contains(w.Body.String(), "Agent index store is not configured") {
					t.Fatalf("missing rendered 503 page with diagnostic: %s", w.Body.String())
				}
			} else if w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Body.String() != "Agent index store is not configured\n" {
				t.Fatalf("payload changed: headers=%v, body=%q", w.Header(), w.Body.String())
			}
		})
	}
}

func (a *recordingAuthorizer) Authorize(_ context.Context, scope string) error {
	a.scopes = append(a.scopes, scope)
	return &authz.ForbiddenError{Scope: scope}
}

func (a *recordingAuthorizer) IsEnforced() bool {
	return true
}

type recordedApprovalSignal struct {
	workflowID string
	runID      string
	signalName string
	arg        interface{}
}

type recordingApprovalClient struct {
	client.Client
	signals             []recordedApprovalSignal
	queries             []*client.QueryWorkflowWithOptionsRequest
	state               string
	queryErr            error
	rejected            bool
	signalErr           error
	queryContext        context.Context
	waitForCancellation bool
}

type approvalQueryValue string

func (v approvalQueryValue) HasValue() bool              { return true }
func (v approvalQueryValue) Get(value interface{}) error { return json.Unmarshal([]byte(v), value) }

func (c *recordingApprovalClient) QueryWorkflowWithOptions(ctx context.Context, request *client.QueryWorkflowWithOptionsRequest) (*client.QueryWorkflowWithOptionsResponse, error) {
	c.queries = append(c.queries, request)
	c.queryContext = ctx
	if c.waitForCancellation {
		if _, ok := ctx.Deadline(); !ok && ctx.Err() == nil {
			return nil, errors.New("query has no deadline")
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if c.queryErr != nil {
		return nil, c.queryErr
	}
	if c.rejected {
		return &client.QueryWorkflowWithOptionsResponse{QueryRejected: &querypb.QueryRejected{Status: enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED}}, nil
	}
	return &client.QueryWorkflowWithOptionsResponse{QueryResult: approvalQueryValue(c.state)}, nil
}

func (c *recordingApprovalClient) SignalWorkflow(_ context.Context, workflowID, runID, signalName string, arg interface{}) error {
	c.signals = append(c.signals, recordedApprovalSignal{
		workflowID: workflowID,
		runID:      runID,
		signalName: signalName,
		arg:        arg,
	})
	return c.signalErr
}

func TestQueryAgentApprovalBoundsWait(t *testing.T) {
	for _, test := range []struct {
		name          string
		parentTimeout time.Duration
		cancelParent  bool
		wantWait      time.Duration
		wantErr       error
	}{
		{name: "unavailable worker", wantWait: 5 * time.Second, wantErr: context.DeadlineExceeded},
		{name: "earlier request deadline", parentTimeout: time.Second, wantWait: time.Second, wantErr: context.DeadlineExceeded},
		{name: "canceled request", cancelParent: true, wantErr: context.Canceled},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if test.parentTimeout != 0 {
					var deadlineCancel context.CancelFunc
					ctx, deadlineCancel = context.WithTimeout(ctx, test.parentTimeout)
					defer deadlineCancel()
				}
				if test.cancelParent {
					cancel()
				}
				c := &recordingApprovalClient{waitForCancellation: true}
				ctx = temporalutil.WithClient(ctx, c)
				start := time.Now()
				_, _, err := queryAgentApproval(ctx, "workflow", "run")
				if !errors.Is(err, test.wantErr) {
					t.Fatalf("error = %v, want %v", err, test.wantErr)
				}
				if elapsed := time.Since(start); elapsed != test.wantWait {
					t.Fatalf("query wait = %v, want %v", elapsed, test.wantWait)
				}
				if test.parentTimeout == 0 && !test.cancelParent && ctx.Err() != nil {
					t.Fatalf("query timeout canceled request: %v", ctx.Err())
				}
			})
		})
	}
}

func TestQueryAgentApprovalReleasesContextAfterSuccess(t *testing.T) {
	c := &recordingApprovalClient{state: `{"protocol_version":1}`}
	ctx := temporalutil.WithClient(t.Context(), c)
	if _, _, err := queryAgentApproval(ctx, "workflow", "run"); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(c.queryContext.Err(), context.Canceled) {
		t.Fatalf("query context error = %v, want cancellation", c.queryContext.Err())
	}
	if ctx.Err() != nil {
		t.Fatalf("successful query canceled request: %v", ctx.Err())
	}
}

func TestModuleRegisterAuthorizedRoutes(t *testing.T) {
	tests := []struct {
		name      string
		method    string
		path      string
		wantScope string
	}{
		{name: "agent list", method: http.MethodGet, path: "/system/agents", wantScope: rbac.ScopeWorkflowView},
		{name: "dashboard", method: http.MethodGet, path: "/dashboards/agents", wantScope: rbac.ScopeWorkflowView},
		{name: "duration stats", method: http.MethodGet, path: "/dashboards/agents/duration_stats", wantScope: rbac.ScopeWorkflowView},
		{name: "choice stats", method: http.MethodGet, path: "/dashboards/agents/choice_stats", wantScope: rbac.ScopeWorkflowView},
		{name: "choice over time stats", method: http.MethodGet, path: "/dashboards/agents/choice_over_time_stats", wantScope: rbac.ScopeWorkflowView},
		{name: "agent detail", method: http.MethodGet, path: "/system/agents/workflow-id", wantScope: rbac.ScopeWorkflowView},
		{name: "approve agent", method: http.MethodPost, path: "/system/agents/workflow-id/approve", wantScope: rbac.ScopeWorkflowAdmin},
		{name: "remembered approvals", method: http.MethodGet, path: "/system/agent-approvals", wantScope: rbac.ScopeWorkflowView},
		{name: "revoke a remembered approval", method: http.MethodPost, path: "/system/agent-approvals/7/revoke", wantScope: rbac.ScopeWorkflowAdmin},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mux := http.NewServeMux()
			authorizer := &recordingAuthorizer{}
			authMux := authz.NewAuthorizedMux(router.WithRouteTags(mux), authorizer)
			(&Module{}).RegisterAuthorizedRoutes(authMux)

			response := httptest.NewRecorder()
			mux.ServeHTTP(response, httptest.NewRequest(test.method, test.path, nil))

			if response.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want %d", response.Code, http.StatusForbidden)
			}
			if len(authorizer.scopes) != 1 {
				t.Fatalf("Authorize calls = %d, want 1", len(authorizer.scopes))
			}
			if authorizer.scopes[0] != test.wantScope {
				t.Errorf("scope = %q, want %q", authorizer.scopes[0], test.wantScope)
			}
		})
	}
}

// The remembered approvals page joins the System menu only with policy_first
// on. Without it no approval can be remembered, and the menu stays as it was.
func TestRegisterUIListsRememberedApprovalsOnlyWithPolicyFirst(t *testing.T) {
	systemItems := func(mod *Module) string {
		var ids []string
		for _, group := range mod.RegisterUI().NavItems {
			if group.ID != tenant.NavGroupSystem {
				continue
			}
			for _, child := range group.Children {
				ids = append(ids, child.ID)
			}
		}
		return strings.Join(ids, ",")
	}

	if got, want := systemItems(&Module{}), "system-agents"; got != want {
		t.Errorf("policy_first off: System items = %q, want %q", got, want)
	}
	on := &Module{config: ModuleConfig{PolicyFirst: true}}
	if got, want := systemItems(on), "system-agents,system-agent-approvals"; got != want {
		t.Errorf("policy_first on: System items = %q, want %q", got, want)
	}
}

func TestAgentDetailApprovalControlsRequireWorkflowAdmin(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewAgentIndexStore(pool)
	mod := &Module{indexStore: store, logger: slogt.New(t)}
	tenantUUID := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	insertAgentRun(t, pool, tenantUUID, AgentRunRow{
		WorkflowID:         "approval-workflow",
		RunID:              "approval-run",
		AgentLabel:         "test-agent",
		InitialPrompt:      "test prompt",
		Choices:            []byte(`{"DONE":"the task is finished"}`),
		Tools:              []byte("[]"),
		Status:             "RUNNING",
		WaitingForApproval: false,
		StartedAt:          time.Now().UTC(),
		IndexedByVersion:   AgentIndexerVersion,
		CreatedAt:          time.Now().UTC(),
	})

	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}})
	if err := store.InsertMessage(ctx, "approval-workflow", "approval-run", 1, 1, "assistant", "stale_indexed_code()"); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name         string
		canAdmin     bool
		wantControls bool
		state        string
		queryErr     error
		rejected     bool
	}{
		{name: "admin sees live proposal", canAdmin: true, wantControls: true, state: `{"protocol_version":1,"pending":{"call_id":"live-call-token","tool_name":"bash","code":"live_exact_code()","iteration":2}}`},
		{name: "legacy admin sees live proposal", canAdmin: true, wantControls: true, state: `{"protocol_version":0,"pending":{"tool_name":"bash","code":"live_exact_code()","iteration":2}}`},
		{name: "query unavailable preserves history", canAdmin: true, queryErr: errors.New("query unavailable")},
		{name: "query timeout preserves history", canAdmin: true, queryErr: context.DeadlineExceeded},
		{name: "closed run hides controls", canAdmin: true, rejected: true},
		{name: "no pending proposal hides controls", canAdmin: true, state: `{"protocol_version":1}`},
		{name: "unknown protocol hides controls", canAdmin: true, state: `{"protocol_version":2,"pending":{"call_id":"live-call-token","code":"live_exact_code()"}}`},
		{name: "viewer does not see approval controls", state: `{"protocol_version":1,"pending":{"call_id":"live-call-token","code":"live_exact_code()"}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}})
			ctx = temporalutil.WithClient(ctx, &recordingApprovalClient{state: test.state, queryErr: test.queryErr, rejected: test.rejected})
			ctx = rbac.ContextWithScopeChecker(ctx, func(_ context.Context, scope string) bool {
				return test.canAdmin && scope == rbac.ScopeWorkflowAdmin
			})
			req := httptest.NewRequest(http.MethodGet, "/system/agents/approval-workflow?run_id=approval-run", nil).WithContext(ctx)
			req.SetPathValue("workflowID", "approval-workflow")
			response := httptest.NewRecorder()

			mod.getAgentDetailHandler(response, req)

			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
			}
			body := response.Body.String()
			hasControls := strings.Contains(body, "sendApproval('approve')")
			if hasControls != test.wantControls {
				t.Errorf("approval controls present = %t, want %t", hasControls, test.wantControls)
			}
			if test.queryErr != nil && !strings.Contains(body, "Approval is temporarily unavailable") {
				t.Error("approval unavailable message missing")
			}
			if !strings.Contains(body, "stale_indexed_code()") {
				t.Error("indexed conversation history missing")
			}
			if test.wantControls && !strings.Contains(body, "live_exact_code()") {
				t.Error("live proposal code missing")
			}
			if test.wantControls && strings.Contains(test.state, `"protocol_version":1`) && !strings.Contains(body, `data-approval-call-id="live-call-token"`) {
				t.Error("live proposal token missing")
			}
			if test.wantControls {
				// The controls lead the left panel: an approver must not have to
				// scroll past the choices and the tools to find them.
				choices := strings.Index(body, "Available Choices")
				if choices < 0 {
					t.Fatal("choices card missing; the order check needs it")
				}
				if strings.Index(body, "sendApproval('approve')") > choices {
					t.Error("approval controls render after the choices card")
				}
			}
			if !strings.Contains(body, "call_id") {
				t.Error("approval submission omits call_id")
			}
		})
	}
}

// The tool-call rows hold who approved what and what the policy answered. A
// run page without them would read as if nothing had been decided, so a load
// that fails is an error and not a page with the records missing.
func TestAgentDetailIsAnErrorWhenToolCallsCannotBeLoaded(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	mod := &Module{indexStore: NewAgentIndexStore(pool), logger: slogt.New(t)}
	tenantUUID := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	insertAgentRun(t, pool, tenantUUID, AgentRunRow{
		WorkflowID:       "record-workflow",
		RunID:            "record-run",
		AgentLabel:       "test-agent",
		InitialPrompt:    "test prompt",
		Choices:          []byte(`{"DONE":"the task is finished"}`),
		Tools:            []byte("[]"),
		Status:           "RUNNING",
		StartedAt:        time.Now().UTC(),
		IndexedByVersion: AgentIndexerVersion,
		CreatedAt:        time.Now().UTC(),
	})

	request := func() *httptest.ResponseRecorder {
		ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}})
		ctx = temporalutil.WithClient(ctx, &recordingApprovalClient{state: `{"protocol_version":1}`})
		ctx = rbac.ContextWithScopeChecker(ctx, func(context.Context, string) bool { return false })
		req := httptest.NewRequest(http.MethodGet, "/system/agents/record-workflow?run_id=record-run", nil).WithContext(ctx)
		req.SetPathValue("workflowID", "record-workflow")
		response := httptest.NewRecorder()
		mod.getAgentDetailHandler(response, req)
		return response
	}
	if response := request(); response.Code != http.StatusOK {
		t.Fatalf("with the records readable: status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}

	// The test database is this test's own, so the table can be taken away to
	// make the load fail.
	if _, err := pool.Exec(t.Context(), `ALTER TABLE agent_tool_calls RENAME TO agent_tool_calls_unavailable`); err != nil {
		t.Fatal(err)
	}
	if response := request(); response.Code != http.StatusInternalServerError {
		t.Fatalf("with the records unreadable: status = %d, want %d: %s", response.Code, http.StatusInternalServerError, response.Body.String())
	}
}

func TestSendApprovalHandlerScopesSignalsToTenantOwnedRun(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewAgentIndexStore(pool)
	mod := &Module{indexStore: store, logger: slogt.New(t)}
	tenantA := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	tenantB := uuid.MustParse("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
	startedAt := time.Now().UTC()

	for _, run := range []struct {
		tenantUUID uuid.UUID
		workflowID string
		runID      string
	}{
		{tenantUUID: tenantA, workflowID: "shared-workflow", runID: "tenant-a-run"},
		{tenantUUID: tenantA, workflowID: "other-workflow", runID: "tenant-a-other-workflow"},
		{tenantUUID: tenantB, workflowID: "shared-workflow", runID: "tenant-b-run"},
	} {
		insertAgentRun(t, pool, run.tenantUUID, AgentRunRow{
			WorkflowID:         run.workflowID,
			RunID:              run.runID,
			AgentLabel:         "test-agent",
			InitialPrompt:      "test prompt",
			Choices:            []byte("{}"),
			Tools:              []byte("[]"),
			Status:             "RUNNING",
			WaitingForApproval: true,
			StartedAt:          startedAt,
			IndexedByVersion:   AgentIndexerVersion,
			CreatedAt:          startedAt,
		})
	}

	sendRequest := func(t *testing.T, workflowID string, values url.Values, overrides ...*recordingApprovalClient) (*httptest.ResponseRecorder, *recordingApprovalClient) {
		t.Helper()
		temporalClient := &recordingApprovalClient{state: `{"protocol_version":1,"pending":{"call_id":"pending-call","tool_name":"bash","code":"run()"}}`}
		if len(overrides) != 0 {
			temporalClient = overrides[0]
		}
		ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantA}})
		ctx = temporalutil.WithClient(ctx, temporalClient)
		req := httptest.NewRequest(http.MethodPost, "/system/agents/"+workflowID+"/approve", strings.NewReader(values.Encode())).WithContext(ctx)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("workflowID", workflowID)
		response := httptest.NewRecorder()
		mod.sendApprovalHandler(response, req)
		return response, temporalClient
	}

	t.Run("signals the exact tenant-owned run", func(t *testing.T) {
		response, temporalClient := sendRequest(t, "shared-workflow", url.Values{
			"decision": {"approve"},
			"run_id":   {"tenant-a-run"},
			"call_id":  {"pending-call"},
		})
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
		}
		if len(temporalClient.signals) != 1 {
			t.Fatalf("SignalWorkflow calls = %d, want 1", len(temporalClient.signals))
		}
		got := temporalClient.signals[0]
		if got.workflowID != "shared-workflow" || got.runID != "tenant-a-run" || got.signalName != "approve-deny-call" {
			t.Fatalf("SignalWorkflow call = %+v, want exact tenant-owned run approval", got)
		}
		payload, err := json.Marshal(got.arg)
		if err != nil {
			t.Fatal(err)
		}
		var decision map[string]string
		if err := json.Unmarshal(payload, &decision); err != nil {
			t.Fatal(err)
		}
		if decision["call_id"] != "pending-call" || decision["decision"] != "approve" {
			t.Fatalf("signal payload = %s", payload)
		}
		if len(temporalClient.queries) != 1 {
			t.Fatalf("query count = %d", len(temporalClient.queries))
		}
		query := temporalClient.queries[0]
		if query.WorkflowID != "shared-workflow" || query.RunID != "tenant-a-run" || query.QueryType != "agent-approval-state" || query.QueryRejectCondition != enumspb.QUERY_REJECT_CONDITION_NOT_OPEN {
			t.Fatalf("query = %+v", query)
		}
	})

	// The call ID binds the decision; the route also says who sent it and when,
	// which the workflow keeps for the run's record. Without a signed-in caller
	// the approver is recorded as anonymous.
	t.Run("the decision carries the signed-in approver and the time", func(t *testing.T) {
		for _, test := range []struct{ email, want string }{{"approver@example.com", "approver@example.com"}, {"", "anonymous"}} {
			temporalClient := &recordingApprovalClient{state: `{"protocol_version":1,"pending":{"call_id":"pending-call","tool_name":"bash","code":"run()"}}`}
			ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantA}})
			ctx = temporalutil.WithClient(ctx, temporalClient)
			if test.email != "" {
				ctx = token.ContextWithClaims(ctx, &token.Claims{Subject: "user-1", Email: test.email})
			}
			values := url.Values{"decision": {"approve"}, "run_id": {"tenant-a-run"}, "call_id": {"pending-call"}}
			req := httptest.NewRequest(http.MethodPost, "/system/agents/shared-workflow/approve", strings.NewReader(values.Encode())).WithContext(ctx)
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.SetPathValue("workflowID", "shared-workflow")
			response := httptest.NewRecorder()
			mod.sendApprovalHandler(response, req)
			if response.Code != http.StatusOK || len(temporalClient.signals) != 1 {
				t.Fatalf("status = %d, signals = %d: %s", response.Code, len(temporalClient.signals), response.Body.String())
			}
			decision, ok := temporalClient.signals[0].arg.(ApprovalDecision)
			if !ok || decision.CallID != "pending-call" || decision.Approver != test.want || decision.ApprovedAt.IsZero() {
				t.Fatalf("approval payload = %+v, want approver %q with a time", temporalClient.signals[0].arg, test.want)
			}
		}
	})

	for _, test := range []struct {
		name       string
		state      string
		callID     string
		decision   string
		queryErr   error
		signalErr  error
		rejected   bool
		wantStatus int
		legacy     bool
	}{
		{name: "legacy approval explicitly queried", state: `{"protocol_version":0,"pending":{"code":"run()"}}`, decision: "deny", wantStatus: 200, legacy: true},
		{name: "missing call ID", state: `{"protocol_version":1,"pending":{"call_id":"pending-call"}}`, decision: "approve", wantStatus: 400},
		{name: "stale call ID", state: `{"protocol_version":1,"pending":{"call_id":"pending-call"}}`, callID: "old-call", decision: "approve", wantStatus: 409},
		{name: "not pending", state: `{"protocol_version":1}`, callID: "pending-call", decision: "approve", wantStatus: 409},
		{name: "closed with pending state", state: `{"protocol_version":1,"pending":{"call_id":"pending-call"}}`, callID: "pending-call", decision: "approve", rejected: true, wantStatus: 409},
		{name: "query unavailable", queryErr: errors.New("query unavailable"), callID: "pending-call", decision: "approve", wantStatus: 503},
		{name: "query timeout sends no signal", queryErr: context.DeadlineExceeded, callID: "pending-call", decision: "approve", wantStatus: 503},
		{name: "missing query during mixed rollout", queryErr: errors.New("unknown query type"), decision: "approve", wantStatus: 503},
		{name: "malformed query result", state: `not json`, callID: "pending-call", decision: "approve", wantStatus: 503},
		{name: "unrecognized protocol", state: `{"protocol_version":2,"pending":{"call_id":"pending-call"}}`, callID: "pending-call", decision: "approve", wantStatus: 503},
		{name: "missing protocol must not infer legacy", state: `{"pending":{"code":"run()"}}`, decision: "approve", wantStatus: 503},
		{name: "bound proposal missing call ID", state: `{"protocol_version":1,"pending":{"code":"run()"}}`, callID: "pending-call", decision: "approve", wantStatus: 503},
		{name: "legacy without pending", state: `{"protocol_version":0}`, decision: "approve", wantStatus: 409},
		{name: "invalid decision", decision: "accept", wantStatus: 400},
		{name: "signal backend unavailable", state: `{"protocol_version":1,"pending":{"call_id":"pending-call"}}`, callID: "pending-call", decision: "approve", signalErr: errors.New("backend unavailable"), wantStatus: 503},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := &recordingApprovalClient{state: test.state, queryErr: test.queryErr, rejected: test.rejected, signalErr: test.signalErr}
			response, _ := sendRequest(t, "shared-workflow", url.Values{"decision": {test.decision}, "run_id": {"tenant-a-run"}, "call_id": {test.callID}}, c)
			if response.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d: %s", response.Code, test.wantStatus, response.Body.String())
			}
			if test.legacy {
				if len(c.signals) != 1 || c.signals[0].signalName != approveOrDenySignalName || c.signals[0].arg != "deny" {
					t.Fatalf("legacy signals = %+v", c.signals)
				}
			} else if test.signalErr == nil && len(c.signals) != 0 {
				t.Fatalf("unexpected signals: %+v", c.signals)
			}
		})
	}

	for _, test := range []struct {
		name       string
		workflowID string
		runID      string
		wantStatus int
	}{
		{name: "rejects another tenant's run", workflowID: "shared-workflow", runID: "tenant-b-run", wantStatus: http.StatusNotFound},
		{name: "rejects a workflow and run mismatch", workflowID: "other-workflow", runID: "tenant-a-run", wantStatus: http.StatusNotFound},
		{name: "rejects a nonexistent run", workflowID: "shared-workflow", runID: "missing-run", wantStatus: http.StatusNotFound},
		{name: "requires a run ID", workflowID: "shared-workflow", runID: "", wantStatus: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, temporalClient := sendRequest(t, test.workflowID, url.Values{
				"decision": {"approve"},
				"run_id":   {test.runID},
			})
			if response.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d: %s", response.Code, test.wantStatus, response.Body.String())
			}
			if len(temporalClient.signals) != 0 {
				t.Fatalf("SignalWorkflow calls = %d, want 0", len(temporalClient.signals))
			}
			if len(temporalClient.queries) != 0 {
				t.Fatalf("queries for inaccessible run = %d, want 0", len(temporalClient.queries))
			}
		})
	}
}

func TestRenderAgentMessageUsesSafeMarkdown(t *testing.T) {
	for _, input := range []string{`<img src=x onerror=alert(1)>`, `[click](javascript:alert%281%29)`, `<script>alert(1)</script>`} {
		rendered, err := renderAgentMessage(input)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{`<img`, `<script`, `href="javascript:`} {
			if strings.Contains(string(rendered), forbidden) {
				t.Errorf("active content %q in %s", forbidden, rendered)
			}
		}
	}
	rendered, err := renderAgentMessage("**agent response**")
	if err != nil || !strings.Contains(string(rendered), "<strong>agent response</strong>") {
		t.Fatalf("normal message = %s, error = %v", rendered, err)
	}
}

func TestIterationsTimelineEscapesEventType(t *testing.T) {
	rendered := string(iterationsTimelineFormatter(TimelineData{
		Iterations:  []IterationSummary{{ToolName: "choose"}},
		FinalChoice: `"><img src=x onerror=alert(1)>`,
	}))
	if !strings.Contains(rendered, "<timeline-event") {
		t.Fatalf("no timeline event in %s", rendered)
	}
	if strings.Contains(rendered, "<img") {
		t.Errorf("choice injected markup into %s", rendered)
	}
	if !strings.Contains(rendered, `event-type="&#34;&gt;&lt;img src=x onerror=alert(1)&gt;"`) {
		t.Errorf("timeline event does not carry the escaped choice: %s", rendered)
	}
}
