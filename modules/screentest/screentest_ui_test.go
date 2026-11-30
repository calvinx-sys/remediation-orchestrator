// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"
	commonpb "go.temporal.io/api/common/v1"
	"golang.org/x/net/html"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline/pipelinetest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router/routertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/staticurl"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalcodec"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

// =============================================================================
// Test-only structs for template rendering tests
// These are local to tests and match template field expectations.
// Production code uses results.ScreentestRunSummary, ScreentestRunResult, etc.
// =============================================================================
//

const TEST_CLUSTER_ID = "cluster1"

func TestHandleTouchlessPipelineStateSummary(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())

	pipelineRun := createTouchlessPipelineRunForUITest(t, ctx, pool, tenantUUID)
	applyTouchlessTransitionForUITest(
		t,
		ctx,
		pool,
		pipelineRun.ID,
		"dcn-ready-snst",
		pipeline.NodeTransitionMovedToNextPhaseReservation,
		pipeline.PhaseSNST,
		pipeline.PhaseStatusDiscovered,
		pipeline.PhaseSNST,
	)
	applyTouchlessTransitionForUITest(
		t,
		ctx,
		pool,
		pipelineRun.ID,
		"dcn-stale-registry",
		pipeline.NodeTransitionMovedToNextPhaseReservation,
		pipeline.PhaseSNST,
		pipeline.PhaseStatusDiscovered,
		pipeline.PhaseSNST,
	)
	applyTouchlessTransitionForUITest(
		t,
		ctx,
		pool,
		pipelineRun.ID,
		"dcn-missing-registry",
		pipeline.NodeTransitionMovedToNextPhaseReservation,
		pipeline.PhaseSNST,
		pipeline.PhaseStatusDiscovered,
		pipeline.PhaseSNST,
	)
	// Never placed in the SNST/MNST reservation, so it must be excluded despite the
	// projection saying ready.
	applyTouchlessTransitionForUITest(
		t,
		ctx,
		pool,
		pipelineRun.ID,
		"dcn-missing-slurm",
		pipeline.NodeTransitionMovedToNextPhaseReservation,
		pipeline.PhaseSNST,
		pipeline.PhaseStatusDiscovered,
		pipeline.PhaseSNST,
	)
	applyTouchlessTransitionForUITestWithHostname(
		t,
		ctx,
		pool,
		pipelineRun.ID,
		"dcn-reused-old",
		"reused-host",
		pipeline.NodeTransitionMovedToNextPhaseReservation,
		pipeline.PhaseSNST,
		pipeline.PhaseStatusDiscovered,
		pipeline.PhaseSNST,
	)

	nodeRegistryProvider := newMockNodeRegistryProvider()
	nodeRegistryProvider.AddNodeWithSync(TEST_CLUSTER_ID, "dcn-ready-snst-host", "dcn-ready-snst", noderegistry.SyncStatusCurrent)
	nodeRegistryProvider.AddNodeWithSync(TEST_CLUSTER_ID, "dcn-stale-registry-host", "dcn-stale-registry", noderegistry.SyncStatusStale)
	nodeRegistryProvider.AddNodeWithSync(TEST_CLUSTER_ID, "dcn-missing-slurm-host", "dcn-missing-slurm", noderegistry.SyncStatusCurrent)
	nodeRegistryProvider.AddNodeWithSync(TEST_CLUSTER_ID, "reused-host", "dcn-reused-current", noderegistry.SyncStatusCurrent)

	// dcn-missing-slurm is left out here, so it must not show as ready.
	placeTouchlessNodesInSlurmReservation(t, ctx, pool, touchlessPipelineSNSTMNSTReservation, "dcn-ready-snst-host", "dcn-stale-registry-host")

	m := &Module{
		logger:               slogt.New(t),
		pool:                 pool,
		slurmProvider:        &mockSlurmProvider{},
		nodeRegistryProvider: nodeRegistryProvider,
	}
	req := httptest.NewRequest(http.MethodGet, "/screen-test/pipeline/touchless/state-summary", nil).WithContext(ctx)
	rec := httptest.NewRecorder()

	m.handleTouchlessPipelineStateSummary(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	var got touchlessPipelineStateSummaryResponse
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Pipeline != "touchless" {
		t.Fatalf("pipeline = %q, want touchless", got.Pipeline)
	}
	// the page's log links select this name; without it they land on
	// whichever registered pipeline sorts first
	if got.PipelineName != pipeline.E2ETouchlessPipelineTag {
		t.Fatalf("pipelineName = %q, want %q", got.PipelineName, pipeline.E2ETouchlessPipelineTag)
	}
	if got.UpdatedAt == "" {
		t.Fatal("updatedAt is empty")
	}

	phaseByID := map[string]touchlessPhaseNode{}
	for _, phase := range got.Phases {
		phaseByID[phase.ID] = phase
	}
	wantMRSTWLSTReservation := touchlessPipelineMRSTWLSTReservationCandidates[0]
	if phaseByID["MRST"].ReservationName != wantMRSTWLSTReservation {
		t.Fatalf("MRST reservation = %q, want %q", phaseByID["MRST"].ReservationName, wantMRSTWLSTReservation)
	}
	if phaseByID["WLST"].ReservationName != wantMRSTWLSTReservation {
		t.Fatalf("WLST reservation = %q, want %q", phaseByID["WLST"].ReservationName, wantMRSTWLSTReservation)
	}

	if len(got.HandoffMetrics) != 0 {
		t.Fatalf("handoff metric count = %d, want 0 without Slurm reservation rows", len(got.HandoffMetrics))
	}

	phaseMetricByID := map[string]touchlessPhaseMetrics{}
	for _, metric := range got.PhaseMetrics {
		phaseMetricByID[metric.PhaseID] = metric
	}
	snstMetric, ok := phaseMetricByID["SNST"]
	if !ok {
		t.Fatal("missing SNST phase metric")
	}
	// dcn-missing-slurm is registry-current but never placed in a reservation, so it must be
	// excluded from ready rather than showing up there off a stale projection.
	wantReadyNodeIDs := []string{"dcn-ready-snst-host", "dcn-stale-registry-host"}
	if !reflect.DeepEqual(snstMetric.ReadyNodeIds, wantReadyNodeIDs) {
		t.Fatalf("SNST readyNodeIds = %v, want %v", snstMetric.ReadyNodeIds, wantReadyNodeIDs)
	}
}

func TestLiveTouchlessPipelineNodeRefsReadsAllProviderPages(t *testing.T) {
	// touchlessNodeRegistryRefs resolves every hostname in one unbounded registry call. The
	// exact count is not meaningful beyond clearing a conventional page size, so that a
	// regression which reintroduces paging returns a short first page and trips the count
	// assertion below instead of quietly passing.
	const nodeCount = 51
	refs := make([]touchlessPipelineNodeRef, 0, nodeCount)
	nodeRegistryProvider := newMockNodeRegistryProvider()
	for i := range nodeCount {
		hostname := fmt.Sprintf("gpu-rack-b999-T%03d", i)
		datacenterNodeID := "id-" + hostname
		refs = append(refs, touchlessPipelineNodeRef{hostname: hostname, datacenterNodeID: datacenterNodeID})
		nodeRegistryProvider.AddNode(TEST_CLUSTER_ID, hostname, datacenterNodeID)
	}
	m := &Module{
		nodeRegistryProvider: nodeRegistryProvider,
	}

	liveRefs, err := m.liveTouchlessPipelineNodeRefs(t.Context(), refs)
	if err != nil {
		t.Fatalf("liveTouchlessPipelineNodeRefs: %v", err)
	}
	if len(liveRefs) != len(refs) {
		t.Fatalf("live node refs = %d, want %d", len(liveRefs), len(refs))
	}
}

// Departed domains accumulate forever in the transitions table; the Domain Status filter's
// "active" value (the parse-layer default) hides rows older than the visibility window unless
// the node is still registry-current or the domain has recent activity. "departed" inverts it,
// "all" disables it, and explicit hostname/domain searches bypass it entirely.
func TestTouchlessPipelineLogHidesRetiredDomains(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	pipelinetest.SeedRegisteredPipeline(t, ctx, pool, pipeline.TouchlessPipelineScope(), pipeline.E2ETouchlessPipelineTag, nil)
	pipelineRun := createTouchlessPipelineRunForUITest(t, ctx, pool, tenantUUID)

	record := func(nodeID, hostname, domainName string) {
		t.Helper()
		if _, _, err := pipeline.ApplyNodeTransition(ctx, pool, pipeline.NodeTransitionArgs{
			PipelineRunID:    pipelineRun.ID,
			DatacenterNodeID: nodeID,
			Hostname:         &hostname,
			DomainName:       &domainName,
			TransitionType:   pipeline.NodeTransitionPhaseStarted,
			Phase:            pipeline.PhaseSNST,
			ReasonCode:       pipeline.ReasonCodeNone,
		}, pipeline.NodeStateArgs{
			DatacenterNodeID:   nodeID,
			Hostname:           &hostname,
			DomainName:         &domainName,
			CurrentPhase:       pipeline.PhaseSNST,
			CurrentPhaseStatus: pipeline.PhaseStatusInProgress,
			NextStep:           pipeline.PhaseSNST,
		}); err != nil {
			t.Fatalf("ApplyNodeTransition: %v", err)
		}
	}
	backdate := func(nodeID string, days int) {
		t.Helper()
		if _, err := pool.Exec(ctx, `
			UPDATE screentest_pipeline_node_transitions
			SET created_at = now() - make_interval(days => $1)
			WHERE tenant_uuid = $2 AND datacenter_node_id = $3
		`, days, tenantUUID, nodeID); err != nil {
			t.Fatalf("backdate %s: %v", nodeID, err)
		}
	}

	// Departed domain: last activity 11 days ago, no registry row.
	record("dcn-ret-01", "gpu-rack-b101-T01", "gpu-rack-b101")
	backdate("dcn-ret-01", 11)
	// Still-in-cluster node: transition just as old, but the hostname is current in the registry.
	record("dcn-cur-01", "gpu-rack-b102-T01", "gpu-rack-b102")
	backdate("dcn-cur-01", 11)
	if _, err := pool.Exec(ctx, `
		INSERT INTO datacenter_nodes (tenant_uuid, datacenter_node_id, cluster_id, hostname, version, sync_status, last_synced_at)
		VALUES ($1, 'dcn-cur-01', 'test-cluster', 'gpu-rack-b102-T01', 0, 'current'::sync_status_enum, now())
	`, tenantUUID); err != nil {
		t.Fatalf("seed registry node: %v", err)
	}
	// Active domain: one old row, one fresh row — recent domain activity keeps both visible.
	record("dcn-act-01", "gpu-rack-b103-T01", "gpu-rack-b103")
	backdate("dcn-act-01", 11)
	record("dcn-act-02", "gpu-rack-b103-T02", "gpu-rack-b103")

	provider := &touchlessLogProvider{module: &Module{pool: pool}}
	// "active" is what the parse layer injects by default (DefaultFilterValue on the column).
	active, err := provider.GetData(ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 10,
		Filters:  map[string]string{"domain_status": "active"},
	})
	if err != nil {
		t.Fatalf("GetData active: %v", err)
	}
	if active.TotalItems != 3 {
		t.Fatalf("active total = %d, want 3 (registry-current node + both rows of the active domain)", active.TotalItems)
	}
	for _, raw := range active.Rows {
		row := raw.(map[string]any)
		if row["domain_name"] == "gpu-rack-b101" {
			t.Fatalf("retired domain gpu-rack-b101 visible in the active view: %#v", row)
		}
		if row["domain_status"] != "active" {
			t.Fatalf("active view row carries domain_status %q: %#v", row["domain_status"], row)
		}
	}

	// "departed" inverts the predicate; only the retired domain's row matches.
	departed, err := provider.GetData(ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 10,
		Filters:  map[string]string{"domain_status": "departed"},
	})
	if err != nil {
		t.Fatalf("GetData departed: %v", err)
	}
	if departed.TotalItems != 1 {
		t.Fatalf("departed total = %d, want 1 (only the retired domain)", departed.TotalItems)
	}
	if row := departed.Rows[0].(map[string]any); row["domain_name"] != "gpu-rack-b101" || row["domain_status"] != "departed" {
		t.Fatalf("departed row = %#v, want retired domain gpu-rack-b101 marked departed", row)
	}

	// "all" disables the visibility clause entirely.
	all, err := provider.GetData(ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 10,
		Filters:  map[string]string{"domain_status": "all"},
	})
	if err != nil {
		t.Fatalf("GetData all: %v", err)
	}
	if all.TotalItems != 4 {
		t.Fatalf("all total = %d, want 4 (every row)", all.TotalItems)
	}

	// An explicit domain search bypasses the visibility filter even when it says active, so
	// departed domains stay investigable without also flipping the toggle.
	searched, err := provider.GetData(ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 10,
		Filters:  map[string]string{"domain_name": "gpu-rack-b101", "domain_status": "active"},
	})
	if err != nil {
		t.Fatalf("GetData searched: %v", err)
	}
	if searched.TotalItems != 1 {
		t.Fatalf("searched total = %d, want 1 (retired domain visible when asked for by name)", searched.TotalItems)
	}
}

func TestTouchlessPipelineLogProviderFiltersAndGroups(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	pipelinetest.SeedRegisteredPipeline(t, ctx, pool, pipeline.TouchlessPipelineScope(), pipeline.E2ETouchlessPipelineTag, nil)
	pipelineRun := createTouchlessPipelineRunForUITest(t, ctx, pool, tenantUUID)

	record := func(nodeID, hostname, domainName string, transitionType pipeline.NodeTransitionType, phase pipeline.PhaseType, reasonCode pipeline.ReasonCodeType, reason string) {
		t.Helper()
		workflowName := "mnst_phase"
		if _, _, err := pipeline.ApplyNodeTransition(ctx, pool, pipeline.NodeTransitionArgs{
			PipelineRunID:    pipelineRun.ID,
			DatacenterNodeID: nodeID,
			Hostname:         &hostname,
			DomainName:       &domainName,
			TransitionType:   transitionType,
			Phase:            phase,
			TestWorkflowName: &workflowName,
			ReasonCode:       reasonCode,
			Reason:           &reason,
		}, pipeline.NodeStateArgs{
			DatacenterNodeID:   nodeID,
			Hostname:           &hostname,
			DomainName:         &domainName,
			CurrentPhase:       phase,
			CurrentPhaseStatus: pipeline.PhaseStatusSkipped,
			NextStep:           phase,
		}); err != nil {
			t.Fatalf("ApplyNodeTransition: %v", err)
		}
	}
	record("dcn-086-01", "gpu-rack-b086-T01", "gpu-rack-b086", pipeline.NodeTransitionExcluded, pipeline.PhaseMNST, pipeline.ReasonCodeNodeNotEligible, "node remained in breakfix")
	record("dcn-086-02", "gpu-rack-b086-T02", "gpu-rack-b086", pipeline.NodeTransitionRoutedToBreakfix, pipeline.PhaseMNST, pipeline.ReasonCodeFailureCapExceeded, "failure cap exceeded")
	record("dcn-087-01", "gpu-rack-b087-T01", "gpu-rack-b087", pipeline.NodeTransitionPhaseStarted, pipeline.PhaseSNST, pipeline.ReasonCodeNone, "")

	otherTenantUUID := uuid.New()
	otherCtx := tenantcontext.WithTenantUUIDInContext(t.Context(), otherTenantUUID.String())
	otherRun := createTouchlessPipelineRunForUITest(t, otherCtx, pool, otherTenantUUID)
	hostname := "gpu-rack-b999-T01"
	domainName := "gpu-rack-b999"
	if _, _, err := pipeline.ApplyNodeTransition(otherCtx, pool, pipeline.NodeTransitionArgs{
		PipelineRunID:    otherRun.ID,
		DatacenterNodeID: "dcn-other-tenant",
		Hostname:         &hostname,
		DomainName:       &domainName,
		TransitionType:   pipeline.NodeTransitionPhaseStarted,
		Phase:            pipeline.PhaseSNST,
		ReasonCode:       pipeline.ReasonCodeNone,
	}, pipeline.NodeStateArgs{
		DatacenterNodeID:   "dcn-other-tenant",
		Hostname:           &hostname,
		DomainName:         &domainName,
		CurrentPhase:       pipeline.PhaseSNST,
		CurrentPhaseStatus: pipeline.PhaseStatusInProgress,
		NextStep:           pipeline.PhaseSNST,
	}); err != nil {
		t.Fatalf("ApplyNodeTransition other tenant: %v", err)
	}

	provider := &touchlessLogProvider{module: &Module{pool: pool}}
	data, err := provider.GetData(ctx, htmlutil.TableRequest{
		Page:       1,
		PageSize:   10,
		SortColumn: "transition_at",
		SortDir:    htmlutil.SortAsc,
		Filters: map[string]string{
			"domain_name": "gpu-rack-b086",
			"reason_code": string(pipeline.ReasonCodeNodeNotEligible),
		},
	})
	if err != nil {
		t.Fatalf("GetData: %v", err)
	}
	if data.TotalItems != 1 {
		t.Fatalf("total items = %d, want 1", data.TotalItems)
	}
	row, ok := data.Rows[0].(map[string]any)
	if !ok {
		t.Fatalf("row type = %T, want map[string]any", data.Rows[0])
	}
	if row["hostname"] != "gpu-rack-b086-T01" || row["reason"] != "node remained in breakfix" {
		t.Fatalf("filtered row = %#v", row)
	}

	partialHostnameData, err := provider.GetData(ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 10,
		Filters: map[string]string{
			"hostname": "gpu-rack-b086-T0",
		},
	})
	if err != nil {
		t.Fatalf("GetData partial hostname: %v", err)
	}
	if partialHostnameData.TotalItems != 0 {
		t.Fatalf("partial hostname total items = %d, want 0", partialHostnameData.TotalItems)
	}

	exactHostnameData, err := provider.GetData(ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 10,
		Filters: map[string]string{
			"hostname": "gpu-rack-b086-T01",
		},
	})
	if err != nil {
		t.Fatalf("GetData exact hostname: %v", err)
	}
	if exactHostnameData.TotalItems != 1 {
		t.Fatalf("exact hostname total items = %d, want 1", exactHostnameData.TotalItems)
	}

	grouped, err := provider.GetGroupedData(ctx, htmlutil.TableRequest{
		Page:       1,
		PageSize:   10,
		SortColumn: "transition_at",
		SortDir:    htmlutil.SortAsc,
		GroupBy:    "domain_name",
		Filters:    map[string]string{},
	})
	if err != nil {
		t.Fatalf("GetGroupedData: %v", err)
	}
	gotGroups := map[string]int{}
	for _, summary := range grouped.GroupSummaries {
		gotGroups[summary.Value] = summary.TotalRows
	}
	wantGroups := map[string]int{"gpu-rack-b086": 2, "gpu-rack-b087": 1}
	if !reflect.DeepEqual(gotGroups, wantGroups) {
		t.Fatalf("groups = %v, want %v", gotGroups, wantGroups)
	}

	if _, err = provider.GetGroupedData(ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 10,
		Filters:  map[string]string{},
	}); err == nil {
		t.Fatalf("GetGroupedData without group_by succeeded, want error")
	}

	m := &Module{logger: slogt.New(t), pool: pool}
	req := httptest.NewRequest(http.MethodGet, touchlessLogBasePath, nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	m.handleTouchlessPipelineLog(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Touchless Log") {
		t.Fatalf("response does not include Touchless Log title")
	}
	if strings.Count(body, "<h1") != 1 {
		t.Fatalf("response contains %d h1 elements, want 1", strings.Count(body, "<h1"))
	}
	if !strings.Contains(body, "Pipeline transition history") {
		t.Fatalf("response does not include Touchless Log page description")
	}
	if !strings.Contains(body, "gpu-rack-b086-T01") {
		t.Fatalf("response does not include seeded touchless log row")
	}
	if !strings.Contains(body, `<nve-badge color="purple-violet">MNST</nve-badge>`) {
		t.Fatalf("response does not render phase as badge")
	}
	if !strings.Contains(body, `<nve-badge color="yellow-amber">NODE_NOT_ELIGIBLE</nve-badge>`) {
		t.Fatalf("response does not render reason code as badge")
	}
}

func TestTouchlessPipelineLogEnumMetadataCoversPipelineEnums(t *testing.T) {
	assertTouchlessLogEnumMetadata(t, "phase", touchlessLogPhaseMetadata, []string{
		string(pipeline.PhaseSNST),
		string(pipeline.PhaseMNST),
		string(pipeline.PhaseMRST),
		string(pipeline.PhaseWLST),
		string(pipeline.PhaseNone),
	})
	assertTouchlessLogEnumMetadata(t, "transition", touchlessLogTransitionMetadata, []string{
		string(pipeline.NodeTransitionMovedToNextPhaseReservation),
		string(pipeline.NodeTransitionPhaseStarted),
		string(pipeline.NodeTransitionPhasePassed),
		string(pipeline.NodeTransitionPhaseFailed),
		string(pipeline.NodeTransitionPhaseErrored),
		string(pipeline.NodeTransitionPhaseSkipped),
		string(pipeline.NodeTransitionPhaseCanceled),
		string(pipeline.NodeTransitionExcluded),
		string(pipeline.NodeTransitionRoutedToBreakfix),
		string(pipeline.NodeTransitionRoutedToUnhealthy),
		string(pipeline.NodeTransitionMovedToHealthy),
		string(pipeline.NodeTransitionReset),
	})
	assertTouchlessLogEnumMetadata(t, "reason code", touchlessLogReasonCodeMetadata, []string{
		string(pipeline.ReasonCodeNone),
		string(pipeline.ReasonCodeSlurmUnhealthy),
		string(pipeline.ReasonCodeNodeLocked),
		string(pipeline.ReasonCodeNodeNotEligible),
		string(pipeline.ReasonCodeFailureCapExceeded),
	})
}

func assertTouchlessLogEnumMetadata(t *testing.T, name string, metadata map[string]touchlessLogEnumMetadata, values []string) {
	t.Helper()
	if len(metadata) != len(values) {
		t.Fatalf("%s metadata entries = %d, want %d", name, len(metadata), len(values))
	}
	for _, value := range values {
		entry, ok := metadata[value]
		if !ok {
			t.Fatalf("%s metadata missing %q", name, value)
		}
		if entry.optionLabel == "" {
			t.Fatalf("%s metadata %q has empty option label", name, value)
		}
		if entry.badgeColor == "" {
			t.Fatalf("%s metadata %q has empty badge color", name, value)
		}
	}
}

// With no slurmProvider the handler buckets handoffs by recorded transition alone and
// leaves reservation labels blank. A node routed to breakfix must surface as a handoff
// metric even though slurm_nodes_reservations is empty.
func TestHandleTouchlessPipelineStateSummaryWithoutSlurmProvider(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())

	pipelineRun := createTouchlessPipelineRunForUITest(t, ctx, pool, tenantUUID)
	applyTouchlessTransitionForUITest(
		t,
		ctx,
		pool,
		pipelineRun.ID,
		"dcn-breakfix",
		pipeline.NodeTransitionRoutedToBreakfix,
		pipeline.PhaseMNST,
		pipeline.PhaseStatusFailed,
		pipeline.PhaseNone,
	)

	// The live-inventory filter is node-registry backed, so it still applies
	// without slurm: the projected node must be registered to survive it.
	nodeRegistryProvider := newMockNodeRegistryProvider()
	nodeRegistryProvider.AddNodeWithSync(TEST_CLUSTER_ID, "dcn-breakfix-host", "dcn-breakfix", noderegistry.SyncStatusCurrent)

	m := &Module{
		logger:               slogt.New(t),
		pool:                 pool,
		nodeRegistryProvider: nodeRegistryProvider,
	}
	req := httptest.NewRequest(http.MethodGet, "/screen-test/pipeline/touchless/state-summary", nil).WithContext(ctx)
	rec := httptest.NewRecorder()

	m.handleTouchlessPipelineStateSummary(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	var got touchlessPipelineStateSummaryResponse
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	for _, phase := range got.Phases {
		if phase.ReservationName != "" {
			t.Fatalf("phase %s reservation = %q, want empty without slurm provider", phase.ID, phase.ReservationName)
		}
	}
	for _, handoff := range got.Handoffs {
		if handoff.ReservationName != "" {
			t.Fatalf("handoff %s reservation = %q, want empty without slurm provider", handoff.ID, handoff.ReservationName)
		}
	}

	handoffMetricByID := map[string]touchlessHandoffMetrics{}
	for _, metric := range got.HandoffMetrics {
		handoffMetricByID[metric.HandoffID] = metric
	}
	breakfixMetric, ok := handoffMetricByID["breakfix"]
	if !ok {
		t.Fatal("missing breakfix handoff metric")
	}
	if breakfixMetric.Count != 1 {
		t.Fatalf("breakfix handoff count = %d, want 1", breakfixMetric.Count)
	}
	wantBreakfixNodeIDs := []string{"dcn-breakfix-host"}
	if !reflect.DeepEqual(breakfixMetric.NodeIds, wantBreakfixNodeIDs) {
		t.Fatalf("breakfix handoff nodeIds = %v, want %v", breakfixMetric.NodeIds, wantBreakfixNodeIDs)
	}
}

// The SLURM node-selection tab is rendered client-side, gated on the form's
// data-slurm-available attribute (see screen_test_form.jsx), so the server
// contract under test is that attribute: "false" without a SlurmProvider —
// hiding the tab — and "true" with one. A slurm-less deployment cannot be
// exercised end-to-end in the Playwright suite because the loaders skip
// screentest entirely without slurm, so this pins the gate at the handler.
func TestHandleScreenTestForm_SlurmAvailableGatesSlurmTab(t *testing.T) {
	retries := 1
	newFormModule := func(sp SlurmProvider) *Module {
		return &Module{
			logger: slogt.New(t),
			config: &ModuleConfig{
				MaxParallelTests: 10,
				RetryAttempts:    &retries,
			},
			mainStore:     mockstore.NewMockStore(mockstore.MockStoreData{}),
			slurmProvider: sp,
		}
	}
	render := func(t *testing.T, m *Module) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/screen-test/new", nil)
		rec := httptest.NewRecorder()
		m.handleScreenTestForm(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
		}
		return rec.Body.String()
	}

	t.Run("nil SlurmProvider hides the SLURM tab", func(t *testing.T) {
		body := render(t, newFormModule(nil))
		if !strings.Contains(body, `data-slurm-available="false"`) {
			t.Error(`rendered form missing data-slurm-available="false"; the SLURM tab would render without a slurm provider`)
		}
	})

	t.Run("wired SlurmProvider shows the SLURM tab", func(t *testing.T) {
		body := render(t, newFormModule(&mockSlurmProvider{}))
		if !strings.Contains(body, `data-slurm-available="true"`) {
			t.Error(`rendered form missing data-slurm-available="true"; the SLURM tab would be hidden with a slurm provider wired`)
		}
	})
}

