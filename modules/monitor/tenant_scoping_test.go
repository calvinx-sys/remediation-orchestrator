// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package monitor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func monitorTenantContextWithConfig(parent context.Context, tenantUUID uuid.UUID, tenantID, configTOML string) context.Context {
	return tenant.NewContext(parent, &tenant.TenantContext{
		SelectedTenants: []uuid.UUID{tenantUUID},
		TenantID:        tenantID,
		Datacenter:      "test",
		TenantInfos: map[uuid.UUID]*tenant.TenantInfo{
			tenantUUID: {ConfigTOML: configTOML},
		},
	})
}

type recordingSlurmProvider struct {
	node       *slurm.Node
	tenantUUID *uuid.UUID
}

func (p *recordingSlurmProvider) GetNodeByKeyCtx(ctx context.Context, _ string) (*slurm.Node, error) {
	if tc := tenant.FromContext(ctx); tc != nil {
		p.tenantUUID = tc.PrimaryTenantUUID()
	}
	return p.node, nil
}

func (p *recordingSlurmProvider) GetSyncInterval() time.Duration {
	return time.Minute
}

type recordingNodeRegistryProvider struct {
	node       *noderegistry.DatacenterNode
	tenantUUID *uuid.UUID
}

func (p *recordingNodeRegistryProvider) GetNodeByHostnameCtx(ctx context.Context, _, _ string) (*noderegistry.DatacenterNode, error) {
	if tc := tenant.FromContext(ctx); tc != nil {
		p.tenantUUID = tc.PrimaryTenantUUID()
	}
	return p.node, nil
}

func seedSharedMonitorHistory(t *testing.T, hm *history.Module, ctx context.Context, status, markerTag, serial string) {
	t.Helper()

	baseTime := time.Date(2024, 3, 1, 12, 0, 0, 0, time.UTC)
	if err := hm.BatchInsert(ctx, []*history.NodeHistory{
		{
			Hostname:   "shared-node",
			ClusterID:  "cluster-1",
			EventType:  history.ENTERED_BREAKFIX,
			OccurredAt: baseTime,
			Tags:       map[string]string{"reason": markerTag, "serial": serial},
		},
		{
			Hostname:   "shared-node",
			ClusterID:  "cluster-1",
			EventType:  history.ASSIGNED_TO_ENGINEER,
			OccurredAt: baseTime.Add(time.Minute),
			Tags:       map[string]string{"ticket": markerTag, "status": status, markerTag: "yes", "serial": serial},
		},
	}); err != nil {
		t.Fatalf("failed to seed %s history: %v", markerTag, err)
	}
}

func TestMonitorURLPreservesTenantAndEscapesParams(t *testing.T) {
	tenantUUID := uuid.New()
	req := httptest.NewRequest(http.MethodGet, "/monitor", nil)
	req = req.WithContext(monitorTenantContextWithConfig(req.Context(), tenantUUID, "tenant-a", ""))

	got := monitorURL(req, "/monitor/node", url.Values{"nodeId": []string{"node/with space"}})
	want := "/monitor/node?nodeId=node%2Fwith+space&tenant=tenant-a"
	if got != want {
		t.Fatalf("monitorURL() = %q, want %q", got, want)
	}
}

