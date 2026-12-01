// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflowserver

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/neilotoole/slogt"
	"golang.org/x/net/html"
)

func sendMaintenanceStatusRequest(sm http.Handler) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/api/v1/workflows/maintenance_status?tenant=default", nil)
	w := httptest.NewRecorder()
	sm.ServeHTTP(w, r)
	return w
}

func sendMaintenanceStatusRequestNoTenant(sm http.Handler) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/api/v1/workflows/maintenance_status", nil)
	w := httptest.NewRecorder()
	sm.ServeHTTP(w, r)
	return w
}

func TestGetMaintenanceStatus_NoWorkflows(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	sm := setupWorkflowPauseMux(t, server)

	w := sendMaintenanceStatusRequest(sm)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp maintenanceStatusResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Status != "running" {
		t.Errorf("expected status 'running' with no workflows, got %q", resp.Status)
	}
	if len(resp.Workflows) != 0 {
		t.Errorf("expected empty workflows, got %v", resp.Workflows)
	}
}

func TestGetMaintenanceStatus_AllPaused(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	ctx := context.Background()

	for _, name := range []string{"w1", "w2"} {
		if err := ms.UpsertWorkflow(ctx, "s", name, nil); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
		if err := ms.SetWorkflowPauseOnMaintenance(ctx, "s", name, true); err != nil {
			t.Fatalf("set pause %s: %v", name, err)
		}
	}

	sm := setupWorkflowPauseMux(t, server)
	// bulk disable both
	sendWorkflowPauseRequest(sm, workflowPauseRequest{PauseWorkflows: true})

	w := sendMaintenanceStatusRequest(sm)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp maintenanceStatusResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Status != "paused" {
		t.Errorf("expected status 'paused', got %q", resp.Status)
	}
	if len(resp.Workflows) != 2 {
		t.Fatalf("expected 2 workflows, got %d", len(resp.Workflows))
	}
	for _, wf := range resp.Workflows {
		if wf.Status != "disabled" {
			t.Errorf("workflow %s: expected status 'disabled', got %q", wf.WorkflowName, wf.Status)
		}
	}
}

func TestGetMaintenanceStatus_PartiallyRunning(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	ctx := context.Background()

	for _, name := range []string{"w1", "w2"} {
		if err := ms.UpsertWorkflow(ctx, "s", name, nil); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
		if err := ms.SetWorkflowPauseOnMaintenance(ctx, "s", name, true); err != nil {
			t.Fatalf("set pause %s: %v", name, err)
		}
	}

	sm := setupWorkflowPauseMux(t, server)
	// BulkDisable pauses w1 and w2 (both get maintenance_disabled_at).
	sendWorkflowPauseRequest(sm, workflowPauseRequest{PauseWorkflows: true})

	// Add w3 with pause_on_maintenance AFTER BulkDisable — it has maintenance_disabled_at=NULL.
	// This represents an operator adding a new workflow during an active maintenance window.
	if err := ms.UpsertWorkflow(ctx, "s", "w3", nil); err != nil {
		t.Fatalf("upsert w3: %v", err)
	}
	if err := ms.SetWorkflowPauseOnMaintenance(ctx, "s", "w3", true); err != nil {
		t.Fatalf("set pause w3: %v", err)
	}
	// w1: maintenance-disabled, w2: maintenance-disabled, w3: running → partially_running.

	w := sendMaintenanceStatusRequest(sm)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp maintenanceStatusResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Status != "partially_running" {
		t.Errorf("expected status 'partially_running', got %q", resp.Status)
	}
}

func TestGetMaintenanceStatus_ManuallyDisabledCountsAsDown(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	ctx := context.Background()

	if err := ms.UpsertWorkflow(ctx, "s", "w1", nil); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := ms.SetWorkflowPauseOnMaintenance(ctx, "s", "w1", true); err != nil {
		t.Fatalf("set pause: %v", err)
	}
	// Manually disable — should not count toward maintenance status.
	if err := ms.DisableWorkflow(ctx, "s", "w1"); err != nil {
		t.Fatalf("disable: %v", err)
	}

	sm := setupWorkflowPauseMux(t, server)
	w := sendMaintenanceStatusRequest(sm)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp maintenanceStatusResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// Maintenance was never started (maintenance_disabled_at is null), so overall
	// status is "running" even though the workflow is manually disabled.
	if resp.Status != "running" {
		t.Errorf("expected overall status 'running' when no maintenance pause is active, got %q", resp.Status)
	}
	if len(resp.Workflows) != 1 || resp.Workflows[0].Status != "manually_disabled" {
		t.Errorf("expected workflow status 'manually_disabled', got %v", resp.Workflows)
	}
}

func TestGetMaintenanceStatus_AllDownDuringActiveMaintenance(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	ctx := context.Background()

	// w1 and w2: maintenance-paused by BulkDisable.
	for _, name := range []string{"w1", "w2"} {
		if err := ms.UpsertWorkflow(ctx, "s", name, nil); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
		if err := ms.SetWorkflowPauseOnMaintenance(ctx, "s", name, true); err != nil {
			t.Fatalf("set pause %s: %v", name, err)
		}
	}
	if _, err := ms.BulkDisableWorkflowsForMaintenance(ctx); err != nil {
		t.Fatalf("bulk disable: %v", err)
	}

	// w3: added and manually disabled AFTER BulkDisable, so maintenance_disabled_at is NULL.
	// This exercises the effectivelyDownCount++ branch for the "manually_disabled" path in
	// getMaintenanceStatus — DisabledAt != nil but MaintenanceDisabledAt == nil while
	// maintenance is still active via w1 and w2.
	if err := ms.UpsertWorkflow(ctx, "s", "w3", nil); err != nil {
		t.Fatalf("upsert w3: %v", err)
	}
	if err := ms.SetWorkflowPauseOnMaintenance(ctx, "s", "w3", true); err != nil {
		t.Fatalf("set pause w3: %v", err)
	}
	if err := ms.DisableWorkflow(ctx, "s", "w3"); err != nil {
		t.Fatalf("disable w3: %v", err)
	}
	// w1: disabled (maintenance), w2: disabled (maintenance), w3: manually_disabled → all effectively down.

	sm := setupWorkflowPauseMux(t, server)
	w := sendMaintenanceStatusRequest(sm)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp maintenanceStatusResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Status != "paused" {
		t.Errorf("expected 'paused' when all workflows are down and maintenance is active, got %q", resp.Status)
	}
	// Verify w3 appears as manually_disabled, not disabled.
	for _, wf := range resp.Workflows {
		if wf.WorkflowName == "w3" && wf.Status != "manually_disabled" {
			t.Errorf("expected w3 status 'manually_disabled', got %q", wf.Status)
		}
	}
}