// testResultSummary is a test-only struct for template tests.
type testResultSummary struct {
	ID            int64
	RunID         string
	TestTimestamp time.Time
	SchemaVersion string
	TestType      string
	ResultPath    string
	OverallPassed bool
	Overridden    bool
	TotalTests    int
	PassedTests   int
	FailedTests   int
	SkippedTests  int
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// testResult is a test-only struct for template tests.
type testResult struct {
	ID            int64
	SummaryID     int64
	TestName      string
	ArtifactPath  string
	Status        string
	Overridden    bool
	FailureReason *string // Test-only field - not on production results.ScreentestRunResult type
	RetryCount    int
	RetryEligible bool
	StartTime     *time.Time
	EndTime       *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// testFailure is a test-only struct for template tests.
type testFailure struct {
	ID               int64
	ResultID         int64
	TestName         string
	TestStep         *string
	ErrorMessage     string // Matches production ParsedFailure.ErrorMessage (plain string, not pointer)
	NormalizedReason *string
	FailureCategory  *string
	FailureSeverity  *string
	LikelyRootCause  *string
	CreatedAt        time.Time
}

// testNode is a test-only struct for template tests.
type testNode struct {
	ID         int64
	ResultID   int64
	Hostname   string
	HostStatus *string
	CreatedAt  time.Time
}

func TestExtractEntrypointNameFromWorkflowID(t *testing.T) {
	tests := []struct {
		name                   string
		workflowID             string
		expectedEntrypointName string
		expectedError          error
	}{
		{
			name:                   "normal case",
			workflowID:             "screen-test-test_script.star-validate-1734854400",
			expectedEntrypointName: "validate",
		},
		{
			name:                   "custom prefix with multiple hyphens",
			workflowID:             "screen-test-racks-095-097-098-099-104-screen_test_workload_screen_test-1761163641",
			expectedEntrypointName: "screen_test_workload_screen_test",
		},
		{
			// A tenant-scoped ID prepends "tenantUUID:" (or
			// "tenantID:tenantUUID:"). Entrypoint extraction reads from the tail,
			// so the prefix must not disturb it.
			name:                   "tenant-scoped ID",
			workflowID:             "00000000-0000-0000-0000-0000000000aa:screen-test-test_script.star-validate-1734854400",
			expectedEntrypointName: "validate",
		},
		{
			name:          "too few parts",
			workflowID:    "screen-test-test_script.star",
			expectedError: fmt.Errorf("invalid workflow ID \"screen-test-test_script.star\" must contain at least hyphen-separated 4 parts"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entrypointName, err := extractEntrypointNameFromWorkflowID(tt.workflowID)
			if tt.expectedError != nil {
				if err == nil {
					t.Fatalf("expected error %v, got nil", tt.expectedError)
				}
				if err.Error() != tt.expectedError.Error() {
					t.Errorf("expected error %v, got %v", tt.expectedError, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if entrypointName != tt.expectedEntrypointName {
				t.Errorf("expected entrypoint name %s, got %s", tt.expectedEntrypointName, entrypointName)
			}
		})
	}
}

func TestExtractScriptAndEntrypointFromMemo(t *testing.T) {
	tests := []struct {
		name               string
		memo               *commonpb.Memo
		expectedScript     string
		expectedEntrypoint string
	}{
		{
			name: "both fields present",
			memo: &commonpb.Memo{
				Fields: map[string]*commonpb.Payload{
					MemoKeyScriptName: {
						Metadata: map[string][]byte{"encoding": []byte("json/plain")},
						Data:     []byte(`"test_script.star"`),
					},
					MemoKeyEntrypointName: {
						Metadata: map[string][]byte{"encoding": []byte("json/plain")},
						Data:     []byte(`"screen_test_validate"`),
					},
				},
			},
			expectedScript:     "test_script.star",
			expectedEntrypoint: "screen_test_validate",
		},
		{
			name: "only entrypoint present",
			memo: &commonpb.Memo{
				Fields: map[string]*commonpb.Payload{
					MemoKeyEntrypointName: {
						Metadata: map[string][]byte{"encoding": []byte("json/plain")},
						Data:     []byte(`"screen_test_validate"`),
					},
				},
			},
			expectedScript:     "",
			expectedEntrypoint: "screen_test_validate",
		},
		{
			name: "only script present",
			memo: &commonpb.Memo{
				Fields: map[string]*commonpb.Payload{
					MemoKeyScriptName: {
						Metadata: map[string][]byte{"encoding": []byte("json/plain")},
						Data:     []byte(`"test_script.star"`),
					},
				},
			},
			expectedScript:     "test_script.star",
			expectedEntrypoint: "",
		},
		{
			name:               "nil memo",
			memo:               nil,
			expectedScript:     "",
			expectedEntrypoint: "",
		},
		{
			name:               "empty fields",
			memo:               &commonpb.Memo{Fields: map[string]*commonpb.Payload{}},
			expectedScript:     "",
			expectedEntrypoint: "",
		},
		{
			name:               "nil fields",
			memo:               &commonpb.Memo{Fields: nil},
			expectedScript:     "",
			expectedEntrypoint: "",
		},
		{
			name: "invalid payload data",
			memo: &commonpb.Memo{
				Fields: map[string]*commonpb.Payload{
					MemoKeyScriptName: {
						Metadata: map[string][]byte{"encoding": []byte("invalid")},
						Data:     []byte(`invalid`),
					},
				},
			},
			expectedScript:     "", // Should fail gracefully
			expectedEntrypoint: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scriptName, entrypointName := extractScriptAndEntrypointFromMemo(tt.memo)

			if scriptName != tt.expectedScript {
				t.Errorf("expected script name %q, got %q", tt.expectedScript, scriptName)
			}
			if entrypointName != tt.expectedEntrypoint {
				t.Errorf("expected entrypoint name %q, got %q", tt.expectedEntrypoint, entrypointName)
			}
		})
	}
}

func TestTopologyTableProvider_GetData(t *testing.T) {
	t.Parallel()

	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := context.Background()
	logger := slogt.New(t)

	// Create a test screentest run (required for foreign key constraint on history)
	testRun := &ScreenTestRun{
		WorkflowID:     "test-workflow-id",
		RunID:          "test-run-id",
		ScriptName:     "test-script",
		EntrypointName: "test-entrypoint",
		NodeSelection: &NodeSelectionConfig{
			ExplicitNodes: []string{"node-001", "node-002", "node-003", "node-004"},
		},
		RequestedBy:      "test-user",
		MaxParallelTests: 1,
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}
	if err := Insert(ctx, db, testRun); err != nil {
		t.Fatalf("failed to insert test run: %v", err)
	}

	// Insert test history events for nodes
	now := time.Now()
	historyEvents := []*history.ScreenTestHistory{
		{OccurredAt: now, OrchestrationID: 1, Hostname: ptr("node-001"), EventType: history.EventTypePassed, TestKind: "test", WorkflowID: "test-workflow-id", RunID: "test-run-id"},
		{OccurredAt: now, OrchestrationID: 1, Hostname: ptr("node-002"), EventType: history.EventTypeFailed, TestKind: "test", WorkflowID: "test-workflow-id", RunID: "test-run-id"},
		{OccurredAt: now, OrchestrationID: 1, Hostname: ptr("node-003"), EventType: history.EventTypeRunning, TestKind: "test", WorkflowID: "test-workflow-id", RunID: "test-run-id"},
		// node-004 has no history - should show as unknown
	}

	for _, event := range historyEvents {
		if err := history.Insert(ctx, db, event); err != nil {
			t.Fatalf("failed to insert history event for %s: %v", *event.Hostname, err)
		}
	}

	// Create mock node provider with topology data
	blockA := topology.NewBlock(0, "block-a", "node-[001-002]", []string{"node-001", "node-002"})
	blockB := topology.NewBlock(1, "block-b", "node-[003-004]", []string{"node-003", "node-004"})
	mockProvider := &mockTopologyProvider{
		topology: &topology.Topology{
			Blocks: []*topology.Block{blockA, blockB},
		},
	}

	// Create module with db pool and mock providers; the node registry backs
	// the block-membership lookup in getNodeInfoForBlock. The stale node-001
	// row must not produce a duplicate waffle cell.
	module := &Module{
		pool:             db,
		topologyProvider: mockProvider,
		nodeRegistryProvider: newMockNodeRegistryProvider().
			AddNode(TEST_CLUSTER_ID, "node-001", "DCID001").
			AddNodeWithSync(TEST_CLUSTER_ID, "node-001", "DCID900", noderegistry.SyncStatusStale).
			AddNode(TEST_CLUSTER_ID, "node-002", "DCID002").
			AddNode(TEST_CLUSTER_ID, "node-003", "DCID003").
			AddNode(TEST_CLUSTER_ID, "node-004", "DCID004"),
		logger: logger,
	}

	tests := []struct {
		name          string
		request       htmlutil.TableRequest
		expectedRows  int
		expectedTotal int
		expectError   bool
		errorContains string
		validateRows  func(t *testing.T, rows []any)
	}{
		{
			name: "basic retrieval - single cluster",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 10,
				Filters:  map[string]string{},
			},
			expectedRows:  2, // 2 blocks
			expectedTotal: 2,
		},

		{
			name: "filter by block",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 10,
				Filters:  map[string]string{"block": "001-002"},
			},
			expectedRows:  1, // only block-a matches
			expectedTotal: 1,
			validateRows: func(t *testing.T, rows []any) {
				if len(rows) != 1 {
					return
				}
				rowMap := rows[0].(map[string]any)
				if !strings.Contains(rowMap["block"].(string), "001-002") {
					t.Errorf("expected block to contain 001-002, got %v", rowMap["block"])
				}
			},
		},
		{
			name: "filter by block - no matching blocks",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 10,
				Filters:  map[string]string{"block": "zzz-no-match"},
			},
			expectedRows:  0,
			expectedTotal: 0,
		},
		{
			name: "pagination - first page",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 1,
				Filters:  map[string]string{},
			},
			expectedRows:  1, // page size is 1
			expectedTotal: 2, // total is 2 blocks
		},
		{
			name: "pagination - second page",
			request: htmlutil.TableRequest{
				Page:     2,
				PageSize: 1,
				Filters:  map[string]string{},
			},
			expectedRows:  1, // only 1 remaining
			expectedTotal: 2,
		},
		{
			name: "block filter with no matches returns empty",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 10,
				Filters:  map[string]string{"block": "nonexistent"},
			},
			expectedRows:  0,
			expectedTotal: 0,
		},
		{
			name: "node status mapping - verify nodes field contains NodeInfo",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 10,
				Filters:  map[string]string{"block": "001-002"},
			},
			expectedRows:  1,
			expectedTotal: 1,
			validateRows: func(t *testing.T, rows []any) {
				if len(rows) != 1 {
					return
				}
				rowMap := rows[0].(map[string]any)
				nodes := rowMap["nodes"].([]*NodeInfo)
				if len(nodes) != 2 {
					t.Errorf("expected 2 nodes, got %d", len(nodes))
					return
				}
				// Check that statuses are correctly mapped from history
				statusFound := make(map[string]bool)
				for _, node := range nodes {
					statusFound[node.Status.Name] = true
				}
				// node-001 should be passed, node-002 should be failed
				if !statusFound["passed"] {
					t.Error("expected to find a node with 'passed' status")
				}
				if !statusFound["failed"] {
					t.Error("expected to find a node with 'failed' status")
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			provider := &topologyTableProvider{
				module: module,
			}

			result, err := provider.GetData(ctx, tc.request)

			if tc.expectError {
				if err == nil {
					t.Fatal("expected error but got none")
				}
				if tc.errorContains != "" && !strings.Contains(err.Error(), tc.errorContains) {
					t.Errorf("expected error to contain %q, got: %v", tc.errorContains, err)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if len(result.Rows) != tc.expectedRows {
				t.Errorf("expected %d rows, got %d", tc.expectedRows, len(result.Rows))
			}

			if result.TotalItems != tc.expectedTotal {
				t.Errorf("expected total items %d, got %d", tc.expectedTotal, result.TotalItems)
			}

			if tc.validateRows != nil {
				tc.validateRows(t, result.Rows)
			}
		})
	}
}

func TestTopologyTableProviderKeepsLeafBlocksSeparateWithinDomain(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()

	blockA := topology.NewBlock(0, "block-a", "fabric001-R01-T[01-02]", []string{"fabric001-R01-T01", "fabric001-R01-T02"})
	blockA.DomainName = "fabric001"
	blockB := topology.NewBlock(1, "block-b", "fabric001-R02-T[01-02]", []string{"fabric001-R02-T01", "fabric001-R02-T02"})
	blockB.DomainName = "fabric001"
	registry := newMockNodeRegistryProvider()
	for _, hostname := range append(blockA.Hostnames(), blockB.Hostnames()...) {
		registry.AddNode("", hostname, "dcn-"+hostname)
	}

	provider := &topologyTableProvider{module: &Module{
		pool: db,
		topologyProvider: &mockTopologyProvider{topology: &topology.Topology{
			Blocks: []*topology.Block{blockA, blockB},
		}},
		nodeRegistryProvider: registry,
		logger:               slogt.New(t),
	}}
	data, err := provider.GetData(t.Context(), htmlutil.TableRequest{
		Page: 1, PageSize: 10, Filters: map[string]string{},
	})
	if err != nil {
		t.Fatalf("GetData failed: %v", err)
	}
	if data.TotalItems != 2 || len(data.Rows) != 2 {
		t.Fatalf("topology table returned total=%d rows=%d, want two leaf-block rows", data.TotalItems, len(data.Rows))
	}
	for i, row := range data.Rows {
		nodes := row.(map[string]any)["nodes"].([]*NodeInfo)
		if len(nodes) != 2 {
			t.Errorf("row %d contains %d nodes, want 2", i, len(nodes))
		}
	}
}

func TestHandleReportTestDetailsTable(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	store := results.NewStore(db, nil)

	t.Run("invalid summary ID returns bad request and disables push URL", func(t *testing.T) {
		module := &Module{
			logger:       slogt.New(t),
			resultsStore: store,
		}

		req := httptest.NewRequest(http.MethodGet, "/screen-test/report/test-details/not-a-number", nil)
		req.SetPathValue("summaryID", "not-a-number")
		w := httptest.NewRecorder()

		module.handleReportTestDetailsTable(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected status %d, got %d", http.StatusBadRequest, w.Code)
		}
		if got := req.Header.Get("HX-Push-Url"); got != "false" {
			t.Fatalf("expected request HX-Push-Url header to be false, got %q", got)
		}
	})

	t.Run("valid summary ID serves table and disables push URL", func(t *testing.T) {
		module := &Module{
			logger:       slogt.New(t),
			resultsStore: store,
		}

		req := httptest.NewRequest(http.MethodGet, "/screen-test/report/test-details/123", nil)
		req.SetPathValue("summaryID", "123")
		w := httptest.NewRecorder()

		module.handleReportTestDetailsTable(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected status %d, got %d with body %q", http.StatusOK, w.Code, w.Body.String())
		}
		if got := req.Header.Get("HX-Push-Url"); got != "false" {
			t.Fatalf("expected request HX-Push-Url header to be false, got %q", got)
		}
	})
}

// seedSNSTWorkflow inserts the screentest_runs row and history entries that GetSummariesForWorkflow needs to resolve groupRunIDs under workflowID.
func seedSNSTWorkflow(t *testing.T, db *pgxpool.Pool, ctx context.Context, workflowID, orchRunID string, orchID int64, groupRunIDs []string, tenantUUID *uuid.UUID) {
	t.Helper()
	if tenantUUID != nil {
		if _, err := db.Exec(context.Background(), `
			INSERT INTO screentest_runs (workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, created_at, tenant_uuid)
			VALUES ($1, $2, 'test.star', 'test', '{}'::jsonb, 1, NOW(), $3) ON CONFLICT DO NOTHING`,
			workflowID, orchRunID, *tenantUUID); err != nil {
			t.Fatalf("seedSNSTWorkflow screentest_runs: %v", err)
		}
	} else {
		if _, err := db.Exec(ctx, `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, created_at)
			VALUES ($1, $2, $3, 'test.star', 'test', '{}'::jsonb, 1, NOW()) ON CONFLICT DO NOTHING`,
			tenant.DefaultTenantUUID, workflowID, orchRunID); err != nil {
			t.Fatalf("seedSNSTWorkflow screentest_runs: %v", err)
		}
	}
	if err := history.Insert(ctx, db, &history.ScreenTestHistory{
		OccurredAt: time.Now(), OrchestrationID: orchID,
		WorkflowID: workflowID, RunID: orchRunID,
		EventType: history.EventTypePassed, TestKind: "SNST",
	}); err != nil {
		t.Fatalf("seedSNSTWorkflow orchestration history: %v", err)
	}
	phase := 1
	for i, runID := range groupRunIDs {
		gid := fmt.Sprintf("g%d", i+1)
		if err := history.Insert(ctx, db, &history.ScreenTestHistory{
			OccurredAt: time.Now(), OrchestrationID: orchID, PhaseNumber: &phase, GroupID: &gid,
			WorkflowID: workflowID, RunID: runID,
			EventType: history.EventTypePassed, TestKind: "SNST",
		}); err != nil {
			t.Fatalf("seedSNSTWorkflow group history %d: %v", i, err)
		}
	}
}

func lookupFailureID(t *testing.T, db *pgxpool.Pool, runID string) int64 {
	t.Helper()
	var id int64
	if err := db.QueryRow(context.Background(), `
		SELECT f.id FROM screentest_test_failures f
		JOIN screentest_run_results r ON f.result_id = r.id
		JOIN screentest_run_summaries s ON r.summary_id = s.id
		WHERE s.run_id = $1 LIMIT 1`, runID).Scan(&id); err != nil {
		t.Fatalf("lookupFailureID(%s): %v", runID, err)
	}
	return id
}

func newChipTestModule(t *testing.T, db *pgxpool.Pool, resultsStore *results.Store) (*Module, *FailureClassificationStore) {
	t.Helper()
	fcStore := NewFailureClassificationStore(db)
	return &Module{logger: slogt.New(t), config: &ModuleConfig{}, resultsStore: resultsStore, classificationStore: fcStore}, fcStore
}

func TestHandleScreenTestReportRunRecommendationCard(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	store := results.NewStore(db, nil)
	ctx := t.Context()

	reportModule := func() *Module {
		return &Module{
			logger:              slogt.New(t),
			pool:                db,
			resultsStore:        store,
			runAnalysisStore:    NewRunAnalysisStore(db),
			classificationStore: NewFailureClassificationStore(db),
			config:              &ModuleConfig{},
		}
	}
	// seedSNSTRun creates a one-node SNST run (results + history bridge) and
	// returns its summary id, so the report handler resolves it end to end.
	seedSNSTRun := func(workflowID, runID string, orchID int64) int64 {
		t.Helper()
		if _, err := store.StoreResult(ctx, &parser.ParsedResult{
			Summary: &parser.ParsedSummary{
				RunID: runID, TestTimestamp: time.Now(), SchemaVersion: "1.0.2",
				TestType: results.TestTypeSNST, ResultPath: "s3://test/rec/results.json",
				OverallPassed: false, TotalTests: 1, FailedTests: 1,
			},
			Results: []*parser.ParsedTest{{
				TestName: "mem_check", Status: results.StatusFailed,
				Nodes:    []parser.ParsedNode{{Hostname: "host-a01", HostStatus: ptr(results.StatusFailed)}},
				Failures: []parser.ParsedFailure{{TestName: "mem_check", ErrorMessage: "OOM"}},
			}},
		}); err != nil {
			t.Fatalf("StoreResult: %v", err)
		}
		seedSNSTWorkflow(t, db, ctx, workflowID, workflowID+"-orch", orchID, []string{runID}, nil)
		var sid int64
		if err := db.QueryRow(ctx, `SELECT id FROM screentest_run_summaries WHERE run_id = $1`, runID).Scan(&sid); err != nil {
			t.Fatalf("lookup summary id: %v", err)
		}
		return sid
	}

	t.Run("card present with the recommendation when an analysis row exists", func(t *testing.T) {
		sid := seedSNSTRun("rec-wf-1", "rec-run-1", 9101)
		if err := NewRunAnalysisStore(db).UpsertRunAnalysis(ctx, UpsertRunAnalysisArgs{
			SummaryID: sid, Status: "completed",
			Recommendation: RunRecommendationEscalateHardware, SummaryText: "fabric fault suspected",
		}); err != nil {
			t.Fatalf("UpsertRunAnalysis: %v", err)
		}
		req := httptest.NewRequest(http.MethodGet, "/screen-test/report/rec-wf-1", nil)
		req.SetPathValue("workflowID", "rec-wf-1")
		w := httptest.NewRecorder()
		reportModule().handleScreenTestReport(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		body := w.Body.String()
		if !strings.Contains(body, "PRISM run recommendations") {
			t.Errorf("report should render the run-recommendation card; body had no card")
		}
		if !strings.Contains(body, ">ESCALATE</nve-badge>") {
			t.Errorf("card should render the ESCALATE recommendation chip")
		}
	})

	t.Run("an SNST report shows no block hosts label", func(t *testing.T) {
		seedSNSTRun("rec-wf-3", "rec-run-3", 9103)
		req := httptest.NewRequest(http.MethodGet, "/screen-test/report/rec-wf-3", nil)
		req.SetPathValue("workflowID", "rec-wf-3")
		w := httptest.NewRecorder()
		reportModule().handleScreenTestReport(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		body := w.Body.String()
		// The matrix fetch proves the SNST section rendered, so the absence
		// check below cannot pass on an empty page.
		if !strings.Contains(body, "/screen-test/report/snst-matrix/rec-wf-3") {
			t.Fatal("SNST report did not render its node matrix")
		}
		if strings.Contains(body, `data-role="report-block-hosts"`) {
			t.Error("SNST report rendered a block hosts label; the matrix already names each node")
		}
	})

	t.Run("card absent when no analysis rows exist", func(t *testing.T) {
		seedSNSTRun("rec-wf-2", "rec-run-2", 9102) // deliberately no UpsertRunAnalysis
		req := httptest.NewRequest(http.MethodGet, "/screen-test/report/rec-wf-2", nil)
		req.SetPathValue("workflowID", "rec-wf-2")
		w := httptest.NewRecorder()
		reportModule().handleScreenTestReport(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "PRISM run recommendations") {
			t.Errorf("report should omit the card entirely when no analysis rows exist")
		}
	})
}

func TestHandleScreenTestReportExcludesSkippedNodes(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := t.Context()
	store := results.NewStore(db, nil)
	summaryID, err := store.StoreResult(ctx, &parser.ParsedResult{
		Summary: &parser.ParsedSummary{
			RunID: "skipped-run", TestTimestamp: time.Now(), SchemaVersion: "2.0.0",
			TestType: results.TestTypeSNST, ResultPath: "s3://test/skipped/results.json",
			TotalTests: 1, FailedTests: 1,
		},
		Results: []*parser.ParsedTest{{
			TestName: "mem_check", Status: results.StatusFailed,
			Nodes: []parser.ParsedNode{
				{Hostname: "host-failed", HostStatus: ptr(results.StatusFailed)},
				{Hostname: "host-skipped", HostStatus: ptr(results.StatusSkipped)},
			},
			Failures: []parser.ParsedFailure{{TestName: "mem_check", ErrorMessage: "memory fault"}},
		}},
	})
	if err != nil {
		t.Fatalf("StoreResult: %v", err)
	}
	seedSNSTWorkflow(t, db, ctx, "skipped-wf", "skipped-orch", 9103, []string{"skipped-run"}, nil)
	m := &Module{
		logger: slogt.New(t), pool: db, config: &ModuleConfig{},
		resultsStore: store, runAnalysisStore: NewRunAnalysisStore(db),
		classificationStore: NewFailureClassificationStore(db),
	}
	if err := m.runAnalysisStore.UpsertRunAnalysis(ctx, UpsertRunAnalysisArgs{
		SummaryID: summaryID, Status: "completed", Recommendation: RunRecommendationRetest,
	}); err != nil {
		t.Fatalf("UpsertRunAnalysis: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/screen-test/report/skipped-wf", nil)
	req.SetPathValue("workflowID", "skipped-wf")
	w := httptest.NewRecorder()
	m.handleScreenTestReport(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "Affected nodes (1):") {
		t.Error("skipped host should not count as an affected node")
	}
	if !strings.Contains(w.Body.String(), ">1 nodes with failures<") {
		t.Error("PRISM card should contain only the failed host")
	}
}

// TestHandleScreenTestReportMNSTFailureAnalysis exercises the MNST accordion end
// to end. The test-name filter is the interesting half: TestResultsList is only
// populated for a run that passed, so a drop keyed on it alone hid the failure
// accordions on exactly the runs an operator filters for.
func TestHandleScreenTestReportMNSTFailureAnalysis(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	store := results.NewStore(db, nil)
	ctx := t.Context()

	reportModule := func() *Module {
		return &Module{
			logger:              slogt.New(t),
			pool:                db,
			resultsStore:        store,
			runAnalysisStore:    NewRunAnalysisStore(db),
			classificationStore: NewFailureClassificationStore(db),
			config:              &ModuleConfig{},
		}
	}
	// seedMNSTRun stores a failed two-test MNST run and returns its summary id.
	seedMNSTRun := func(workflowID, runID string, orchID int64) int64 {
		t.Helper()
		failed := func(name string) *parser.ParsedTest {
			return &parser.ParsedTest{
				TestName: name, Status: results.StatusFailed,
				Nodes:    []parser.ParsedNode{{Hostname: "host-b01", HostStatus: ptr(results.StatusFailed)}},
				Failures: []parser.ParsedFailure{{TestName: name, ErrorMessage: "boom"}},
			}
		}
		if _, err := store.StoreResult(ctx, &parser.ParsedResult{
			Summary: &parser.ParsedSummary{
				RunID: runID, TestTimestamp: time.Now(), SchemaVersion: "1.0.2",
				TestType: results.TestTypeMNST, ResultPath: "s3://test/mnst/results.json",
				OverallPassed: false, TotalTests: 2, FailedTests: 2,
			},
			Results: []*parser.ParsedTest{failed("multinccl"), failed("nvlink_bw")},
		}); err != nil {
			t.Fatalf("StoreResult: %v", err)
		}
		seedSNSTWorkflow(t, db, ctx, workflowID, workflowID+"-orch", orchID, []string{runID}, nil)
		var sid int64
		if err := db.QueryRow(ctx, `SELECT id FROM screentest_run_summaries WHERE run_id = $1`, runID).Scan(&sid); err != nil {
			t.Fatalf("lookup summary id: %v", err)
		}
		return sid
	}
	get := func(workflowID, query string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/screen-test/report/"+workflowID+query, nil)
		req.SetPathValue("workflowID", workflowID)
		w := httptest.NewRecorder()
		reportModule().handleScreenTestReport(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	sid := seedMNSTRun("mnst-wf-1", "mnst-run-1", 9201)
	if _, err := db.Exec(ctx, `
		UPDATE screentest_test_failures SET failure_category = 'NETWORK', normalized_reason = 'link flap'
		 WHERE test_name = 'multinccl'`); err != nil {
		t.Fatalf("classify multinccl: %v", err)
	}
	if err := NewRunAnalysisStore(db).UpsertRunAnalysis(ctx, UpsertRunAnalysisArgs{
		SummaryID: sid, Status: "completed", Recommendation: RunRecommendationRetest,
		SummaryText: "two links flapping on the same switch",
	}); err != nil {
		t.Fatalf("UpsertRunAnalysis: %v", err)
	}

	t.Run("unfiltered report renders both accordions and the block chip", func(t *testing.T) {
		body := get("mnst-wf-1", "")
		for _, want := range []string{
			"multinccl", "nvlink_bw", ">2 issues<", ">NETWORK</nve-badge>",
			">RETEST</nve-badge>", "two links flapping on the same switch",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("unfiltered MNST report missing %q", want)
			}
		}
	})

	t.Run("the test details table and the failure analysis card name their host", func(t *testing.T) {
		body := get("mnst-wf-1", "")
		hosts := regexp.MustCompile(hostsSpan("host-b01"))
		if got := len(hosts.FindAllString(body, -1)); got != 2 {
			t.Errorf("want host-b01 above the test details table and on the failure analysis card, found it %d times", got)
		}
	})

	t.Run("the capture flag reaches the accordion through the handler", func(t *testing.T) {
		// The template reads CorrectionCaptureEnabled out of a string-keyed map, and
		// html/template zero-values a missing key without erroring. Asserting the
		// controls through the handler is what pins the map write; the template-level
		// test supplies its own map and would stay green if the key were dropped.
		render := func(capture bool) string {
			t.Helper()
			m := reportModule()
			m.config.CorrectionCaptureEnabled = capture
			req := httptest.NewRequest(http.MethodGet, "/screen-test/report/mnst-wf-1", nil)
			req.SetPathValue("workflowID", "mnst-wf-1")
			w := httptest.NewRecorder()
			m.handleScreenTestReport(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d", w.Code)
			}
			return scriptBlocks.ReplaceAllString(w.Body.String(), "")
		}
		if on := render(true); !strings.Contains(on, `data-role="prism-edit"`) {
			t.Error("capture on, but no correction control reached the accordion")
		}
		if off := render(false); strings.Contains(off, `data-role="prism-edit"`) {
			t.Error("capture off, but a correction control still rendered")
		}
	})

	t.Run("test-name filter keeps the matching failure accordion", func(t *testing.T) {
		body := get("mnst-wf-1", "?testName=multinccl")
		// The issue count is the accordion's own header, so it says both that the
		// block survived the filter and that its failures were narrowed to one.
		// The test names alone would not: the details table above the accordion
		// renders pre-filter and still lists every test.
		if !strings.Contains(body, ">1 issue<") {
			t.Error("filtered report dropped the block whose failure matches the filter")
		}
		if strings.Contains(body, ">2 issues<") {
			t.Error("filtered report kept a failure that does not match the filter")
		}
		// Counts follow the filtered rows, so the header cannot claim a category
		// no visible row carries.
		if !strings.Contains(body, ">NETWORK</nve-badge>") {
			t.Error("filtered report lost the category chip for the surviving failure")
		}
	})

	t.Run("no analysis row renders no recommendation chip", func(t *testing.T) {
		seedMNSTRun("mnst-wf-2", "mnst-run-2", 9202) // deliberately no UpsertRunAnalysis
		body := get("mnst-wf-2", "")
		if !strings.Contains(body, "multinccl") {
			t.Fatal("expected the failure accordion to render")
		}
		if strings.Contains(body, ">pending</nve-badge>") {
			t.Error("a block with no analysis must render no chip, not a pending one")
		}
		// Reasoning is set with the chip or not at all, so it cannot appear alone.
		if strings.Contains(body, "Queued for analysis") {
			t.Error("reasoning rendered for a block with no analysis")
		}
	})

	t.Run("a run overridden to PASSED keeps its failures but drops the recommendation", func(t *testing.T) {
		if _, err := db.Exec(ctx,
			`UPDATE screentest_run_summaries SET overall_passed = true WHERE id = @id`,
			pgx.NamedArgs{"id": sid}); err != nil {
			t.Fatalf("override run to passed: %v", err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec(context.Background(),
				`UPDATE screentest_run_summaries SET overall_passed = false WHERE id = @id`,
				pgx.NamedArgs{"id": sid}); err != nil {
				t.Fatalf("restore run: %v", err)
			}
		})
		body := get("mnst-wf-1", "")
		// The failures happened, so they still render. Telling an operator to act
		// on a run someone deliberately passed is what the chip must not do.
		if !strings.Contains(body, ">2 issues<") {
			t.Error("overriding to PASSED should not hide the failures")
		}
		if strings.Contains(body, ">RETEST</nve-badge>") {
			t.Error("recommendation chip rendered for a run overridden to PASSED")
		}
		if strings.Contains(body, "two links flapping on the same switch") {
			t.Error("reasoning rendered for a run overridden to PASSED")
		}
	})
}

func TestHandleScreenTestReportPassedBlockHosts(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	store := results.NewStore(db, nil)
	ctx := t.Context()

	passed := func(host string) parser.ParsedNode {
		return parser.ParsedNode{Hostname: host, HostStatus: ptr(results.StatusPassed)}
	}
	if _, err := store.StoreResult(ctx, &parser.ParsedResult{
		Summary: &parser.ParsedSummary{
			RunID: "mnst-hosts-run", TestTimestamp: time.Now(), SchemaVersion: "1.0.2",
			TestType: results.TestTypeMNST, ResultPath: "s3://test/mnst/hosts.json",
			OverallPassed: true, TotalTests: 2, PassedTests: 1, SkippedTests: 1,
		},
		Results: []*parser.ParsedTest{
			{
				TestName: "multinccl", Status: results.StatusPassed,
				Nodes: []parser.ParsedNode{passed("host-c02"), passed("host-c01")},
			},
			// A second status for host-c01 makes the store return it twice.
			{
				TestName: "nvlink_bw", Status: results.StatusSkipped,
				Nodes: []parser.ParsedNode{{Hostname: "host-c01", HostStatus: ptr(results.StatusSkipped)}},
			},
		},
	}); err != nil {
		t.Fatalf("StoreResult: %v", err)
	}
	seedSNSTWorkflow(t, db, ctx, "mnst-hosts-wf", "mnst-hosts-wf-orch", 9411, []string{"mnst-hosts-run"}, nil)

	req := httptest.NewRequest(http.MethodGet, "/screen-test/report/mnst-hosts-wf", nil)
	req.SetPathValue("workflowID", "mnst-hosts-wf")
	w := httptest.NewRecorder()
	(&Module{
		logger:              slogt.New(t),
		pool:                db,
		resultsStore:        store,
		runAnalysisStore:    NewRunAnalysisStore(db),
		classificationStore: NewFailureClassificationStore(db),
		config:              &ModuleConfig{},
	}).handleScreenTestReport(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	hosts := regexp.MustCompile(hostsSpan("host-c[01-02]"))
	if got := len(hosts.FindAllString(w.Body.String(), -1)); got != 1 {
		t.Errorf("want one passed-block header listing host-c[01-02], found %d", got)
	}
}

func TestReportBlockEnrichedNodeLabel(t *testing.T) {
	nodes := func(hosts ...string) []results.NodeWithStatus {
		var out []results.NodeWithStatus
		for _, h := range hosts {
			out = append(out, results.NodeWithStatus{Hostname: h})
		}
		return out
	}
	for _, tc := range []struct {
		name  string
		nodes []results.NodeWithStatus
		want  string
	}{
		{name: "no nodes", nodes: nil, want: ""},
		{name: "one node", nodes: nodes("host-c01"), want: "host-c01"},
		{name: "unsorted repeats", nodes: nodes("host-c02", "host-c01", "host-c02"), want: "host-c[01-02]"},
		{name: "gap", nodes: nodes("host-c03", "host-c01"), want: "host-c[01,03]"},
		{name: "two racks", nodes: nodes("rack2-n01", "rack1-n02", "rack1-n01", "rack2-n02"), want: "rack1-n[01-02], rack2-n[01-02]"},
		{name: "names without numbers", nodes: nodes("beta", "alpha"), want: "alpha, beta"},
		{name: "gaps in two racks", nodes: nodes("rack1-n01", "rack1-n03", "rack2-n01", "rack2-n03"), want: "rack1-n[01,03], rack2-n[01,03]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := (ReportBlockEnriched{Nodes: tc.nodes}).NodeLabel(); got != tc.want {
				t.Errorf("NodeLabel() = %q, want %q", got, tc.want)
			}
		})
	}
}

// hostsSpan matches a report-block-hosts span holding label. It tolerates a
// closing tag the formatter split across lines, and a link around the label so
// these tests keep holding when the label becomes a link to its section.
func hostsSpan(label string) string {
	return `data-role="report-block-hosts"[^>]*>\s*(?:<a [^>]*>)?` + regexp.QuoteMeta(label) + `(?:</a>)?\s*</span\s*>`
}

func TestHandleReportSNSTMatrixTable(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	store := results.NewStore(db, nil)

	t.Run("empty workflow ID returns bad request and disables push URL", func(t *testing.T) {
		module := &Module{
			logger:       slogt.New(t),
			resultsStore: store,
		}

		req := httptest.NewRequest(http.MethodGet, "/screen-test/report/snst-matrix/", nil)
		req.SetPathValue("workflowID", "")
		w := httptest.NewRecorder()

		module.handleReportSNSTMatrixTable(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected status %d, got %d", http.StatusBadRequest, w.Code)
		}
		if got := req.Header.Get("HX-Push-Url"); got != "false" {
			t.Fatalf("expected request HX-Push-Url header to be false, got %q", got)
		}
	})

	t.Run("valid workflow ID with no SNST data returns OK with empty table", func(t *testing.T) {
		module := &Module{
			logger:       slogt.New(t),
			resultsStore: store,
		}

		req := httptest.NewRequest(http.MethodGet, "/screen-test/report/snst-matrix/nonexistent-workflow", nil)
		req.SetPathValue("workflowID", "nonexistent-workflow")
		w := httptest.NewRecorder()

		module.handleReportSNSTMatrixTable(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected status %d, got %d with body %q", http.StatusOK, w.Code, w.Body.String())
		}
		if got := req.Header.Get("HX-Push-Url"); got != "false" {
			t.Fatalf("expected request HX-Push-Url header to be false, got %q", got)
		}
	})

	t.Run("classified SNST failure shows chip in response", func(t *testing.T) {
		ctx := context.Background()
		module, fcStore := newChipTestModule(t, db, store)
		module.config.CorrectionCaptureEnabled = true

		if _, err := store.StoreResult(ctx, &parser.ParsedResult{
			Summary: &parser.ParsedSummary{
				RunID: "chips-run-01", TestTimestamp: time.Now(), SchemaVersion: "1.0.2",
				TestType: results.TestTypeSNST, ResultPath: "s3://test/chips/results.json",
				OverallPassed: false, TotalTests: 1, FailedTests: 1,
			},
			Results: []*parser.ParsedTest{{
				TestName: "mem_check", Status: results.StatusFailed,
				Nodes:    []parser.ParsedNode{{Hostname: "host-a01", HostStatus: ptr(results.StatusFailed)}},
				Failures: []parser.ParsedFailure{{TestName: "mem_check", ErrorMessage: "OOM"}},
			}},
		}); err != nil {
			t.Fatalf("StoreResult: %v", err)
		}
		seedSNSTWorkflow(t, db, ctx, "chips-run-01", "chips-orchid-run", 9001, []string{"chips-run-01"}, nil)

		failureID := lookupFailureID(t, db, "chips-run-01")
		if err := fcStore.WriteRegexClassification(ctx, WriteRegexClassificationArgs{
			FailureID: failureID, Category: "memory",
			Severity: "high", NormalizedReason: "oom", LikelyRootCause: "memory leak", Confidence: 0.85,
		}); err != nil {
			t.Fatalf("WriteRegexClassification: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/screen-test/report/snst-matrix/chips-run-01", nil)
		req.SetPathValue("workflowID", "chips-run-01")
		w := httptest.NewRecorder()
		module.handleReportSNSTMatrixTable(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), ">MEMORY<") {
			t.Errorf("response body must contain MEMORY chip; got:\n%s", w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `data-role="prism-edit"`) {
			t.Errorf("response body must offer Edit while capture is on; got:\n%s", w.Body.String())
		}
	})

	t.Run("chip appears for classified failure across multiple summaries", func(t *testing.T) {
		ctx := context.Background()
		module, fcStore := newChipTestModule(t, db, store)

		for i, pair := range []struct{ runID, host string }{
			{"multi-run-g1", "host-b01"},
			{"multi-run-g2", "host-c01"},
		} {
			if _, err := store.StoreResult(ctx, &parser.ParsedResult{
				Summary: &parser.ParsedSummary{
					RunID: pair.runID, TestTimestamp: time.Now(), SchemaVersion: "1.0.2",
					TestType: results.TestTypeSNST, ResultPath: fmt.Sprintf("s3://test/multi/%d/results.json", i),
					OverallPassed: false, TotalTests: 1, FailedTests: 1,
				},
				Results: []*parser.ParsedTest{{
					TestName: "multi_check", Status: results.StatusFailed,
					Nodes:    []parser.ParsedNode{{Hostname: pair.host, HostStatus: ptr(results.StatusFailed)}},
					Failures: []parser.ParsedFailure{{TestName: "multi_check", ErrorMessage: "failure"}},
				}},
			}); err != nil {
				t.Fatalf("StoreResult %d: %v", i, err)
			}
		}
		seedSNSTWorkflow(t, db, ctx, "multi-run-01", "multi-orchid-run", 9002, []string{"multi-run-g1", "multi-run-g2"}, nil)

		rows, err := db.Query(ctx, `
			SELECT f.id FROM screentest_test_failures f
			JOIN screentest_run_results r ON f.result_id = r.id
			JOIN screentest_run_summaries s ON r.summary_id = s.id
			WHERE s.run_id IN ('multi-run-g1', 'multi-run-g2') ORDER BY f.id`)
		if err != nil {
			t.Fatalf("query failure IDs: %v", err)
		}
		defer rows.Close()
		var failureIDs []int64
		for rows.Next() {
			var fid int64
			if err := rows.Scan(&fid); err != nil {
				t.Fatalf("scan failure ID: %v", err)
			}
			failureIDs = append(failureIDs, fid)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("rows error: %v", err)
		}
		if len(failureIDs) < 2 {
			t.Fatalf("expected >=2 failure IDs, got %d", len(failureIDs))
		}
		for _, fid := range failureIDs {
			if err := fcStore.WriteRegexClassification(ctx, WriteRegexClassificationArgs{
				FailureID: fid, Category: "gpu", Severity: "high",
				NormalizedReason: "gpu-err", LikelyRootCause: "driver", Confidence: 0.80,
			}); err != nil {
				t.Fatalf("WriteRegexClassification failure %d: %v", fid, err)
			}
		}

		req := httptest.NewRequest(http.MethodGet, "/screen-test/report/snst-matrix/multi-run-01", nil)
		req.SetPathValue("workflowID", "multi-run-01")
		w := httptest.NewRecorder()
		module.handleReportSNSTMatrixTable(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), ">GPU<") {
			t.Errorf("response body must contain GPU chip; got:\n%s", w.Body.String())
		}
	})

	t.Run("chip appears for agent-classified failure", func(t *testing.T) {
		ctx := context.Background()
		module, fcStore := newChipTestModule(t, db, store)

		if _, err := store.StoreResult(ctx, &parser.ParsedResult{
			Summary: &parser.ParsedSummary{
				RunID: "agent-run-01", TestTimestamp: time.Now(), SchemaVersion: "1.0.2",
				TestType: results.TestTypeSNST, ResultPath: "s3://test/agent/results.json",
				OverallPassed: false, TotalTests: 1, FailedTests: 1,
			},
			Results: []*parser.ParsedTest{{
				TestName: "gpu_diag", Status: results.StatusFailed,
				Nodes:    []parser.ParsedNode{{Hostname: "host-d01", HostStatus: ptr(results.StatusFailed)}},
				Failures: []parser.ParsedFailure{{TestName: "gpu_diag", ErrorMessage: "GPU hang detected"}},
			}},
		}); err != nil {
			t.Fatalf("StoreResult: %v", err)
		}
		seedSNSTWorkflow(t, db, ctx, "agent-run-01", "agent-orchid-run", 9003, []string{"agent-run-01"}, nil)

		failureID := lookupFailureID(t, db, "agent-run-01")

		// Agent path: regex_unmatched -> agent_running -> agent_classified.
		if err := fcStore.MarkRegexUnmatched(ctx, failureID); err != nil {
			t.Fatalf("MarkRegexUnmatched: %v", err)
		}
		acquired, _, err := fcStore.AcquireAgentLock(ctx, failureID, "test-agent-run-01")
		if err != nil {
			t.Fatalf("AcquireAgentLock: %v", err)
		}
		if !acquired {
			t.Fatal("expected agent lock to be acquired")
		}
		if err := fcStore.WriteAgentClassification(ctx, WriteAgentClassificationArgs{
			FailureID:   failureID,
			State:       results.ClassificationStateAgentClassified,
			Category:    "gpu",
			Description: "GPU hang detected during diagnostic",
		}); err != nil {
			t.Fatalf("WriteAgentClassification: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/screen-test/report/snst-matrix/agent-run-01", nil)
		req.SetPathValue("workflowID", "agent-run-01")
		w := httptest.NewRecorder()
		module.handleReportSNSTMatrixTable(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), ">GPU<") {
			t.Errorf("response body must contain GPU chip; got:\n%s", w.Body.String())
		}
	})

	t.Run("classified failure from different tenant not visible in matrix", func(t *testing.T) {
		otherTenant := uuid.New()
		otherCtx := tenantcontext.WithTenantUUIDInContext(context.Background(), otherTenant.String())
		module, fcStore := newChipTestModule(t, db, store)

		if _, err := store.StoreResult(otherCtx, &parser.ParsedResult{
			Summary: &parser.ParsedSummary{
				RunID: "iso-run-01", TestTimestamp: time.Now(), SchemaVersion: "1.0.2",
				TestType: results.TestTypeSNST, ResultPath: "s3://test/iso/results.json",
				OverallPassed: false, TotalTests: 1, FailedTests: 1,
			},
			Results: []*parser.ParsedTest{{
				TestName: "net_check", Status: results.StatusFailed,
				Nodes:    []parser.ParsedNode{{Hostname: "host-e01", HostStatus: ptr(results.StatusFailed)}},
				Failures: []parser.ParsedFailure{{TestName: "net_check", ErrorMessage: "NIC failure"}},
			}},
		}); err != nil {
			t.Fatalf("StoreResult: %v", err)
		}

		seedSNSTWorkflow(t, db, otherCtx, "iso-run-01", "iso-orchid-run", 9004, []string{"iso-run-01"}, &otherTenant)

		failureID := lookupFailureID(t, db, "iso-run-01")
		if err := fcStore.WriteRegexClassification(otherCtx, WriteRegexClassificationArgs{
			FailureID: failureID, Category: "network", Severity: "high",
			NormalizedReason: "nic-fail", LikelyRootCause: "NIC hardware", Confidence: 0.90,
		}); err != nil {
			t.Fatalf("WriteRegexClassification: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/screen-test/report/snst-matrix/iso-run-01", nil)
		req.SetPathValue("workflowID", "iso-run-01")
		w := httptest.NewRecorder()
		module.handleReportSNSTMatrixTable(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), ">NETWORK<") {
			t.Errorf("response body must not contain NETWORK chip from other tenant; got:\n%s", w.Body.String())
		}
	})
}

// TestTemplateHelperFunctions tests the template helper functions used in report templates.
func TestTemplateHelperFunctions(t *testing.T) {
	t.Run("derefString", func(t *testing.T) {
		derefString := func(s *string) string {
			if s == nil {
				return ""
			}
			return *s
		}

		// Test nil case
		if got := derefString(nil); got != "" {
			t.Errorf("derefString(nil) = %q, want %q", got, "")
		}

		// Test non-nil case
		s := "test value"
		if got := derefString(&s); got != s {
			t.Errorf("derefString(&s) = %q, want %q", got, s)
		}
	})

	t.Run("derefFloat", func(t *testing.T) {
		derefFloat := func(f *float64) float64 {
			if f == nil {
				return 0.0
			}
			return *f
		}

		// Test nil case
		if got := derefFloat(nil); got != 0.0 {
			t.Errorf("derefFloat(nil) = %f, want %f", got, 0.0)
		}

		// Test non-nil case
		f := 45.5
		if got := derefFloat(&f); got != f {
			t.Errorf("derefFloat(&f) = %f, want %f", got, f)
		}
	})

	t.Run("hasValue", func(t *testing.T) {
		hasValue := func(v interface{}) bool {
			if v == nil {
				return false
			}
			switch val := v.(type) {
			case *string:
				return val != nil && *val != ""
			case string:
				return val != ""
			case *float64:
				return val != nil
			case *int:
				return val != nil
			case *time.Time:
				return val != nil && !val.IsZero()
			default:
				return true
			}
		}

		// Test nil
		if hasValue(nil) {
			t.Error("hasValue(nil) should be false")
		}

		// Test empty string
		if hasValue("") {
			t.Error("hasValue('') should be false")
		}

		// Test non-empty string
		if !hasValue("test") {
			t.Error("hasValue('test') should be true")
		}

		// Test nil *string
		var nilStr *string
		if hasValue(nilStr) {
			t.Error("hasValue(nil *string) should be false")
		}

		// Test empty *string
		emptyStr := ""
		if hasValue(&emptyStr) {
			t.Error("hasValue(&'') should be false")
		}

		// Test non-empty *string
		nonEmptyStr := "test"
		if !hasValue(&nonEmptyStr) {
			t.Error("hasValue(&'test') should be true")
		}

		// Test nil *float64
		var nilFloat *float64
		if hasValue(nilFloat) {
			t.Error("hasValue(nil *float64) should be false")
		}

		// Test non-nil *float64
		f := 0.0
		if !hasValue(&f) {
			t.Error("hasValue(&0.0) should be true (pointer exists)")
		}

		// Test nil *time.Time
		var nilTime *time.Time
		if hasValue(nilTime) {
			t.Error("hasValue(nil *time.Time) should be false")
		}

		// Test zero *time.Time
		zeroTime := time.Time{}
		if hasValue(&zeroTime) {
			t.Error("hasValue(&time.Time{}) should be false (zero time)")
		}

		// Test valid *time.Time
		validTime := time.Now()
		if !hasValue(&validTime) {
			t.Error("hasValue(&time.Now()) should be true")
		}
	})

	t.Run("shortHostname", func(t *testing.T) {
		cases := []struct {
			in   string
			want string
		}{
			{"gpu-rack-b013-T01.site-b.fixture.example.com", "gpu-rack-b013-T01"},
			{"node01.dc.example.com", "node01"},
			{"node01", "node01"},
			{"", ""},
			// A pairwise metric key names two hosts; truncating it would link
			// to a node page named after only the first.
			{"node-a.dc.example.com \u2192 node-b.dc.example.com", "node-a.dc.example.com \u2192 node-b.dc.example.com"},
		}
		for _, tc := range cases {
			if got := shortHostname(tc.in); got != tc.want {
				t.Errorf("shortHostname(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})

	t.Run("hasS3Location", func(t *testing.T) {
		cases := []struct {
			in   string
			want bool
		}{
			{"s3://bucket/key", true},
			{"s3://bucket/prefix/file.tar.gz", true},
			{"/shared/example/runs/artifact.tar.gz", false},
			{"https://example.com/file", false},
			{"", false},
		}
		for _, tc := range cases {
			if got := hasS3Location(tc.in); got != tc.want {
				t.Errorf("hasS3Location(%q) = %v, want %v", tc.in, got, tc.want)
			}
		}
	})
}

// testSummaryWithFailures mirrors SummaryWithFailures for template tests.
type testSummaryWithFailures struct {
	Summary     *testResultSummary
	FailedTests []string
}

// testReportBlock mirrors ReportBlock for template tests.
type testReportBlock struct {
	Summary           *testResultSummary
	FailedTests       []string
	TestResultsList   []testResult
	AllFailures       []testFailure
	FailureCategories map[string]int
}

// scriptBlocks matches the template's inline <script> elements so markup
// assertions do not match JavaScript that builds the same markup.
var scriptBlocks = regexp.MustCompile(`(?s)<script\b.*?</script>`)

// TestReportTemplateRendersNonSNSTAnalysis executes the real report template —
// the other template tests in this file use mirror structs and an inline
// template, so a bad field reference or index call in screen_test_report.html
// compiles and only fails when a report is served.
func TestReportTemplateRendersNonSNSTAnalysis(t *testing.T) {
	category := "NETWORK"
	block := ReportBlockEnriched{
		ReportBlock: ReportBlock{
			Summary: &results.ScreentestRunSummary{ID: 7, ParsedSummary: parser.ParsedSummary{TestType: "MNST"}},
			AllFailures: []*results.ScreentestTestFailure{
				{ID: 11, ParsedFailure: parser.ParsedFailure{
					TestName: "multinccl", FailureCategory: &category, NormalizedReason: ptr("link flap"),
					FailureSeverity: ptr("low"),
				}},
				{ID: 12, ParsedFailure: parser.ParsedFailure{TestName: "unclassified"}},
				{ID: 13, ParsedFailure: parser.ParsedFailure{TestName: "classifier-error"}},
			},
			FailureCategories: map[string]int{"NETWORK": 1, "not classified yet": 1, "classifier failed": 1},
		},
		FailureAnalysis: map[int64]failureAnalysisView{
			11: newFailureAnalysisView(newTestFailureAnalysis(
				&results.ScreentestTestFailure{ID: 11, ParsedFailure: parser.ParsedFailure{
					TestName: "multinccl", FailureCategory: &category, NormalizedReason: ptr("link flap"),
				}},
				&results.FailureClassification{
					State:  results.ClassificationStateRegexMatched,
					Source: ptr(results.ClassifierSourceRegex),
				}, "", classifierFlags{}, true)),
			12: newFailureAnalysisView(newTestFailureAnalysis(
				&results.ScreentestTestFailure{ID: 12, ParsedFailure: parser.ParsedFailure{TestName: "unclassified"}}, nil, "", classifierFlags{}, true)),
			13: newFailureAnalysisView(newTestFailureAnalysis(
				&results.ScreentestTestFailure{ID: 13, ParsedFailure: parser.ParsedFailure{TestName: "classifier-error"}},
				&results.FailureClassification{State: results.ClassificationStateAgentErrored}, "", classifierFlags{}, true)),
		},
		RunRecChip:      runRecommendationChip(&RunAnalysisRow{Recommendation: ptr(RunRecommendationRetest)}),
		RunRecReasoning: runReasoningCell(&RunAnalysisRow{SummaryText: ptr("two links flapping on the same switch")}),
		// Open the diagnosed failure rather than an unsettled one.
		ExpandedFailureID: 11,
	}

	render := func(captureEnabled bool) string {
		t.Helper()
		data := reportTemplateData()
		data["CorrectionCaptureEnabled"] = captureEnabled
		data["ReportSections"] = []ReportTypeSection{{
			TestType: "MNST",
			Blocks: []ReportBlockEnriched{block, {
				// Passing runs are not analyzed, so they get no debug link.
				ReportBlock: ReportBlock{
					Summary: &results.ScreentestRunSummary{ID: 8, ParsedSummary: parser.ParsedSummary{TestType: "MNST", OverallPassed: true}},
				},
			}},
		}}
		return renderReportTemplate(t, t.Context(), data)
	}

	out := render(true)

	// The chip and summary must use the same category abbreviation.
	if !strings.Contains(out, `data-testid="prism-category-accordion-11"`) ||
		!strings.Contains(out, `data-testid="prism-category-label-accordion-11">NETWORK</span>`) {
		t.Error("accordion category slot is missing NETWORK")
	}
	root := parseReportHTML(t, out)
	counts := reportElement(t, root, "data-testid", "prism-category-counts-7")
	network := reportElement(t, counts, "data-category-count", "NETWORK")
	if got := reportText(reportElement(t, network, "data-category-count-value", "")); got != "1" {
		t.Errorf("NETWORK count = %q, want 1", got)
	}
	if _, hidden := reportAttribute(network, "hidden"); hidden {
		t.Error("NETWORK count is hidden")
	}
	memory := reportElement(t, counts, "data-testid", "prism-category-count-7-MEMORY")
	if _, hidden := reportAttribute(memory, "hidden"); !hidden {
		t.Error("unused MEMORY count should be hidden")
	}
	if got := reportText(reportElement(t, memory, "data-category-count-value", "")); got != "0" {
		t.Errorf("unused MEMORY count = %q, want 0", got)
	}
	var pendingCounts []string
	for _, count := range reportElements(counts, "data-category-count-label", "") {
		pendingCounts = append(pendingCounts, reportText(count.Parent))
	}
	if want := []string{"classifier failed 1", "not classified yet 1"}; !slices.Equal(pendingCounts, want) {
		t.Errorf("pending counts = %q, want %q", pendingCounts, want)
	}
	if !strings.Contains(out, `<span nve-text="body sm muted">REGEX</span>`) {
		t.Error("classifier source missing from the accordion header")
	}
	// The rule confidences are hand-authored and do not separate an evidence
	// match from a name-only fallback, so no number is shown.
	if strings.Contains(out, "confidence") {
		t.Error("classifier confidence rendered; it implies a precision the value does not have")
	}
	if !strings.Contains(out, "RETEST") {
		t.Error("per-block run-recommendation chip missing")
	}
	if got := strings.Count(out, `href="/screen-test/prism-runs/7"`); got != 1 {
		t.Errorf("PRISM debug link rendered %d times, want 1 (failure analysis header)", got)
	}
	if !strings.Contains(out, "open in PRISM debug") {
		t.Error("failure analysis header is missing its PRISM debug link text")
	}
	if strings.Contains(out, `href="/screen-test/prism-runs/8"`) {
		t.Error("a passing run rendered a PRISM debug link; passing runs are not analyzed")
	}
	if !strings.Contains(out, "two links flapping on the same switch") {
		t.Error("run-recommendation reasoning missing; the chip alone doesn't say why")
	}
	// Exactly one row opens, and it is the diagnosed one rather than whichever
	// failure happens to sort first. Scoped to the card because the page renders
	// unrelated accordions elsewhere.
	card := out[strings.Index(out, "Failure Analysis ("):]
	card = card[:strings.Index(card, "</nve-card>")]
	if got := strings.Count(card, "</nve-accordion>"); got != 3 {
		t.Fatalf("rendered %d accordion rows, want 3", got)
	}
	// Each segment holds one row's markup up to its closing tag, so the segment
	// carrying the expanded attribute is the row that opens.
	// From the group only: the card header above it carries the per-category
	// counts, whose text would otherwise be read as row content.
	group := card[strings.Index(card, "<nve-accordion-group"):]
	var open []string
	for _, seg := range strings.Split(group, "</nve-accordion>") {
		if strings.Contains(seg, "expanded") {
			open = append(open, seg)
		}
	}
	if len(open) != 1 {
		t.Fatalf("%d rows open by default, want exactly 1", len(open))
	}
	// The pending failure sorts first by ID; the diagnosed one must be the one open.
	if strings.Contains(open[0], "not classified yet") {
		t.Error("the pending row is the one left open; expected the diagnosed row")
	}
	if !strings.Contains(open[0], "NETWORK") {
		t.Error("the open row is not the diagnosed one")
	}

	// A pending state is not a category: both the row and its count render it as
	// muted text, never as a chip. The count carries the tally, the row does not.
	const pendingMuted = `<span data-category-empty nve-text="body sm muted">not classified yet</span>`
	if got := strings.Count(out, pendingMuted); got != 1 {
		t.Errorf("pending row text rendered %d times, want 1", got)
	}
	for _, label := range []string{"not classified yet", "classifier failed"} {
		count := reportElement(t, counts, "data-category-count", label)
		for child := range count.Descendants() {
			if child.Data == "nve-badge" {
				t.Errorf("pending state %q rendered as a category badge", label)
			}
		}
	}

	// The classifier's rule fields appear once, under the PRISM attribution.
	// Rendering them again as bare Summary/Root Cause rows presented the
	// classifier's inference as the test's own output.
	const detailLabel = `<span nve-text="label sm medium muted">`
	if got := strings.Count(out, detailLabel); got != 1 {
		t.Errorf("accordion rendered %d detail labels, want 1 — Summary and Root Cause were removed from this surface", got)
	}
	if !strings.Contains(out, detailLabel+"Why PRISM classified this</span>") {
		t.Error("the one remaining detail label is not the PRISM attribution")
	}
	if got := strings.Count(out, "link flap"); got != 1 {
		t.Errorf("%q appears %d times, want 1 (analysis block only)", "link flap", got)
	}
	// Correction controls. Failure 11 is classified and uncorrected, so it gets
	// both; failure 12 has no category, so Confirm is withheld — there is nothing
	// to confirm — while Edit stays available.
	if !strings.Contains(out, `data-role="prism-confirm" data-failure-id="11"`) {
		t.Error("classified row is missing the Confirm control")
	}
	if !strings.Contains(out, `data-role="prism-edit" data-failure-id="11"`) {
		t.Error("classified row is missing the Edit control")
	}
	if strings.Contains(out, `data-role="prism-confirm" data-failure-id="12"`) {
		t.Error("unclassified row offers Confirm; there is no PRISM category to confirm")
	}
	if !strings.Contains(out, `data-role="prism-edit" data-failure-id="12"`) {
		t.Error("unclassified row should still be editable")
	}
	// Confirm posts what PRISM said, which is not recoverable from Category once
	// an operator override has been applied over it.
	if !strings.Contains(out, `data-prism-category="NETWORK"`) {
		t.Error("Confirm does not carry the classifier's own category")
	}

	// With capture off the controls disappear entirely; the classification the
	// rest of this test asserts on is unaffected.
	off := render(false)
	if strings.Contains(off, `data-role="prism-confirm" data-failure-id=`) ||
		strings.Contains(off, `data-role="prism-edit" data-failure-id=`) {
		t.Error("controls rendered with correction capture disabled")
	}
	if !strings.Contains(off, `data-testid="prism-category-label-accordion-11">NETWORK</span>`) {
		t.Error("disabling capture should hide the controls, not the classification")
	}

	// The fixture's failure carries severity "low". It used to render in a
	// hardcoded danger badge, which showed the five rules emitting "low" in the
	// same red as the two emitting "critical".
	if strings.Contains(out, `<nve-badge status="danger">low</nve-badge>`) {
		t.Error("severity badge still rendered; it was removed from the accordion")
	}
}

// reportTemplateData is the smallest data the report's content template
// executes with: one test type, so the filter bar renders, and no sections.
func reportTemplateData() map[string]any {
	return map[string]any{
		"WorkflowID":           "wf-1",
		"RunID":                "run-1",
		"OrchStatus":           "COMPLETED",
		"OrchStartTime":        time.Time{},
		"ReportGenerated":      time.Time{},
		"OrchCompletedAt":      (*time.Time)(nil),
		"Links":                map[string]any{"TemporalUIBasePath": "", "GrafanaBasePath": ""},
		"HasResultsData":       true, // gates the whole per-section region
		"AvailableTestTypes":   []string{"MNST"},
		"ActiveTestTypeFilter": "",
		"ActiveTestNameFilter": "",
	}
}

// renderReportTemplate executes the real report template under ctx, so the
// layout funcs see that request's tenant, and drops the inline scripts.
func renderReportTemplate(t *testing.T, ctx context.Context, data map[string]any) string {
	t.Helper()
	tmpl, err := template.New("maestro_htmlutil").
		Funcs(htmlutil.Funcs(ctx)).
		Funcs(reportTemplateFuncs()).
		ParseFS(templateFS, "templates/screen_test_report.html")
	if err != nil {
		t.Fatalf("parse report template: %v", err)
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "content", data); err != nil {
		t.Fatalf("execute report template: %v", err)
	}
	return scriptBlocks.ReplaceAllString(buf.String(), "")
}

// TestReportFilterFormKeepsTheTenant pins the hidden tenant field. A GET form
// replaces the page's query string, so the tenant has to be a form field.
func TestReportFilterFormKeepsTheTenant(t *testing.T) {
	field := `name="tenant"`
	withTenant := renderReportTemplate(t, tenant.NewContext(t.Context(), &tenant.TenantContext{TenantID: "tenant&one"}), reportTemplateData())
	if !strings.Contains(withTenant, field) || !strings.Contains(withTenant, `value="tenant&amp;one"`) {
		t.Errorf("filter form has no tenant field for tenant&one:\n%s", withTenant)
	}
	if out := renderReportTemplate(t, t.Context(), reportTemplateData()); strings.Contains(out, field) {
		t.Error("filter form has a tenant field with no tenant selected")
	}
}

// TestReportTemplateRendering tests that the report template can render with various data scenarios.
// Template iterates over ReportBlocks (multi-summary) instead of a single TestResults/AllFailures.
func TestReportTemplateRendering(t *testing.T) {
	// Define template helpers
	funcMap := template.FuncMap{
		"derefString": func(s *string) string {
			if s == nil {
				return ""
			}
			return *s
		},
		"derefFloat": func(f *float64) float64 {
			if f == nil {
				return 0.0
			}
			return *f
		},
		"hasValue": func(v interface{}) bool {
			if v == nil {
				return false
			}
			switch val := v.(type) {
			case *string:
				return val != nil && *val != ""
			case string:
				return val != ""
			case *float64:
				return val != nil
			case *time.Time:
				return val != nil && !val.IsZero()
			default:
				return true
			}
		},
	}

	// Template that mirrors the new production template structure:
	// - .TestResults is the first summary (for header compat)
	// - .ReportBlocks contains all summary blocks with detail data
	// - .HasResultsData indicates whether any blocks exist
	tmplText := `
{{if .HasResultsData}}
{{range $blockIdx, $block := .ReportBlocks}}
Summary: {{$block.Summary.TestType}} - {{if $block.Summary.OverallPassed}}PASSED{{else}}FAILED{{end}}
Total: {{$block.Summary.TotalTests}} | Passed: {{$block.Summary.PassedTests}} | Failed: {{$block.Summary.FailedTests}}
{{range $block.TestResultsList}}
- {{.TestName}}: {{.Status}}{{if eq .Status "FAILED"}} (See Failure Analysis){{end}}
{{if .ArtifactPath}}  Artifact: {{.ArtifactPath}}{{end}}
{{end}}
{{if $block.FailedTests}}
Failed Tests:
{{range $block.FailedTests}}- {{.}}
{{end}}
{{end}}
{{if $block.AllFailures}}
Failures:
{{range $block.AllFailures}}
- {{.TestName}}{{if hasValue .FailureCategory}}: [{{derefString .FailureCategory}}]{{end}}
  {{if hasValue .ErrorMessage}}Error: {{.ErrorMessage}}{{end}}
{{end}}
{{end}}
{{end}}
{{else}}
No results available
{{end}}
`

	tmpl, err := template.New("test").Funcs(funcMap).Parse(tmplText)
	if err != nil {
		t.Fatalf("Failed to parse template: %v", err)
	}

	t.Run("WithSingleBlock", func(t *testing.T) {
		category := "NETWORK"
		errorMsg := "NCCL bandwidth test failed"

		data := struct {
			TestResults    *testResultSummary
			ReportBlocks   []testReportBlock
			HasResultsData bool
		}{
			TestResults: &testResultSummary{
				TestType:      "SNST",
				OverallPassed: false,
				TotalTests:    5,
				PassedTests:   4,
				FailedTests:   1,
			},
			ReportBlocks: []testReportBlock{
				{
					Summary: &testResultSummary{
						TestType:      "SNST",
						OverallPassed: false,
						TotalTests:    5,
						PassedTests:   4,
						FailedTests:   1,
					},
					FailedTests: []string{"nccl_bandwidth"},
					TestResultsList: []testResult{
						{TestName: "healthcheck", Status: "PASSED", ArtifactPath: "artifacts/health.json"},
						{TestName: "nccl_bandwidth", Status: "FAILED", ArtifactPath: "artifacts/nccl.json"},
					},
					AllFailures: []testFailure{
						{TestName: "nccl_bandwidth", FailureCategory: &category, ErrorMessage: errorMsg},
					},
					FailureCategories: map[string]int{"NETWORK": 1},
				},
			},
			HasResultsData: true,
		}

		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, data); err != nil {
			t.Fatalf("Template execution failed: %v", err)
		}

		output := buf.String()

		expectedStrings := []string{
			"SNST - FAILED",
			"Total: 5",
			"Passed: 4",
			"Failed: 1",
			"healthcheck: PASSED",
			"nccl_bandwidth: FAILED",
			"See Failure Analysis",
			"[NETWORK]",
			"NCCL bandwidth test failed",
		}

		for _, expected := range expectedStrings {
			if !strings.Contains(output, expected) {
				t.Errorf("Expected output to contain %q, got:\n%s", expected, output)
			}
		}
	})

	t.Run("WithMultipleBlocks", func(t *testing.T) {
		// Two summaries from different child workflows (common in multi-group orchestration)
		category := "GPU"
		errorMsg := "GPU memory error"

		data := struct {
			TestResults    *testResultSummary
			ReportBlocks   []testReportBlock
			HasResultsData bool
		}{
			TestResults: &testResultSummary{TestType: "SNST", OverallPassed: true, TotalTests: 3, PassedTests: 3, FailedTests: 0},
			ReportBlocks: []testReportBlock{
				{
					Summary:     &testResultSummary{TestType: "SNST", OverallPassed: true, TotalTests: 3, PassedTests: 3, FailedTests: 0},
					FailedTests: nil,
					TestResultsList: []testResult{
						{TestName: "healthcheck", Status: "PASSED"},
						{TestName: "nccl_bandwidth", Status: "PASSED"},
						{TestName: "gpu_memory", Status: "PASSED"},
					},
					AllFailures:       nil,
					FailureCategories: nil,
				},
				{
					Summary:     &testResultSummary{TestType: "MNST", OverallPassed: false, TotalTests: 2, PassedTests: 1, FailedTests: 1},
					FailedTests: []string{"gpu_memory_check"},
					TestResultsList: []testResult{
						{TestName: "multinode_ping", Status: "PASSED"},
						{TestName: "gpu_memory_check", Status: "FAILED"},
					},
					AllFailures: []testFailure{
						{TestName: "gpu_memory_check", FailureCategory: &category, ErrorMessage: errorMsg},
					},
					FailureCategories: map[string]int{"GPU": 1},
				},
			},
			HasResultsData: true,
		}

		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, data); err != nil {
			t.Fatalf("Template execution failed: %v", err)
		}

		output := buf.String()

		// Both blocks should render
		expectedStrings := []string{
			"SNST - PASSED",
			"Total: 3",
			"MNST - FAILED",
			"Total: 2",
			"gpu_memory_check: FAILED",
			"[GPU]",
			"GPU memory error",
		}

		for _, expected := range expectedStrings {
			if !strings.Contains(output, expected) {
				t.Errorf("Expected output to contain %q, got:\n%s", expected, output)
			}
		}
	})

	t.Run("WithNilPointers", func(t *testing.T) {
		// Test that nil pointers don't cause panics
		data := struct {
			TestResults    *testResultSummary
			ReportBlocks   []testReportBlock
			HasResultsData bool
		}{
			TestResults: &testResultSummary{
				TestType:      "MNST",
				OverallPassed: true,
				TotalTests:    3,
				PassedTests:   3,
				FailedTests:   0,
			},
			ReportBlocks: []testReportBlock{
				{
					Summary: &testResultSummary{
						TestType:      "MNST",
						OverallPassed: true,
						TotalTests:    3,
						PassedTests:   3,
						FailedTests:   0,
					},
					TestResultsList: []testResult{
						{TestName: "test1", Status: "PASSED", ArtifactPath: "artifacts/test1.json", FailureReason: nil},
						{TestName: "test2", Status: "PASSED", ArtifactPath: "artifacts/test2.json", FailureReason: nil},
					},
					AllFailures: []testFailure{},
				},
			},
			HasResultsData: true,
		}

		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, data); err != nil {
			t.Fatalf("Template execution failed with nil pointers: %v", err)
		}

		output := buf.String()
		if !strings.Contains(output, "MNST - PASSED") {
			t.Errorf("Expected 'MNST - PASSED' in output, got:\n%s", output)
		}
	})

	t.Run("WithEmptyResults", func(t *testing.T) {
		data := struct {
			TestResults    *testResultSummary
			ReportBlocks   []testReportBlock
			HasResultsData bool
		}{
			TestResults:    nil,
			ReportBlocks:   nil,
			HasResultsData: false,
		}

		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, data); err != nil {
			t.Fatalf("Template execution failed with empty data: %v", err)
		}

		output := buf.String()
		if !strings.Contains(output, "No results available") {
			t.Errorf("Expected 'No results available' in output, got:\n%s", output)
		}
		if strings.Contains(output, "nil") || strings.Contains(output, "panic") {
			t.Errorf("Template output contains unexpected error indicators:\n%s", output)
		}
	})
}

// TestDataStructSerialization verifies that our test structs work correctly.
// Note: Production code uses results.ScreentestRunSummary, ScreentestRunResult, etc.
func TestDataStructSerialization(t *testing.T) {
	t.Run("testResultSummary", func(t *testing.T) {
		summary := testResultSummary{
			ID:            1,
			RunID:         "test-run-123",
			TestTimestamp: time.Date(2025, 1, 22, 10, 30, 0, 0, time.UTC),
			SchemaVersion: "1.0.1",
			TestType:      "SNST",
			ResultPath:    "s3://bucket/path/results.json",
			OverallPassed: true,
			TotalTests:    10,
			PassedTests:   10,
			FailedTests:   0,
			SkippedTests:  0,
		}

		if summary.TestType != "SNST" {
			t.Errorf("Expected TestType SNST, got %s", summary.TestType)
		}
		if !summary.OverallPassed {
			t.Error("Expected OverallPassed to be true")
		}
	})

	t.Run("testResult", func(t *testing.T) {
		failureReason := "Test timeout"
		startTime := time.Now().Add(-2 * time.Minute)
		endTime := time.Now()

		result := testResult{
			ID:            1,
			SummaryID:     1,
			TestName:      "nccl_bandwidth",
			ArtifactPath:  "artifacts/nccl/results.json",
			Status:        "FAILED",
			FailureReason: &failureReason,
			RetryCount:    2,
			RetryEligible: true,
			StartTime:     &startTime,
			EndTime:       &endTime,
		}

		if result.TestName != "nccl_bandwidth" {
			t.Errorf("Expected TestName nccl_bandwidth, got %s", result.TestName)
		}
		if *result.FailureReason != "Test timeout" {
			t.Errorf("Expected FailureReason 'Test timeout', got %s", *result.FailureReason)
		}
	})

	t.Run("testFailure", func(t *testing.T) {
		testStep := "bandwidth_measurement"
		errorMsg := "Bandwidth below threshold: 380 GB/s < 400 GB/s"
		category := "NETWORK"
		severity := "high"
		rootCause := "NVLink congestion"

		failure := testFailure{
			ID:              1,
			ResultID:        1,
			TestName:        "nccl_bandwidth",
			TestStep:        &testStep,
			ErrorMessage:    errorMsg,
			FailureCategory: &category,
			FailureSeverity: &severity,
			LikelyRootCause: &rootCause,
		}

		if failure.TestName != "nccl_bandwidth" {
			t.Errorf("Expected TestName nccl_bandwidth, got %s", failure.TestName)
		}
		if *failure.FailureCategory != "NETWORK" {
			t.Errorf("Expected FailureCategory NETWORK, got %s", *failure.FailureCategory)
		}
	})

	t.Run("testNode", func(t *testing.T) {
		hostStatus := "PASSED"

		node := testNode{
			ID:         1,
			ResultID:   1,
			Hostname:   "node-001.cluster.fixture.example.com",
			HostStatus: &hostStatus,
			CreatedAt:  time.Now(),
		}

		if node.Hostname != "node-001.cluster.fixture.example.com" {
			t.Errorf("Expected Hostname node-001.cluster.fixture.example.com, got %s", node.Hostname)
		}
	})
}

// =============================================================================
// Node Conflict Detection Tests
// =============================================================================

// nodeRegistryForConflictTests is the node registry backing the conflict
// subtests, seeded with the hostnames they request, since explicit-node
// selection resolves through it.
func nodeRegistryForConflictTests() *mockNodeRegistryProvider {
	return newMockNodeRegistryProvider().
		AddNode(TEST_CLUSTER_ID, "node-001", "DCID001").
		AddNode(TEST_CLUSTER_ID, "node-002", "DCID002").
		AddNode(TEST_CLUSTER_ID, "node-003", "DCID003")
}

func TestHandleCheckNodeConflicts(t *testing.T) {
	logger := slogt.New(t)
	pool := dbtest.NewMaestroTestDB(t)
	ctx := context.Background()

	// Clean up any existing locks and runs before each test
	t.Cleanup(func() {
		pool.Exec(ctx, `DELETE FROM screentest_node_locks`)
		pool.Exec(ctx, `DELETE FROM screentest_runs`)
	})

	t.Run("NoConflicts", func(t *testing.T) {
		// Setup: User requests nodes node-001, node-002
		// No existing locks in database
		module := &Module{
			logger:               logger,
			nodeRegistryProvider: nodeRegistryForConflictTests(),
			pool:                 pool,
		}

		// Create request
		nodeSelection := NodeSelectionConfig{
			ExplicitNodes: []string{"node-001", "node-002"},
		}
		body, _ := json.Marshal(nodeSelection)
		req := httptest.NewRequest("POST", "/screen-test/check-node-conflicts", bytes.NewReader(body))
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		// Execute
		module.handleCheckNodeConflicts(w, req)

		// Assert
		if w.Code != http.StatusOK {
			t.Fatalf("Expected status 200, got %d: %s", w.Code, w.Body.String())
		}

		bodyStr := w.Body.String()
		t.Logf("Response body: %s", bodyStr)

		var response map[string]interface{}
		if err := json.Unmarshal([]byte(bodyStr), &response); err != nil {
			t.Fatalf("Failed to decode response: %v", err)
		}

		conflicts, ok := response["conflicts"].([]interface{})
		if !ok {
			t.Fatalf("Expected conflicts array in response, got: %v (type: %T)", response, response["conflicts"])
		}

		if len(conflicts) != 0 {
			t.Errorf("Expected no conflicts, got %d", len(conflicts))
		}
	})

	t.Run("ConflictsWithOneWorkflow", func(t *testing.T) {
		// Setup: User requests node-001, node-002
		// One workflow has locks on these nodes in the database
		now := time.Now()
		workflowID := "screen-test-test.star-validate-1234567890"
		runID := "run-123"
		entrypointName := "validate"

		// Insert screentest_runs record first (required for JOIN)
		_, err := pool.Exec(ctx, `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, created_at)
			VALUES ($1, $2, $3, 'test.star', $4, '{}'::jsonb, 1, $5)
		`, tenant.DefaultTenantUUID, workflowID, runID, entrypointName, now.Add(-1*time.Hour))
		if err != nil {
			t.Fatalf("Failed to insert test run: %v", err)
		}
		defer pool.Exec(ctx, `DELETE FROM screentest_runs WHERE run_id = $1`, runID)

		// Insert locks into database
		_, err = pool.Exec(ctx, `
			INSERT INTO screentest_node_locks (tenant_uuid, hostname, workflow_id, run_id)
			VALUES
				($1, 'node-001', $2, $3),
				($1, 'node-002', $2, $3)
		`, tenant.DefaultTenantUUID, workflowID, runID)
		if err != nil {
			t.Fatalf("Failed to insert test locks: %v", err)
		}
		defer pool.Exec(ctx, `DELETE FROM screentest_node_locks WHERE workflow_id = $1`, workflowID)

		module := &Module{
			logger:               logger,
			nodeRegistryProvider: nodeRegistryForConflictTests(),
			pool:                 pool,
		}

		// Create request
		nodeSelection := NodeSelectionConfig{
			ExplicitNodes: []string{"node-001", "node-002"},
		}
		body, _ := json.Marshal(nodeSelection)
		req := httptest.NewRequest("POST", "/screen-test/check-node-conflicts", bytes.NewReader(body))
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		// Execute
		module.handleCheckNodeConflicts(w, req)

		// Assert
		if w.Code != http.StatusOK {
			t.Fatalf("Expected status 200, got %d: %s", w.Code, w.Body.String())
		}

		var response map[string]interface{}
		if err := json.NewDecoder(w.Body).Decode(&response); err != nil {
			t.Fatalf("Failed to decode response: %v", err)
		}

		conflicts, ok := response["conflicts"].([]interface{})
		if !ok {
			t.Fatalf("Expected conflicts array in response")
		}

		if len(conflicts) != 1 {
			t.Errorf("Expected 1 conflict, got %d", len(conflicts))
		}

		conflict := conflicts[0].(map[string]interface{})
		if conflict["workflow_id"] != "screen-test-test.star-validate-1234567890" {
			t.Errorf("Unexpected workflow_id: %v", conflict["workflow_id"])
		}
		if conflict["entrypoint_name"] != "validate" {
			t.Errorf("Unexpected entrypoint_name: %v", conflict["entrypoint_name"])
		}
		if conflict["node_count"].(float64) != 2 {
			t.Errorf("Expected 2 conflict nodes, got %v", conflict["node_count"])
		}
	})

	t.Run("PartialConflicts", func(t *testing.T) {
		// Setup: User requests node-001, node-002, node-003
		// Workflow has lock on only node-001
		now := time.Now()

		workflowID := "screen-test-test.star-partial-2222222222"
		runID := "run-222"

		// Insert screentest_runs record first (required for JOIN)
		_, err := pool.Exec(ctx, `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, created_at)
			VALUES ($1, $2, $3, 'test.star', 'partial', '{}'::jsonb, 1, $4)
		`, tenant.DefaultTenantUUID, workflowID, runID, now.Add(-30*time.Minute))
		if err != nil {
			t.Fatalf("Failed to insert test run: %v", err)
		}
		defer pool.Exec(ctx, `DELETE FROM screentest_runs WHERE run_id = $1`, runID)

		// Insert lock for only node-001
		_, err = pool.Exec(ctx, `
			INSERT INTO screentest_node_locks (tenant_uuid, hostname, workflow_id, run_id)
			VALUES ($1, 'node-001', $2, $3)
		`, tenant.DefaultTenantUUID, workflowID, runID)
		if err != nil {
			t.Fatalf("Failed to insert test locks: %v", err)
		}
		defer pool.Exec(ctx, `DELETE FROM screentest_node_locks WHERE workflow_id = $1`, workflowID)

		module := &Module{
			logger:               logger,
			nodeRegistryProvider: nodeRegistryForConflictTests(),
			pool:                 pool,
		}

		// Create request
		nodeSelection := NodeSelectionConfig{
			ExplicitNodes: []string{"node-001", "node-002", "node-003"},
		}
		body, _ := json.Marshal(nodeSelection)
		req := httptest.NewRequest("POST", "/screen-test/check-node-conflicts", bytes.NewReader(body))
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		// Execute
		module.handleCheckNodeConflicts(w, req)

		// Assert
		if w.Code != http.StatusOK {
			t.Fatalf("Expected status 200, got %d: %s", w.Code, w.Body.String())
		}

		var response map[string]interface{}
		if err := json.NewDecoder(w.Body).Decode(&response); err != nil {
			t.Fatalf("Failed to decode response: %v", err)
		}

		conflicts, ok := response["conflicts"].([]interface{})
		if !ok {
			t.Fatalf("Expected conflicts array in response")
		}

		if len(conflicts) != 1 {
			t.Errorf("Expected 1 conflict, got %d", len(conflicts))
		}

		conflict := conflicts[0].(map[string]interface{})
		if conflict["node_count"].(float64) != 1 {
			t.Errorf("Expected 1 conflict node (node-001), got %v", conflict["node_count"])
		}
	})

	t.Run("EmptyNodeSelection", func(t *testing.T) {
		// Empty selections are rejected outright: there is no fetch-all
		// default, so a conflict check over "nothing" is a caller error.
		module := &Module{
			logger:               logger,
			nodeRegistryProvider: nodeRegistryForConflictTests(),
			pool:                 pool,
		}

		// Create request
		nodeSelection := NodeSelectionConfig{
			ExplicitNodes: []string{},
		}
		body, _ := json.Marshal(nodeSelection)
		req := httptest.NewRequest("POST", "/screen-test/check-node-conflicts", bytes.NewReader(body))
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		// Execute
		module.handleCheckNodeConflicts(w, req)

		// Assert
		if w.Code != http.StatusBadRequest {
			t.Fatalf("Expected status 400, got %d: %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "no node selection specified") {
			t.Errorf("Expected no-node-selection error, got: %s", w.Body.String())
		}
	})

	t.Run("MultipleConflictingWorkflows", func(t *testing.T) {
		// Setup: User requests node-001, node-002, node-003
		// Workflow 1 uses node-001
		// Workflow 2 uses node-002, node-003
		now := time.Now()

		workflowID1 := "screen-test-test.star-validate1-1111111111"
		runID1 := "run-111"
		workflowID2 := "screen-test-test.star-validate2-2222222222"
		runID2 := "run-222"

		// Insert screentest_runs records first (required for JOIN)
		_, err := pool.Exec(ctx, `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, created_at)
			VALUES
				($1, $2, $3, 'test.star', 'validate1', '{}'::jsonb, 1, $4),
				($1, $5, $6, 'test.star', 'validate2', '{}'::jsonb, 1, $7)
		`, tenant.DefaultTenantUUID, workflowID1, runID1, now.Add(-2*time.Hour), workflowID2, runID2, now.Add(-1*time.Hour))
		if err != nil {
			t.Fatalf("Failed to insert test runs: %v", err)
		}
		defer pool.Exec(ctx, `DELETE FROM screentest_runs WHERE run_id IN ($1, $2)`, runID1, runID2)

		// Insert locks for two different workflows
		_, err = pool.Exec(ctx, `
			INSERT INTO screentest_node_locks (tenant_uuid, hostname, workflow_id, run_id)
			VALUES
				($1, 'node-001', $2, $3),
				($1, 'node-002', $4, $5),
				($1, 'node-003', $4, $5)
		`, tenant.DefaultTenantUUID, workflowID1, runID1, workflowID2, runID2)
		if err != nil {
			t.Fatalf("Failed to insert test locks: %v", err)
		}
		defer pool.Exec(ctx, `DELETE FROM screentest_node_locks WHERE workflow_id IN ($1, $2)`, workflowID1, workflowID2)

		module := &Module{
			logger:               logger,
			nodeRegistryProvider: nodeRegistryForConflictTests(),
			pool:                 pool,
		}

		// Create request
		nodeSelection := NodeSelectionConfig{
			ExplicitNodes: []string{"node-001", "node-002", "node-003"},
		}
		body, _ := json.Marshal(nodeSelection)
		req := httptest.NewRequest("POST", "/screen-test/check-node-conflicts", bytes.NewReader(body))
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		// Execute
		module.handleCheckNodeConflicts(w, req)

		// Assert
		if w.Code != http.StatusOK {
			t.Fatalf("Expected status 200, got %d: %s", w.Code, w.Body.String())
		}

		var response map[string]interface{}
		if err := json.NewDecoder(w.Body).Decode(&response); err != nil {
			t.Fatalf("Failed to decode response: %v", err)
		}

		conflicts, ok := response["conflicts"].([]interface{})
		if !ok {
			t.Fatalf("Expected conflicts array in response")
		}

		if len(conflicts) != 2 {
			t.Errorf("Expected 2 conflicts (one per workflow), got %d", len(conflicts))
		}

		// Verify conflicts contain the expected workflows (order may vary)
		workflowIDs := make(map[string]int)
		for _, c := range conflicts {
			conflict := c.(map[string]interface{})
			wfID := conflict["workflow_id"].(string)
			nodeCount := int(conflict["node_count"].(float64))
			workflowIDs[wfID] = nodeCount
		}

		if count, ok := workflowIDs["screen-test-test.star-validate1-1111111111"]; !ok || count != 1 {
			t.Errorf("Expected workflow1 with 1 node, got %d", count)
		}
		if count, ok := workflowIDs["screen-test-test.star-validate2-2222222222"]; !ok || count != 2 {
			t.Errorf("Expected workflow2 with 2 nodes, got %d", count)
		}
	})

	t.Run("InvalidJSON", func(t *testing.T) {
		module := &Module{
			logger: logger,
		}

		// Create request with invalid JSON
		req := httptest.NewRequest("POST", "/screen-test/check-node-conflicts", bytes.NewReader([]byte("invalid json")))
		req = req.WithContext(context.Background())
		w := httptest.NewRecorder()

		// Execute
		module.handleCheckNodeConflicts(w, req)

		// Assert
		if w.Code != http.StatusBadRequest {
			t.Errorf("Expected status 400, got %d", w.Code)
		}
	})
}

// TestHandleScreenTestStart_RequiresTags tests that the HTTP handler rejects requests without tags
func TestHandleScreenTestStart_RequiresTags(t *testing.T) {
	// Setup test database
	db := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)

	// Create a mock store for entrypoint validation
	// Empty store will return no entrypoints, causing validation to fail with 400
	mockStore := mockstore.NewMockStore(mockstore.MockStoreData{})

	// Create a minimal module instance for testing the handler
	module := &Module{
		logger: logger,
		config: &ModuleConfig{
			MaxParallelTests: 10,
		},
		pool:      db,
		mainStore: mockStore,
	}

	tests := []struct {
		name           string
		requestBody    map[string]interface{}
		expectedStatus int
		expectTagError bool
	}{
		{
			name: "reject request with empty tags array",
			requestBody: map[string]interface{}{
				"script_name":     "test.star",
				"entrypoint_name": "screen_test_validator",
				"tags":            []string{},
			},
			expectedStatus: 400,
			expectTagError: true,
		},
		{
			name: "reject request with missing tags field",
			requestBody: map[string]interface{}{
				"script_name":     "test.star",
				"entrypoint_name": "screen_test_validator",
				// tags field omitted entirely
			},
			expectedStatus: 400,
			expectTagError: true,
		},
		{
			name: "accept request with tags (may fail later for other reasons)",
			requestBody: map[string]interface{}{
				"script_name":     "test.star",
				"entrypoint_name": "screen_test_validator",
				"tags":            []string{"test-tag"},
			},
			expectedStatus: 400, // Will still fail due to missing script, but not due to tags
			expectTagError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create request
			bodyBytes, err := json.Marshal(tt.requestBody)
			if err != nil {
				t.Fatalf("Failed to marshal request body: %v", err)
			}

			req := httptest.NewRequest("POST", "/screen-test/start", bytes.NewReader(bodyBytes))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()

			// Call handler
			module.handleScreenTestStart(w, req)

			// Check response
			if w.Code != tt.expectedStatus {
				t.Errorf("Expected status %d, got %d", tt.expectedStatus, w.Code)
			}

			responseBody := w.Body.String()
			if tt.expectTagError {
				if responseBody == "" {
					t.Error("Expected error message in response body, got empty response")
				}
				// Check that the error message mentions tags
				if !strings.Contains(strings.ToLower(responseBody), "tag") {
					t.Errorf("Expected error message to mention tags, got: %s", responseBody)
				}
			} else if tt.expectedStatus == 400 {
				// If we expect bad request but not due to tags, make sure it's not a tag error
				lowerBody := strings.ToLower(responseBody)
				if strings.Contains(lowerBody, "tag") && strings.Contains(lowerBody, "specified") {
					t.Errorf("Got tag validation error when tags were provided: %s", responseBody)
				}
			}
		})
	}
}

func TestIsTagValid(t *testing.T) {
	tests := []struct {
		name  string
		tag   string
		valid bool
	}{
		{name: "simple word", tag: "testing", valid: true},
		{name: "key:value", tag: "provider:aws", valid: true},
		{name: "allowed special chars", tag: "a.b-c_d", valid: true},
		{name: "value with special chars", tag: "key:val.ue-1", valid: true},
		{name: "exactly 128 chars", tag: strings.Repeat("a", 128), valid: true},
		{name: "empty string", tag: "", valid: false},
		{name: "whitespace only", tag: "  ", valid: false},
		{name: "contains space", tag: "has space", valid: false},
		{name: "special char @", tag: "@invalid", valid: false},
		{name: "empty key", tag: ":value", valid: false},
		{name: "empty value", tag: "key:", valid: false},
		{name: "dots only", tag: "...", valid: false},
		{name: "dots only value", tag: "key:...", valid: false},
		{name: "dots only key", tag: "...:value", valid: false},
		{name: "multiple colons", tag: "a:b:c", valid: false},
		{name: "exceeds 128 chars", tag: strings.Repeat("a", 129), valid: false},
		{name: "leading/trailing spaces trimmed valid", tag: "  testing  ", valid: true},
		{name: "padded tagging input", tag: "    tagging    ", valid: true},
		{name: "tab character", tag: "has\ttab", valid: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isTagValid(tt.tag)
			if got != tt.valid {
				t.Errorf("isTagValid(%q) = %v, want %v", tt.tag, got, tt.valid)
			}
		})
	}
}

func TestHandleScreenTestStart_RejectsInvalidTagFormat(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)
	mockStore := mockstore.NewMockStore(mockstore.MockStoreData{})

	module := &Module{
		logger: logger,
		config: &ModuleConfig{
			MaxParallelTests: 10,
		},
		pool:      db,
		mainStore: mockStore,
	}

	tests := []struct {
		name           string
		tags           []string
		expectTagError bool
	}{
		{name: "reject tag with spaces", tags: []string{"has space"}, expectTagError: true},
		{name: "reject tag with special chars", tags: []string{"@invalid"}, expectTagError: true},
		{name: "reject dots-only tag", tags: []string{"..."}, expectTagError: true},
		{name: "reject empty key", tags: []string{":value"}, expectTagError: true},
		{name: "reject empty value", tags: []string{"key:"}, expectTagError: true},
		{name: "accept valid tag", tags: []string{"test-tag"}, expectTagError: false},
		{name: "accept key:value tag", tags: []string{"provider:aws"}, expectTagError: false},
		{name: "reject if any tag invalid", tags: []string{"valid", "in valid"}, expectTagError: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := map[string]interface{}{
				"script_name":     "test.star",
				"entrypoint_name": "screen_test_validator",
				"tags":            tt.tags,
			}
			bodyBytes, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("Failed to marshal request body: %v", err)
			}

			req := httptest.NewRequest("POST", "/screen-test/start", bytes.NewReader(bodyBytes))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()

			module.handleScreenTestStart(w, req)

			responseBody := strings.ToLower(w.Body.String())
			if tt.expectTagError {
				if w.Code != 400 {
					t.Errorf("Expected status 400, got %d", w.Code)
				}
				if !strings.Contains(responseBody, "invalid tag") {
					t.Errorf("Expected invalid tag error, got: %s", w.Body.String())
				}
			} else {
				if strings.Contains(responseBody, "invalid tag") {
					t.Errorf("Got unexpected invalid tag error: %s", w.Body.String())
				}
			}
		})
	}
}

