// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestRenderTopologyNotificationsFragment(t *testing.T) {
	now := time.Date(2026, time.July, 22, 9, 30, 0, 0, time.UTC)
	dismissedAt := now.Add(-time.Hour)
	clearedAt := now.Add(-2 * time.Hour)
	dismissedBy := "operator<script>"
	notifications := []*pipelineNotificationState{
		{
			Channel:         "test-channel",
			ScriptName:      "pipeline.star",
			EntrypointName:  "main",
			NotificationKey: "notification-1",
			Active:          true,
			PipelineRunID:   301,
			Phase:           "MNST",
			TestName:        "mnst_test_suite",
			NodeHostnames:   []string{"node-1"},
			Reason:          "Domain <script>needs attention</script>",
			Action:          "Restore quorum",
			StateChangedAt:  now,
		},
		{
			Channel:         "test-channel",
			ScriptName:      "pipeline.star",
			EntrypointName:  "main",
			NotificationKey: "notification-2",
			Active:          true,
			PipelineRunID:   300,
			Phase:           "MRST",
			TestName:        "mrst_test_suite",
			StateChangedAt:  now.Add(-time.Hour),
			DismissedAt:     &dismissedAt,
			DismissedBy:     &dismissedBy,
		},
		{
			Channel:         "test-channel",
			ScriptName:      "pipeline.star",
			EntrypointName:  "main",
			NotificationKey: "notification-3",
			NodeHostnames:   []string{"node-2", "node-3"},
			Active:          false,
			PipelineRunID:   299,
			StateChangedAt:  now.Add(-2 * time.Hour),
			DismissedAt:     &dismissedAt,
			DismissedBy:     &dismissedBy,
			ClearedAt:       &clearedAt,
		},
	}

	fragment, openCount, err := renderTopologyNotificationsFragment(t.Context(), notifications, "domain", testResultsView(liveResultsView), true)
	if err != nil {
		t.Fatalf("renderTopologyNotificationsFragment returned error: %v", err)
	}
	if openCount != 1 {
		t.Fatalf("open count = %d, want 1", openCount)
	}
	html := string(fragment)
	for _, want := range []string{
		`aria-label="Open notifications"`,
		`data-testid="open-notification"`,
		`Affected nodes: 1`,
		`Affected nodes: 0`,
		`Previously affected nodes: 2`,
		`Hosts: node-1`,
		`Hosts: node-2, node-3`,
		`--background: var(--nve-sys-layer-container-background)`,
		`aria-label="Notification history"`,
		`2 recent`,
		`data-testid="notification-history-item"`,
		`<nve-badge status="ignored">Dismissed</nve-badge>`,
		`<nve-badge status="success">Cleared</nve-badge>`,
		`data-notification-action="dismiss"`,
		`<time-renderer timestamp="2026-07-22T09:30:00Z"></time-renderer>`,
		`Domain &lt;script&gt;needs attention&lt;/script&gt;`,
		`Dismissed by operator&lt;script&gt; · <time-renderer timestamp="2026-07-22T08:30:00Z"></time-renderer>`,
		`Previously dismissed by operator&lt;script&gt; · <time-renderer timestamp="2026-07-22T08:30:00Z"></time-renderer>`,
		`Cleared automatically · <time-renderer timestamp="2026-07-22T07:30:00Z"></time-renderer>`,
		`Touchless pipeline`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered fragment does not contain %q:\n%s", want, html)
		}
	}
	if strings.Contains(html, "Domain <script>") {
		t.Fatalf("rendered fragment contains unescaped notification text:\n%s", html)
	}
	if got := strings.Count(html, "<nve-accordion-header>"); got != 1 {
		t.Errorf("history accordion headers = %d, want one for the entire history", got)
	}
	if got := strings.Count(html, `data-testid="notification-history-item"`); got != 2 {
		t.Errorf("history items = %d, want 2", got)
	}
	for _, removed := range []string{"Needs action", "Domain actions:", "Rack actions:", "notification-scope-summary"} {
		if strings.Contains(html, removed) {
			t.Errorf("fragment contains redundant content %q", removed)
		}
	}
	if got := strings.Count(html, `data-notification-action="reopen"`); got != 1 {
		t.Errorf("reopen buttons = %d, want 1; cleared notifications must not be reopenable", got)
	}
	if !strings.Contains(html, `data-notification-key="notification-2"`) {
		t.Errorf("active dismissed notification is missing its reopen action:\n%s", html)
	}
	if strings.Contains(html, `data-notification-key="notification-3"`) {
		t.Errorf("cleared notification has a lifecycle action:\n%s", html)
	}
}