func TestMonitorOverview_UsesRequestTenantContext(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)
	hm, err := history.NewModule(&history.ModuleConfig{}, "http://localhost:4444/", pool, worker.NewMockWorker(), logger)
	if err != nil {
		t.Fatalf("couldn't initialize history module: %v", err)
	}

	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := monitorTenantContextWithConfig(t.Context(), tenantA, "tenant-a", "")
	ctxB := monitorTenantContextWithConfig(t.Context(), tenantB, "tenant-b", "")
	seedSharedMonitorHistory(t, hm, ctxA, "OPEN_A", "tenant_a_only", "SERIAL-A")
	seedSharedMonitorHistory(t, hm, ctxB, "OPEN_B", "tenant_b_only", "SERIAL-B")

	m, err := NewModule(&ModuleConfig{}, "test-datacenter", hm, nil, nil, "", "", logger)
	if err != nil {
		t.Fatalf("failed to create monitor module: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/monitor", nil)
	req = req.WithContext(ctxA)
	rec := httptest.NewRecorder()
	m.monitorOverview(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("monitorOverview status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"OPEN_A",
		"/monitor/node?nodeId=shared-node&amp;tenant=tenant-a",
		"/monitor/node?serial=SERIAL-A&amp;tenant=tenant-a",
		`name="tenant" value="tenant-a"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected overview body to contain %q, body=%s", want, body)
		}
	}
	for _, leaked := range []string{"OPEN_B", "tenant_b_only", "SERIAL-B"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("overview leaked %q, body=%s", leaked, body)
		}
	}
}

func TestMonitorNode_UsesRequestTenantContext(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)
	hm, err := history.NewModule(&history.ModuleConfig{}, "http://localhost:4444/", pool, worker.NewMockWorker(), logger)
	if err != nil {
		t.Fatalf("couldn't initialize history module: %v", err)
	}

	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := monitorTenantContextWithConfig(t.Context(), tenantA, "tenant-a", "tenant-a-config")
	ctxB := monitorTenantContextWithConfig(t.Context(), tenantB, "tenant-b", "tenant-b-config")
	seedSharedMonitorHistory(t, hm, ctxA, "OPEN_A", "tenant_a_only", "SERIAL-A")
	seedSharedMonitorHistory(t, hm, ctxB, "OPEN_B", "tenant_b_only", "SERIAL-B")

	slurmProvider := &recordingSlurmProvider{node: &slurm.Node{
		ClusterID:     "cluster-1",
		NodeID:        "shared-node",
		ScontrolState: []string{"DRAIN"},
		Reason:        "tenant-a-slurm",
		UpdatedAt:     time.Now(),
	}}
	nodeRegistryProvider := &recordingNodeRegistryProvider{node: &noderegistry.DatacenterNode{
		Hostname:  "shared-node",
		ClusterID: "cluster-1",
		Identifiers: map[string]*noderegistry.SystemNodeIdentifier{
			"teleport": {SystemNodeID: "tenant-a-teleport"},
		},
	}}
	m, err := newModule(&ModuleConfig{
		TeleportConsole: TeleportConsoleConfig{
			ProxyAddress:  "teleport.example.com:443",
			IdentifierKey: "teleport",
		},
	}, "test-datacenter", hm, slurmProvider, nodeRegistryProvider, "", "", logger)
	if err != nil {
		t.Fatalf("failed to create monitor module: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/monitor/node?nodeId=shared-node", nil)
	ctx := token.ContextWithClaims(ctxA, &token.Claims{Email: "operator@example.com"})
	ctx = rbac.ContextWithScopeChecker(ctx, func(_ context.Context, scope string) bool {
		return scope == "repl:write"
	})
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	m.monitorNode(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("monitorNode status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"OPEN_A",
		"tenant-a-slurm",
		"tenant-a-teleport",
		"/history?filter_hostname=shared-node&amp;tenant=tenant-a",
		`name="tenant" value="tenant-a"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected node body to contain %q, body=%s", want, body)
		}
	}
	for _, leaked := range []string{"OPEN_B", "tenant_b_only", "SERIAL-B"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("node page leaked %q, body=%s", leaked, body)
		}
	}
	if slurmProvider.tenantUUID == nil || *slurmProvider.tenantUUID != tenantA {
		t.Fatalf("slurm tenant UUID = %v, want %s", slurmProvider.tenantUUID, tenantA)
	}
	if nodeRegistryProvider.tenantUUID == nil || *nodeRegistryProvider.tenantUUID != tenantA {
		t.Fatalf("node registry tenant UUID = %v, want %s", nodeRegistryProvider.tenantUUID, tenantA)
	}

	req = router.RequestWithTenantQuery(req)
	configHTML, err := m.renderNodeTabContent("config", &Node{NodeID: "shared-node"}, req)
	if err != nil {
		t.Fatalf("render config tab failed: %v", err)
	}
	if !strings.Contains(string(configHTML), "tenant-a-config") {
		t.Fatalf("config tab did not render tenant A config: %s", configHTML)
	}
	if strings.Contains(string(configHTML), "tenant-b-config") {
		t.Fatalf("config tab leaked tenant B config: %s", configHTML)
	}
}

func TestMonitorNodeConfigTab_RequiresTenantWrite(t *testing.T) {
	m, _ := setupTestModule(t)
	az := authz.NewRBACAuthorizer()
	mux := http.NewServeMux()
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(mux, az))
	handler := authz.WithAuthorizer(az, mux)

	for _, tc := range []struct {
		role    rbac.Role
		allowed bool
	}{
		{role: rbac.RoleViewer},
		{role: rbac.RoleOperator},
		{role: rbac.RoleMaintainer},
		{role: rbac.RoleAdmin, allowed: true},
	} {
		t.Run(tc.role.Name, func(t *testing.T) {
			ctx := monitorTenantContextWithConfig(t.Context(), uuid.New(), "tenant-a", "tenant-a-config")
			ctx = rbac.ContextWithRole(ctx, tc.role)
			ctx = token.ContextWithClaims(ctx, &token.Claims{Subject: "test-user"})

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/monitor/node?nodeId=test-node", nil).WithContext(ctx))
			if rec.Code != http.StatusOK {
				t.Fatalf("node page status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
			}
			if got := strings.Contains(rec.Body.String(), "/monitor/node/tab/config"); got != tc.allowed {
				t.Fatalf("node page shows the config tab = %v, want %v", got, tc.allowed)
			}

			wantStatus := http.StatusForbidden
			if tc.allowed {
				wantStatus = http.StatusOK
			}
			rec = httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/monitor/node/tab/config?nodeId=test-node", nil).WithContext(ctx))
			if rec.Code != wantStatus {
				t.Fatalf("config tab status = %d, want %d: %s", rec.Code, wantStatus, rec.Body.String())
			}
			if got := strings.Contains(rec.Body.String(), "tenant-a-config"); got != tc.allowed {
				t.Fatalf("config tab rendered the tenant config = %v, want %v", got, tc.allowed)
			}
		})
	}
}