func TestHandleScreenTestStart_RequiresNodeSelection(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)
	mockStore := mockstore.NewMockStore(mockstore.MockStoreData{})

	// Test Nodes
	testNodes := []*slurm.Node{
		{ClusterID: TEST_CLUSTER_ID, NodeID: "node-001", ActiveReservations: []string{"reservation-001"}},
		{ClusterID: TEST_CLUSTER_ID, NodeID: "node-002", ActiveReservations: []string{"reservation-002"}},
		{ClusterID: TEST_CLUSTER_ID, NodeID: "node-003", ActiveReservations: []string{"reservation-003"}},
		{ClusterID: TEST_CLUSTER_ID, NodeID: "node-004", ActiveReservations: []string{"reservation-001"}},
	}

	// Test Topology
	testTopology := &topology.Topology{
		Blocks: []*topology.Block{
			topology.NewBlock(1, "block1", "", []string{"node-001", "node-002", "node-003", "node-004"}),
		},
	}

	// Set up module with mock providers; explicit-node selection resolves
	// through the node registry, reservation selection through slurm.
	module := &Module{
		logger:           logger,
		pool:             db,
		mainStore:        mockStore,
		topologyProvider: &mockTopologyProvider{topology: testTopology},
		slurmProvider:    &mockSlurmProvider{nodes: testNodes},
		nodeRegistryProvider: newMockNodeRegistryProvider().
			AddNode(TEST_CLUSTER_ID, "node-001", "DCID001").
			AddNode(TEST_CLUSTER_ID, "node-002", "DCID002").
			AddNode(TEST_CLUSTER_ID, "node-003", "DCID003").
			AddNode(TEST_CLUSTER_ID, "node-004", "DCID004"),
		config: &ModuleConfig{
			MaxParallelTests: 10,
		},
	}

	testCases := []struct {
		testName                          string
		nodeSelection                     NodeSelectionConfig
		expectedStatus                    int
		shouldPassNodeSelectionValidation bool
	}{
		{
			testName: "ExplicitNodes exists - at least one node matches",
			nodeSelection: NodeSelectionConfig{
				ExplicitNodes: []string{"node-001", "node-002", "node-003"},
			},
			expectedStatus:                    400,
			shouldPassNodeSelectionValidation: true,
		},
		{
			testName:                          "Empty NodeSelection - 0 nodes match",
			nodeSelection:                     NodeSelectionConfig{},
			expectedStatus:                    400,
			shouldPassNodeSelectionValidation: false,
		},
		{
			testName: "ExplicitNodes does not exist - 0 nodes match",
			nodeSelection: NodeSelectionConfig{
				ExplicitNodes: []string{"dummy-node-1", "dummy-node-2", "dummy-node-3"},
			},
			expectedStatus:                    400,
			shouldPassNodeSelectionValidation: false,
		},
		{
			testName: "SlurmReservation exists - at least one node matches",
			nodeSelection: NodeSelectionConfig{
				SlurmReservation: "reservation-001",
			},
			expectedStatus:                    400,
			shouldPassNodeSelectionValidation: true,
		},
		{
			testName: "SlurmReservation does not exist - 0 nodes match",
			nodeSelection: NodeSelectionConfig{
				SlurmReservation: "reservation-004",
			},
			expectedStatus:                    400,
			shouldPassNodeSelectionValidation: false,
		},
		{
			testName: "Regex filter matches nodes - at least one node matches",
			nodeSelection: NodeSelectionConfig{
				ExplicitNodes: []string{"node-001", "node-002", "node-003"},
				HostnameRegex: "^node-001$",
			},
			expectedStatus:                    400,
			shouldPassNodeSelectionValidation: true,
		},
		{
			testName: "Regex filter does not match nodes - 0 nodes match",
			nodeSelection: NodeSelectionConfig{
				ExplicitNodes: []string{"node-001", "node-002", "node-003"},
				HostnameRegex: "^node-004$",
			},
			expectedStatus:                    400,
			shouldPassNodeSelectionValidation: false,
		},
		{
			testName: "Include hostname regex but no explicit nodes or SLURM reservation",
			nodeSelection: NodeSelectionConfig{
				HostnameRegex: "^node-001$",
			},
			expectedStatus:                    400,
			shouldPassNodeSelectionValidation: false,
		},
		{
			testName: "Include both slurm reservation and explicit nodes",
			nodeSelection: NodeSelectionConfig{
				SlurmReservation: "reservation-001",
				ExplicitNodes:    []string{"node-001", "node-002", "node-003"},
			},
			expectedStatus:                    400,
			shouldPassNodeSelectionValidation: true,
		},
		{
			testName: "Include both slurm reservation and regex",
			nodeSelection: NodeSelectionConfig{
				SlurmReservation: "reservation-001",
				HostnameRegex:    "^node-001$",
			},
			expectedStatus:                    400,
			shouldPassNodeSelectionValidation: true,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.testName, func(t *testing.T) {
			// Create request
			requestBody := map[string]interface{}{
				"script_name":     "test.star",
				"entrypoint_name": "screen_test_validator",
				"node_selection":  testCase.nodeSelection,
				"tags":            []string{"test-tag"},
			}
			bodyBytes, err := json.Marshal(requestBody)
			if err != nil {
				t.Fatalf("Failed to marshal request body: %v", err)
			}
			req := httptest.NewRequest("POST", "/screen-test/start", bytes.NewReader(bodyBytes))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()

			// Call handler
			module.handleScreenTestStart(w, req)

			// Check response
			if w.Code != testCase.expectedStatus {
				t.Errorf("Expected status %d, got %d, with err: %s", testCase.expectedStatus, w.Code, w.Body.String())
			}

			responseBody := strings.ToLower(w.Body.String())
			switch testCase.expectedStatus {
			case 400:
				if responseBody == "" {
					t.Error("Expected error message in response body, got empty response")
				}

				if testCase.shouldPassNodeSelectionValidation {
					if strings.Contains(responseBody, "node selection") {
						t.Errorf("Expected error message to NOT mention node selection, got: %s", responseBody)
					}
				} else {
					if !strings.Contains(responseBody, "node selection") {
						t.Errorf("Expected error message to mention node selection, got: %s", responseBody)
					}
				}
			}
		})
	}
}