func TestGetMaintenanceStatus_RunningAfterResumeEvenWithManuallyDisabled(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	ctx := context.Background()

	for _, name := range []string{"w1", "w2"} {
		if err := ms.UpsertWorkflow(ctx, "s", name, nil); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
		if err := ms.SetWorkflowPauseOnMaintenance(ctx, "s", name, true); err != nil {
			t.Fatalf("set pause %s: %v", name, err)
		}
	}
	// Manually disable w2 before maintenance.
	if err := ms.DisableWorkflow(ctx, "s", "w2"); err != nil {
		t.Fatalf("disable w2: %v", err)
	}
	// Pause: w1 → maintenance-disabled, w2 skipped (already disabled).
	if _, err := ms.BulkDisableWorkflowsForMaintenance(ctx); err != nil {
		t.Fatalf("bulk disable: %v", err)
	}
	// Resume: w1 → running, w2 stays manually_disabled (maintenance_disabled_at was always NULL).
	if _, err := ms.BulkEnableWorkflowsForMaintenance(ctx); err != nil {
		t.Fatalf("bulk enable: %v", err)
	}
	// After resume: maintenance_disabled_at=NULL for all → "running".

	sm := setupWorkflowPauseMux(t, server)
	w := sendMaintenanceStatusRequest(sm)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp maintenanceStatusResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Status != "running" {
		t.Errorf("expected 'running' after resume even though w2 is manually disabled, got %q", resp.Status)
	}
}

func TestGetMaintenanceStatus_ExcludesNonTaggedWorkflows(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	ctx := context.Background()

	// tagged workflow
	if err := ms.UpsertWorkflow(ctx, "s", "tagged", nil); err != nil {
		t.Fatalf("upsert tagged: %v", err)
	}
	if err := ms.SetWorkflowPauseOnMaintenance(ctx, "s", "tagged", true); err != nil {
		t.Fatalf("set pause: %v", err)
	}
	// untagged workflow — should not appear in response
	if err := ms.UpsertWorkflow(ctx, "s", "untagged", nil); err != nil {
		t.Fatalf("upsert untagged: %v", err)
	}

	sm := setupWorkflowPauseMux(t, server)
	w := sendMaintenanceStatusRequest(sm)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp maintenanceStatusResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Workflows) != 1 || resp.Workflows[0].WorkflowName != "tagged" {
		t.Errorf("expected only 'tagged' workflow, got %v", resp.Workflows)
	}
}

func TestGetMaintenanceStatus_MaintenanceModeFlag(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	ctx := context.Background()

	if err := ms.SetFeatureFlag(ctx, "maintenance_mode", true); err != nil {
		t.Fatalf("set feature flag: %v", err)
	}

	sm := setupWorkflowPauseMux(t, server)
	w := sendMaintenanceStatusRequest(sm)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp maintenanceStatusResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.MaintenanceMode {
		t.Errorf("expected maintenance_mode=true in response")
	}
	if resp.Status != "paused" {
		t.Errorf("expected status 'paused' when maintenance_mode flag is true, got %q", resp.Status)
	}
}

func TestSetPauseOnMaintenance(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)

	ctx := context.Background()
	if err := ms.UpsertWorkflow(ctx, "test-script", "test-workflow", nil); err != nil {
		t.Fatalf("failed to create test workflow: %v", err)
	}

	originalMux := http.NewServeMux()
	sm := router.WithRouteTags(originalMux)
	server.RegisterRoutes(authz.NewAuthorizedMux(sm, authz.NewAllowAllAuthorizer()))

	sendRequest := func(pause string) int {
		form := url.Values{}
		form.Set("pause", pause)
		req := httptest.NewRequest("POST", "/workflows/test-script/test-workflow/pause_on_maintenance?tenant=default", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		sm.ServeHTTP(w, req)
		return w.Code
	}

	// No tenant → 400
	noTenantReq := httptest.NewRequest("POST", "/workflows/test-script/test-workflow/pause_on_maintenance", strings.NewReader("pause=true"))
	noTenantReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	noTenantW := httptest.NewRecorder()
	sm.ServeHTTP(noTenantW, noTenantReq)
	if noTenantW.Code != http.StatusBadRequest {
		t.Errorf("expected 400 when no tenant provided, got %d", noTenantW.Code)
	}

	if code := sendRequest("true"); code != http.StatusOK {
		t.Fatalf("expected 200 enabling pause, got %d", code)
	}
	workflow, err := ms.GetWorkflow(ctx, "test-script", "test-workflow")
	if err != nil {
		t.Fatalf("failed to get workflow: %v", err)
	}
	if !workflow.PauseOnMaintenance {
		t.Errorf("expected PauseOnMaintenance true after enabling")
	}

	if code := sendRequest("false"); code != http.StatusOK {
		t.Fatalf("expected 200 disabling pause, got %d", code)
	}
	workflow, err = ms.GetWorkflow(ctx, "test-script", "test-workflow")
	if err != nil {
		t.Fatalf("failed to get workflow: %v", err)
	}
	if workflow.PauseOnMaintenance {
		t.Errorf("expected PauseOnMaintenance false after disabling")
	}
}