func TestMonitorCSVExports_UseRequestTenantContext(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)
	hm, err := history.NewModule(&history.ModuleConfig{}, "http://localhost:4444/", pool, worker.NewMockWorker(), logger)
	if err != nil {
		t.Fatalf("couldn't initialize history module: %v", err)
	}

	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := monitorTenantContextWithConfig(t.Context(), tenantA, "tenant-a", "")
	ctxB := monitorTenantContextWithConfig(t.Context(), tenantB, "tenant-b", "")
	seedSharedMonitorHistory(t, hm, ctxA, "OPEN_A", "tenant_a_only", "SERIAL-A")
	seedSharedMonitorHistory(t, hm, ctxB, "OPEN_B", "tenant_b_only", "SERIAL-B")

	m, err := NewModule(&ModuleConfig{}, "test-datacenter", hm, nil, nil, "", "", logger)
	if err != nil {
		t.Fatalf("failed to create monitor module: %v", err)
	}

	for _, tt := range []struct {
		name string
		path string
		run  func(http.ResponseWriter, *http.Request)
	}{
		{
			name: "overview",
			path: "/monitor?format=csv",
			run:  m.monitorOverview,
		},
		{
			name: "node",
			path: "/monitor/node?nodeId=shared-node&format=csv",
			run:  m.monitorNode,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			req = req.WithContext(ctxA)
			rec := httptest.NewRecorder()
			tt.run(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s CSV status = %d, want %d: %s", tt.name, rec.Code, http.StatusOK, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, "tenant_a_only") {
				t.Fatalf("%s CSV missing tenant A data: %s", tt.name, body)
			}
			for _, leaked := range []string{"OPEN_B", "tenant_b_only", "SERIAL-B"} {
				if strings.Contains(body, leaked) {
					t.Fatalf("%s CSV leaked %q: %s", tt.name, leaked, body)
				}
			}
		})
	}
}

func TestNodeHistoryTable_UsesRequestTenantContext(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)
	hm, initErr := history.NewModule(&history.ModuleConfig{}, "http://localhost:4444/", pool, worker.NewMockWorker(), logger)
	if initErr != nil {
		t.Fatalf("couldn't initialize history module: %v", initErr)
	}

	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := monitorTenantContextWithConfig(t.Context(), tenantA, "tenant-a", "")
	ctxB := monitorTenantContextWithConfig(t.Context(), tenantB, "tenant-b", "")

	baseTime := time.Date(2024, 3, 1, 12, 0, 0, 0, time.UTC)
	if err := hm.BatchInsert(ctxA, []*history.NodeHistory{
		{Hostname: "shared-node", ClusterID: "cluster-1", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime, Tags: map[string]string{"reason": "tenant-a"}},
		{Hostname: "shared-node", ClusterID: "cluster-1", EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: baseTime.Add(time.Minute), Tags: map[string]string{"ticket": "A-1", "status": "OPEN_A", "tenant_a_only": "yes"}},
	}); err != nil {
		t.Fatalf("failed to seed tenant A history: %v", err)
	}
	if err := hm.BatchInsert(ctxB, []*history.NodeHistory{
		{Hostname: "shared-node", ClusterID: "cluster-1", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime, Tags: map[string]string{"reason": "tenant-b"}},
		{Hostname: "shared-node", ClusterID: "cluster-1", EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: baseTime.Add(time.Minute), Tags: map[string]string{"ticket": "B-1", "status": "OPEN_B", "tenant_b_only": "yes"}},
	}); err != nil {
		t.Fatalf("failed to seed tenant B history: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/monitor/node?serial=serial-from-request", nil)
	req = req.WithContext(ctxA)
	table, err := getNodeHistoryTable(req, NodeHistoryTableConfig{
		NodeID:  "shared-node",
		History: hm,
	})
	if err != nil {
		t.Fatalf("failed to create node history table: %v", err)
	}

	rendered, err := table.RenderWithRequest(req)
	if err != nil {
		t.Fatalf("failed to render node history table: %v", err)
	}

	body := string(rendered)
	if !strings.Contains(body, "OPEN_A") {
		t.Fatalf("expected rendered table to include tenant A status, body=%s", body)
	}
	if strings.Contains(body, "OPEN_B") {
		t.Fatalf("rendered table leaked tenant B status, body=%s", body)
	}
	if strings.Contains(body, "tenant_b_only") || strings.Contains(body, "Tag: Tenant B Only") {
		t.Fatalf("rendered table leaked tenant B dynamic tag metadata, body=%s", body)
	}
	wantFullExport := `href="/monitor/node?format=csv&amp;nodeId=shared-node&amp;tenant=tenant-a"`
	if !strings.Contains(body, wantFullExport) {
		t.Fatalf("rendered table missing canonical full export %q, body=%s", wantFullExport, body)
	}
}