func TestHandleScreenTestStart_TooManyTags(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)
	mockStore := mockstore.NewMockStore(mockstore.MockStoreData{})

	module := &Module{
		logger:    logger,
		config:    &ModuleConfig{MaxParallelTests: 10},
		pool:      db,
		mainStore: mockStore,
	}

	body, err := json.Marshal(map[string]interface{}{
		"script_name":     "test.star",
		"entrypoint_name": "screen_test_validator",
		"tags":            makeTags(MaxTagsPerRun + 1),
	})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}

	req := httptest.NewRequest("POST", "/screen-test/start", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	module.handleScreenTestStart(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(strings.ToLower(w.Body.String()), "too many") {
		t.Errorf("expected 'too many' in response body, got: %s", w.Body.String())
	}
}

func TestHandleScreenTestStart_DisabledGroupingStrategy(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)
	mockStore := mockstore.NewMockStore(mockstore.MockStoreData{})

	module := &Module{
		logger: logger,
		config: &ModuleConfig{
			MaxParallelTests:           10,
			GroupingStrategiesDisabled: []string{"slurm_topology", "fpt_random"},
		},
		pool:      db,
		mainStore: mockStore,
	}

	tests := []struct {
		name           string
		phaseConfigs   []map[string]string
		expectedStatus int
		expectDisabled bool
	}{
		{
			name: "reject disabled strategy slurm_topology",
			phaseConfigs: []map[string]string{
				{"phase_name": "Phase 1", "phase_type": "slurm_topology"},
			},
			expectedStatus: http.StatusBadRequest,
			expectDisabled: true,
		},
		{
			name: "reject disabled strategy fpt_random",
			phaseConfigs: []map[string]string{
				{"phase_name": "Phase 1", "phase_type": "fpt_random"},
			},
			expectedStatus: http.StatusBadRequest,
			expectDisabled: true,
		},
		{
			name: "allow enabled strategy individual",
			phaseConfigs: []map[string]string{
				{"phase_name": "Phase 1", "phase_type": "individual"},
			},
			expectedStatus: http.StatusBadRequest, // will still fail on node selection, but not disabled-strategy
			expectDisabled: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]interface{}{
				"script_name":         "test.star",
				"entrypoint_name":     "screen_test_validator",
				"tags":                []string{"env:test"},
				"fixed_phase_configs": tt.phaseConfigs,
			})
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}

			req := httptest.NewRequest("POST", "/screen-test/start", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()

			module.handleScreenTestStart(w, req)

			if w.Code != tt.expectedStatus {
				t.Errorf("expected status %d, got %d: %s", tt.expectedStatus, w.Code, w.Body.String())
			}
			if tt.expectDisabled && !strings.Contains(w.Body.String(), "disabled in this environment") {
				t.Errorf("expected 'not allowed' in response body, got: %s", w.Body.String())
			}
			if !tt.expectDisabled && strings.Contains(w.Body.String(), "disabled in this environment") {
				t.Errorf("got disabled-strategy error for allowed strategy: %s", w.Body.String())
			}
		})
	}
}

