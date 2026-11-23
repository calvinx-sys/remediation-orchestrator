// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

const maxRackNameLength = 255

type topologyNotificationView struct {
	Channel         string
	ScriptName      string
	EntrypointName  string
	NotificationKey string
	BadgeStatus     string
	BadgeText       string
	Title           string
	Reason          string
	Action          string
	Hosts           string
	NodeCount       int
	PipelineRunID   int64
	StateChangedAt  time.Time
	DismissedAt     time.Time
	DismissedBy     string
	ClearedAt       time.Time
	HasDismissed    bool
	HasCleared      bool
	isOpen          bool
	CanDismiss      bool
	CanReopen       bool
}

type topologyNotificationsView struct {
	ScopeLabel            string
	PipelineLabel         string
	IncludesPipelineState bool
	Open                  []topologyNotificationView
	Recent                []topologyNotificationView
}

type notificationSummaryIndicator struct {
	Label       string
	Color       string
	Description string
	Count       int
}

func notificationSummaryIndicators(summary pipelineNotificationSummary) []notificationSummaryIndicator {
	indicators := []notificationSummaryIndicator{
		{Label: "Domain actions", Color: "yellow-amber", Description: "Open notifications owned by this Domain, for the selected pipeline", Count: summary.DomainActions},
		{Label: "Rack actions", Color: "blue-cobalt", Description: "Open Rack-scoped notifications, for the selected pipeline", Count: summary.RackActions},
	}
	visible := make([]notificationSummaryIndicator, 0, len(indicators))
	for _, indicator := range indicators {
		if indicator.Count > 0 {
			visible = append(visible, indicator)
		}
	}
	return visible
}

type topologyNotificationsPanelView struct {
	Endpoint string
}

func (m *Module) handleDomainNotificationsFragment(w http.ResponseWriter, r *http.Request) {
	m.handleTopologyNotificationsFragment(w, r, "")
}

func (m *Module) handleRackNotificationsFragment(w http.ResponseWriter, r *http.Request) {
	rackName := strings.TrimSpace(r.PathValue("rack"))
	if rackName == "" {
		http.Error(w, "rack is required", http.StatusBadRequest)
		return
	}
	if len(rackName) > maxRackNameLength {
		http.Error(w, fmt.Sprintf("rack_name cannot exceed %d characters", maxRackNameLength), http.StatusBadRequest)
		return
	}
	m.handleTopologyNotificationsFragment(w, r, rackName)
}

func (m *Module) handleTopologyNotificationsFragment(w http.ResponseWriter, r *http.Request, rackName string) {
	ctx := r.Context()
	domainName := strings.TrimSpace(r.PathValue("domain"))
	if domainName == "" {
		http.Error(w, "domain is required", http.StatusBadRequest)
		return
	}
	if len(domainName) > maxDomainNameLength {
		http.Error(w, fmt.Sprintf("domain_name cannot exceed %d characters", maxDomainNameLength), http.StatusBadRequest)
		return
	}

	resultsView, ok := m.screenTestResultsViewFromRequest(w, r)
	if !ok {
		return
	}
	var notifications []*pipelineNotificationState
	if scope, includePipelineState := resultsView.pipelineScope(); includePipelineState {
		var err error
		notifications, err = getPipelineNotificationsByTopologyScope(ctx, m.pool, scope, domainName, rackName)
		if err != nil {
			m.logger.ErrorContext(ctx, "failed to get pipeline notifications for topology detail", "error", err, "domain", domainName, "rack", rackName)
			htmlutil.WriteInternalServerError(w, r, "Failed to get pipeline notifications for topology detail")
			return
		}
	}

	scopeLabel := "domain"
	if rackName != "" {
		scopeLabel = "rack"
	}
	fragment, openCount, err := renderTopologyNotificationsFragment(
		ctx,
		notifications,
		scopeLabel,
		resultsView,
		rbac.Allowed(ctx, ScopeScreentestManage),
	)
	if err != nil {
		m.logger.ErrorContext(ctx, "failed to render pipeline notifications", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to render pipeline notifications")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Open-Notification-Count", fmt.Sprintf("%d", openCount))
	_, _ = w.Write([]byte(fragment))
}

func renderTopologyNotificationsFragment(
	ctx context.Context,
	notifications []*pipelineNotificationState,
	scopeLabel string,
	resultsView screenTestResultsView,
	canManage bool,
) (template.HTML, int, error) {
	_, includesPipelineState := resultsView.pipelineScope()
	view := topologyNotificationsView{ScopeLabel: scopeLabel, PipelineLabel: resultsView.label(), IncludesPipelineState: includesPipelineState}
	for _, notification := range notifications {
		item := newTopologyNotificationView(notification, canManage)
		if item.isOpen {
			view.Open = append(view.Open, item)
		} else {
			view.Recent = append(view.Recent, item)
		}
	}

	fragmentTemplate, err := template.New("screen_test_topology_detail_notifications.html").Funcs(htmlutil.Funcs(ctx)).ParseFS(
		templateFS,
		"templates/screen_test_topology_detail_notifications.html",
	)
	if err != nil {
		return "", 0, fmt.Errorf("parse topology notifications template: %w", err)
	}
	var rendered bytes.Buffer
	if err := fragmentTemplate.ExecuteTemplate(&rendered, "topology-notifications", view); err != nil {
		return "", 0, fmt.Errorf("render topology notifications: %w", err)
	}
	return template.HTML(rendered.String()), len(view.Open), nil
}

func newTopologyNotificationView(notification *pipelineNotificationState, canManage bool) topologyNotificationView {
	isDismissed := notification.DismissedAt != nil
	isOpen := notification.Active && !isDismissed
	title := strings.Join(nonEmptyStrings(notification.Phase, notification.TestName), " · ")
	if title == "" {
		title = "Touchless pipeline"
	}
	dismissedBy := "unknown"
	if notification.DismissedBy != nil && *notification.DismissedBy != "" {
		dismissedBy = *notification.DismissedBy
	}

	badgeStatus := "success"
	badgeText := "Cleared"
	if isOpen {
		badgeStatus = "warning"
		badgeText = "Needs action"
	} else if notification.Active {
		badgeStatus = "ignored"
		badgeText = "Dismissed"
	}
	return topologyNotificationView{
		Channel:         notification.Channel,
		ScriptName:      notification.ScriptName,
		EntrypointName:  notification.EntrypointName,
		NotificationKey: notification.NotificationKey,
		BadgeStatus:     badgeStatus,
		BadgeText:       badgeText,
		Title:           title,
		Reason:          notification.Reason,
		Action:          notification.Action,
		Hosts:           strings.Join(notification.NodeHostnames, ", "),
		NodeCount:       len(notification.NodeHostnames),
		PipelineRunID:   notification.PipelineRunID,
		StateChangedAt:  notification.StateChangedAt,
		DismissedAt:     pipelineNotificationTimeValue(notification.DismissedAt),
		DismissedBy:     dismissedBy,
		ClearedAt:       pipelineNotificationTimeValue(notification.ClearedAt),
		HasDismissed:    isDismissed,
		HasCleared:      notification.ClearedAt != nil,
		isOpen:          isOpen,
		CanDismiss:      canManage && isOpen,
		CanReopen:       canManage && notification.Active && isDismissed,
	}
}

func pipelineNotificationTimeValue(value *time.Time) time.Time {
	if value == nil {
		return time.Time{}
	}
	return *value
}

func nonEmptyStrings(values ...string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			result = append(result, value)
		}
	}
	return result
}