func setupWorkflowPauseMux(t *testing.T, server *Server) http.Handler {
	t.Helper()
	originalMux := http.NewServeMux()
	sm := router.WithRouteTags(originalMux)
	server.RegisterRoutes(authz.NewAuthorizedMux(sm, authz.NewAllowAllAuthorizer()))
	return sm
}

func sendWorkflowPauseRequest(sm http.Handler, req workflowPauseRequest) *httptest.ResponseRecorder {
	body, _ := json.Marshal(req)
	r := httptest.NewRequest("POST", "/api/v1/workflows/workflow_pause?tenant=default", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	sm.ServeHTTP(w, r)
	return w
}

func sendWorkflowPauseRequestNoTenant(sm http.Handler, req workflowPauseRequest) *httptest.ResponseRecorder {
	body, _ := json.Marshal(req)
	r := httptest.NewRequest("POST", "/api/v1/workflows/workflow_pause", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	sm.ServeHTTP(w, r)
	return w
}

func TestSetWorkflowPause_RequiresTenant(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	sm := setupWorkflowPauseMux(t, server)

	w := sendWorkflowPauseRequestNoTenant(sm, workflowPauseRequest{PauseWorkflows: true})
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400 when no tenant provided, got %d", w.Code)
	}
}

func TestSetWorkflowPause_RequiresWorkflowAdmin(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)

	originalMux := http.NewServeMux()
	sm := router.WithRouteTags(originalMux)
	server.RegisterRoutes(authz.NewAuthorizedMux(sm, authz.NewRBACAuthorizer()))

	body, _ := json.Marshal(workflowPauseRequest{PauseWorkflows: true})
	makeReq := func(role rbac.Role) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/workflows/workflow_pause?tenant=default", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		ctx := token.ContextWithClaims(r.Context(), &token.Claims{Email: "tester@example.com"})
		ctx = rbac.ContextWithRole(ctx, role)
		r = r.WithContext(ctx)
		w := httptest.NewRecorder()
		sm.ServeHTTP(w, r)
		return w
	}

	operatorResp := makeReq(rbac.RoleOperator)
	if operatorResp.Code != http.StatusForbidden {
		t.Fatalf("operator expected 403, got %d: %s", operatorResp.Code, operatorResp.Body.String())
	}
	var forbidden struct {
		Error string `json:"error"`
		Scope string `json:"scope"`
	}
	if err := json.NewDecoder(operatorResp.Body).Decode(&forbidden); err != nil {
		t.Fatalf("decode forbidden response: %v", err)
	}
	if forbidden.Scope != rbac.ScopeWorkflowAdmin {
		t.Errorf("forbidden scope = %q, want %q", forbidden.Scope, rbac.ScopeWorkflowAdmin)
	}

	maintainerResp := makeReq(rbac.RoleMaintainer)
	if maintainerResp.Code != http.StatusOK {
		t.Fatalf("maintainer expected 200, got %d: %s", maintainerResp.Code, maintainerResp.Body.String())
	}
}

func TestGetMaintenanceStatus_RequiresTenant(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	sm := setupWorkflowPauseMux(t, server)

	w := sendMaintenanceStatusRequestNoTenant(sm)
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400 when no tenant provided, got %d", w.Code)
	}
}

func TestSetWorkflowPause_AcceptsTenantHeader(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	sm := setupWorkflowPauseMux(t, server)

	body, _ := json.Marshal(workflowPauseRequest{PauseWorkflows: true})
	r := httptest.NewRequest("POST", "/api/v1/workflows/workflow_pause", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(router.TenantHeader, "00000000-0000-0000-0000-000000000001")
	w := httptest.NewRecorder()
	sm.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200 with X-Tenant-UUID header, got %d: %s", w.Code, w.Body.String())
	}
}

func TestGetMaintenanceStatus_AcceptsTenantHeader(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	sm := setupWorkflowPauseMux(t, server)

	r := httptest.NewRequest("GET", "/api/v1/workflows/maintenance_status", nil)
	r.Header.Set(router.TenantHeader, "00000000-0000-0000-0000-000000000001")
	w := httptest.NewRecorder()
	sm.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200 with X-Tenant-UUID header, got %d: %s", w.Code, w.Body.String())
	}
}

func TestSetWorkflowPause_SkipsSetterWhenSetMaintenanceModeIsFalse(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	var setterCalled bool
	setter := MaintenanceModeSetter(func(_ context.Context, _ bool, _ string) error {
		setterCalled = true
		return nil
	})
	server := NewServer(ms, nil, slogt.New(t), setter)
	sm := setupWorkflowPauseMux(t, server)

	w := sendWorkflowPauseRequest(sm, workflowPauseRequest{PauseWorkflows: true})
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if setterCalled {
		t.Error("expected setter not to be called when set_maintenance_mode is omitted")
	}
}

func TestSetWorkflowPause_BulkDisablesTaggedWorkflows(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	ctx := context.Background()

	for _, name := range []string{"w-paused", "w-normal"} {
		if err := ms.UpsertWorkflow(ctx, "s", name, nil); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
	}
	if err := ms.SetWorkflowPauseOnMaintenance(ctx, "s", "w-paused", true); err != nil {
		t.Fatalf("set pause: %v", err)
	}

	sm := setupWorkflowPauseMux(t, server)
	w := sendWorkflowPauseRequest(sm, workflowPauseRequest{PauseWorkflows: true})

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp workflowPauseResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.PauseWorkflows {
		t.Errorf("expected enabled=true in response")
	}
	if len(resp.AffectedWorkflows) != 1 || resp.AffectedWorkflows[0].WorkflowName != "w-paused" {
		t.Errorf("expected only w-paused affected, got %v", resp.AffectedWorkflows)
	}
}