func TestModuleConfig_Validate_GroupingStrategiesDisabled(t *testing.T) {
	tests := []struct {
		name     string
		disabled []string
		wantErr  bool
	}{
		{name: "empty list", disabled: nil, wantErr: false},
		{name: "all valid keys", disabled: []string{"fpt_random", "regex", "individual", "single", "slurm_topology"}, wantErr: false},
		{name: "single valid key", disabled: []string{"slurm_topology"}, wantErr: false},
		{name: "typo in key", disabled: []string{"slurm_topologyyy"}, wantErr: true},
		{name: "unknown key", disabled: []string{"fpt_random", "bogus"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mc := ModuleConfig{GroupingStrategiesDisabled: tt.disabled}
			err := mc.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestHandleUpdateScreenTestTags(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)
	mockStore := mockstore.NewMockStore(mockstore.MockStoreData{})

	module := &Module{
		logger:    logger,
		pool:      db,
		mainStore: mockStore,
		config:    &ModuleConfig{MaxParallelTests: 10},
	}

	// Insert a run for the successful-update case.
	run := ScreenTestRun{
		WorkflowID:     "wf-update-tags",
		RunID:          "run-update-tags",
		ScriptName:     "test.star",
		EntrypointName: "test-entry",
		NodeSelection:  &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
		RequestedBy:    "test-user",
		Tags:           []string{"initial"},
	}
	if err := Insert(t.Context(), db, &run); err != nil {
		t.Fatalf("setup: failed to insert run: %v", err)
	}

	tests := []struct {
		name               string
		runID              string
		tags               []string
		expectedStatus     int
		expectBodyContains string
	}{
		{
			name:           "missing runID returns 400",
			runID:          "",
			tags:           []string{"tag1"},
			expectedStatus: http.StatusBadRequest,
		},
		{
			name:               "too many tags returns 400",
			runID:              run.RunID,
			tags:               makeTags(MaxTagsPerRun + 1),
			expectedStatus:     http.StatusBadRequest,
			expectBodyContains: "too many",
		},
		{
			name:               "invalid tag format returns 400",
			runID:              run.RunID,
			tags:               []string{"invalid tag"},
			expectedStatus:     http.StatusBadRequest,
			expectBodyContains: "invalid tag",
		},
		{
			name:           "valid tags returns 200",
			runID:          run.RunID,
			tags:           []string{"tag1", "tag2"},
			expectedStatus: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]interface{}{"tags": tt.tags})
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			req := httptest.NewRequest("PUT", "/screen-test/run/"+tt.runID+"/tags", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			if tt.runID != "" {
				req.SetPathValue("runID", tt.runID)
			}
			w := httptest.NewRecorder()

			module.handleUpdateScreenTestTags(w, req)

			if w.Code != tt.expectedStatus {
				t.Errorf("expected status %d, got %d: %s", tt.expectedStatus, w.Code, w.Body.String())
			}
			if tt.expectBodyContains != "" {
				if !strings.Contains(strings.ToLower(w.Body.String()), strings.ToLower(tt.expectBodyContains)) {
					t.Errorf("expected body to contain %q, got: %s", tt.expectBodyContains, w.Body.String())
				}
			}
		})
	}
}

func TestGetEntrypointWithScriptID(t *testing.T) {
	ctx := context.Background()
	logger := slogt.New(t)
	customTime := time.Date(2026, 2, 27, 12, 0, 0, 0, time.UTC)

	script1ID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	script2ID := uuid.MustParse("22222222-2222-2222-2222-222222222222")

	storeScripts := []scriptrt.Script{
		{
			ID:             script1ID,
			Name:           "test-script-1",
			Contents:       "def test1(): pass",
			ContentsSHA256: scriptrt.ContentsToHash("def test1(): pass"),
			CreatedBy:      "test-user-1",
			Tags:           []string{"test-tag-1", "screen-test"},
			CreatedAt:      customTime,
		},
		{
			ID:             script2ID,
			Name:           "test-script-2",
			Contents:       "def test(): pass",
			ContentsSHA256: scriptrt.ContentsToHash("def test(): pass"),
			CreatedBy:      "test-user-2",
			Tags:           []string{"test-tag-2"},
			CreatedAt:      customTime,
		},
	}

	scripts := map[string]struct {
		scriptName  string
		createdBy   string
		tags        []string
		entrypoints []string
	}{
		script1ID.String(): {
			scriptName:  "test-script-1",
			createdBy:   "test-user-1",
			tags:        []string{"test-tag-1", "screen-test"},
			entrypoints: []string{"screen-test-test1", "screen-test-test2"},
		},
		script2ID.String(): {
			scriptName:  "test-script-2",
			createdBy:   "test-user-2",
			tags:        []string{"test-tag-2"},
			entrypoints: []string{"screen-test-test"},
		},
	}

	ms := mockstore.NewMockStore(mockstore.MockStoreData{Scripts: storeScripts})
	for _, sc := range storeScripts {
		expected := scripts[sc.ID.String()]
		for _, epName := range expected.entrypoints {
			err := ms.AddOrUpdateEntrypoint(ctx, scriptrt.NewTestEntrypoint(epName, ScreenTestEntrypoint, sc.ID, sc.Name))
			if err != nil {
				t.Fatalf("failed to add entrypoint: %v", err)
			}
		}
	}

	module := &Module{
		logger:    logger,
		pool:      nil,
		mainStore: ms,
	}

	addedScriptIds := []*uuid.UUID{&script1ID, &script2ID}
	for _, scriptId := range addedScriptIds {
		req, err := http.NewRequest("GET", "/screen-test/scripts/"+scriptId.String()+"/entrypoints", nil)
		if err != nil {
			t.Fatalf("failed to create request: %v", err)
		}
		req.SetPathValue("scriptID", scriptId.String())

		w := httptest.NewRecorder()

		module.handleGetEntrypointsByScriptID(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected status OK, got %d", w.Code)
		}

		bodyStr := w.Body.String()
		t.Logf("response body: %s", bodyStr)

		var entrypoints []store.Entrypoint
		err = json.Unmarshal([]byte(bodyStr), &entrypoints)
		if err != nil {
			t.Fatalf("failed to decode response body: %v", err)
		}

		if len(entrypoints) == 0 {
			t.Fatal("expected entrypoints, got none")
		}

		expected := scripts[scriptId.String()]
		for _, entrypoint := range entrypoints {
			if entrypoint.Script.Name != expected.scriptName {
				t.Errorf("expected script name %s, got %s", expected.scriptName, entrypoint.Script.Name)
			}
			if entrypoint.Script.CreatedBy != expected.createdBy {
				t.Errorf("expected created by %s, got %s", expected.createdBy, entrypoint.Script.CreatedBy)
			}
			if !slices.Contains(expected.entrypoints, entrypoint.Name) {
				t.Errorf("expected entrypoint name in %v, got %s", expected.entrypoints, entrypoint.Name)
			}
			if !slices.Equal(expected.tags, entrypoint.Script.Tags) {
				t.Errorf("expected tags %v, got %v", expected.tags, entrypoint.Script.Tags)
			}
			if entrypoint.Script.CreatedAt.Format(time.RFC3339) != customTime.Format(time.RFC3339) {
				t.Errorf("expected created at %s, got %s", customTime.Format(time.RFC3339), entrypoint.Script.CreatedAt.Format(time.RFC3339))
			}
		}
	}
}

type stubResultsStore struct {
	getSummariesFn             func(ctx context.Context, workflowID string, page, pageSize int) ([]*results.ScreentestRunSummary, int, error)
	getSummaryFn               func(summaryID int64) (*results.ScreentestRunSummary, error)
	getArtifactPathFn          func(resultID int64) (string, error)
	getArtifactsForSummariesFn func(summaryIDs []int64) (map[int64][]*results.ScreentestRunArtifact, error)
	getArtifactFn              func(id int64) (*results.ScreentestRunArtifact, error)
	getScreenTestReportsFn     func(ctx context.Context, opts *results.GetScreenTestReportsOptions) (*results.GetScreenTestReportsResult, error)
	getProcessStatusesFn       func(datacenterNodeIDs []string) ([]*results.ScreenTestProcessStatus, error)
	getTestsFn                 func(ctx context.Context, opts results.GetTestsOptions) (*results.GetTestsResult, error)
	getFailuresForWorkflowFn   func(ctx context.Context, workflowID string, page, pageSize int) (*results.GetFailuresForWorkflowPage, error)
	getArtifactsForWorkflowFn  func(ctx context.Context, workflowID string, page, pageSize int) (*results.GetArtifactsForWorkflowPage, error)
	getTestResultsFn           func(ctx context.Context, opts results.GetTestResultsOptions) (*results.GetTestResultsPage, error)
	callCount                  int
}

func (s *stubResultsStore) GetSummariesForWorkflow(ctx context.Context, workflowID string, page, pageSize int) ([]*results.ScreentestRunSummary, int, error) {
	s.callCount++
	if s.getSummariesFn != nil {
		return s.getSummariesFn(ctx, workflowID, page, pageSize)
	}
	return nil, 0, nil
}

func (s *stubResultsStore) GetResultsBySummaryID(_ context.Context, _ int64) ([]*results.ScreentestRunResult, error) {
	return nil, nil
}

func (s *stubResultsStore) GetResultsBySummaryIDPaginated(_ context.Context, _ results.GetResultsBySummaryIDArgs) (*results.GetResultsBySummaryIDResult, error) {
	return nil, nil
}

func (s *stubResultsStore) GetFailuresBySummaryID(_ context.Context, _ int64) ([]*results.ScreentestTestFailure, error) {
	return nil, nil
}

func (s *stubResultsStore) GetFailedTestNames(_ context.Context, _ int64) ([]string, error) {
	return nil, nil
}

func (s *stubResultsStore) GetFailuresByResultID(_ context.Context, _ int64) ([]*results.ScreentestTestFailure, error) {
	return nil, nil
}

func (s *stubResultsStore) GetNodesByResultID(_ context.Context, _ int64) ([]*results.ScreentestRunResultNode, error) {
	return nil, nil
}

func (s *stubResultsStore) GetFailureCategorySummary(_ context.Context, _ int64) (map[string]int, error) {
	return nil, nil
}

func (s *stubResultsStore) GetFailuresForWorkflow(ctx context.Context, workflowID string, page, pageSize int) (*results.GetFailuresForWorkflowPage, error) {
	if s.getFailuresForWorkflowFn != nil {
		return s.getFailuresForWorkflowFn(ctx, workflowID, page, pageSize)
	}
	return &results.GetFailuresForWorkflowPage{}, nil
}

func (s *stubResultsStore) GetArtifactsForWorkflow(ctx context.Context, workflowID string, page, pageSize int) (*results.GetArtifactsForWorkflowPage, error) {
	if s.getArtifactsForWorkflowFn != nil {
		return s.getArtifactsForWorkflowFn(ctx, workflowID, page, pageSize)
	}
	return &results.GetArtifactsForWorkflowPage{}, nil
}

func (s *stubResultsStore) GetTests(ctx context.Context, opts results.GetTestsOptions) (*results.GetTestsResult, error) {
	if s.getTestsFn != nil {
		return s.getTestsFn(ctx, opts)
	}
	return nil, nil
}

func (s *stubResultsStore) GetTestResults(ctx context.Context, opts results.GetTestResultsOptions) (*results.GetTestResultsPage, error) {
	if s.getTestResultsFn != nil {
		return s.getTestResultsFn(ctx, opts)
	}
	return nil, nil
}

func (s *stubResultsStore) GetNodeHealthHistory(_ context.Context, _ int64, _ int) ([]*results.NodeHealthHistory, error) {
	return nil, nil
}

func (s *stubResultsStore) GetMaxNodeHealthHistoryID(_ context.Context) (int64, error) { return 0, nil }

func (s *stubResultsStore) UpsertNodeHealth(_ context.Context, _ []*results.NodeHealthHistory) error {
	return nil
}

func (s *stubResultsStore) InsertNodeHealthHistory(_ context.Context, _ []*results.NodeHealthHistory) ([]int64, error) {
	return nil, nil
}

func (s *stubResultsStore) GetScreenTestProcessStatuses(_ context.Context, datacenterNodeIDs []string) ([]*results.ScreenTestProcessStatus, error) {
	if s.getProcessStatusesFn != nil {
		return s.getProcessStatusesFn(datacenterNodeIDs)
	}
	return nil, nil
}

func (s *stubResultsStore) GetNodesForSummaries(_ context.Context, _ []int64) (map[int64][]*results.NodeWithStatus, error) {
	return nil, nil
}

func (s *stubResultsStore) GetTestResultsWithNodes(_ context.Context, _ []int64) ([]*results.TestResultWithNode, error) {
	return nil, nil
}

func (s *stubResultsStore) GetScreenTestRunOutputReportsByRunID(_ context.Context, _ *results.GetScreenTestRunOutputReportsByRunIDOptions) ([]*results.ScreenTestRunOutputReport, error) {
	return nil, nil
}

func (s *stubResultsStore) GetSummaryGroupContext(_ context.Context, _ []string) (map[string]*results.GroupContext, error) {
	return nil, nil
}

func (s *stubResultsStore) ClassifyTestResults(_ context.Context, _ []int64, _, _, _ string) ([]*results.ScreentestOverride, error) {
	return nil, nil
}

func (s *stubResultsStore) GetOverrides(_ context.Context, _ []int64) (map[int64][]*results.ScreentestOverride, error) {
	return nil, nil
}

func (s *stubResultsStore) GetMetricOutcomes(_ context.Context, _ int64) (map[int64][]*bool, error) {
	return nil, nil
}

func (s *stubResultsStore) GetResults(_ context.Context, _ []int64) (map[int64][]*results.ScreentestRunResult, error) {
	return nil, nil
}

func (s *stubResultsStore) GetSummariesForExecution(_ context.Context, _, _ string) ([]*results.ScreentestRunSummary, error) {
	return nil, nil
}

func (s *stubResultsStore) GetFailures(_ context.Context, _ []int64) (map[int64][]*results.ScreentestTestFailure, error) {
	return nil, nil
}

func (s *stubResultsStore) GetScreentestRunSummary(_ context.Context, _ string) (*results.ParsedSummary, error) {
	return nil, nil
}

func (s *stubResultsStore) GetFailedTestNamesForSummaries(_ context.Context, _ []int64) (map[int64][]string, error) {
	return nil, nil
}

func (s *stubResultsStore) GetSummaryByID(_ context.Context, summaryID int64) (*results.ScreentestRunSummary, error) {
	if s.getSummaryFn != nil {
		return s.getSummaryFn(summaryID)
	}
	return &results.ScreentestRunSummary{}, nil
}

func (s *stubResultsStore) GetArtifactPathByResultID(_ context.Context, resultID int64) (string, error) {
	if s.getArtifactPathFn != nil {
		return s.getArtifactPathFn(resultID)
	}
	return "", nil
}

func (s *stubResultsStore) GetArtifactsForSummaries(_ context.Context, summaryIDs []int64) (map[int64][]*results.ScreentestRunArtifact, error) {
	if s.getArtifactsForSummariesFn != nil {
		return s.getArtifactsForSummariesFn(summaryIDs)
	}
	return map[int64][]*results.ScreentestRunArtifact{}, nil
}

func (s *stubResultsStore) GetArtifactByID(_ context.Context, id int64) (*results.ScreentestRunArtifact, error) {
	if s.getArtifactFn != nil {
		return s.getArtifactFn(id)
	}
	return nil, nil
}

func (s *stubResultsStore) GetScreenTestReports(ctx context.Context, opts *results.GetScreenTestReportsOptions) (*results.GetScreenTestReportsResult, error) {
	if s.getScreenTestReportsFn != nil {
		return s.getScreenTestReportsFn(ctx, opts)
	}
	return &results.GetScreenTestReportsResult{}, nil
}

func (s *stubResultsStore) GetTestMetricMap(_ context.Context) (map[string][]string, error) {
	return map[string][]string{}, nil
}

func (s *stubResultsStore) GetMetricTrend(_ context.Context, _ results.MetricTrendOptions) (*results.MetricTrendResult, error) {
	return nil, nil
}

func (s *stubResultsStore) GetOutliers(_ context.Context, _ int) ([]results.OutlierResult, bool, error) {
	return []results.OutlierResult{}, false, nil
}

func (s *stubResultsStore) GetAvailableConfigPairs(_ context.Context) ([]results.ConfigPair, error) {
	return nil, nil
}

func (s *stubResultsStore) GetMetricAggregatesForConfigs(_ context.Context, _ []results.ConfigPair) ([]results.MetricAggregate, error) {
	return nil, nil
}

func (s *stubResultsStore) GetThresholdForMetric(_ context.Context, testName, metricName, _, _ string) (*results.DynamicThreshold, error) {
	return nil, fmt.Errorf("%w: test %q metric %q", results.ErrThresholdNotFound, testName, metricName)
}

// TODO(MR6174, MR6186): both MRs add GetParsedSummaryByRunID to ResultsStoreProvider.
// Whichever lands first will break compilation here. Add the stub at that point:
//
//   func (s *stubResultsStore) GetParsedSummaryByRunID(_ context.Context, _ string) (*results.ScreentestRunSummary, error) {
//       return nil, nil
//   }

// makeSummary creates a minimal ScreentestRunSummary with the given ID for use in stub responses.
func makeSummary(id int64) *results.ScreentestRunSummary {
	s := &results.ScreentestRunSummary{}
	s.ID = id
	s.RunID = fmt.Sprintf("run-%d", id)
	return s
}

// =============================================================================
// Tests for getSummaries
// =============================================================================

func TestGetSummaries(t *testing.T) {
	ctx := context.Background()

	newModule := func(fn func(ctx context.Context, workflowID string, page, pageSize int) ([]*results.ScreentestRunSummary, int, error)) (*Module, *stubResultsStore) {
		stub := &stubResultsStore{getSummariesFn: fn}
		m := &Module{
			logger:       slogt.New(t),
			resultsStore: stub,
		}
		return m, stub
	}

	t.Run("SinglePage", func(t *testing.T) {
		// 3 summaries returned on page 1, totalCount=3 — loop should stop after one call.
		summaries := []*results.ScreentestRunSummary{makeSummary(1), makeSummary(2), makeSummary(3)}
		m, stub := newModule(func(_ context.Context, _ string, page, _ int) ([]*results.ScreentestRunSummary, int, error) {
			if page != 1 {
				t.Errorf("unexpected page %d — should only call page 1", page)
			}
			return summaries, 3, nil
		})

		got, total, err := m.getSummaries(ctx, "wf-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if total != 3 {
			t.Errorf("total = %d, want 3", total)
		}
		if len(got) != 3 {
			t.Errorf("len(summaries) = %d, want 3", len(got))
		}
		if stub.callCount != 1 {
			t.Errorf("store called %d times, want 1", stub.callCount)
		}
	})

	t.Run("MultiPage", func(t *testing.T) {
		// totalCount=3, pageSize=200 — first page returns all 3, loop terminates.
		// Simulate a case where page 1 has pageSize results (forcing a page 2 attempt).
		pages := map[int][]*results.ScreentestRunSummary{
			1: func() []*results.ScreentestRunSummary {
				s := make([]*results.ScreentestRunSummary, maxSummariesPerPage)
				for i := range s {
					s[i] = makeSummary(int64(i + 1))
				}
				return s
			}(),
			2: {makeSummary(201), makeSummary(202)},
		}

		m, stub := newModule(func(_ context.Context, _ string, page, _ int) ([]*results.ScreentestRunSummary, int, error) {
			return pages[page], maxSummariesPerPage + 2, nil
		})

		got, total, err := m.getSummaries(ctx, "wf-multi")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if total != maxSummariesPerPage+2 {
			t.Errorf("total = %d, want %d", total, maxSummariesPerPage+2)
		}
		if len(got) != maxSummariesPerPage+2 {
			t.Errorf("len(summaries) = %d, want %d", len(got), maxSummariesPerPage+2)
		}
		if stub.callCount != 2 {
			t.Errorf("store called %d times, want 2", stub.callCount)
		}
	})

	t.Run("EmptyResult", func(t *testing.T) {
		m, stub := newModule(func(_ context.Context, _ string, _ int, _ int) ([]*results.ScreentestRunSummary, int, error) {
			return []*results.ScreentestRunSummary{}, 0, nil
		})

		got, total, err := m.getSummaries(ctx, "wf-empty")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if total != 0 || len(got) != 0 {
			t.Errorf("expected empty result, got total=%d len=%d", total, len(got))
		}
		if stub.callCount != 1 {
			t.Errorf("store called %d times, want 1", stub.callCount)
		}
	})

	t.Run("MidPaginationError", func(t *testing.T) {
		// Page 1 succeeds with a full page; page 2 fails. Partial results + error are returned.
		page1 := make([]*results.ScreentestRunSummary, maxSummariesPerPage)
		for i := range page1 {
			page1[i] = makeSummary(int64(i + 1))
		}

		m, _ := newModule(func(_ context.Context, _ string, page, _ int) ([]*results.ScreentestRunSummary, int, error) {
			if page == 1 {
				return page1, maxSummariesPerPage + 1, nil
			}
			return nil, 0, fmt.Errorf("DB timeout on page 2")
		})

		got, total, err := m.getSummaries(ctx, "wf-error")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		// Partial results from page 1 should still be returned.
		if len(got) != maxSummariesPerPage {
			t.Errorf("expected %d partial summaries, got %d", maxSummariesPerPage, len(got))
		}
		// totalCount from page 1 should still be returned.
		if total != maxSummariesPerPage+1 {
			t.Errorf("total = %d, want %d", total, maxSummariesPerPage+1)
		}
	})

	t.Run("TotalCountBoundsLoop", func(t *testing.T) {
		// Even if page 1 returns a full page, totalCount=pageSize stops the loop after one call.
		page1 := make([]*results.ScreentestRunSummary, maxSummariesPerPage)
		for i := range page1 {
			page1[i] = makeSummary(int64(i + 1))
		}

		m, stub := newModule(func(_ context.Context, _ string, page, _ int) ([]*results.ScreentestRunSummary, int, error) {
			if page != 1 {
				t.Errorf("unexpected page %d — totalCount should have stopped the loop", page)
			}
			return page1, maxSummariesPerPage, nil // totalCount == len(batch) → stop
		})

		got, _, err := m.getSummaries(ctx, "wf-bounded")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != maxSummariesPerPage {
			t.Errorf("expected %d summaries, got %d", maxSummariesPerPage, len(got))
		}
		if stub.callCount != 1 {
			t.Errorf("store called %d times, want 1", stub.callCount)
		}
	})

	t.Run("PageCapPreventsInfiniteLoop", func(t *testing.T) {
		// Store always returns a full page with an unreachable totalCount — simulates
		// inconsistent store data that would otherwise loop forever.
		// The loop must stop after exactly maxSummariesPages calls.
		fullPage := make([]*results.ScreentestRunSummary, maxSummariesPerPage)
		for i := range fullPage {
			fullPage[i] = makeSummary(int64(i + 1))
		}

		m, stub := newModule(func(_ context.Context, _ string, _ int, _ int) ([]*results.ScreentestRunSummary, int, error) {
			// totalCount is always larger than what can ever be accumulated.
			return fullPage, maxSummariesPages*maxSummariesPerPage + 1, nil
		})

		_, _, err := m.getSummaries(ctx, "wf-cap")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if stub.callCount != maxSummariesPages {
			t.Errorf("store called %d times, want %d (page cap)", stub.callCount, maxSummariesPages)
		}
	})
}

func TestFilterNodeTestMatrix(t *testing.T) {
	makeMatrix := func(nodes, tests []string, cells map[string]map[string]CellData) *NodeTestMatrix {
		nodePassed := make(map[string]bool, len(nodes))
		for _, node := range nodes {
			passed := true
			for _, test := range tests {
				c, ok := cells[node][test]
				if !ok || c.Status != "PASSED" {
					passed = false
				}
			}
			nodePassed[node] = passed
		}
		return &NodeTestMatrix{Nodes: nodes, Tests: tests, Cells: cells, NodePassed: nodePassed}
	}

	cells := map[string]map[string]CellData{
		"node-a": {
			"healthcheck": {Status: "PASSED"},
			"bandwidth":   {Status: "FAILED"},
		},
		"node-b": {
			"healthcheck": {Status: "PASSED"},
			"bandwidth":   {Status: "PASSED"},
		},
	}
	nodes := []string{"node-a", "node-b"}
	tests := []string{"bandwidth", "healthcheck"}
	m := makeMatrix(nodes, tests, cells)

	t.Run("AllMatch_ReturnsSamePointer", func(t *testing.T) {
		got := filterNodeTestMatrix(m, "")
		if got != m {
			t.Error("expected same pointer when substr is empty")
		}
		got2 := filterNodeTestMatrix(m, "a") // both "bandwidth" and "healthcheck" contain "a"
		if got2 != m {
			t.Error("expected same pointer when all tests match")
		}
	})

	t.Run("SubstringFilter_CaseInsensitive", func(t *testing.T) {
		got := filterNodeTestMatrix(m, "HEALTH")
		if len(got.Tests) != 1 || got.Tests[0] != "healthcheck" {
			t.Errorf("expected [healthcheck], got %v", got.Tests)
		}
	})

	t.Run("NodePassed_Recomputed_FromFilteredTests", func(t *testing.T) {
		// After filtering to "healthcheck" only, both nodes pass.
		got := filterNodeTestMatrix(m, "healthcheck")
		if !got.NodePassed["node-a"] {
			t.Error("node-a should pass when only healthcheck is in filter")
		}
		if !got.NodePassed["node-b"] {
			t.Error("node-b should pass when only healthcheck is in filter")
		}
		if !got.AllPassed() {
			t.Error("AllPassed should be true when all filtered tests pass")
		}
	})

	t.Run("NoMatch_EmptyTests_AllPassedFalse", func(t *testing.T) {
		got := filterNodeTestMatrix(m, "nccl")
		if got.Tests != nil {
			t.Errorf("expected nil Tests, got %v", got.Tests)
		}
		if got.AllPassed() {
			t.Error("AllPassed must be false when no tests match")
		}
		for _, node := range nodes {
			if got.NodePassed[node] {
				t.Errorf("NodePassed[%s] should be false when no tests match", node)
			}
		}
	})

	t.Run("MissingCell_TreatedAsNotPassed", func(t *testing.T) {
		// node-c has no cells at all — missing cell must be not-passed.
		sparseNodes := []string{"node-a", "node-c"}
		sparseCells := map[string]map[string]CellData{
			"node-a": {"healthcheck": {Status: "PASSED"}},
			// node-c intentionally missing
		}
		sparse := &NodeTestMatrix{
			Nodes:      sparseNodes,
			Tests:      []string{"healthcheck"},
			Cells:      sparseCells,
			NodePassed: map[string]bool{"node-a": true, "node-c": false},
		}
		// Filter to "healthcheck" — len(filtered)==len(Tests) so returns same pointer.
		// Force a partial match to exercise the loop: add a second test that matches substr.
		sparse.Tests = []string{"healthcheck", "bandwidth"}
		got := filterNodeTestMatrix(sparse, "healthcheck")
		if got.NodePassed["node-c"] {
			t.Error("missing cell must be treated as not-passed")
		}
		if got.AllPassed() {
			t.Error("AllPassed must be false when a node has a missing cell")
		}
	})

	t.Run("NodesAndCellsPreserved", func(t *testing.T) {
		got := filterNodeTestMatrix(m, "bandwidth")
		if len(got.Nodes) != len(nodes) {
			t.Errorf("nodes must be preserved: got %v", got.Nodes)
		}
		if got.Cells["node-a"]["bandwidth"].Status != "FAILED" {
			t.Error("cell data must be preserved from original")
		}
	})
}

func TestRecomputeAggregate(t *testing.T) {
	makeResult := func(status string) *results.ScreentestRunResult {
		r := &results.ScreentestRunResult{}
		r.Status = status
		return r
	}
	makeBlock := func(statuses []string, failedTests []string) ReportBlockEnriched {
		var list []*results.ScreentestRunResult
		for _, s := range statuses {
			list = append(list, makeResult(s))
		}
		return ReportBlockEnriched{
			ReportBlock: ReportBlock{
				TestResultsList: list,
				FailedTests:     failedTests,
			},
		}
	}
	orig := TestTypeAggregate{
		NodeCount:       5,
		FailedNodeCount: 2,
		NodeListSyntax:  "node[1-5]",
		FailedNodeList:  "node[2,4]",
	}

	t.Run("EmptyBlocks", func(t *testing.T) {
		got := recomputeAggregate(orig, nil)
		if got.TotalTests != 0 || got.TotalGroups != 0 {
			t.Errorf("expected zeros, got %+v", got)
		}
		if got.OverallPassed {
			t.Error("OverallPassed must be false when there are no blocks")
		}
	})

	t.Run("MixedStatuses", func(t *testing.T) {
		blocks := []ReportBlockEnriched{
			makeBlock([]string{"PASSED", "FAILED", "SKIPPED"}, []string{"bandwidth"}),
			makeBlock([]string{"PASSED", "PASSED"}, []string{}),
		}
		got := recomputeAggregate(orig, blocks)
		if got.TotalTests != 5 {
			t.Errorf("TotalTests: got %d, want 5", got.TotalTests)
		}
		if got.PassedTests != 3 {
			t.Errorf("PassedTests: got %d, want 3", got.PassedTests)
		}
		if got.FailedTests != 1 {
			t.Errorf("FailedTests: got %d, want 1", got.FailedTests)
		}
		if got.SkippedTests != 1 {
			t.Errorf("SkippedTests: got %d, want 1", got.SkippedTests)
		}
		if got.TotalGroups != 2 {
			t.Errorf("TotalGroups: got %d, want 2", got.TotalGroups)
		}
		if got.PassedGroups != 1 || got.FailedGroups != 1 {
			t.Errorf("groups: passed=%d failed=%d, want 1/1", got.PassedGroups, got.FailedGroups)
		}
		if got.OverallPassed {
			t.Error("OverallPassed should be false")
		}
	})

	t.Run("DuplicateFailedTestNames_Deduped", func(t *testing.T) {
		blocks := []ReportBlockEnriched{
			makeBlock([]string{"FAILED"}, []string{"healthcheck"}),
			makeBlock([]string{"FAILED"}, []string{"healthcheck", "bandwidth"}),
		}
		got := recomputeAggregate(orig, blocks)
		if len(got.FailedTestNames) != 2 {
			t.Errorf("FailedTestNames: got %v, want [healthcheck bandwidth]", got.FailedTestNames)
		}
	})

	t.Run("UnknownStatus_CountedAsFailed", func(t *testing.T) {
		blocks := []ReportBlockEnriched{
			makeBlock([]string{"ERRORED"}, []string{"healthcheck"}),
		}
		got := recomputeAggregate(orig, blocks)
		if got.FailedTests != 1 {
			t.Errorf("ERRORED status should count as failed, got %d", got.FailedTests)
		}
	})

	t.Run("NodeCountPreserved", func(t *testing.T) {
		got := recomputeAggregate(orig, nil)
		if got.NodeCount != orig.NodeCount {
			t.Errorf("NodeCount: got %d, want %d", got.NodeCount, orig.NodeCount)
		}
		if got.FailedNodeCount != orig.FailedNodeCount {
			t.Errorf("FailedNodeCount: got %d, want %d", got.FailedNodeCount, orig.FailedNodeCount)
		}
		if got.NodeListSyntax != orig.NodeListSyntax {
			t.Errorf("NodeListSyntax: got %q, want %q", got.NodeListSyntax, orig.NodeListSyntax)
		}
	})
}

func TestGetSummariesPageCapEmitsTruncationSignal(t *testing.T) {
	ctx := context.Background()
	t.Run("PageCap_EmitsTruncationSignal", func(t *testing.T) {
		// When the loop exits via the page cap, a Warn log must be emitted with
		// workflow_id and fetched/total_count fields. The metric nil-check in
		// recordSummariesTruncated makes it safe even without an OTel provider.
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

		stub := &stubResultsStore{
			getSummariesFn: func(_ context.Context, _ string, _ int, _ int) ([]*results.ScreentestRunSummary, int, error) {
				return make([]*results.ScreentestRunSummary, maxSummariesPerPage), maxSummariesPages*maxSummariesPerPage + 1, nil
			},
		}
		m := &Module{
			logger:       logger,
			resultsStore: stub,
			// metrics is nil — recordSummariesTruncated nil-checks and no-ops safely.
		}

		_, _, err := m.getSummaries(ctx, "wf-truncated")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		logOutput := logBuf.String()
		if !strings.Contains(logOutput, "page cap") {
			t.Errorf("expected truncation warning in log, got: %s", logOutput)
		}
		if !strings.Contains(logOutput, "wf-truncated") {
			t.Errorf("expected workflow_id in log, got: %s", logOutput)
		}
	})
}

// stubPresignedURLProvider implements PresignedURLProvider for handler tests.
type stubPresignedURLProvider struct {
	url         string
	urlForPath  func(string) string
	err         error
	header      http.Header   // optional, returned as PresignedRequest.SignedHeader
	gotDuration time.Duration // TTL of the last request
}

// artifactWithLocation is a small constructor for stub return values; saves
// repeating the embedded ParsedArtifact form across every fetch-reaching test.
func artifactWithLocation(name, location string) *results.ScreentestRunArtifact {
	return &results.ScreentestRunArtifact{
		ParsedArtifact: parser.ParsedArtifact{Name: name, Location: location},
	}
}

func (s *stubPresignedURLProvider) CreateReadOnlyPresignedURLDirect(_ context.Context, objectPath string, duration time.Duration, _ *slog.Logger) (*objectstore.PresignedRequest, error) {
	s.gotDuration = duration
	if s.err != nil {
		return nil, s.err
	}
	url := s.url
	if s.urlForPath != nil {
		url = s.urlForPath(objectPath)
	}
	return &objectstore.PresignedRequest{URL: url, Method: "GET", SignedHeader: s.header}, nil
}

// newViewTestModule returns a Module wired with the given store + provider and
// a real http.Client that can reach httptest.NewServer URLs. Subtests that
// don't reach the proxy fetch (no-presign, no-store, invalid id) build their
// Module directly without this helper.
func newViewTestModule(logger *slog.Logger, store ResultsStoreProvider, provider PresignedURLProvider) *Module {
	return &Module{
		logger:               logger,
		resultsStore:         store,
		presignedURLProvider: provider,
		artifactViewClient:   &http.Client{Timeout: 5 * time.Second},
	}
}

func TestHandleResultJSON(t *testing.T) {
	logger := slogt.New(t)

	t.Run("no presigned URL provider returns 503", func(t *testing.T) {
		m := &Module{logger: logger, resultsStore: &stubResultsStore{}}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/results/1/json", nil)
		m.handleResultJSON(w, r)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("got %d, want %d", w.Code, http.StatusServiceUnavailable)
		}
	})

	t.Run("invalid ID returns 400", func(t *testing.T) {
		m := &Module{
			logger:               logger,
			resultsStore:         &stubResultsStore{},
			presignedURLProvider: &stubPresignedURLProvider{url: "https://s3.example.com/obj"},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/results/abc/json", nil)
		r.SetPathValue("summaryID", "abc")
		m.handleResultJSON(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("got %d, want %d", w.Code, http.StatusBadRequest)
		}
	})

	t.Run("not found returns 404", func(t *testing.T) {
		m := &Module{
			logger: logger,
			resultsStore: &stubResultsStore{
				getSummaryFn: func(_ int64) (*results.ScreentestRunSummary, error) {
					return nil, fmt.Errorf("%w: summary_id 99", results.ErrSummaryNotFound)
				},
			},
			presignedURLProvider: &stubPresignedURLProvider{url: "https://s3.example.com/obj"},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/results/99/json", nil)
		r.SetPathValue("summaryID", "99")
		m.handleResultJSON(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("got %d, want %d", w.Code, http.StatusNotFound)
		}
	})

	t.Run("empty path returns 404", func(t *testing.T) {
		m := &Module{
			logger: logger,
			resultsStore: &stubResultsStore{
				getSummaryFn: func(_ int64) (*results.ScreentestRunSummary, error) {
					return &results.ScreentestRunSummary{}, nil
				},
			},
			presignedURLProvider: &stubPresignedURLProvider{url: "https://s3.example.com/obj"},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/results/1/json", nil)
		r.SetPathValue("summaryID", "1")
		m.handleResultJSON(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("got %d, want %d", w.Code, http.StatusNotFound)
		}
	})

	const body = "{\"schema_version\": \"2.1.0\",\n    \"unknown\": 1}\n"
	for _, tc := range []struct {
		name          string
		header        http.Header
		contentLength string
		chunked       bool
		wantStatus    int
		wantBody      string
	}{
		{name: "happy path streams the stored bytes", header: http.Header{"X-Signed": {"yes"}}, wantStatus: http.StatusOK, wantBody: body},
		{name: "upstream failure returns 502", wantStatus: http.StatusBadGateway, wantBody: "failed to fetch result JSON from storage\n"},
		{name: "oversized result returns 502", header: http.Header{"X-Signed": {"yes"}}, contentLength: fmt.Sprint(results.MaxResultFileSizeBytes + 1), wantStatus: http.StatusBadGateway, wantBody: "result JSON exceeds the size limit\n"},
		{name: "unknown result size returns 502", header: http.Header{"X-Signed": {"yes"}}, chunked: true, wantStatus: http.StatusBadGateway, wantBody: "result JSON size is unavailable\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Signed") != "yes" {
					http.Error(w, "private upstream failure", http.StatusForbidden)
					return
				}
				if tc.contentLength != "" {
					w.Header().Set("Content-Length", tc.contentLength)
				}
				if tc.chunked {
					w.(http.Flusher).Flush()
				}
				fmt.Fprint(w, body)
			}))
			defer upstream.Close()
			m := newViewTestModule(logger,
				&stubResultsStore{
					getSummaryFn: func(_ int64) (*results.ScreentestRunSummary, error) {
						return &results.ScreentestRunSummary{ParsedSummary: parser.ParsedSummary{ResultPath: "screen-tests/results.json"}}, nil
					},
				},
				&stubPresignedURLProvider{url: upstream.URL, header: tc.header},
			)
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", "/screen-test/results/1/json", nil)
			r.SetPathValue("summaryID", "1")
			m.handleResultJSON(w, r)
			if w.Code != tc.wantStatus {
				t.Fatalf("got %d, want %d", w.Code, tc.wantStatus)
			}
			if got := w.Body.String(); got != tc.wantBody {
				t.Errorf("body = %q, want %q", got, tc.wantBody)
			}
			if w.Code == http.StatusOK && w.Header().Get("Content-Type") != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", w.Header().Get("Content-Type"))
			}
		})
	}
}

