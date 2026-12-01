// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestPipelineNotificationAPILifecycle(t *testing.T) {
	pool := newTouchlessTestDB(t)
	defer pool.Close()

	sendCtx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenant.DefaultTenantUUID.String())
	slack := &fakeSlackDirectSender{}
	m := &Module{logger: slogt.New(t), pool: pool, slackDirectSender: slack}
	args := sendPipelineNotificationArgs{
		Channel:         "test-channel",
		Status:          "NEEDS_ACTION",
		ScriptName:      pipeline.TouchlessPipelineScriptName,
		EntrypointName:  pipeline.TouchlessPipelineEntrypointName,
		PipelineRunID:   1,
		Phase:           "MNST",
		TestName:        "mnst-test",
		NodeHostnames:   []string{"node-1"},
		Reason:          "manual review required",
		Action:          "Review the result.",
		NotificationKey: "failure-cap:MNST:mnst-test:domain-1",
		DomainName:      "domain-1",
	}
	emptyArgs := args
	emptyArgs.NodeHostnames = nil
	if err := m.sendPipelineNotification(sendCtx, emptyArgs); err != nil {
		t.Fatalf("send initial empty notification: %v", err)
	}
	var initialStateCount int
	if err := pool.QueryRow(t.Context(), `SELECT COUNT(*) FROM screentest_pipeline_notification_state`).Scan(&initialStateCount); err != nil {
		t.Fatalf("count initial notification states: %v", err)
	}
	if initialStateCount != 0 {
		t.Fatalf("initial empty notification created %d states, want 0", initialStateCount)
	}

	if err := m.sendPipelineNotification(sendCtx, args); err != nil {
		t.Fatalf("send notification: %v", err)
	}

	get := func(t *testing.T) []*pipelineNotificationState {
		t.Helper()
		notifications, err := getPipelineNotificationsByTopologyScope(t.Context(), pool, pipeline.TouchlessPipelineScope(), "domain-1", "")
		if err != nil {
			t.Fatalf("get notifications: %v", err)
		}
		return notifications
	}

	notifications := get(t)
	if len(notifications) != 1 {
		t.Fatalf("notifications = %d, want 1", len(notifications))
	}
	if !notifications[0].Active || notifications[0].Reason != args.Reason {
		t.Fatalf("notification = %+v", notifications[0])
	}
	fragmentRequest := httptest.NewRequest(http.MethodGet, "/screen-test/domain/domain-1/notifications", nil).WithContext(
		tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID}}))
	fragmentRequest.SetPathValue("domain", "domain-1")
	fragmentResponse := httptest.NewRecorder()
	m.handleDomainNotificationsFragment(fragmentResponse, fragmentRequest)
	if fragmentResponse.Code != http.StatusOK {
		t.Fatalf("notification fragment status = %d, body = %s", fragmentResponse.Code, fragmentResponse.Body.String())
	}
	if got := fragmentResponse.Header().Get("X-Open-Notification-Count"); got != "1" {
		t.Fatalf("notification fragment open count = %q, want 1", got)
	}
	if !strings.Contains(fragmentResponse.Body.String(), args.Reason) {
		t.Fatalf("notification fragment does not contain reason %q: %s", args.Reason, fragmentResponse.Body.String())
	}

	w := performPipelineNotificationAction(t, m.handleDismissPipelineNotification, notifications[0].identity(), "dismiss")
	if w.Code != http.StatusNoContent {
		t.Fatalf("dismiss status = %d, body = %s", w.Code, w.Body.String())
	}

	notifications = get(t)
	if notifications[0].DismissedAt == nil || notifications[0].DismissedBy == nil {
		t.Fatalf("dismissal was not persisted: %+v", notifications[0])
	}

	// Re-observing an identical condition must preserve the operator dismissal.
	args.PipelineRunID = 2
	if err := m.sendPipelineNotification(sendCtx, args); err != nil {
		t.Fatalf("send unchanged notification: %v", err)
	}
	if got := get(t)[0]; got.DismissedAt == nil {
		t.Fatal("unchanged condition reopened a dismissed notification")
	}

	reopen := func(t *testing.T, identity pipelineNotificationIdentity) {
		t.Helper()
		reopenResponse := performPipelineNotificationAction(t, m.handleReopenPipelineNotification, identity, "reopen")
		if reopenResponse.Code != http.StatusNoContent {
			t.Fatalf("reopen status = %d, body = %s", reopenResponse.Code, reopenResponse.Body.String())
		}
	}

	reopen(t, notifications[0].identity())
	reopened := get(t)[0]
	if !reopened.Active || reopened.DismissedAt != nil || reopened.DismissedBy != nil {
		t.Fatalf("dismissed notification was not reopened: %+v", reopened)
	}

	// Reopening changes only the UI lifecycle. Re-observing the same condition
	// must not send another Slack notification.
	args.PipelineRunID = 3
	if err := m.sendPipelineNotification(sendCtx, args); err != nil {
		t.Fatalf("send unchanged notification after reopen: %v", err)
	}
	if len(slack.sent) != 1 {
		t.Fatalf("Slack messages after reopening unchanged notification = %d, want 1", len(slack.sent))
	}

	// A changed condition is a new state and must become visible again.
	args.PipelineRunID = 4
	args.Reason = "the affected set changed"
	if err := m.sendPipelineNotification(sendCtx, args); err != nil {
		t.Fatalf("send changed notification: %v", err)
	}
	if got := get(t)[0]; got.DismissedAt != nil {
		t.Fatal("changed condition remained dismissed")
	}

	counts, err := getActivePipelineNotificationSummariesByDomains(t.Context(), pool, pipeline.TouchlessPipelineScope(), map[string][]string{"domain-1": nil, "other": nil})
	if err != nil {
		t.Fatalf("get active counts: %v", err)
	}
	if counts["domain-1"].totalOpen() != 1 || counts["other"].totalOpen() != 0 {
		t.Fatalf("active counts = %v", counts)
	}

	const dismissedBy = "operator@example.com"
	changedNotification := get(t)[0]
	err = dismissPipelineNotification(t.Context(), pool, changedNotification.identity(), dismissedBy)
	if err != nil {
		t.Fatalf("dismiss changed notification: %v", err)
	}
	dismissedBeforeClear := get(t)[0]
	if dismissedBeforeClear.DismissedAt == nil || dismissedBeforeClear.DismissedBy == nil {
		t.Fatalf("dismissal before automatic clear was not persisted: %+v", dismissedBeforeClear)
	}
	dismissedAt := *dismissedBeforeClear.DismissedAt

	// An empty affected set is Touchless's automatic clear signal. The state is
	// closed without discarding the preceding condition's hosts or last dismissal.
	args.PipelineRunID = 5
	args.NodeHostnames = nil
	err = m.sendPipelineNotification(sendCtx, args)
	if err != nil {
		t.Fatalf("send automatic clear: %v", err)
	}
	automaticallyCleared := get(t)[0]
	if automaticallyCleared.Active || automaticallyCleared.ClearedAt == nil {
		t.Fatalf("automatic clear state = %+v", automaticallyCleared)
	}
	if len(automaticallyCleared.NodeHostnames) != 1 || automaticallyCleared.NodeHostnames[0] != "node-1" {
		t.Fatalf("automatic clear discarded affected hosts: %v", automaticallyCleared.NodeHostnames)
	}
	if automaticallyCleared.DismissedAt == nil || !automaticallyCleared.DismissedAt.Equal(dismissedAt) {
		t.Fatalf("automatic clear discarded dismissed_at: %+v", automaticallyCleared)
	}
	if automaticallyCleared.DismissedBy == nil || *automaticallyCleared.DismissedBy != dismissedBy {
		t.Fatalf("automatic clear discarded dismissed_by: %+v", automaticallyCleared)
	}
	counts, err = getActivePipelineNotificationSummariesByDomains(t.Context(), pool, pipeline.TouchlessPipelineScope(), map[string][]string{"domain-1": nil})
	if err != nil {
		t.Fatalf("get active counts after clear: %v", err)
	}
	if counts["domain-1"] != (pipelineNotificationSummary{}) {
		t.Fatalf("active counts after clear = %v", counts)
	}

	// Operators can reopen only their own dismissals; a pipeline-cleared
	// condition remains closed until Touchless observes it again.
	reopenResponse := performPipelineNotificationAction(
		t,
		m.handleReopenPipelineNotification,
		automaticallyCleared.identity(),
		"reopen",
	)
	if reopenResponse.Code != http.StatusNotFound {
		t.Fatalf("reopen cleared notification status = %d, want 404", reopenResponse.Code)
	}
	if got := get(t)[0]; got.Active || got.ClearedAt == nil {
		t.Fatalf("manual reopen changed pipeline-cleared state: %+v", got)
	}
	dismissResponse := performPipelineNotificationAction(
		t,
		m.handleDismissPipelineNotification,
		automaticallyCleared.identity(),
		"dismiss",
	)
	if dismissResponse.Code != http.StatusNotFound {
		t.Fatalf("dismiss cleared notification status = %d, want 404", dismissResponse.Code)
	}

	args.PipelineRunID = 6
	args.NodeHostnames = []string{"node-1"}
	err = m.sendPipelineNotification(sendCtx, args)
	if err != nil {
		t.Fatalf("send condition observed after automatic clear: %v", err)
	}
	reopened = get(t)[0]
	if !reopened.Active || reopened.ClearedAt != nil || reopened.DismissedAt != nil || reopened.DismissedBy != nil {
		t.Fatalf("Touchless did not reopen cleared condition: %+v", reopened)
	}
	if len(slack.sent) != 3 {
		t.Fatalf("Slack messages after Touchless reopened condition = %d, want 3", len(slack.sent))
	}
}