func TestSetWorkflowPause_BulkEnableTaggedWorkflows(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	ctx := context.Background()

	if err := ms.UpsertWorkflow(ctx, "s", "w-paused", nil); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := ms.SetWorkflowPauseOnMaintenance(ctx, "s", "w-paused", true); err != nil {
		t.Fatalf("set pause: %v", err)
	}

	sm := setupWorkflowPauseMux(t, server)

	// First disable, then re-enable
	if w := sendWorkflowPauseRequest(sm, workflowPauseRequest{PauseWorkflows: true}); w.Code != http.StatusOK {
		t.Fatalf("disable: expected 200, got %d", w.Code)
	}
	w := sendWorkflowPauseRequest(sm, workflowPauseRequest{PauseWorkflows: false})
	if w.Code != http.StatusOK {
		t.Fatalf("enable: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp workflowPauseResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.PauseWorkflows {
		t.Errorf("expected enabled=false in response")
	}
	if len(resp.AffectedWorkflows) != 1 || resp.AffectedWorkflows[0].WorkflowName != "w-paused" {
		t.Errorf("expected w-paused re-enabled, got %v", resp.AffectedWorkflows)
	}
}

func TestSetWorkflowPause_InvalidJSON(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	sm := setupWorkflowPauseMux(t, server)

	r := httptest.NewRequest("POST", "/api/v1/workflows/workflow_pause?tenant=default", strings.NewReader("not json"))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	sm.ServeHTTP(w, r)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
	if w.Body.String() != "invalid request body\n" {
		t.Errorf("expected invalid request body error, got %q", w.Body.String())
	}
}

func TestSetWorkflowPause_MaintenanceModeNotConfigured(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil) // nil setter
	sm := setupWorkflowPauseMux(t, server)

	w := sendWorkflowPauseRequest(sm, workflowPauseRequest{PauseWorkflows: true, SetMaintenanceMode: true})
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400 when maintenance_mode not configured, got %d: %s", w.Code, w.Body.String())
	}
}

func TestSetWorkflowPause_SetsMaintenanceModeFlag(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})

	var setterCalled bool
	var setterEnabled bool
	setter := MaintenanceModeSetter(func(_ context.Context, enabled bool, _ string) error {
		setterCalled = true
		setterEnabled = enabled
		return nil
	})
	server := NewServer(ms, nil, slogt.New(t), setter)
	sm := setupWorkflowPauseMux(t, server)

	w := sendWorkflowPauseRequest(sm, workflowPauseRequest{PauseWorkflows: true, SetMaintenanceMode: true})
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !setterCalled {
		t.Error("expected maintenance mode setter to be called")
	}
	if !setterEnabled {
		t.Error("expected setter called with enabled=true")
	}
	var resp workflowPauseResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.MaintenanceModeSet {
		t.Errorf("expected maintenance_mode_set=true in response")
	}

	// Resume: setter must be called with enabled=false.
	setterCalled = false
	setterEnabled = true
	w = sendWorkflowPauseRequest(sm, workflowPauseRequest{PauseWorkflows: false, SetMaintenanceMode: true})
	if w.Code != http.StatusOK {
		t.Fatalf("resume: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !setterCalled {
		t.Error("resume: expected maintenance mode setter to be called")
	}
	if setterEnabled {
		t.Error("resume: expected setter called with enabled=false")
	}
}

func TestSetWorkflowPause_PreservesManualDisable(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	ctx := context.Background()

	for _, name := range []string{"w-manual", "w-active"} {
		if err := ms.UpsertWorkflow(ctx, "s", name, nil); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
		if err := ms.SetWorkflowPauseOnMaintenance(ctx, "s", name, true); err != nil {
			t.Fatalf("set pause flag %s: %v", name, err)
		}
	}
	// The operator disabled w-manual before maintenance started.
	if err := ms.DisableWorkflow(ctx, "s", "w-manual"); err != nil {
		t.Fatalf("manual disable: %v", err)
	}

	sm := setupWorkflowPauseMux(t, server)
	for _, pause := range []bool{true, false} {
		w := sendWorkflowPauseRequest(sm, workflowPauseRequest{PauseWorkflows: pause})
		if w.Code != http.StatusOK {
			t.Fatalf("pause=%v: expected 200, got %d: %s", pause, w.Code, w.Body.String())
		}
		var resp workflowPauseResponse
		if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(resp.AffectedWorkflows) != 1 || resp.AffectedWorkflows[0].WorkflowName != "w-active" {
			t.Errorf("pause=%v: expected only w-active affected, got %v", pause, resp.AffectedWorkflows)
		}
	}

	manual, err := ms.GetWorkflow(ctx, "s", "w-manual")
	if err != nil {
		t.Fatalf("get w-manual: %v", err)
	}
	if manual.DisabledAt == nil || manual.MaintenanceDisabledAt != nil {
		t.Errorf("w-manual should remain manually disabled after resume: %+v", manual)
	}
	active, err := ms.GetWorkflow(ctx, "s", "w-active")
	if err != nil {
		t.Fatalf("get w-active: %v", err)
	}
	if active.DisabledAt != nil || active.MaintenanceDisabledAt != nil {
		t.Errorf("w-active should be enabled after resume: %+v", active)
	}
}