func TestHandleArtifactDownload(t *testing.T) {
	logger := slogt.New(t)

	t.Run("no presigned URL provider returns 503", func(t *testing.T) {
		m := &Module{logger: logger, resultsStore: &stubResultsStore{}}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/results/1/artifacts", nil)
		m.handleArtifactDownload(w, r)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("got %d, want %d", w.Code, http.StatusServiceUnavailable)
		}
	})

	t.Run("invalid ID returns 400", func(t *testing.T) {
		m := &Module{
			logger:               logger,
			resultsStore:         &stubResultsStore{},
			presignedURLProvider: &stubPresignedURLProvider{url: "https://s3.example.com/obj"},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/results/0/artifacts", nil)
		r.SetPathValue("resultID", "0")
		m.handleArtifactDownload(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("got %d, want %d", w.Code, http.StatusBadRequest)
		}
	})

	t.Run("not found returns 404", func(t *testing.T) {
		m := &Module{
			logger: logger,
			resultsStore: &stubResultsStore{
				getArtifactPathFn: func(_ int64) (string, error) {
					return "", fmt.Errorf("%w: result_id 99", results.ErrResultNotFound)
				},
			},
			presignedURLProvider: &stubPresignedURLProvider{url: "https://s3.example.com/obj"},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/results/99/artifacts", nil)
		r.SetPathValue("resultID", "99")
		m.handleArtifactDownload(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("got %d, want %d", w.Code, http.StatusNotFound)
		}
	})

	t.Run("empty artifact path returns 404", func(t *testing.T) {
		m := &Module{
			logger: logger,
			resultsStore: &stubResultsStore{
				getArtifactPathFn: func(_ int64) (string, error) { return "", nil },
			},
			presignedURLProvider: &stubPresignedURLProvider{url: "https://s3.example.com/obj"},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/results/1/artifacts", nil)
		r.SetPathValue("resultID", "1")
		m.handleArtifactDownload(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("got %d, want %d", w.Code, http.StatusNotFound)
		}
	})

	t.Run("happy path streams as an attachment", func(t *testing.T) {
		// Download must stream through Remediation Orchestrator with an attachment disposition; a
		// 302 to object storage would render JSON/text inline instead of saving.
		body := `{"result":"data"}`
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, body)
		}))
		defer upstream.Close()
		m := newViewTestModule(logger,
			&stubResultsStore{
				getArtifactPathFn: func(_ int64) (string, error) {
					return "artifacts/logs-healthcheck/results.json", nil
				},
			},
			&stubPresignedURLProvider{url: upstream.URL},
		)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/results/1/artifacts", nil)
		r.SetPathValue("resultID", "1")
		m.handleArtifactDownload(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
		}
		if got := w.Header().Get("Content-Disposition"); !strings.Contains(got, "attachment") || !strings.Contains(got, "results.json") {
			t.Errorf("Content-Disposition = %q, want attachment with filename=results.json", got)
		}
		if got := w.Header().Get("Content-Type"); got != "application/octet-stream" {
			t.Errorf("Content-Type = %q, want application/octet-stream", got)
		}
		if got := w.Body.String(); got != body {
			t.Errorf("body = %q, want %q", got, body)
		}
	})
}