func TestRenderTopologyDomainNotificationsFragmentEmpty(t *testing.T) {
	fragment, openCount, err := renderTopologyNotificationsFragment(t.Context(), nil, "domain", testResultsView(liveResultsView), true)
	if err != nil {
		t.Fatalf("renderTopologyNotificationsFragment returned error: %v", err)
	}
	if openCount != 0 {
		t.Fatalf("open count = %d, want 0", openCount)
	}
	if !strings.Contains(string(fragment), "No open actions for this domain.") {
		t.Fatalf("empty fragment = %q", fragment)
	}
}

func TestRenderTopologyRackNotificationsFragmentEmpty(t *testing.T) {
	fragment, openCount, err := renderTopologyNotificationsFragment(t.Context(), nil, "rack", testResultsView(liveResultsView), true)
	if err != nil {
		t.Fatalf("renderTopologyNotificationsFragment returned error: %v", err)
	}
	if openCount != 0 {
		t.Fatalf("open count = %d, want 0", openCount)
	}
	if !strings.Contains(string(fragment), "No open actions for this rack.") {
		t.Fatalf("empty fragment = %q", fragment)
	}
}

func TestRenderTopologyNotificationsFragmentHidesActionsWithoutManagePermission(t *testing.T) {
	now := time.Date(2026, time.July, 22, 9, 30, 0, 0, time.UTC)
	dismissedAt := now.Add(-time.Hour)
	notifications := []*pipelineNotificationState{
		{
			Active:          true,
			NotificationKey: "open-notification",
			StateChangedAt:  now,
		},
		{
			Active:          true,
			NotificationKey: "dismissed-notification",
			StateChangedAt:  dismissedAt,
			DismissedAt:     &dismissedAt,
		},
	}

	fragment, openCount, err := renderTopologyNotificationsFragment(t.Context(), notifications, "rack", testResultsView(liveResultsView), false)
	if err != nil {
		t.Fatalf("renderTopologyNotificationsFragment returned error: %v", err)
	}
	if openCount != 1 {
		t.Fatalf("open count = %d, want 1", openCount)
	}
	html := string(fragment)
	if strings.Contains(html, `data-notification-action=`) {
		t.Fatalf("view-only fragment contains notification mutation controls:\n%s", html)
	}
	for _, want := range []string{`data-testid="open-notification"`, `aria-label="Notification history"`, "1 recent"} {
		if !strings.Contains(html, want) {
			t.Errorf("view-only fragment does not contain %q:\n%s", want, html)
		}
	}
}

func TestRenderTopologyNotificationsPanel(t *testing.T) {
	const endpoint = `/screen-test/domain/domain%2F1/rack/rack%2F1/notifications?tenant=tenant-a&unsafe=\"><script>`
	page, err := renderTopologyDetailPage(t.Context(), topologyDetailPageView{
		Title:         "Screen Test Rack",
		ScopeLabel:    "Rack",
		Notifications: &topologyNotificationsPanelView{Endpoint: endpoint},
	})
	if err != nil {
		t.Fatalf("renderTopologyDetailPage() error = %v", err)
	}
	html := string(page)
	for _, want := range []string{
		`id="topology-detail-tabs"`,
		`>Rack status</nve-tabs-item`,
		`<span>Action notifications</span>`,
		`data-open-notifications-count`,
		`data-topology-notifications-panel`,
		`data-notifications-endpoint="/screen-test/domain/domain%2F1/rack/rack%2F1/notifications?tenant=tenant-a&amp;unsafe=\&#34;&gt;&lt;script&gt;"`,
		`Loading notifications…`,
		`function loadTopologyNotifications()`,
		`X-Open-Notification-Count`,
		`function handleTopologyNotificationAction(event)`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("notification panel missing %q:\n%s", want, html)
		}
	}
	if strings.Contains(html, endpoint) {
		t.Fatalf("notification panel renders unsafe endpoint without escaping:\n%s", html)
	}
}