func TestUpdateBreakerConfig(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)

	// Create a test workflow first
	ctx := context.Background()
	err := ms.UpsertWorkflow(ctx, "test-script", "test-workflow", nil)
	if err != nil {
		t.Fatalf("failed to create test workflow: %v", err)
	}

	// Verify the workflow exists
	workflow, err := ms.GetWorkflow(ctx, "test-script", "test-workflow")
	if err != nil {
		t.Fatalf("failed to get workflow: %v", err)
	}
	if workflow == nil {
		t.Fatalf("workflow should exist")
	}

	// Set up router
	originalMux := http.NewServeMux()
	sm := router.WithRouteTags(originalMux)
	server.RegisterRoutes(authz.NewAuthorizedMux(sm, authz.NewAllowAllAuthorizer()))

	// Test updating circuit breaker config
	form := url.Values{}
	form.Set("threshold", "10")
	form.Set("interval", "30m")
	form.Set("auto_reset", "true")
	form.Set("reason", "thisisatest")

	req := httptest.NewRequest("POST", "/workflows/test-script/test-workflow/breaker/config", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()

	sm.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d, body: %s", w.Code, w.Body.String())
	}

	// Verify circuit breaker config was updated
	workflow, err = ms.GetWorkflow(ctx, "test-script", "test-workflow")
	if err != nil {
		t.Fatalf("failed to get workflow: %v", err)
	}
	if workflow.CircuitBreakerThreshold == nil || *workflow.CircuitBreakerThreshold != 10 {
		t.Errorf("expected threshold 10, got %v", workflow.CircuitBreakerThreshold)
	}
	if workflow.CircuitBreakerInterval == nil || *workflow.CircuitBreakerInterval != 30*time.Minute {
		t.Errorf("expected interval 30m, got %v", workflow.CircuitBreakerInterval)
	}
	if !workflow.CircuitBreakerAutoReset {
		t.Errorf("expected auto_reset true, got %v", workflow.CircuitBreakerAutoReset)
	}
}

func TestRemoveBreakerConfig(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)

	// Create a test workflow first
	ctx := context.Background()
	err := ms.UpsertWorkflow(ctx, "test-script", "test-workflow", nil)
	if err != nil {
		t.Fatalf("failed to create test workflow: %v", err)
	}

	// Add circuit breaker config
	threshold := 5
	interval := 1 * time.Hour
	err = ms.UpdateCircuitBreakerConfig(ctx, "test-script", "test-workflow", &threshold, &interval, true)
	if err != nil {
		t.Fatalf("failed to add circuit breaker config: %v", err)
	}

	// Set up router
	originalMux := http.NewServeMux()
	sm := router.WithRouteTags(originalMux)
	server.RegisterRoutes(authz.NewAuthorizedMux(sm, authz.NewAllowAllAuthorizer()))

	// Test removing circuit breaker config
	form := url.Values{}
	form.Set("reason", "thisisatest")
	req := httptest.NewRequest("POST", "/workflows/test-script/test-workflow/breaker/config/remove", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()

	sm.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d, body: %s", w.Code, w.Body.String())
	}

	// Verify the config was removed
	workflow, err := ms.GetWorkflow(ctx, "test-script", "test-workflow")
	if err != nil {
		t.Fatalf("failed to get workflow: %v", err)
	}

	if workflow.CircuitBreakerThreshold != nil {
		t.Errorf("expected threshold to be nil, got %v", workflow.CircuitBreakerThreshold)
	}

	if workflow.CircuitBreakerInterval != nil {
		t.Errorf("expected interval to be nil, got %v", workflow.CircuitBreakerInterval)
	}

	if !workflow.CircuitBreakerAutoReset {
		t.Errorf("expected auto_reset to be true after removal, got %v", workflow.CircuitBreakerAutoReset)
	}
}

func TestEnableDisableWorkflowPreservesCircuitBreaker(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)

	// Create a test workflow first
	ctx := context.Background()
	err := ms.UpsertWorkflow(ctx, "test-script", "test-workflow", nil)
	if err != nil {
		t.Fatalf("failed to create test workflow: %v", err)
	}

	// Add circuit breaker config
	threshold := 5
	interval := 1 * time.Hour
	err = ms.UpdateCircuitBreakerConfig(ctx, "test-script", "test-workflow", &threshold, &interval, true)
	if err != nil {
		t.Fatalf("failed to add circuit breaker config: %v", err)
	}

	// Verify circuit breaker config exists
	workflow, err := ms.GetWorkflow(ctx, "test-script", "test-workflow")
	if err != nil {
		t.Fatalf("failed to get workflow: %v", err)
	}
	if workflow.CircuitBreakerThreshold == nil || *workflow.CircuitBreakerThreshold != 5 {
		t.Errorf("expected threshold 5, got %v", workflow.CircuitBreakerThreshold)
	}

	// Set up router
	originalMux := http.NewServeMux()
	sm := router.WithRouteTags(originalMux)
	server.RegisterRoutes(authz.NewAuthorizedMux(sm, authz.NewAllowAllAuthorizer()))

	// Test disabling workflow
	formData := "reason=Test disable reason for testing purposes"
	req := httptest.NewRequest("POST", "/workflows/test-script/test-workflow/disable", strings.NewReader(formData))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()

	sm.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d, body: %s", w.Code, w.Body.String())
	}

	// Verify circuit breaker config is preserved after disable
	workflow, err = ms.GetWorkflow(ctx, "test-script", "test-workflow")
	if err != nil {
		t.Fatalf("failed to get workflow: %v", err)
	}
	if workflow.CircuitBreakerThreshold == nil || *workflow.CircuitBreakerThreshold != 5 {
		t.Errorf("expected threshold 5 after disable, got %v", workflow.CircuitBreakerThreshold)
	}
	if workflow.CircuitBreakerInterval == nil || *workflow.CircuitBreakerInterval != 1*time.Hour {
		t.Errorf("expected interval 1h after disable, got %v", workflow.CircuitBreakerInterval)
	}
	if !workflow.CircuitBreakerAutoReset {
		t.Errorf("expected auto_reset true after disable, got %v", workflow.CircuitBreakerAutoReset)
	}

	// Test enabling workflow
	formDataEnable := "reason=Test enable reason for testing purposes"
	req = httptest.NewRequest("POST", "/workflows/test-script/test-workflow/enable", strings.NewReader(formDataEnable))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()

	sm.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d, body: %s", w.Code, w.Body.String())
	}

	// Verify circuit breaker config is preserved after enable
	workflow, err = ms.GetWorkflow(ctx, "test-script", "test-workflow")
	if err != nil {
		t.Fatalf("failed to get workflow: %v", err)
	}
	if workflow.CircuitBreakerThreshold == nil || *workflow.CircuitBreakerThreshold != 5 {
		t.Errorf("expected threshold 5 after enable, got %v", workflow.CircuitBreakerThreshold)
	}
	if workflow.CircuitBreakerInterval == nil || *workflow.CircuitBreakerInterval != 1*time.Hour {
		t.Errorf("expected interval 1h after enable, got %v", workflow.CircuitBreakerInterval)
	}
	if !workflow.CircuitBreakerAutoReset {
		t.Errorf("expected auto_reset true after enable, got %v", workflow.CircuitBreakerAutoReset)
	}
}