func TestHandleRunArtifactDownload(t *testing.T) {
	t.Parallel()
	logger := slogt.New(t)

	t.Run("no presigned URL provider returns 503", func(t *testing.T) {
		m := &Module{logger: logger, resultsStore: &stubResultsStore{}}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/1/download", nil)
		r.SetPathValue("artifactID", "1")
		m.handleRunArtifactDownload(w, r)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("got %d, want %d", w.Code, http.StatusServiceUnavailable)
		}
	})

	t.Run("no results store returns 503", func(t *testing.T) {
		m := &Module{logger: logger, presignedURLProvider: &stubPresignedURLProvider{}}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/1/download", nil)
		r.SetPathValue("artifactID", "1")
		m.handleRunArtifactDownload(w, r)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("got %d, want %d", w.Code, http.StatusServiceUnavailable)
		}
	})

	t.Run("invalid artifact ID returns 400", func(t *testing.T) {
		m := &Module{
			logger:               logger,
			resultsStore:         &stubResultsStore{},
			presignedURLProvider: &stubPresignedURLProvider{},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/0/download", nil)
		r.SetPathValue("artifactID", "0")
		m.handleRunArtifactDownload(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("got %d, want %d", w.Code, http.StatusBadRequest)
		}
	})

	t.Run("artifact not found returns 404", func(t *testing.T) {
		m := &Module{
			logger: logger,
			resultsStore: &stubResultsStore{
				getArtifactFn: func(_ int64) (*results.ScreentestRunArtifact, error) {
					return nil, fmt.Errorf("artifact_id 99: %w", results.ErrArtifactNotFound)
				},
			},
			presignedURLProvider: &stubPresignedURLProvider{},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/99/download", nil)
		r.SetPathValue("artifactID", "99")
		m.handleRunArtifactDownload(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("got %d, want %d", w.Code, http.StatusNotFound)
		}
	})

	t.Run("store error returns 500", func(t *testing.T) {
		m := &Module{
			logger: logger,
			resultsStore: &stubResultsStore{
				getArtifactFn: func(_ int64) (*results.ScreentestRunArtifact, error) {
					return nil, fmt.Errorf("connection refused")
				},
			},
			presignedURLProvider: &stubPresignedURLProvider{},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/1/download", nil)
		r.SetPathValue("artifactID", "1")
		m.handleRunArtifactDownload(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("got %d, want %d", w.Code, http.StatusInternalServerError)
		}
	})

	t.Run("non-S3 location returns 404", func(t *testing.T) {
		m := &Module{
			logger: logger,
			resultsStore: &stubResultsStore{
				getArtifactFn: func(_ int64) (*results.ScreentestRunArtifact, error) {
					return artifactWithLocation("artifact.tar.gz", "/shared/example/runs/run123/artifact.tar.gz"), nil
				},
			},
			presignedURLProvider: &stubPresignedURLProvider{},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/1/download", nil)
		r.SetPathValue("artifactID", "1")
		m.handleRunArtifactDownload(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("got %d, want %d", w.Code, http.StatusNotFound)
		}
	})

	t.Run("S3 location redirects to presigned URL", func(t *testing.T) {
		m := &Module{
			logger: logger,
			resultsStore: &stubResultsStore{
				getArtifactFn: func(_ int64) (*results.ScreentestRunArtifact, error) {
					return artifactWithLocation("artifact.tar.gz", "s3://my-bucket/prefix/artifact.tar.gz"), nil
				},
			},
			presignedURLProvider: &stubPresignedURLProvider{url: "https://s3.example.com/run-artifact-presigned"},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/1/download", nil)
		r.SetPathValue("artifactID", "1")
		m.handleRunArtifactDownload(w, r)
		if w.Code != http.StatusFound {
			t.Errorf("got %d, want %d", w.Code, http.StatusFound)
		}
		if loc := w.Header().Get("Location"); loc != "https://s3.example.com/run-artifact-presigned" {
			t.Errorf("Location = %q, want %q", loc, "https://s3.example.com/run-artifact-presigned")
		}
	})
}

func prepareAndDownloadArchive(t *testing.T, m *Module, summaryID string, query string) *httptest.ResponseRecorder {
	t.Helper()
	postURL := "/screen-test/results/" + summaryID + "/run-artifacts/archive"
	if query != "" {
		postURL += "?" + query
	}
	prepReq := httptest.NewRequest("POST", postURL, nil)
	prepReq.SetPathValue("summaryID", summaryID)
	prepW := httptest.NewRecorder()
	m.handlePrepareArtifactsArchive(prepW, prepReq)
	if prepW.Code != http.StatusCreated {
		t.Fatalf("prepare: status = %d, want %d: %s", prepW.Code, http.StatusCreated, prepW.Body.String())
	}
	var prepResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(prepW.Body.Bytes(), &prepResp); err != nil {
		t.Fatalf("failed to parse prepare response: %v", err)
	}
	dlReq := httptest.NewRequest("GET", "/screen-test/results/"+summaryID+"/run-artifacts/archive/"+prepResp.ID, nil)
	dlReq.SetPathValue("summaryID", summaryID)
	dlReq.SetPathValue("archiveID", prepResp.ID)
	dlW := httptest.NewRecorder()
	m.handleDownloadArtifactsArchive(dlW, dlReq)
	return dlW
}

func TestArtifactArchiveDownload(t *testing.T) {
	t.Parallel()
	logger := slogt.New(t)

	rid1 := int64(10)
	rid2 := int64(20)
	artifactA := artifactWithLocation("a.log", "s3://bucket/a.log")
	artifactA.ID = 1
	artifactA.SummaryID = 99
	artifactA.ResultID = &rid1
	artifactB := artifactWithLocation("b.log", "s3://bucket/b.log")
	artifactB.ID = 2
	artifactB.SummaryID = 99
	artifactB.ResultID = &rid2
	localArtifact := artifactWithLocation("local.log", "/lustre/local.log")
	localArtifact.ID = 3
	localArtifact.SummaryID = 99
	localArtifact.ResultID = &rid1
	runLevelArtifact := artifactWithLocation("run.log", "s3://bucket/run.log")
	runLevelArtifact.ID = 4
	runLevelArtifact.SummaryID = 99
	failingArtifact := artifactWithLocation("missing.log", "s3://bucket/missing.log")
	failingArtifact.ID = 5
	failingArtifact.SummaryID = 99
	failingArtifact.ResultID = &rid1

	objectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing.log" {
			http.Error(w, "missing artifact", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(strings.TrimPrefix(r.URL.Path, "/")))
	}))
	t.Cleanup(objectServer.Close)

	store := &stubResultsStore{
		getArtifactsForSummariesFn: func(summaryIDs []int64) (map[int64][]*results.ScreentestRunArtifact, error) {
			if !slices.Equal(summaryIDs, []int64{99}) {
				t.Fatalf("summaryIDs = %v, want [99]", summaryIDs)
			}
			return map[int64][]*results.ScreentestRunArtifact{
				99: {artifactA, artifactB, localArtifact, runLevelArtifact},
			}, nil
		},
	}
	provider := &stubPresignedURLProvider{
		urlForPath: func(objectPath string) string {
			return objectServer.URL + "/" + strings.TrimPrefix(objectPath, "s3://bucket/")
		},
	}
	m := newViewTestModule(logger, store, provider)

	t.Run("downloads all S3 artifacts for summary as zip", func(t *testing.T) {
		w := prepareAndDownloadArchive(t, m, "99", "")
		if w.Code != http.StatusOK {
			t.Fatalf("got %d, want %d: %s", w.Code, http.StatusOK, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/zip" {
			t.Errorf("Content-Type = %q, want application/zip", ct)
		}
		if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, "screentest-summary-99-artifacts.zip") {
			t.Errorf("Content-Disposition = %q, want archive filename", cd)
		}
		got := readZipEntries(t, w.Body.Bytes())
		want := map[string]string{
			"result-10/1-a.log": "a.log",
			"result-20/2-b.log": "b.log",
			"run/4-run.log":     "run.log",
			"manifest.json":     "",
		}
		want["manifest.json"] = got["manifest.json"]
		if !reflect.DeepEqual(got, want) {
			t.Errorf("zip entries = %v, want %v", got, want)
		}
		manifest := readManifestEntry(t, got)
		if manifest.Counts.Total != 4 || manifest.Counts.Included != 3 || manifest.Counts.Skipped != 1 {
			t.Errorf("manifest counts = %+v, want total=4 included=3 skipped=1", manifest.Counts)
		}
		if strings.Contains(got["manifest.json"], "s3://") || strings.Contains(got["manifest.json"], "/lustre") {
			t.Errorf("manifest leaked storage location: %s", got["manifest.json"])
		}
		if gotNames := manifestNames(manifest.Included); !reflect.DeepEqual(gotNames, []string{"a.log", "b.log", "run.log"}) {
			t.Errorf("included manifest names = %v", gotNames)
		}
		if len(manifest.Skipped) != 1 || manifest.Skipped[0].Name != "local.log" || manifest.Skipped[0].Reason != "non_s3_location" {
			t.Errorf("skipped manifest entries = %+v, want local.log skipped for non_s3_location", manifest.Skipped)
		}
	})

	t.Run("filters archive by result ID", func(t *testing.T) {
		w := prepareAndDownloadArchive(t, m, "99", "resultID=10")
		if w.Code != http.StatusOK {
			t.Fatalf("got %d, want %d: %s", w.Code, http.StatusOK, w.Body.String())
		}
		got := readZipEntries(t, w.Body.Bytes())
		want := map[string]string{"result-10/1-a.log": "a.log", "manifest.json": got["manifest.json"]}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("zip entries = %v, want %v", got, want)
		}
		manifest := readManifestEntry(t, got)
		if manifest.Counts.Total != 2 || manifest.Counts.Included != 1 || manifest.Counts.Skipped != 1 {
			t.Errorf("manifest counts = %+v, want total=2 included=1 skipped=1", manifest.Counts)
		}
	})

	t.Run("filters archive to run-level artifacts", func(t *testing.T) {
		w := prepareAndDownloadArchive(t, m, "99", "runLevel=1")
		if w.Code != http.StatusOK {
			t.Fatalf("got %d, want %d: %s", w.Code, http.StatusOK, w.Body.String())
		}
		got := readZipEntries(t, w.Body.Bytes())
		want := map[string]string{"run/4-run.log": "run.log", "manifest.json": got["manifest.json"]}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("zip entries = %v, want %v", got, want)
		}
	})

	t.Run("local-only artifacts produce an empty zip", func(t *testing.T) {
		localOnlyM := newViewTestModule(logger, &stubResultsStore{
			getArtifactsForSummariesFn: func(_ []int64) (map[int64][]*results.ScreentestRunArtifact, error) {
				return map[int64][]*results.ScreentestRunArtifact{99: {localArtifact}}, nil
			},
		}, provider)
		w := prepareAndDownloadArchive(t, localOnlyM, "99", "")
		if w.Code != http.StatusOK {
			t.Fatalf("got %d, want %d: %s", w.Code, http.StatusOK, w.Body.String())
		}
		got := readZipEntries(t, w.Body.Bytes())
		if len(got) != 1 || got["manifest.json"] == "" {
			t.Errorf("zip entries = %v, want only manifest.json", got)
		}
		manifest := readManifestEntry(t, got)
		if manifest.Counts.Total != 1 || manifest.Counts.Included != 0 || manifest.Counts.Skipped != 1 {
			t.Errorf("manifest counts = %+v, want total=1 included=0 skipped=1", manifest.Counts)
		}
	})

	t.Run("failed S3 fetch is skipped in a valid zip", func(t *testing.T) {
		failM := newViewTestModule(logger, &stubResultsStore{
			getArtifactsForSummariesFn: func(_ []int64) (map[int64][]*results.ScreentestRunArtifact, error) {
				return map[int64][]*results.ScreentestRunArtifact{99: {artifactA, failingArtifact}}, nil
			},
		}, provider)
		w := prepareAndDownloadArchive(t, failM, "99", "")
		if w.Code != http.StatusOK {
			t.Fatalf("got %d, want %d: %s", w.Code, http.StatusOK, w.Body.String())
		}
		got := readZipEntries(t, w.Body.Bytes())
		want := map[string]string{"result-10/1-a.log": "a.log", "manifest.json": got["manifest.json"]}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("zip entries = %v, want %v", got, want)
		}
		manifest := readManifestEntry(t, got)
		if manifest.Counts.Total != 2 || manifest.Counts.Included != 1 || manifest.Counts.Skipped != 1 {
			t.Errorf("manifest counts = %+v, want total=2 included=1 skipped=1", manifest.Counts)
		}
		if len(manifest.Skipped) != 1 || manifest.Skipped[0].Name != "missing.log" || manifest.Skipped[0].Reason != "fetch_failed" {
			t.Errorf("skipped manifest entries = %+v, want missing.log skipped for fetch_failed", manifest.Skipped)
		}
	})

	t.Run("duplicate names are disambiguated by artifact ID", func(t *testing.T) {
		duplicateA := artifactWithLocation("screenshot.png", "s3://bucket/screenshot-a.png")
		duplicateA.ID = 6
		duplicateA.SummaryID = 99
		duplicateA.ResultID = &rid1
		duplicateB := artifactWithLocation("screenshot.png", "s3://bucket/screenshot-b.png")
		duplicateB.ID = 7
		duplicateB.SummaryID = 99
		duplicateB.ResultID = &rid1
		dupM := newViewTestModule(logger, &stubResultsStore{
			getArtifactsForSummariesFn: func(_ []int64) (map[int64][]*results.ScreentestRunArtifact, error) {
				return map[int64][]*results.ScreentestRunArtifact{99: {duplicateA, duplicateB}}, nil
			},
		}, provider)
		w := prepareAndDownloadArchive(t, dupM, "99", "")
		if w.Code != http.StatusOK {
			t.Fatalf("got %d, want %d: %s", w.Code, http.StatusOK, w.Body.String())
		}
		got := readZipEntries(t, w.Body.Bytes())
		want := map[string]string{
			"result-10/6-screenshot.png": "screenshot-a.png",
			"result-10/7-screenshot.png": "screenshot-b.png",
			"manifest.json":              got["manifest.json"],
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("zip entries = %v, want %v", got, want)
		}
	})

	t.Run("missing summary ID returns 404", func(t *testing.T) {
		missingM := newViewTestModule(logger, &stubResultsStore{
			getArtifactsForSummariesFn: func(_ []int64) (map[int64][]*results.ScreentestRunArtifact, error) {
				return map[int64][]*results.ScreentestRunArtifact{}, nil
			},
		}, provider)
		prepReq := httptest.NewRequest("POST", "/screen-test/results/42/run-artifacts/archive", nil)
		prepReq.SetPathValue("summaryID", "42")
		prepW := httptest.NewRecorder()
		missingM.handlePrepareArtifactsArchive(prepW, prepReq)
		if prepW.Code != http.StatusNotFound {
			t.Fatalf("got %d, want 404", prepW.Code)
		}
	})

	t.Run("unknown archive ID returns 404", func(t *testing.T) {
		r := httptest.NewRequest("GET", "/screen-test/results/99/run-artifacts/archive/nonexistent", nil)
		r.SetPathValue("archiveID", "nonexistent")
		w := httptest.NewRecorder()
		m.handleDownloadArtifactsArchive(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("got %d, want 404", w.Code)
		}
	})

	t.Run("supports range requests for resumable download", func(t *testing.T) {
		prepReq := httptest.NewRequest("POST", "/screen-test/results/99/run-artifacts/archive", nil)
		prepReq.SetPathValue("summaryID", "99")
		prepW := httptest.NewRecorder()
		m.handlePrepareArtifactsArchive(prepW, prepReq)
		if prepW.Code != http.StatusCreated {
			t.Fatalf("prepare: status = %d, want %d: %s", prepW.Code, http.StatusCreated, prepW.Body.String())
		}
		var prepResp struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(prepW.Body.Bytes(), &prepResp); err != nil {
			t.Fatalf("failed to parse prepare response: %v", err)
		}

		// Full download to get the reference bytes.
		fullReq := httptest.NewRequest("GET", "/screen-test/results/99/run-artifacts/archive/"+prepResp.ID, nil)
		fullReq.SetPathValue("archiveID", prepResp.ID)
		fullW := httptest.NewRecorder()
		m.handleDownloadArtifactsArchive(fullW, fullReq)
		if fullW.Code != http.StatusOK {
			t.Fatalf("full download: status = %d, want 200", fullW.Code)
		}
		fullBytes := fullW.Body.Bytes()
		if fullW.Header().Get("Accept-Ranges") != "bytes" {
			t.Errorf("Accept-Ranges = %q, want bytes", fullW.Header().Get("Accept-Ranges"))
		}

		// Range request: mid-file slice to prove seeking is correct, not just byte count.
		const rangeStart, rangeEnd = 10, 29
		dlReq := httptest.NewRequest("GET", "/screen-test/results/99/run-artifacts/archive/"+prepResp.ID, nil)
		dlReq.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", rangeStart, rangeEnd))
		dlReq.SetPathValue("archiveID", prepResp.ID)
		dlW := httptest.NewRecorder()
		m.handleDownloadArtifactsArchive(dlW, dlReq)
		if dlW.Code != http.StatusPartialContent {
			t.Fatalf("range request: status = %d, want 206", dlW.Code)
		}
		wantRange := fmt.Sprintf("bytes %d-%d/%d", rangeStart, rangeEnd, len(fullBytes))
		if got := dlW.Header().Get("Content-Range"); got != wantRange {
			t.Errorf("Content-Range = %q, want %q", got, wantRange)
		}
		if got, want := dlW.Body.Bytes(), fullBytes[rangeStart:rangeEnd+1]; !bytes.Equal(got, want) {
			t.Errorf("range body mismatch: got %d bytes, want %d; first bytes got=%v want=%v",
				len(got), len(want), got[:min(4, len(got))], want[:min(4, len(want))])
		}
	})
}

func TestArchiveScopeFromRequest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		query        string
		wantResultID *int64
		wantRunLevel bool
		wantErr      bool
	}{
		{name: "no params", query: ""},
		{name: "resultID", query: "resultID=10", wantResultID: func() *int64 { v := int64(10); return &v }()},
		{name: "runLevel", query: "runLevel=1", wantRunLevel: true},
		{name: "resultID and runLevel are mutually exclusive", query: "resultID=10&runLevel=1", wantErr: true},
		{name: "resultID non-numeric", query: "resultID=abc", wantErr: true},
		{name: "resultID zero", query: "resultID=0", wantErr: true},
		{name: "resultID negative", query: "resultID=-5", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/archive?"+tt.query, nil)
			resultID, runLevel, err := parseArchiveQueryParams(r)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if tt.wantResultID == nil && resultID != nil {
				t.Errorf("resultID = %v, want nil", *resultID)
			}
			if tt.wantResultID != nil && (resultID == nil || *resultID != *tt.wantResultID) {
				t.Errorf("resultID = %v, want %v", resultID, tt.wantResultID)
			}
			if runLevel != tt.wantRunLevel {
				t.Errorf("runLevel = %v, want %v", runLevel, tt.wantRunLevel)
			}
		})
	}
}

func TestStageArtifactsForArchiveSkipsCanceledFetches(t *testing.T) {
	t.Parallel()
	logger := slogt.New(t)
	artifact := artifactWithLocation("timeout.log", "s3://bucket/timeout.log")
	artifact.ID = 1
	artifact.SummaryID = 99
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	m := newViewTestModule(logger, &stubResultsStore{}, &stubPresignedURLProvider{})
	staged, skipped := m.stageArtifactsForArchive(ctx, []*results.ScreentestRunArtifact{artifact})
	if len(staged) != 0 {
		t.Fatalf("staged artifacts = %d, want 0", len(staged))
	}
	if len(skipped) != 1 || skipped[0].Artifact != artifact || skipped[0].Reason != "fetch_failed" {
		t.Fatalf("skipped artifacts = %+v, want artifact skipped for fetch_failed", skipped)
	}
}

func readZipEntries(t *testing.T, body []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("failed to read zip: %v", err)
	}
	got := map[string]string{}
	for _, file := range zr.File {
		rc, err := file.Open()
		if err != nil {
			t.Fatalf("failed to open zip entry %q: %v", file.Name, err)
		}
		content, err := io.ReadAll(rc)
		if closeErr := rc.Close(); closeErr != nil {
			t.Fatalf("failed to close zip entry %q: %v", file.Name, closeErr)
		}
		if err != nil {
			t.Fatalf("failed to read zip entry %q: %v", file.Name, err)
		}
		got[file.Name] = string(content)
	}
	return got
}

func readManifestEntry(t *testing.T, entries map[string]string) artifactArchiveManifest {
	t.Helper()
	raw, ok := entries["manifest.json"]
	if !ok {
		t.Fatal("manifest.json missing from archive")
	}
	var manifest artifactArchiveManifest
	if err := json.Unmarshal([]byte(raw), &manifest); err != nil {
		t.Fatalf("failed to unmarshal manifest.json: %v", err)
	}
	return manifest
}

func manifestNames(entries []artifactArchiveManifestEntry) []string {
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name
	}
	return names
}