func TestHandleDomainNotificationsFragmentValidatesDomain(t *testing.T) {
	m := &Module{}
	for _, domain := range []string{
		"",
		strings.Repeat("d", maxDomainNameLength+1),
	} {
		req := httptest.NewRequest(http.MethodGet, "/screen-test/domain/domain/notifications", nil)
		req.SetPathValue("domain", domain)
		response := httptest.NewRecorder()
		m.handleDomainNotificationsFragment(response, req)
		if response.Code != http.StatusBadRequest {
			t.Errorf("domain %q status = %d, want %d", domain, response.Code, http.StatusBadRequest)
		}
	}
}

func TestHandleDomainNotificationsFragmentRendersEmptyState(t *testing.T) {
	m := &Module{pool: newTouchlessTestDB(t), logger: slogt.New(t)}
	req := httptest.NewRequest(http.MethodGet, "/screen-test/domain/domain-a/notifications", nil).WithContext(tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID}}))
	req.SetPathValue("domain", "domain-a")
	response := httptest.NewRecorder()

	m.handleDomainNotificationsFragment(response, req)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	if got := response.Header().Get("X-Open-Notification-Count"); got != "0" {
		t.Errorf("X-Open-Notification-Count = %q, want 0", got)
	}
	if !strings.Contains(response.Body.String(), "No open actions for this domain.") {
		t.Errorf("domain notification response = %q", response.Body.String())
	}
}

func TestHandleRackNotificationsFragment(t *testing.T) {
	m := &Module{pool: newTouchlessTestDB(t), logger: slogt.New(t)}
	req := httptest.NewRequest(http.MethodGet, "/screen-test/domain/domain-a/rack/rack-a/notifications", nil).WithContext(tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID}}))
	req.SetPathValue("domain", "domain-a")
	req.SetPathValue("rack", "rack-a")
	response := httptest.NewRecorder()

	m.handleRackNotificationsFragment(response, req)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	if got := response.Header().Get("X-Open-Notification-Count"); got != "0" {
		t.Errorf("X-Open-Notification-Count = %q, want 0", got)
	}
	if !strings.Contains(response.Body.String(), "No open actions for this rack.") {
		t.Errorf("rack notification response = %q", response.Body.String())
	}
}

func TestRackNotificationsFragmentRoute(t *testing.T) {
	m := &Module{pool: newTouchlessTestDB(t), logger: slogt.New(t)}
	mux := http.NewServeMux()
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
	req := httptest.NewRequest(http.MethodGet, "/screen-test/domain/domain-a/rack/rack-a/notifications", nil).WithContext(tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID}}))
	response := httptest.NewRecorder()

	mux.ServeHTTP(response, req)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "No open actions for this rack.") {
		t.Errorf("rack notification response = %q", response.Body.String())
	}
}

func TestHandleRackNotificationsFragmentValidatesScope(t *testing.T) {
	m := &Module{}
	for _, scope := range []struct {
		name   string
		domain string
		rack   string
	}{
		{name: "empty domain", domain: "", rack: "rack-a"},
		{name: "empty rack", domain: "domain-a", rack: ""},
		{name: "domain too long", domain: strings.Repeat("d", maxDomainNameLength+1), rack: "rack-a"},
		{name: "rack too long", domain: "domain-a", rack: strings.Repeat("r", maxRackNameLength+1)},
	} {
		t.Run(scope.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/screen-test/domain/domain-a/rack/rack-a/notifications", nil)
			req.SetPathValue("domain", scope.domain)
			req.SetPathValue("rack", scope.rack)
			response := httptest.NewRecorder()
			m.handleRackNotificationsFragment(response, req)
			if response.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want %d", response.Code, http.StatusBadRequest)
			}
		})
	}
}