func TestUpsertWorkflowPreservesCircuitBreaker(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})

	// Create a test workflow first
	ctx := context.Background()
	err := ms.UpsertWorkflow(ctx, "test-script", "test-workflow", nil)
	if err != nil {
		t.Fatalf("failed to create test workflow: %v", err)
	}

	// Add circuit breaker config
	threshold := 5
	interval := 1 * time.Hour
	err = ms.UpdateCircuitBreakerConfig(ctx, "test-script", "test-workflow", &threshold, &interval, true)
	if err != nil {
		t.Fatalf("failed to add circuit breaker config: %v", err)
	}

	// Verify circuit breaker config exists
	workflow, err := ms.GetWorkflow(ctx, "test-script", "test-workflow")
	if err != nil {
		t.Fatalf("failed to get workflow: %v", err)
	}
	if workflow.CircuitBreakerThreshold == nil || *workflow.CircuitBreakerThreshold != 5 {
		t.Errorf("expected threshold 5, got %v", workflow.CircuitBreakerThreshold)
	}

	// Call UpsertWorkflow with nil circuit breaker (simulating script reload)
	maxConcurrency := 10
	err = ms.UpsertWorkflow(ctx, "test-script", "test-workflow", &maxConcurrency)
	if err != nil {
		t.Fatalf("failed to upsert workflow: %v", err)
	}

	// Verify circuit breaker config is preserved
	workflow, err = ms.GetWorkflow(ctx, "test-script", "test-workflow")
	if err != nil {
		t.Fatalf("failed to get workflow: %v", err)
	}
	if workflow.CircuitBreakerThreshold == nil || *workflow.CircuitBreakerThreshold != 5 {
		t.Errorf("expected threshold 5 after upsert, got %v", workflow.CircuitBreakerThreshold)
	}
	if workflow.CircuitBreakerInterval == nil || *workflow.CircuitBreakerInterval != 1*time.Hour {
		t.Errorf("expected interval 1h after upsert, got %v", workflow.CircuitBreakerInterval)
	}
	if !workflow.CircuitBreakerAutoReset {
		t.Errorf("expected auto_reset true after upsert, got %v", workflow.CircuitBreakerAutoReset)
	}
	if workflow.MaxConcurrency == nil || *workflow.MaxConcurrency != 10 {
		t.Errorf("expected max_concurrency 10 after upsert, got %v", workflow.MaxConcurrency)
	}
}