func TestInlineContentTypeForName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"json", "result.json", "application/json"},
		{"json uppercase ext", "RESULT.JSON", "application/json"},
		{"yaml", "config.yaml", "application/yaml"},
		{"yml", "config.yml", "application/yaml"},
		{"csv", "metrics.csv", "text/csv; charset=utf-8"},
		{"txt falls through to default", "log.txt", "text/plain; charset=utf-8"},
		{"html downgrades to text/plain", "evil.html", "text/plain; charset=utf-8"},
		{"svg downgrades to text/plain", "evil.svg", "text/plain; charset=utf-8"},
		{"no extension", "README", "text/plain; charset=utf-8"},
		{"empty name", "", "text/plain; charset=utf-8"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := inlineContentTypeForName(tt.in); got != tt.want {
				t.Errorf("inlineContentTypeForName(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestHandleRunArtifactView(t *testing.T) {
	t.Parallel()
	logger := slogt.New(t)

	t.Run("no presigned URL provider returns 503", func(t *testing.T) {
		m := &Module{logger: logger, resultsStore: &stubResultsStore{}}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/1/view", nil)
		r.SetPathValue("artifactID", "1")
		m.handleRunArtifactView(w, r)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("got %d, want %d", w.Code, http.StatusServiceUnavailable)
		}
	})

	t.Run("no results store returns 503", func(t *testing.T) {
		m := &Module{logger: logger, presignedURLProvider: &stubPresignedURLProvider{}}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/1/view", nil)
		r.SetPathValue("artifactID", "1")
		m.handleRunArtifactView(w, r)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("got %d, want %d", w.Code, http.StatusServiceUnavailable)
		}
	})

	t.Run("invalid artifact ID returns 400", func(t *testing.T) {
		m := &Module{
			logger:               logger,
			resultsStore:         &stubResultsStore{},
			presignedURLProvider: &stubPresignedURLProvider{},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/0/view", nil)
		r.SetPathValue("artifactID", "0")
		m.handleRunArtifactView(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("got %d, want %d", w.Code, http.StatusBadRequest)
		}
	})

	t.Run("artifact not found returns 404", func(t *testing.T) {
		m := &Module{
			logger: logger,
			resultsStore: &stubResultsStore{
				getArtifactFn: func(_ int64) (*results.ScreentestRunArtifact, error) {
					return nil, fmt.Errorf("artifact_id 99: %w", results.ErrArtifactNotFound)
				},
			},
			presignedURLProvider: &stubPresignedURLProvider{},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/99/view", nil)
		r.SetPathValue("artifactID", "99")
		m.handleRunArtifactView(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("got %d, want %d", w.Code, http.StatusNotFound)
		}
	})

	t.Run("store error returns 500", func(t *testing.T) {
		m := &Module{
			logger: logger,
			resultsStore: &stubResultsStore{
				getArtifactFn: func(_ int64) (*results.ScreentestRunArtifact, error) {
					return nil, fmt.Errorf("connection refused")
				},
			},
			presignedURLProvider: &stubPresignedURLProvider{},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/1/view", nil)
		r.SetPathValue("artifactID", "1")
		m.handleRunArtifactView(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("got %d, want %d", w.Code, http.StatusInternalServerError)
		}
	})

	t.Run("non-S3 location returns 404", func(t *testing.T) {
		m := &Module{
			logger: logger,
			resultsStore: &stubResultsStore{
				getArtifactFn: func(_ int64) (*results.ScreentestRunArtifact, error) {
					return artifactWithLocation("result.json", "/shared/example/runs/run123/result.json"), nil
				},
			},
			presignedURLProvider: &stubPresignedURLProvider{},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/1/view", nil)
		r.SetPathValue("artifactID", "1")
		m.handleRunArtifactView(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("got %d, want %d", w.Code, http.StatusNotFound)
		}
	})

	t.Run("upstream non-2xx returns 502", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		}))
		defer upstream.Close()
		m := newViewTestModule(logger,
			&stubResultsStore{
				getArtifactFn: func(_ int64) (*results.ScreentestRunArtifact, error) {
					return artifactWithLocation("result.json", "s3://my-bucket/prefix/result.json"), nil
				},
			},
			&stubPresignedURLProvider{url: upstream.URL},
		)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/1/view", nil)
		r.SetPathValue("artifactID", "1")
		m.handleRunArtifactView(w, r)
		if w.Code != http.StatusBadGateway {
			t.Errorf("got %d, want %d", w.Code, http.StatusBadGateway)
		}
	})

	t.Run("json artifact streams inline with correct headers", func(t *testing.T) {
		body := `{"hello":"world"}`
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			fmt.Fprint(w, body)
		}))
		defer upstream.Close()
		m := newViewTestModule(logger,
			&stubResultsStore{
				getArtifactFn: func(_ int64) (*results.ScreentestRunArtifact, error) {
					return artifactWithLocation("result.json", "s3://my-bucket/prefix/result.json"), nil
				},
			},
			&stubPresignedURLProvider{url: upstream.URL},
		)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/1/view", nil)
		r.SetPathValue("artifactID", "1")
		m.handleRunArtifactView(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
		}
		if got := w.Header().Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q, want %q", got, "application/json")
		}
		if got := w.Header().Get("Content-Disposition"); !strings.Contains(got, "inline") || !strings.Contains(got, "result.json") {
			t.Errorf("Content-Disposition = %q, want inline with filename=result.json", got)
		}
		if got := w.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
		}
		if got := w.Header().Get("Content-Security-Policy"); got != "default-src 'none'" {
			t.Errorf("Content-Security-Policy = %q, want default-src 'none'", got)
		}
		if got := w.Body.String(); got != body {
			t.Errorf("body = %q, want %q", got, body)
		}
	})

	t.Run("non-allowlisted extension downgrades to text/plain", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, "<html><script>alert(1)</script></html>")
		}))
		defer upstream.Close()
		m := newViewTestModule(logger,
			&stubResultsStore{
				getArtifactFn: func(_ int64) (*results.ScreentestRunArtifact, error) {
					return artifactWithLocation("evil.html", "s3://my-bucket/prefix/evil.html"), nil
				},
			},
			&stubPresignedURLProvider{url: upstream.URL},
		)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/1/view", nil)
		r.SetPathValue("artifactID", "1")
		m.handleRunArtifactView(w, r)
		if got := w.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
			t.Errorf("Content-Type = %q, want %q", got, "text/plain; charset=utf-8")
		}
	})

	t.Run("forwards SignedHeader from presigner to upstream", func(t *testing.T) {
		var captured http.Header
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured = r.Header.Clone()
			fmt.Fprint(w, "{}")
		}))
		defer upstream.Close()
		m := newViewTestModule(logger,
			&stubResultsStore{
				getArtifactFn: func(_ int64) (*results.ScreentestRunArtifact, error) {
					return artifactWithLocation("result.json", "s3://my-bucket/prefix/result.json"), nil
				},
			},
			&stubPresignedURLProvider{
				url:    upstream.URL,
				header: http.Header{"X-Amz-Server-Side-Encryption-Customer-Algorithm": []string{"AES256"}},
			},
		)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/1/view", nil)
		r.SetPathValue("artifactID", "1")
		m.handleRunArtifactView(w, r)
		if got := captured.Get("X-Amz-Server-Side-Encryption-Customer-Algorithm"); got != "AES256" {
			t.Errorf("upstream header = %q, want AES256 forwarded from presigner", got)
		}
	})

	t.Run("filename with control chars is RFC 5987 encoded", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{}`)
		}))
		defer upstream.Close()
		m := newViewTestModule(logger,
			&stubResultsStore{
				getArtifactFn: func(_ int64) (*results.ScreentestRunArtifact, error) {
					return artifactWithLocation("bad\nname.json", "s3://my-bucket/prefix/bad.json"), nil
				},
			},
			&stubPresignedURLProvider{url: upstream.URL},
		)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/run-artifacts/1/view", nil)
		r.SetPathValue("artifactID", "1")
		m.handleRunArtifactView(w, r)
		got := w.Header().Get("Content-Disposition")
		if !strings.Contains(got, "filename*=utf-8''") || strings.Contains(got, "\n") {
			t.Errorf("Content-Disposition = %q, want RFC 5987 encoded with no raw newline", got)
		}
	})
}

func TestHandleArtifactView(t *testing.T) {
	t.Parallel()
	logger := slogt.New(t)

	t.Run("no presigned URL provider returns 503", func(t *testing.T) {
		m := &Module{logger: logger, resultsStore: &stubResultsStore{}}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/results/1/artifacts/view", nil)
		r.SetPathValue("resultID", "1")
		m.handleArtifactView(w, r)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("got %d, want %d", w.Code, http.StatusServiceUnavailable)
		}
	})

	t.Run("invalid result ID returns 400", func(t *testing.T) {
		m := &Module{
			logger:               logger,
			resultsStore:         &stubResultsStore{},
			presignedURLProvider: &stubPresignedURLProvider{},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/results/0/artifacts/view", nil)
		r.SetPathValue("resultID", "0")
		m.handleArtifactView(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("got %d, want %d", w.Code, http.StatusBadRequest)
		}
	})

	t.Run("result not found returns 404", func(t *testing.T) {
		m := &Module{
			logger: logger,
			resultsStore: &stubResultsStore{
				getArtifactPathFn: func(_ int64) (string, error) {
					return "", fmt.Errorf("result_id 99: %w", results.ErrResultNotFound)
				},
			},
			presignedURLProvider: &stubPresignedURLProvider{},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/results/99/artifacts/view", nil)
		r.SetPathValue("resultID", "99")
		m.handleArtifactView(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("got %d, want %d", w.Code, http.StatusNotFound)
		}
	})

	t.Run("empty artifact path returns 404", func(t *testing.T) {
		m := &Module{
			logger: logger,
			resultsStore: &stubResultsStore{
				getArtifactPathFn: func(_ int64) (string, error) { return "", nil },
			},
			presignedURLProvider: &stubPresignedURLProvider{},
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/results/1/artifacts/view", nil)
		r.SetPathValue("resultID", "1")
		m.handleArtifactView(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("got %d, want %d", w.Code, http.StatusNotFound)
		}
	})

	t.Run("relative v1 artifact path streams inline", func(t *testing.T) {
		// SNST (schema 1.0.x) artifact paths are relative object keys, not
		// s3:// URIs; the handler must resolve them against the default bucket.
		body := `{"ok":true}`
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, body)
		}))
		defer upstream.Close()
		m := newViewTestModule(logger,
			&stubResultsStore{
				getArtifactPathFn: func(_ int64) (string, error) {
					return "artifacts/logs-healthcheck/results.json", nil
				},
			},
			&stubPresignedURLProvider{url: upstream.URL},
		)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/results/1/artifacts/view", nil)
		r.SetPathValue("resultID", "1")
		m.handleArtifactView(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
		}
		if got := w.Body.String(); got != body {
			t.Errorf("body = %q, want %q", got, body)
		}
	})

	t.Run("json artifact streams inline with correct headers", func(t *testing.T) {
		body := `{"hello":"world"}`
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			fmt.Fprint(w, body)
		}))
		defer upstream.Close()
		m := newViewTestModule(logger,
			&stubResultsStore{
				getArtifactPathFn: func(_ int64) (string, error) {
					return "s3://my-bucket/prefix/result.json", nil
				},
			},
			&stubPresignedURLProvider{url: upstream.URL},
		)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/screen-test/results/1/artifacts/view", nil)
		r.SetPathValue("resultID", "1")
		m.handleArtifactView(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
		}
		if got := w.Header().Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q, want %q", got, "application/json")
		}
		if got := w.Header().Get("Content-Disposition"); !strings.Contains(got, "inline") || !strings.Contains(got, "result.json") {
			t.Errorf("Content-Disposition = %q, want inline with filename=result.json", got)
		}
		if got := w.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
		}
		if got := w.Body.String(); got != body {
			t.Errorf("body = %q, want %q", got, body)
		}
	})
}

func TestHandleTestResults_RouteRegistered(t *testing.T) {
	logger := slogt.New(t)
	pool := dbtest.NewMaestroTestDB(t)
	m := &Module{logger: logger, pool: pool}
	m.SetResultsStore(results.NewStore(pool, nil))

	mux := http.NewServeMux()
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
	h := routertest.WithContext("test-dc", "#000", staticurl.NoopProvider(), mux)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/screen-test/test-results", nil)
	h.ServeHTTP(rec, req)

	if rec.Code == http.StatusNotFound {
		t.Fatalf("GET /screen-test/test-results returned 404; route not registered")
	}
}

func TestHandleTestResults_LegacyFailuresRedirect(t *testing.T) {
	logger := slogt.New(t)
	pool := dbtest.NewMaestroTestDB(t)
	m := &Module{logger: logger, pool: pool}

	mux := http.NewServeMux()
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
	h := routertest.WithContext("test-dc", "#000", staticurl.NoopProvider(), mux)

	tests := []struct {
		name         string
		path         string
		wantLocation string
	}{
		{
			name:         "bare path redirects",
			path:         "/screen-test/failures",
			wantLocation: "/screen-test/test-results",
		},
		{
			name:         "query params preserved",
			path:         "/screen-test/failures?filter_host_status=FAILED",
			wantLocation: "/screen-test/test-results?filter_host_status=FAILED",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest("GET", tt.path, nil)
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusMovedPermanently {
				t.Fatalf("GET %s: want 301, got %d", tt.path, rec.Code)
			}
			if loc := rec.Header().Get("Location"); loc != tt.wantLocation {
				t.Fatalf("Location: want %q, got %q", tt.wantLocation, loc)
			}
		})
	}
}

func TestHandleSingleNodeTestReport_CSVExport(t *testing.T) {
	now := time.Date(2026, 4, 7, 12, 0, 0, 0, time.UTC)
	end := now.Add(30 * time.Second)

	stub := &stubResultsStore{
		getScreenTestReportsFn: func(_ context.Context, _ *results.GetScreenTestReportsOptions) (*results.GetScreenTestReportsResult, error) {
			return &results.GetScreenTestReportsResult{
				Reports: []*results.ScreenTestResultReport{
					{
						ID:        1,
						Hostname:  "node-001",
						TestName:  "nccl_allreduce",
						Status:    "PASSED",
						StartTime: &now,
						EndTime:   &end,
					},
					{
						ID:       2,
						Hostname: "node-001",
						TestName: "gpu_burn",
						Status:   "FAILED",
					},
				},
			}, nil
		},
	}

	m := &Module{
		logger:       slogt.New(t),
		resultsStore: stub,
	}

	r := httptest.NewRequest("GET", "/screen-test/report/wf-123/node-001?format=csv", nil)
	r.SetPathValue("workflowID", "wf-123")
	r.SetPathValue("hostname", "node-001")
	w := httptest.NewRecorder()

	m.handleSingleNodeTestReport(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	contentType := w.Header().Get("Content-Type")
	if !strings.Contains(contentType, "text/csv") {
		t.Fatalf("expected text/csv Content-Type, got %s", contentType)
	}

	body := w.Body.String()
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if len(lines) < 3 {
		t.Fatalf("expected at least 3 CSV lines (header + 2 rows), got %d", len(lines))
	}

	header := lines[0]
	wantHeader := "#,Test Name,Test Status,Duration,Start Time,End Time"
	if header != wantHeader {
		t.Errorf("CSV header\n got: %s\nwant: %s", header, wantHeader)
	}

	if !strings.Contains(lines[1], "nccl_allreduce") {
		t.Errorf("expected first data row to contain nccl_allreduce, got: %s", lines[1])
	}
	if !strings.Contains(lines[1], "PASSED") {
		t.Errorf("expected first data row to contain PASSED, got: %s", lines[1])
	}
	if !strings.Contains(lines[2], "gpu_burn") {
		t.Errorf("expected second data row to contain gpu_burn, got: %s", lines[2])
	}
}

func TestDomainsSummaryReturns404WhenTopologyUnavailable(t *testing.T) {
	module := &Module{
		logger:           slogt.New(t),
		pool:             dbtest.NewMaestroTestDB(t),
		topologyProvider: &mockTopologyProvider{topology: &topology.Topology{}},
	}

	tests := []struct {
		name      string
		handler   http.HandlerFunc
		path      string
		available bool
		wantCode  int
	}{
		{"domains summary 404s without topology", module.handleDomainsSummary, "/screen-test/domains-summary", false, http.StatusNotFound},
		{"domains summary serves with topology", module.handleDomainsSummary, "/screen-test/domains-summary", true, http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// the page resolves its pipelines from the tenant's registry
			ctx := tenant.NewContext(context.Background(), &tenant.TenantContext{TopologyAvailable: tt.available, SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID}})
			req := httptest.NewRequest(http.MethodGet, tt.path, nil).WithContext(ctx)
			w := httptest.NewRecorder()

			tt.handler(w, req)

			if w.Code != tt.wantCode {
				t.Errorf("expected status %d, got %d", tt.wantCode, w.Code)
			}
		})
	}
}

// TestHandleTopologyTable covers the two rendering branches of the topology
// table handler: the happy path that builds the table and renders the
// topology-available template, and the empty-state branch that renders the
// "No Topology Available" card (HTTP 200) instead of returning a 404.
func TestHandleTopologyTable(t *testing.T) {
	module := &Module{
		logger:           slogt.New(t),
		pool:             dbtest.NewMaestroTestDB(t),
		topologyProvider: &mockTopologyProvider{topology: &topology.Topology{}},
	}

	tests := []struct {
		name             string
		available        bool
		wantBodyContains string
	}{
		{
			name:             "renders topology table when available",
			available:        true,
			wantBodyContains: `id="table-content-screentest-topology-table"`,
		},
		{
			name:             "renders no-topology card when unavailable",
			available:        false,
			wantBodyContains: "No Topology Available",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := tenant.NewContext(context.Background(), &tenant.TenantContext{TopologyAvailable: tt.available})
			req := httptest.NewRequest(http.MethodGet, "/screen-test/cluster-topology", nil).WithContext(ctx)
			w := httptest.NewRecorder()

			module.handleTopologyTable(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("expected status %d, got %d (body=%q)", http.StatusOK, w.Code, w.Body.String())
			}
			if body := w.Body.String(); !strings.Contains(body, tt.wantBodyContains) {
				t.Errorf("expected body to contain %q, got: %s", tt.wantBodyContains, body)
			}
		})
	}
}

func TestHandleTopologyTableHostnameMarkupIsText(t *testing.T) {
	hostname := `node-'><img src=x onerror=alert(1)>`
	module := &Module{
		logger: slogt.New(t),
		pool:   dbtest.NewMaestroTestDB(t),
		topologyProvider: &mockTopologyProvider{topology: &topology.Topology{
			Blocks: []*topology.Block{topology.NewBlock(0, "block-a", "node-a", []string{hostname})},
		}},
		nodeRegistryProvider: newMockNodeRegistryProvider().AddNode(TEST_CLUSTER_ID, hostname, "DCID001"),
	}
	ctx := tenant.NewContext(context.Background(), &tenant.TenantContext{TopologyAvailable: true})
	req := httptest.NewRequest(http.MethodGet, "/screen-test/cluster-topology", nil).WithContext(ctx)
	w := httptest.NewRecorder()

	module.handleTopologyTable(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d (body=%q)", http.StatusOK, w.Code, w.Body.String())
	}
	doc := parseReportHTML(t, w.Body.String())
	var charts []*html.Node
	for n := range doc.Descendants() {
		if n.Type == html.ElementNode && n.Data == "waffle-chart" {
			charts = append(charts, n)
		}
	}
	if len(charts) != 1 {
		t.Fatalf("expected one waffle-chart, got %d", len(charts))
	}
	var nodesJSON string
	for _, attr := range charts[0].Attr {
		switch attr.Key {
		case "nodes":
			nodesJSON = attr.Val
		case "tooltip-id", "cell-size", "cell-gap", "nve-layout":
		default:
			t.Errorf("hostname injected waffle-chart attribute %q", attr.Key)
		}
	}
	var nodes []WaffleNode
	if err := json.Unmarshal([]byte(nodesJSON), &nodes); err != nil {
		t.Fatalf("nodes attribute is not valid JSON: %v (%q)", err, nodesJSON)
	}
	if len(nodes) != 1 {
		t.Fatalf("expected one waffle node, got %d", len(nodes))
	}
	assertTooltipShowsHostname(t, nodes[0].TooltipContent, hostname)
}

func TestHandleClusterOverviewHostnameMarkupIsText(t *testing.T) {
	hostname := `node-<img src=x onerror=alert(1)>`
	module := &Module{
		logger:               slogt.New(t),
		pool:                 dbtest.NewMaestroTestDB(t),
		nodeRegistryProvider: newMockNodeRegistryProvider().AddNode(TEST_CLUSTER_ID, hostname, "DCID001"),
	}
	ctx := tenant.NewContext(context.Background(), &tenant.TenantContext{})
	req := httptest.NewRequest(http.MethodGet, "/screen-test/cluster-status", nil).WithContext(ctx)
	w := httptest.NewRecorder()

	module.handleClusterOverview(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d (body=%q)", http.StatusOK, w.Code, w.Body.String())
	}
	doc := parseReportHTML(t, w.Body.String())
	var nodesJSON string
	for n := range doc.Descendants() {
		if n.Type == html.ElementNode && n.Data == "script" && n.Parent.Data == "waffle-chart" && n.FirstChild != nil {
			nodesJSON = n.FirstChild.Data
		}
	}
	var nodes []WaffleNode
	if err := json.Unmarshal([]byte(nodesJSON), &nodes); err != nil {
		t.Fatalf("waffle-chart has no node JSON: %v (%q)", err, nodesJSON)
	}
	if len(nodes) != 1 {
		t.Fatalf("expected one waffle node, got %d", len(nodes))
	}
	assertTooltipShowsHostname(t, nodes[0].TooltipContent, hostname)
}

func assertTooltipShowsHostname(t *testing.T, tooltipContent, hostname string) {
	t.Helper()
	foundText := false
	for n := range parseReportHTML(t, tooltipContent).Descendants() {
		if n.Type == html.ElementNode && n.Data == "img" {
			t.Error("hostname injected an image element into the tooltip")
		}
		if n.Type == html.TextNode && n.Data == hostname {
			foundText = true
		}
	}
	if !foundText {
		t.Errorf("tooltip does not show the hostname as text: %q", tooltipContent)
	}
}

type compareStub struct {
	*stubResultsStore
	aggregates []results.MetricAggregate
	gotConfigs []results.ConfigPair
}

func (c *compareStub) GetMetricAggregatesForConfigs(_ context.Context, configs []results.ConfigPair) ([]results.MetricAggregate, error) {
	c.gotConfigs = configs
	return c.aggregates, nil
}

func TestHandleMetricCompareData_HappyPath(t *testing.T) {
	hw1 := "gb200"
	hw2 := "h100-8gpu"
	sw1 := "firmware-1.2.0"
	sw2 := "firmware-1.3.0"
	unit := "GB/s"
	stub := &compareStub{
		stubResultsStore: &stubResultsStore{},
		aggregates: []results.MetricAggregate{
			{TestName: "nccl_allreduce", MetricName: "busbw", HardwareConfig: &hw1, SoftwareConfig: &sw1, Mean: 11.0, StdDev: 1.0, SampleCount: 2, Unit: &unit},
			{TestName: "nccl_allreduce", MetricName: "busbw", HardwareConfig: &hw2, SoftwareConfig: &sw2, Mean: 21.0, StdDev: 1.0, SampleCount: 2, Unit: &unit},
		},
	}
	m := &Module{logger: slogt.New(t), resultsStore: stub}

	// Pass unsorted with a duplicate to exercise dedup + sort. Use config=hw:sw
	// query parameters. h100-8gpu sorts after gb200 alphabetically.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/metrics/compare?config=h100-8gpu:firmware-1.3.0&config=gb200:firmware-1.2.0&config=gb200:firmware-1.2.0", nil)
	m.handleMetricCompareData(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (body=%q)", rec.Code, rec.Body.String())
	}
	wantConfigs := []results.ConfigPair{
		{HardwareConfig: "gb200", SoftwareConfig: "firmware-1.2.0"},
		{HardwareConfig: "h100-8gpu", SoftwareConfig: "firmware-1.3.0"},
	}
	if !reflect.DeepEqual(stub.gotConfigs, wantConfigs) {
		t.Errorf("store got %+v, want %+v", stub.gotConfigs, wantConfigs)
	}

	var decoded []results.MetricAggregate
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if len(decoded) != 2 {
		t.Fatalf("expected 2 aggregates in body, got %d", len(decoded))
	}
	if decoded[0].SoftwareConfig == nil || *decoded[0].SoftwareConfig != sw1 {
		t.Errorf("decoded[0].SoftwareConfig = %v, want %v", decoded[0].SoftwareConfig, sw1)
	}

	// Verify the wire format uses snake_case JSON keys (json:"" tags on
	// MetricAggregate), so the React consumer can rely on stable
	// snake_case fields without a Go-PascalCase remapping layer.
	var raw []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode body as raw map: %v", err)
	}
	if _, ok := raw[0]["test_name"]; !ok {
		t.Errorf("expected snake_case key test_name in JSON payload, got %v", raw[0])
	}
	if _, ok := raw[0]["software_config"]; !ok {
		t.Errorf("expected snake_case key software_config in JSON payload, got %v", raw[0])
	}
}

func TestHandleMetricCompareData_EmptyResultIsArrayNotNull(t *testing.T) {
	// Store returns nil slice when no rows match. Without an explicit
	// init the handler would encode the nil to JSON `null`, breaking
	// consumers that iterate the response as an array.
	stub := &compareStub{
		stubResultsStore: &stubResultsStore{},
		// aggregates is left at zero-value (nil) on purpose.
	}
	m := &Module{logger: slogt.New(t), resultsStore: stub}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/metrics/compare?config=gb200:firmware-1.2.0&config=gb200:firmware-1.3.0", nil)
	m.handleMetricCompareData(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (body=%q)", rec.Code, rec.Body.String())
	}
	body := strings.TrimSpace(rec.Body.String())
	if body != "[]" {
		t.Errorf("expected empty JSON array, got %q", rec.Body.String())
	}

	// Round-trip decode to a non-nil empty slice. Catches a future
	// regression where the encoder is changed to emit a wrapping object
	// instead of an array.
	var decoded []results.MetricAggregate
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if decoded == nil {
		t.Errorf("expected non-nil empty slice after decode, got nil")
	}
	if len(decoded) != 0 {
		t.Errorf("expected len(decoded)=0, got %d", len(decoded))
	}
}

func TestHandleMetricCompareData_RejectsMalformedInputs(t *testing.T) {
	m := &Module{
		logger:       slogt.New(t),
		resultsStore: &stubResultsStore{},
	}

	tests := []struct {
		name     string
		url      string
		wantMsg  string
		wantCode int
	}{
		{
			name:     "no params",
			url:      "/api/v1/screen-test/metrics/compare",
			wantMsg:  "at least 2 configs",
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "one config",
			url:      "/api/v1/screen-test/metrics/compare?config=gb200:firmware-1.2.0",
			wantMsg:  "at least 2 configs",
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "same config twice",
			url:      "/api/v1/screen-test/metrics/compare?config=gb200:firmware-1.2.0&config=gb200:firmware-1.2.0",
			wantMsg:  "at least 2 configs",
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "missing colon",
			url:      "/api/v1/screen-test/metrics/compare?config=gb200firmware-1.2.0&config=gb200:firmware-1.3.0",
			wantMsg:  "form hw:sw",
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "empty hw side",
			url:      "/api/v1/screen-test/metrics/compare?config=:firmware-1.2.0&config=gb200:firmware-1.3.0",
			wantMsg:  "non-empty hw and sw",
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "empty sw side",
			url:      "/api/v1/screen-test/metrics/compare?config=gb200:&config=gb200:firmware-1.3.0",
			wantMsg:  "non-empty hw and sw",
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "both sides empty",
			url:      "/api/v1/screen-test/metrics/compare?config=:&config=gb200:firmware-1.2.0",
			wantMsg:  "non-empty hw and sw",
			wantCode: http.StatusBadRequest,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			m.handleMetricCompareData(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("expected %d for %q, got %d (body=%q)", tc.wantCode, tc.url, rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.wantMsg) {
				t.Errorf("expected body to contain %q, got %q", tc.wantMsg, rec.Body.String())
			}
		})
	}
}

func TestHandleMetricCompareData_RejectsOversized(t *testing.T) {
	m := &Module{
		logger:       slogt.New(t),
		resultsStore: &stubResultsStore{},
	}

	t.Run("ValueTooLong", func(t *testing.T) {
		// 129 chars exceeds the 128-char per-side cap.
		long := strings.Repeat("a", 129)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/metrics/compare?config="+long+":firmware-1.2.0&config=gb200:firmware-1.3.0", nil)
		m.handleMetricCompareData(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for over-length hw side, got %d (body=%q)", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "characters or fewer per side") {
			t.Errorf("expected length-cap message, got %q", rec.Body.String())
		}
	})

	t.Run("TooManyConfigs", func(t *testing.T) {
		// Build a URL with 51 distinct (hw, sw) tuples.
		parts := make([]string, 0, 51)
		for i := range 51 {
			parts = append(parts, fmt.Sprintf("config=gb200:fw-%d", i))
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/metrics/compare?"+strings.Join(parts, "&"), nil)
		m.handleMetricCompareData(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for too-many configs, got %d (body=%q)", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "at most 50") {
			t.Errorf("expected at-most-50 message, got %q", rec.Body.String())
		}
	})
}

func createTouchlessPipelineRunForUITest(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenantUUID uuid.UUID) *pipeline.PipelineRun {
	t.Helper()
	return createPipelineRunForUITest(t, ctx, pool, tenantUUID, pipeline.TouchlessPipelineScope())
}

func createPipelineRunForUITest(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenantUUID uuid.UUID, scope pipeline.PipelineScope) *pipeline.PipelineRun {
	t.Helper()

	var scriptWorkflowRunID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO script_workflow_runs (
			tenant_uuid, workflow_id, run_id, script_name, script_sha256,
			started_at, status, indexed_by_version
		)
		VALUES (@tenant_uuid, @workflow_id, @run_id, @script_name, 'sha', NOW(), 'COMPLETED', 1)
		RETURNING id
	`, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"workflow_id": "wf-" + scope.EntrypointName + "-" + tenantUUID.String(),
		"run_id":      "run-" + scope.EntrypointName + "-" + tenantUUID.String(),
		"script_name": scope.ScriptName,
	}).Scan(&scriptWorkflowRunID); err != nil {
		t.Fatalf("insert script_workflow_runs: %v", err)
	}

	run, err := pipeline.GetOrCreatePipelineRun(ctx, pool, pipeline.GetOrCreatePipelineRunArgs{
		ScriptWorkflowRunID: scriptWorkflowRunID,
		Scope:               scope,
	})
	if err != nil {
		t.Fatalf("GetOrCreatePipelineRun: %v", err)
	}
	return run
}

func applyTouchlessTransitionForUITest(
	t *testing.T,
	ctx context.Context,
	pool *pgxpool.Pool,
	pipelineRunID int64,
	nodeID string,
	transitionType pipeline.NodeTransitionType,
	currentPhase pipeline.PhaseType,
	phaseStatus pipeline.PhaseStatusType,
	nextStep pipeline.PhaseType,
) {
	t.Helper()

	applyTouchlessTransitionForUITestWithHostname(t, ctx, pool, pipelineRunID, nodeID, nodeID+"-host", transitionType, currentPhase, phaseStatus, nextStep)
}

func applyTouchlessTransitionForUITestWithHostname(
	t *testing.T,
	ctx context.Context,
	pool *pgxpool.Pool,
	pipelineRunID int64,
	nodeID string,
	hostname string,
	transitionType pipeline.NodeTransitionType,
	currentPhase pipeline.PhaseType,
	phaseStatus pipeline.PhaseStatusType,
	nextStep pipeline.PhaseType,
) {
	t.Helper()

	domainName := "domain-a"
	if _, _, err := pipeline.ApplyNodeTransition(ctx, pool, pipeline.NodeTransitionArgs{
		PipelineRunID:    pipelineRunID,
		DatacenterNodeID: nodeID,
		Hostname:         &hostname,
		DomainName:       &domainName,
		TransitionType:   transitionType,
		Phase:            currentPhase,
		ReasonCode:       pipeline.ReasonCodeNone,
	}, pipeline.NodeStateArgs{
		DatacenterNodeID:   nodeID,
		Hostname:           &hostname,
		DomainName:         &domainName,
		CurrentPhase:       currentPhase,
		CurrentPhaseStatus: phaseStatus,
		NextStep:           nextStep,
	}); err != nil {
		t.Fatalf("ApplyNodeTransition: %v", err)
	}
}

// touchlessTestSlurmClusterID is a fixed value for the slurm tables' cluster_id column;
// touchless pipeline reads never filter on it, so any value satisfies the FK chain.
const touchlessTestSlurmClusterID = "test-cluster"

// placeTouchlessNodesInSlurmReservation seeds the slurm_nodes/slurm_reservations/
// slurm_nodes_reservations rows GetPhaseActivityInfo's reservation-verified mode reads, via
// slurm.SetSlurmDB -- the same writer the real slurm sync workflow uses, so this goes through
// production code instead of hand-rolled SQL. SetSlurmDB is a full snapshot per cluster (it
// prunes any slurm_nodes_reservations row not touched by the call), so every node placed in a
// test must go through one call, not one call per node -- a second call would prune the first.
func placeTouchlessNodesInSlurmReservation(t *testing.T, ctx context.Context, pool *pgxpool.Pool, reservationName string, hostnames ...string) {
	t.Helper()
	now := time.Now()
	nodeRows := make([]slurm.NodeRowContent, len(hostnames))
	for i, hostname := range hostnames {
		nodeRows[i] = slurm.NodeRowContent{ClusterID: touchlessTestSlurmClusterID, NodeID: hostname, ScontrolState: []string{"IDLE"}, Reservations: []string{reservationName}}
	}
	if err := slurm.SetSlurmDB(ctx, pool, slurm.SlurmDBRowsContent{
		ClusterID: touchlessTestSlurmClusterID,
		ReservationRows: []slurm.ReservationRowContent{
			{ClusterID: touchlessTestSlurmClusterID, Name: reservationName, StartTime: now.Add(-time.Hour), EndTime: now.Add(24 * time.Hour)},
		},
		NodeRows: nodeRows,
	}); err != nil {
		t.Fatalf("SetSlurmDB: %v", err)
	}
}

// TestPrepareScreenTestStart verifies that module-specific start options remain
// separate from the tenant metadata added by the workflow executor.
func TestPrepareScreenTestStart(t *testing.T) {
	workflowID, opts := prepareScreenTestStart("", ScreenTestOptions{
		ScriptName:     "myscript.star",
		EntrypointName: "my_entry",
	}, "42")

	if opts.TaskQueue != core.ScriptWorkflowName {
		t.Errorf("TaskQueue = %q, want %q", opts.TaskQueue, core.ScriptWorkflowName)
	}
	if opts.ID != "" {
		t.Errorf("StartWorkflowOptions.ID = %q, want empty", opts.ID)
	}
	if got := opts.Memo[MemoKeyScriptID]; got != "42" {
		t.Errorf("memo script id = %v, want 42", got)
	}
	if _, ok := opts.Memo[tenantcontext.WorkflowMemoKeyTenantUUID]; ok {
		t.Error("tenant UUID memo must be owned by tenant workflow executor")
	}
	if _, ok := opts.Memo[tenantcontext.WorkflowMemoKeyTenantID]; ok {
		t.Error("tenant ID memo must be owned by tenant workflow executor")
	}
	if !strings.HasPrefix(workflowID, "screen-test-myscript.star-my_entry-") {
		t.Errorf("workflow ID = %q, want logical screen-test ID", workflowID)
	}
}

// TestAccordionEditAwaitsAVerdictOnlyWhenOneIsComing mirrors the SNST case on
// the accordion's own model path. Both surfaces render the same controls from
// the same builder, but only the SNST one drove the classification states, so a
// change to when Edit is withheld could go red on one surface and silently
// pass on the other.
func TestAccordionEditAwaitsAVerdictOnlyWhenOneIsComing(t *testing.T) {
	state := func(s string) *results.FailureClassification {
		return &results.FailureClassification{State: s, Source: ptr(results.ClassifierSourceRegex)}
	}
	cases := []struct {
		name     string
		class    *results.FailureClassification
		flags    classifierFlags
		wantEdit bool
	}{
		{"regex_unmatched with the agent on is a way-station", state(results.ClassificationStateRegexUnmatched), classifierFlags{classificationEnabled: true, agentEnabled: true}, false},
		{"regex_unmatched with the agent off is where the row rests", state(results.ClassificationStateRegexUnmatched), classifierFlags{classificationEnabled: true}, true},
		{"regex_unmatched with the pipeline off rests too, agent flag notwithstanding", state(results.ClassificationStateRegexUnmatched), classifierFlags{agentEnabled: true}, true},
		{"agent_running is pending whatever the flags say", state(results.ClassificationStateAgentRunning), classifierFlags{}, false},
		{"a terminal agent state is correctable", state(results.ClassificationStateAgentErrored), classifierFlags{classificationEnabled: true, agentEnabled: true}, true},
		{"no row yet with the pipeline on is still coming", nil, classifierFlags{classificationEnabled: true, regexEnabled: true}, false},
		{"no row yet with the pipeline off will never come", nil, classifierFlags{}, true},
		{"no row yet with regex off will never come", nil, classifierFlags{classificationEnabled: true, agentEnabled: true}, true},
		{"no row yet with the master off but regex on will never come", nil, classifierFlags{regexEnabled: true}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newFailureAnalysisView(newTestFailureAnalysis(
				&results.ScreentestTestFailure{ID: 7, ParsedFailure: parser.ParsedFailure{TestName: "multinccl"}},
				tc.class, "", tc.flags, true))
			html := string(correctionControls(a, true))
			if got := strings.Contains(html, `data-role="prism-edit"`); got != tc.wantEdit {
				t.Errorf("Edit rendered = %v, want %v\n%s", got, tc.wantEdit, html)
			}
		})
	}
}

// Compression must not hide the script and entrypoint names needed by the screentest UI.
func TestCompressedScriptMemo(t *testing.T) {
	want := strings.Repeat("script", 100)
	payload, err := temporalcodec.NewDataConverter(true).ToPayload(want)
	if err != nil {
		t.Fatal(err)
	}
	memo := &commonpb.Memo{Fields: map[string]*commonpb.Payload{
		MemoKeyScriptName:     payload,
		MemoKeyEntrypointName: payload,
	}}
	script, entrypoint := extractScriptAndEntrypointFromMemo(memo)
	if script != want || entrypoint != want {
		t.Fatal("compressed script memo differs")
	}
}