func TestPipelineNotificationScopeQueriesAndCounts(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	defer pool.Close()

	m := &Module{pool: pool, slackDirectSender: &fakeSlackDirectSender{}}
	baseArgs := sendPipelineNotificationArgs{
		Channel:        "test-channel",
		Status:         "NEEDS_ACTION",
		ScriptName:     pipeline.TouchlessPipelineScriptName,
		EntrypointName: pipeline.TouchlessPipelineEntrypointName,
		Phase:          "SNST",
		TestName:       "snst-test",
		Reason:         "manual review required",
	}
	send := func(key, domainName, rackName, hostname string, runID int64) sendPipelineNotificationArgs {
		t.Helper()
		args := baseArgs
		args.NotificationKey = key
		args.DomainName = domainName
		args.RackName = rackName
		args.NodeHostnames = []string{hostname}
		args.PipelineRunID = runID
		if err := m.sendPipelineNotification(tenantcontext.WithTenantUUIDInContext(t.Context(), tenant.DefaultTenantUUID.String()), args); err != nil {
			t.Fatalf("send notification %q: %v", key, err)
		}
		return args
	}

	send("domain-a", "domain-a", "", "node-domain", 1)
	send("domain-a:rack-a", "domain-a", "rack-a", "node-a", 2)
	send("domain-a:rack-b", "domain-a", "rack-b", "node-b", 3)
	send("domain-b:rack-a", "domain-b", "rack-a", "node-other-domain", 4)
	send("domain-a:typo", "domain-a", "rack-typo", "node-typo", 5)

	domainNotifications, err := getPipelineNotificationsByTopologyScope(t.Context(), pool, pipeline.TouchlessPipelineScope(), "domain-a", "")
	if err != nil {
		t.Fatalf("get domain notifications: %v", err)
	}
	if len(domainNotifications) != 1 || domainNotifications[0].NotificationKey != "domain-a" || domainNotifications[0].RackName != "" {
		t.Fatalf("domain-native notifications = %+v, want only domain-a", domainNotifications)
	}
	rackNotifications, err := getPipelineNotificationsByTopologyScope(t.Context(), pool, pipeline.TouchlessPipelineScope(), "domain-a", "rack-a")
	if err != nil {
		t.Fatalf("get rack notifications: %v", err)
	}
	if len(rackNotifications) != 1 || rackNotifications[0].NotificationKey != "domain-a:rack-a" || rackNotifications[0].RackName != "rack-a" {
		t.Fatalf("rack-a notifications = %+v, want only domain-a:rack-a", rackNotifications)
	}
	otherDomainRackNotifications, err := getPipelineNotificationsByTopologyScope(t.Context(), pool, pipeline.TouchlessPipelineScope(), "domain-b", "rack-a")
	if err != nil {
		t.Fatalf("get same-named rack from other domain: %v", err)
	}
	if len(otherDomainRackNotifications) != 1 || otherDomainRackNotifications[0].NotificationKey != "domain-b:rack-a" {
		t.Fatalf("domain-b rack-a notifications = %+v", otherDomainRackNotifications)
	}

	domainCounts, err := getActivePipelineNotificationSummariesByDomains(t.Context(), pool, pipeline.TouchlessPipelineScope(), map[string][]string{"domain-a": {"rack-a", "rack-b"}, "domain-b": {"rack-a"}})
	if err != nil {
		t.Fatalf("get domain-native notification counts: %v", err)
	}
	if domainCounts["domain-a"] != (pipelineNotificationSummary{DomainActions: 1, RackActions: 2}) || domainCounts["domain-b"] != (pipelineNotificationSummary{RackActions: 1}) {
		t.Fatalf("domain notification summaries = %v", domainCounts)
	}
	rackCounts, err := getActivePipelineNotificationCountsByRacks(t.Context(), pool, pipeline.TouchlessPipelineScope(), "domain-a", []string{"rack-a", "rack-b", "missing"})
	if err != nil {
		t.Fatalf("get rack notification counts: %v", err)
	}
	if rackCounts["rack-a"] != 1 || rackCounts["rack-b"] != 1 || rackCounts["missing"] != 0 {
		t.Fatalf("domain-a rack notification counts = %v, want rack-a:1 rack-b:1", rackCounts)
	}
	for _, tt := range []struct {
		name  string
		racks []string
		want  int
	}{
		{name: "renamed rack", racks: []string{"rack-renamed", "rack-b"}, want: 1},
		{name: "removed rack", racks: []string{"rack-b"}, want: 1},
		{name: "no current racks", want: 0},
		{name: "restored rack", racks: []string{"rack-a", "rack-b"}, want: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			summaries, err := getActivePipelineNotificationSummariesByDomains(t.Context(), pool, pipeline.TouchlessPipelineScope(), map[string][]string{
				"domain-a": tt.racks,
				"domain-b": {"rack-a"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := summaries["domain-a"]; got != (pipelineNotificationSummary{DomainActions: 1, RackActions: tt.want}) {
				t.Fatalf("domain-a summary = %+v, want 1 domain action and %d rack actions", got, tt.want)
			}
			if got := summaries["domain-b"]; got != (pipelineNotificationSummary{RackActions: 1}) {
				t.Fatalf("domain-b summary = %+v, want 1 rack action", got)
			}
			racks, err := getActivePipelineNotificationCountsByRacks(t.Context(), pool, pipeline.TouchlessPipelineScope(), "domain-a", tt.racks)
			if err != nil {
				t.Fatal(err)
			}
			total := 0
			for _, count := range racks {
				total += count
			}
			if total != summaries["domain-a"].RackActions {
				t.Fatalf("rack table total = %d, summary = %+v", total, summaries["domain-a"])
			}
		})
	}
}

func TestPipelineNotificationDomainSummary(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	defer pool.Close()
	m := &Module{pool: pool, logger: slogt.New(t), slackDirectSender: &fakeSlackDirectSender{}}
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), uuid.NewString())
	seedTouchlessPipelines(t, ctx, pool)
	args := sendPipelineNotificationArgs{
		Channel: "test-channel", ScriptName: pipeline.TouchlessPipelineScriptName, EntrypointName: pipeline.TouchlessPipelineEntrypointName,
		Status: "NEEDS_ACTION", DomainName: "domain-a", PipelineRunID: 1,
	}
	for _, fixture := range []struct {
		key, rack, entrypoint string
		hosts                 []string
	}{
		{"domain", "", pipeline.TouchlessPipelineEntrypointName, []string{"node-1", "node-2"}},
		{"domain-dismissed", "", pipeline.TouchlessPipelineEntrypointName, []string{"node-domain-dismissed"}},
		{"domain-cleared", "", pipeline.TouchlessPipelineEntrypointName, []string{"node-domain-cleared"}},
		{"rack", "rack-a", pipeline.TouchlessPipelineEntrypointName, []string{"node-2", "node-3"}},
		{"rack", "rack-a", pipeline.TouchlessPipelineSpecEntrypointName, []string{"node-spec"}},
		{"dismissed", "rack-a", pipeline.TouchlessPipelineEntrypointName, []string{"node-dismissed"}},
		{"cleared", "rack-b", pipeline.TouchlessPipelineEntrypointName, []string{"node-cleared"}},
	} {
		args.NotificationKey, args.RackName, args.EntrypointName = fixture.key, fixture.rack, fixture.entrypoint
		args.NodeHostnames = fixture.hosts
		if err := m.sendPipelineNotification(ctx, args); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(fixture.key, "dismissed") {
			identity := pipelineNotificationIdentity{Channel: args.Channel, ScriptName: args.ScriptName, EntrypointName: args.EntrypointName, NotificationKey: args.NotificationKey}
			if err := dismissPipelineNotification(ctx, pool, identity, "operator@example.com"); err != nil {
				t.Fatal(err)
			}
		}
		if strings.HasSuffix(fixture.key, "cleared") {
			args.NodeHostnames = nil
			if err := m.sendPipelineNotification(ctx, args); err != nil {
				t.Fatal(err)
			}
		}
	}
	args.NodeHostnames = []string{"node-other-tenant"}
	if err := m.sendPipelineNotification(tenantcontext.WithTenantUUIDInContext(t.Context(), uuid.NewString()), args); err != nil {
		t.Fatal(err)
	}
	args.DomainName = "domain-b"
	args.NotificationKey = "other-domain"
	if err := m.sendPipelineNotification(ctx, args); err != nil {
		t.Fatal(err)
	}
	args.DomainName = "domain-a"
	args.RackName = "rack-a"
	args.ScriptName = "other.star"
	args.NotificationKey = "rack"
	args.NodeHostnames = []string{"node-other-script"}
	if err := m.sendPipelineNotification(ctx, args); err != nil {
		t.Fatal(err)
	}

	counts, err := getActivePipelineNotificationSummariesByDomains(ctx, pool, pipeline.TouchlessPipelineScope(), map[string][]string{"domain-a": {"rack-a", "rack-b"}, "missing": nil})
	if err != nil {
		t.Fatal(err)
	}
	if want := (pipelineNotificationSummary{DomainActions: 1, RackActions: 1}); counts["domain-a"] != want || counts["missing"] != (pipelineNotificationSummary{}) {
		t.Fatalf("summaries = %+v, want domain-a:%+v and no missing domain", counts, want)
	}
	if empty, err := getActivePipelineNotificationSummariesByDomains(ctx, pool, pipeline.TouchlessPipelineScope(), nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty domain selection = %v, %v", empty, err)
	}
	for _, registered := range testRegistrations {
		summaries, err := getActivePipelineNotificationSummariesByDomains(ctx, pool, registered.Scope, map[string][]string{"domain-a": {"rack-a", "rack-b"}})
		if err != nil {
			t.Fatal(err)
		}
		want := pipelineNotificationSummary{RackActions: 1}
		if registered.Name == liveResultsView {
			want.DomainActions = 1
		}
		if summaries["domain-a"] != want {
			t.Errorf("%s summary = %+v, want %+v", registered.Name, summaries["domain-a"], want)
		}
		rackCounts, err := getActivePipelineNotificationCountsByRacks(ctx, pool, registered.Scope, "domain-a", []string{"rack-a", "rack-b"})
		if err != nil {
			t.Fatal(err)
		}
		if rackCounts["rack-a"] != 1 || rackCounts["rack-b"] != 0 {
			t.Errorf("%s rack counts = %v, want rack-a:1", registered.Name, rackCounts)
		}
	}

	for _, tt := range []struct {
		name, rack, open string
		query, label     string
		want, unwanted   []string
	}{
		{
			name: "domain", open: "1", label: liveResultsView,
			want:     []string{"node-1", "node-domain-dismissed", "node-domain-cleared", "2 recent"},
			unwanted: []string{"Rack actions", "Rack rack-", "node-3", "node-dismissed"},
		},
		{
			name: "rack-a", rack: "rack-a", open: "1", label: liveResultsView,
			want:     []string{"node-3", "node-dismissed", "1 recent"},
			unwanted: []string{"Domain actions", "Domain domain-a", "Rack rack-b", "node-1", "node-domain-dismissed"},
		},
		{
			name: "rack-b", rack: "rack-b", open: "0", label: liveResultsView,
			want:     []string{"node-cleared", "No open actions for this rack.", "1 recent"},
			unwanted: []string{"Domain actions", "Rack actions", "Domain domain-a", "Rack rack-a", "node-domain-dismissed"},
		},
		{
			name: "spec rack", rack: "rack-a", query: "pipeline=" + specResultsView, label: specResultsView, open: "1",
			want: []string{"node-spec"}, unwanted: []string{"node-3", "node-dismissed", "Notification history"},
		},
		{
			name: "manual domain", query: "view=others", label: "Manual / Other", open: "0",
			want: []string{"Notifications are only available for registered pipelines."}, unwanted: []string{"node-1", "Notification history"},
		},
		{
			name: "manual rack", rack: "rack-a", query: "view=others", label: "Manual / Other", open: "0",
			want: []string{"Notifications are only available for registered pipelines."}, unwanted: []string{"node-3", "Notification history"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/notifications?"+tt.query, nil).WithContext(ctx)
			req.SetPathValue("domain", "domain-a")
			response := httptest.NewRecorder()
			if tt.rack == "" {
				m.handleDomainNotificationsFragment(response, req)
			} else {
				req.SetPathValue("rack", tt.rack)
				m.handleRackNotificationsFragment(response, req)
			}
			if response.Code != http.StatusOK || response.Header().Get("X-Open-Notification-Count") != tt.open {
				t.Fatalf("notifications: status=%d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
			}
			for _, want := range append(tt.want, tt.label) {
				if !strings.Contains(response.Body.String(), want) {
					t.Errorf("fragment missing %q", want)
				}
			}
			for _, unwanted := range append(tt.unwanted, "node-other-tenant", "node-other-script", "Domain domain-b", "All pipelines") {
				if strings.Contains(response.Body.String(), unwanted) {
					t.Errorf("fragment leaked %q", unwanted)
				}
			}
		})
	}
}

func TestPipelineNotificationFragmentValidatesPipeline(t *testing.T) {
	t.Parallel()
	m := &Module{pool: dbtest.NewMaestroTestDB(t)}
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), uuid.NewString())
	for _, handler := range []http.HandlerFunc{m.handleDomainNotificationsFragment, m.handleRackNotificationsFragment} {
		req := httptest.NewRequest(http.MethodGet, "/notifications?pipeline=unknown", nil).WithContext(ctx)
		req.SetPathValue("domain", "domain-a")
		req.SetPathValue("rack", "rack-a")
		response := httptest.NewRecorder()
		handler(response, req)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("unknown pipeline: status=%d, want 400", response.Code)
		}
	}
}

func TestPipelineNotificationAPIValidation(t *testing.T) {
	m := &Module{}

	for _, test := range []struct {
		name    string
		handler http.HandlerFunc
		body    string
	}{
		{name: "dismiss malformed body", handler: m.handleDismissPipelineNotification, body: "{"},
		{name: "dismiss incomplete identity", handler: m.handleDismissPipelineNotification, body: `{"channel":"channel"}`},
		{name: "reopen empty identity", handler: m.handleReopenPipelineNotification, body: `{}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/screen-test/pipeline-notifications/action", strings.NewReader(test.body))
			w := httptest.NewRecorder()
			test.handler(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", w.Code)
			}
		})
	}
}

func performPipelineNotificationAction(
	t *testing.T,
	handler http.HandlerFunc,
	identity pipelineNotificationIdentity,
	action string,
) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(identity)
	if err != nil {
		t.Fatalf("marshal notification identity: %v", err)
	}
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/screen-test/pipeline-notifications/"+action,
		bytes.NewReader(body),
	)
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler(response, req)
	return response
}