func TestScriptReloadPreservesCircuitBreaker(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})

	// Simulate initial script registration with circuit breaker
	ctx := context.Background()
	threshold := 10
	interval := 30 * time.Minute
	maxConcurrency := 5

	// First, create the workflow without circuit breaker (as it would be done now)
	err := ms.UpsertWorkflow(ctx, "test-script", "test-workflow", &maxConcurrency)
	if err != nil {
		t.Fatalf("failed to create workflow: %v", err)
	}

	// Add circuit breaker config through web UI
	err = ms.UpdateCircuitBreakerConfig(ctx, "test-script", "test-workflow", &threshold, &interval, true)
	if err != nil {
		t.Fatalf("failed to add circuit breaker config: %v", err)
	}

	// Verify initial circuit breaker config
	workflow, err := ms.GetWorkflow(ctx, "test-script", "test-workflow")
	if err != nil {
		t.Fatalf("failed to get workflow: %v", err)
	}
	if workflow.CircuitBreakerThreshold == nil || *workflow.CircuitBreakerThreshold != 10 {
		t.Errorf("expected threshold 10, got %v", workflow.CircuitBreakerThreshold)
	}

	// Simulate script reload (UpsertWorkflow called with nil circuit breaker)
	// This is what happens when the script is reloaded and register_workflow is called without circuit_breaker
	err = ms.UpsertWorkflow(ctx, "test-script", "test-workflow", &maxConcurrency)
	if err != nil {
		t.Fatalf("failed to reload workflow: %v", err)
	}

	// Verify circuit breaker config is preserved after script reload
	workflow, err = ms.GetWorkflow(ctx, "test-script", "test-workflow")
	if err != nil {
		t.Fatalf("failed to get workflow after reload: %v", err)
	}
	if workflow.CircuitBreakerThreshold == nil || *workflow.CircuitBreakerThreshold != 10 {
		t.Errorf("expected threshold 10 after reload, got %v", workflow.CircuitBreakerThreshold)
	}
	if workflow.CircuitBreakerInterval == nil || *workflow.CircuitBreakerInterval != 30*time.Minute {
		t.Errorf("expected interval 30m after reload, got %v", workflow.CircuitBreakerInterval)
	}
	if !workflow.CircuitBreakerAutoReset {
		t.Errorf("expected auto_reset true after reload, got %v", workflow.CircuitBreakerAutoReset)
	}

	// Now simulate updating circuit breaker config through web UI
	newThreshold := 15
	newInterval := 1 * time.Hour
	err = ms.UpdateCircuitBreakerConfig(ctx, "test-script", "test-workflow", &newThreshold, &newInterval, false)
	if err != nil {
		t.Fatalf("failed to update circuit breaker config: %v", err)
	}

	// Verify circuit breaker config was updated
	workflow, err = ms.GetWorkflow(ctx, "test-script", "test-workflow")
	if err != nil {
		t.Fatalf("failed to get workflow after update: %v", err)
	}
	if workflow.CircuitBreakerThreshold == nil || *workflow.CircuitBreakerThreshold != 15 {
		t.Errorf("expected threshold 15 after update, got %v", workflow.CircuitBreakerThreshold)
	}
	if workflow.CircuitBreakerInterval == nil || *workflow.CircuitBreakerInterval != 1*time.Hour {
		t.Errorf("expected interval 1h after update, got %v", workflow.CircuitBreakerInterval)
	}
	if workflow.CircuitBreakerAutoReset {
		t.Errorf("expected auto_reset false after update, got %v", workflow.CircuitBreakerAutoReset)
	}

	// Simulate another script reload - circuit breaker config should still be preserved
	err = ms.UpsertWorkflow(ctx, "test-script", "test-workflow", &maxConcurrency)
	if err != nil {
		t.Fatalf("failed to reload workflow again: %v", err)
	}

	// Verify circuit breaker config is still preserved
	workflow, err = ms.GetWorkflow(ctx, "test-script", "test-workflow")
	if err != nil {
		t.Fatalf("failed to get workflow after second reload: %v", err)
	}
	if workflow.CircuitBreakerThreshold == nil || *workflow.CircuitBreakerThreshold != 15 {
		t.Errorf("expected threshold 15 after second reload, got %v", workflow.CircuitBreakerThreshold)
	}
	if workflow.CircuitBreakerInterval == nil || *workflow.CircuitBreakerInterval != 1*time.Hour {
		t.Errorf("expected interval 1h after second reload, got %v", workflow.CircuitBreakerInterval)
	}
	if workflow.CircuitBreakerAutoReset {
		t.Errorf("expected auto_reset false after second reload, got %v", workflow.CircuitBreakerAutoReset)
	}
}

func sendEnableWorkflowRequest(sm http.Handler, scriptName, workflowName, reason string) *httptest.ResponseRecorder {
	form := url.Values{}
	form.Set("reason", reason)
	r := httptest.NewRequest("POST", "/workflows/"+scriptName+"/"+workflowName+"/enable", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	sm.ServeHTTP(w, r)
	return w
}

func TestEnableWorkflow_BlockedDuringMaintenancePause(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	ctx := context.Background()
	sm := setupWorkflowPauseMux(t, server)

	if err := ms.UpsertWorkflow(ctx, "s", "w", nil); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := ms.SetWorkflowPauseOnMaintenance(ctx, "s", "w", true); err != nil {
		t.Fatalf("set pause on maintenance: %v", err)
	}
	sendWorkflowPauseRequest(sm, workflowPauseRequest{PauseWorkflows: true})

	w := sendEnableWorkflowRequest(sm, "s", "w", "trying to enable during maintenance")
	if w.Code != http.StatusConflict {
		t.Errorf("expected 409 Conflict when enabling maintenance-paused workflow, got %d: %s", w.Code, w.Body.String())
	}
}

func TestEnableWorkflow_AllowedWhenNotMaintenancePaused(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	ctx := context.Background()
	sm := setupWorkflowPauseMux(t, server)

	if err := ms.UpsertWorkflow(ctx, "s", "w", nil); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := ms.DisableWorkflow(ctx, "s", "w"); err != nil {
		t.Fatalf("disable: %v", err)
	}

	w := sendEnableWorkflowRequest(sm, "s", "w", "re-enabling after manual disable")
	if w.Code != http.StatusOK {
		t.Errorf("expected 200 when enabling manually-disabled workflow, got %d: %s", w.Code, w.Body.String())
	}
}

func TestEnableWorkflow_BlockedForManualDisableDuringMaintenancePause(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	ctx := context.Background()
	sm := setupWorkflowPauseMux(t, server)

	for _, name := range []string{"w-manual", "w-peer"} {
		if err := ms.UpsertWorkflow(ctx, "s", name, nil); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
		if err := ms.SetWorkflowPauseOnMaintenance(ctx, "s", name, true); err != nil {
			t.Fatalf("set pause on maintenance %s: %v", name, err)
		}
	}
	if err := ms.DisableWorkflow(ctx, "s", "w-manual"); err != nil {
		t.Fatalf("disable: %v", err)
	}
	sendWorkflowPauseRequest(sm, workflowPauseRequest{PauseWorkflows: true})

	w := sendEnableWorkflowRequest(sm, "s", "w-manual", "trying to enable during maintenance")
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for a manually disabled workflow during a pause, got %d: %s", w.Code, w.Body.String())
	}
	wf, err := ms.GetWorkflow(ctx, "s", "w-manual")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if wf.DisabledAt == nil {
		t.Fatal("rejected enable cleared the disable")
	}

	status := sendMaintenanceStatusRequest(sm)
	var resp maintenanceStatusResponse
	if err := json.NewDecoder(status.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, item := range resp.Workflows {
		want := map[string]string{"w-manual": "manually_disabled", "w-peer": "disabled"}[item.WorkflowName]
		if item.Status != want {
			t.Errorf("%s status = %q, want %q", item.WorkflowName, item.Status, want)
		}
	}
}

// TestMaintenancePause_OptedOutWorkflowsStayPausedUntilResume checks that
// workflows opted out during a pause keep the pause visible, show who holds
// them disabled and block enable until resume releases the pause's hold.
func TestMaintenancePause_OptedOutWorkflowsStayPausedUntilResume(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	server := NewServer(ms, nil, slogt.New(t), nil)
	ctx := context.Background()
	sm := setupWorkflowPauseMux(t, server)

	// Every paused workflow opts out, so nothing else keeps the pause visible.
	for _, name := range []string{"w-opted-out", "w-manual"} {
		if err := ms.UpsertWorkflow(ctx, "s", name, nil); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
		if err := ms.SetWorkflowPauseOnMaintenance(ctx, "s", name, true); err != nil {
			t.Fatalf("set pause on maintenance %s: %v", name, err)
		}
	}
	if err := ms.DisableWorkflow(ctx, "s", "w-manual"); err != nil {
		t.Fatalf("manual disable: %v", err)
	}
	if w := sendWorkflowPauseRequest(sm, workflowPauseRequest{PauseWorkflows: true}); w.Code != http.StatusOK {
		t.Fatalf("pause: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	for _, name := range []string{"w-opted-out", "w-manual"} {
		optOut := httptest.NewRequest("POST", "/workflows/s/"+name+"/pause_on_maintenance?tenant=default", strings.NewReader("pause=false"))
		optOut.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		optOutResp := httptest.NewRecorder()
		sm.ServeHTTP(optOutResp, optOut)
		if optOutResp.Code != http.StatusOK {
			t.Fatalf("opt out %s: expected 200, got %d: %s", name, optOutResp.Code, optOutResp.Body.String())
		}
	}

	wantStatuses := map[string]string{"w-opted-out": "disabled", "w-manual": "manually_disabled"}
	if got := maintenanceStatuses(t, sm); !maps.Equal(got, wantStatuses) {
		t.Fatalf("statuses during pause = %v, want %v", got, wantStatuses)
	}
	button, rows := renderMaintenancePage(t, sm)
	wantRows := map[string]string{"w-opted-out": "Paused for maintenance", "w-manual": "Disabled"}
	if button != "Resume" || !maps.Equal(rows, wantRows) {
		t.Fatalf("maintenance page during pause shows button %q and rows %v, want Resume and %v", button, rows, wantRows)
	}
	for _, name := range []string{"w-opted-out", "w-manual"} {
		if w := sendEnableWorkflowRequest(sm, "s", name, "opted out"); w.Code != http.StatusConflict {
			t.Fatalf("enable opted-out %s during pause: expected 409, got %d: %s", name, w.Code, w.Body.String())
		}
	}

	w := sendWorkflowPauseRequest(sm, workflowPauseRequest{PauseWorkflows: false})
	var resumed workflowPauseResponse
	if err := json.NewDecoder(w.Body).Decode(&resumed); err != nil {
		t.Fatalf("decode resume: %v", err)
	}
	if len(resumed.AffectedWorkflows) != 1 || resumed.AffectedWorkflows[0].WorkflowName != "w-opted-out" {
		t.Fatalf("resume affected %v, want w-opted-out", resumed.AffectedWorkflows)
	}
	if got := maintenanceStatuses(t, sm); len(got) != 0 {
		t.Fatalf("statuses after resume = %v, want none", got)
	}
	button, rows = renderMaintenancePage(t, sm)
	if button != "Pause" || len(rows) != 0 {
		t.Fatalf("maintenance page after resume shows button %q and rows %v, want Pause and no rows", button, rows)
	}
}

func maintenanceStatuses(t *testing.T, sm http.Handler) map[string]string {
	t.Helper()
	w := sendMaintenanceStatusRequest(sm)
	if w.Code != http.StatusOK {
		t.Fatalf("maintenance status: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp maintenanceStatusResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	statuses := make(map[string]string, len(resp.Workflows))
	for _, item := range resp.Workflows {
		statuses[item.WorkflowName] = item.Status
	}
	return statuses
}

// renderMaintenancePage returns the maintenance toggle button's label and the
// status badge of each workflow in the page's workflows table.
func renderMaintenancePage(t *testing.T, sm http.Handler) (button string, statuses map[string]string) {
	t.Helper()
	// The authorizer middleware lets the page check the admin-only toggle button.
	w := httptest.NewRecorder()
	authz.WithAuthorizer(authz.NewAllowAllAuthorizer(), sm).ServeHTTP(w, httptest.NewRequest("GET", "/workflows/maintenance?tenant=default", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("maintenance page: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	doc, err := html.Parse(w.Body)
	if err != nil {
		t.Fatalf("parse maintenance page: %v", err)
	}
	statuses = map[string]string{}
	// The workflow cell precedes the status cell in each row.
	var workflow string
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch {
			case hasAttr(n, "id", "maintenance-toggle-btn"):
				button = strings.TrimSpace(nodeText(n))
			case n.Data == "nve-grid-cell" && hasAttr(n, "data-col-id", "workflow"):
				workflow = strings.TrimSpace(nodeText(n))
				return
			case n.Data == "nve-grid-cell" && hasAttr(n, "data-col-id", "status"):
				statuses[workflow] = strings.TrimSpace(nodeText(n))
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(doc)
	return button, statuses
}
