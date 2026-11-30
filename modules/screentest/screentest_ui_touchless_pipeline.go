// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

const (
	touchlessPipelineSNSTMNSTReservation    = "oos_val_screentest_reservation"
	touchlessPipelineBreakfixReservation    = "oos_val_screentest_failed_reservation"
	touchlessPipelineUnhealthyReservation   = "oos_val_screentest_unhealthy_node_reservation"
	touchlessPipelineHealthyNodeReservation = "oos_val_screentest_healthy_node_reservation"
)

// TODO: revisit and remove once e2e touchless is refactored.
var touchlessPipelineMRSTWLSTReservationCandidates = []string{
	"oos_val_multirack_screentest_reservation",
	"oos_val_multirack_screen_reservation",
}

func (m *Module) resolveTouchlessMRSTWLSTReservation(ctx context.Context) string {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	for _, candidate := range touchlessPipelineMRSTWLSTReservationCandidates {
		var exists bool
		err := m.pool.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM slurm_reservations WHERE tenant_uuid = @tenant_uuid AND name = @name)
		`, pgx.NamedArgs{"tenant_uuid": tenantUUID, "name": candidate}).Scan(&exists)
		if err == nil && exists {
			return candidate
		}
	}
	return touchlessPipelineMRSTWLSTReservationCandidates[0]
}

// touchlessPhaseReservations is nil when no slurm provider is configured -- shared so both
// read paths verify live placement against the same mapping.
func (m *Module) touchlessPhaseReservations(ctx context.Context) pipeline.PhaseReservations {
	if m.slurmProvider == nil {
		return nil
	}
	mrstWLSTReservation := m.resolveTouchlessMRSTWLSTReservation(ctx)
	return pipeline.PhaseReservations{
		pipeline.PhaseSNST: touchlessPipelineSNSTMNSTReservation,
		pipeline.PhaseMNST: touchlessPipelineSNSTMNSTReservation,
		pipeline.PhaseMRST: mrstWLSTReservation,
		pipeline.PhaseWLST: mrstWLSTReservation,
	}
}

func (m *Module) handleTouchlessPipelineOverview(w http.ResponseWriter, r *http.Request) {
	stats, err := pipeline.GetPipelineOverviewStats(r.Context(), m.pool, pipeline.GetPipelineOverviewStatsArgs{
		Scope:        pipeline.TouchlessPipelineScope(),
		Now:          time.Now().UTC(),
		Reservations: m.touchlessPhaseReservations(r.Context()),
	})
	if err != nil {
		m.logger.Error("get pipeline overview stats", "err", err)
		http.Error(w, "failed to fetch overview stats", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(stats); err != nil {
		m.logger.Error("encode touchless pipeline overview response", "err", err)
	}
}

func (m *Module) handleTouchlessPipelineGraph(w http.ResponseWriter, r *http.Request) {
	htmlutil.RenderTemplate(r.Context(), templateFS, "templates/screen_test_touchless_pipeline.html", w, htmlutil.MapPage{
		"Title": "Touchless Pipeline",
	})
}

type touchlessPipelineStateSummaryResponse struct {
	Pipeline       string                    `json:"pipeline"`
	PipelineName   string                    `json:"pipelineName"` // registry name the log links select, or the log lands on the first registered
	Phases         []touchlessPhaseNode      `json:"phases"`
	Edges          []touchlessPhaseEdge      `json:"edges"`
	Handoffs       []touchlessHandoffNode    `json:"handoffs"`
	PhaseMetrics   []touchlessPhaseMetrics   `json:"phaseMetrics"`
	HandoffMetrics []touchlessHandoffMetrics `json:"handoffMetrics"`
	UpdatedAt      string                    `json:"updatedAt"`
}

type touchlessPhaseNode struct {
	ID              string `json:"id"`
	Label           string `json:"label"`
	ReservationName string `json:"reservationName,omitempty"`
	Order           int    `json:"order"`
}

type touchlessPhaseEdge struct {
	ID           string `json:"id"`
	FromPhaseID  string `json:"fromPhaseId"`
	ToPhaseID    string `json:"toPhaseId"`
	Relationship string `json:"relationship"`
}

type touchlessHandoffNode struct {
	ID              string `json:"id"`
	Label           string `json:"label"`
	Kind            string `json:"kind"`
	ReservationName string `json:"reservationName,omitempty"`
	SourceID        string `json:"sourceId,omitempty"`
	TargetID        string `json:"targetId,omitempty"`
}

type touchlessPhaseMetrics struct {
	PhaseID           string   `json:"phaseId"`
	AvgRunningSeconds float64  `json:"avgRunningSeconds"`
	ReadyNodeIds      []string `json:"readyNodeIds"`
	RunningNodeIds    []string `json:"runningNodeIds"`
	FailedNodeIds     []string `json:"failedNodeIds"`
	ErroredNodeIds    []string `json:"erroredNodeIds"`
	SkippedNodeIds    []string `json:"skippedNodeIds"`
}

type touchlessHandoffMetrics struct {
	HandoffID string   `json:"handoffId"`
	Count     int64    `json:"count"`
	NodeIds   []string `json:"nodeIds"`
}

type touchlessPipelineNodeRef struct {
	hostname         string
	datacenterNodeID string
}

// transitionToHandoffID maps DB transition types to the handoff IDs used in the frontend topology.
var transitionToHandoffID = map[pipeline.NodeTransitionType]string{
	pipeline.NodeTransitionRoutedToBreakfix:  "breakfix",
	pipeline.NodeTransitionRoutedToUnhealthy: "unhealthy",
	pipeline.NodeTransitionMovedToHealthy:    "healthy",
}

func (m *Module) touchlessPipelineTopology(ctx context.Context) (string, []touchlessPhaseNode, []touchlessPhaseEdge, []touchlessHandoffNode) {
	// With no slurm module loaded there are no reservations backing the buckets,
	// so blank the labels and let the cards show plain bucket names. Blanking
	// the breakfix TargetID also drops its return arrow from the graph.
	reservation := func(name string) string {
		if m.slurmProvider == nil {
			return ""
		}
		return name
	}
	mrstWLSTReservation := ""
	if m.slurmProvider != nil {
		mrstWLSTReservation = m.resolveTouchlessMRSTWLSTReservation(ctx)
	}
	return "touchless",
		[]touchlessPhaseNode{
			{ID: "SNST", Label: "SNST", ReservationName: reservation(touchlessPipelineSNSTMNSTReservation), Order: 1},
			{ID: "MNST", Label: "MNST", ReservationName: reservation(touchlessPipelineSNSTMNSTReservation), Order: 2},
			{ID: "MRST", Label: "MRST", ReservationName: mrstWLSTReservation, Order: 3},
			{ID: "WLST", Label: "WLST", ReservationName: mrstWLSTReservation, Order: 4},
		},
		[]touchlessPhaseEdge{
			{ID: "SNST-MNST", FromPhaseID: "SNST", ToPhaseID: "MNST", Relationship: "SAME_RESERVATION"},
			{ID: "MNST-MRST", FromPhaseID: "MNST", ToPhaseID: "MRST", Relationship: "PHYSICAL_MOVE"},
			{ID: "MRST-WLST", FromPhaseID: "MRST", ToPhaseID: "WLST", Relationship: "SAME_RESERVATION"},
		},
		[]touchlessHandoffNode{
			{ID: "breakfix", Label: "Breakfix", Kind: "BREAKFIX", ReservationName: reservation(touchlessPipelineBreakfixReservation), SourceID: "SNST-MNST", TargetID: reservation(touchlessPipelineSNSTMNSTReservation)},
			{ID: "unhealthy", Label: "Unhealthy", Kind: "UNHEALTHY", ReservationName: reservation(touchlessPipelineUnhealthyReservation)},
			{ID: "healthy", Label: "Healthy", Kind: "HEALTHY", ReservationName: reservation(touchlessPipelineHealthyNodeReservation)},
		}
}

func (m *Module) handleTouchlessPipelineStateSummary(w http.ResponseWriter, r *http.Request) {
	scope := pipeline.TouchlessPipelineScope()

	phaseInfo, err := pipeline.GetPhaseActivityInfo(r.Context(), m.pool, scope, m.touchlessPhaseReservations(r.Context()))
	if err != nil {
		m.logger.Error("get phase activity info", "err", err)
		http.Error(w, "failed to fetch phase metrics", http.StatusInternalServerError)
		return
	}

	var handoffInfo []pipeline.HandoffStateInfo
	if m.slurmProvider != nil {
		handoffs := pipeline.HandoffReservations{
			Breakfix:  touchlessPipelineBreakfixReservation,
			Unhealthy: touchlessPipelineUnhealthyReservation,
			Healthy:   touchlessPipelineHealthyNodeReservation,
		}
		handoffInfo, err = pipeline.GetHandoffStateInfoBySlurmReservation(r.Context(), m.pool, scope, handoffs)
	} else {
		handoffInfo, err = pipeline.GetHandoffStateInfoByTransitionType(r.Context(), m.pool, scope)
	}
	if err != nil {
		m.logger.Error("get handoff state info", "err", err)
		http.Error(w, "failed to fetch handoff metrics", http.StatusInternalServerError)
		return
	}

	nodeRefs, err := collectTouchlessPipelineNodeRefs(phaseInfo, handoffInfo)
	if err != nil {
		m.logger.Error("collect touchless pipeline node refs", "err", err)
		http.Error(w, "failed to fetch pipeline metrics", http.StatusInternalServerError)
		return
	}
	liveNodeRefs, err := m.liveTouchlessPipelineNodeRefs(r.Context(), nodeRefs)
	if err != nil {
		m.logger.Error("filter touchless pipeline live inventory", "err", err)
		http.Error(w, "failed to fetch live inventory", http.StatusInternalServerError)
		return
	}

	phaseMetrics := make([]touchlessPhaseMetrics, 0, len(phaseInfo))
	for _, c := range phaseInfo {
		readyNodeIDs, err := filterTouchlessHostnamesByLiveInventory(c.ReadyHostnames, c.ReadyDatacenterNodeIDs, liveNodeRefs)
		if err != nil {
			m.logger.Error("filter touchless ready node IDs", "phase", c.Phase, "err", err)
			http.Error(w, "failed to filter phase metrics", http.StatusInternalServerError)
			return
		}
		runningNodeIDs, err := filterTouchlessHostnamesByLiveInventory(c.RunningHostnames, c.RunningDatacenterNodeIDs, liveNodeRefs)
		if err != nil {
			m.logger.Error("filter touchless running node IDs", "phase", c.Phase, "err", err)
			http.Error(w, "failed to filter phase metrics", http.StatusInternalServerError)
			return
		}
		failedNodeIDs, err := filterTouchlessHostnamesByLiveInventory(c.FailedHostnames, c.FailedDatacenterNodeIDs, liveNodeRefs)
		if err != nil {
			m.logger.Error("filter touchless failed node IDs", "phase", c.Phase, "err", err)
			http.Error(w, "failed to filter phase metrics", http.StatusInternalServerError)
			return
		}
		erroredNodeIDs, err := filterTouchlessHostnamesByLiveInventory(c.ErroredHostnames, c.ErroredDatacenterNodeIDs, liveNodeRefs)
		if err != nil {
			m.logger.Error("filter touchless errored node IDs", "phase", c.Phase, "err", err)
			http.Error(w, "failed to filter phase metrics", http.StatusInternalServerError)
			return
		}
		skippedNodeIDs, err := filterTouchlessHostnamesByLiveInventory(c.SkippedHostnames, c.SkippedDatacenterNodeIDs, liveNodeRefs)
		if err != nil {
			m.logger.Error("filter touchless skipped node IDs", "phase", c.Phase, "err", err)
			http.Error(w, "failed to filter phase metrics", http.StatusInternalServerError)
			return
		}
		avgRunningSeconds := c.AvgRunningSeconds
		if len(runningNodeIDs) == 0 {
			avgRunningSeconds = 0
		}
		phaseMetrics = append(phaseMetrics, touchlessPhaseMetrics{
			PhaseID:           string(c.Phase),
			AvgRunningSeconds: avgRunningSeconds,
			ReadyNodeIds:      readyNodeIDs,
			RunningNodeIds:    runningNodeIDs,
			FailedNodeIds:     failedNodeIDs,
			ErroredNodeIds:    erroredNodeIDs,
			SkippedNodeIds:    skippedNodeIDs,
		})
	}

	handoffMetrics := make([]touchlessHandoffMetrics, 0, len(handoffInfo))
	for _, info := range handoffInfo {
		handoffID, ok := transitionToHandoffID[info.TransitionType]
		if !ok {
			continue
		}
		hostnames, err := filterTouchlessHostnamesByLiveInventory(info.Hostnames, info.DatacenterNodeIDs, liveNodeRefs)
		if err != nil {
			m.logger.Error("filter touchless handoff node IDs", "transition_type", info.TransitionType, "err", err)
			http.Error(w, "failed to filter handoff metrics", http.StatusInternalServerError)
			return
		}
		handoffMetrics = append(handoffMetrics, touchlessHandoffMetrics{
			HandoffID: handoffID,
			Count:     int64(len(hostnames)),
			NodeIds:   hostnames,
		})
	}
	sort.Slice(handoffMetrics, func(i, j int) bool {
		return handoffMetrics[i].HandoffID < handoffMetrics[j].HandoffID
	})

	pipelineName, phases, edges, handoffsTopology := m.touchlessPipelineTopology(r.Context())
	resp := touchlessPipelineStateSummaryResponse{
		Pipeline:       pipelineName,
		PipelineName:   pipeline.E2ETouchlessPipelineTag,
		Phases:         phases,
		Edges:          edges,
		Handoffs:       handoffsTopology,
		PhaseMetrics:   phaseMetrics,
		HandoffMetrics: handoffMetrics,
		UpdatedAt:      time.Now().UTC().Format(time.RFC3339),
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		m.logger.Error("encode touchless pipeline response", "err", err)
	}
}

func collectTouchlessPipelineNodeRefs(phaseInfo []pipeline.PhaseActivityInfo, handoffInfo []pipeline.HandoffStateInfo) ([]touchlessPipelineNodeRef, error) {
	refs := make([]touchlessPipelineNodeRef, 0)
	var err error
	for _, info := range phaseInfo {
		refs, err = appendTouchlessNodeRefs(refs, info.ReadyHostnames, info.ReadyDatacenterNodeIDs)
		if err != nil {
			return nil, fmt.Errorf("phase %s ready nodes: %w", info.Phase, err)
		}
		refs, err = appendTouchlessNodeRefs(refs, info.RunningHostnames, info.RunningDatacenterNodeIDs)
		if err != nil {
			return nil, fmt.Errorf("phase %s running nodes: %w", info.Phase, err)
		}
		refs, err = appendTouchlessNodeRefs(refs, info.FailedHostnames, info.FailedDatacenterNodeIDs)
		if err != nil {
			return nil, fmt.Errorf("phase %s failed nodes: %w", info.Phase, err)
		}
		refs, err = appendTouchlessNodeRefs(refs, info.ErroredHostnames, info.ErroredDatacenterNodeIDs)
		if err != nil {
			return nil, fmt.Errorf("phase %s errored nodes: %w", info.Phase, err)
		}
		refs, err = appendTouchlessNodeRefs(refs, info.SkippedHostnames, info.SkippedDatacenterNodeIDs)
		if err != nil {
			return nil, fmt.Errorf("phase %s skipped nodes: %w", info.Phase, err)
		}
	}
	for _, info := range handoffInfo {
		refs, err = appendTouchlessNodeRefs(refs, info.Hostnames, info.DatacenterNodeIDs)
		if err != nil {
			return nil, fmt.Errorf("handoff %s nodes: %w", info.TransitionType, err)
		}
	}
	return refs, nil
}

func appendTouchlessNodeRefs(refs []touchlessPipelineNodeRef, hostnames, datacenterNodeIDs []string) ([]touchlessPipelineNodeRef, error) {
	if len(hostnames) != len(datacenterNodeIDs) {
		return nil, fmt.Errorf("hostname count %d does not match datacenter node ID count %d", len(hostnames), len(datacenterNodeIDs))
	}
	for i, hostname := range hostnames {
		if hostname == "" || datacenterNodeIDs[i] == "" {
			continue
		}
		refs = append(refs, touchlessPipelineNodeRef{hostname: hostname, datacenterNodeID: datacenterNodeIDs[i]})
	}
	return refs, nil
}

func (m *Module) liveTouchlessPipelineNodeRefs(ctx context.Context, refs []touchlessPipelineNodeRef) (map[touchlessPipelineNodeRef]struct{}, error) {
	liveRefs := make(map[touchlessPipelineNodeRef]struct{})
	if len(refs) == 0 {
		return liveRefs, nil
	}
	if m.nodeRegistryProvider == nil {
		return nil, fmt.Errorf("node registry provider is not configured")
	}

	hostnames := uniqueTouchlessHostnames(refs)
	registryRefs, err := m.touchlessNodeRegistryRefs(ctx, hostnames)
	if err != nil {
		return nil, err
	}

	for _, ref := range refs {
		if _, ok := registryRefs[ref]; !ok {
			continue
		}
		liveRefs[ref] = struct{}{}
	}
	return liveRefs, nil
}

func (m *Module) touchlessNodeRegistryRefs(ctx context.Context, hostnames []string) (map[touchlessPipelineNodeRef]struct{}, error) {
	// Node Registry sync can briefly mark known nodes stale before the new current
	// rows land, so this intentionally does not filter by sync status. Hostname reuse
	// is still guarded by the datacenter_node_id match below. The page size is
	// unbounded for the same reason as in resolveDatacenterNodeIDsForHistory: this
	// query's cost is per call, not per row returned.
	result, err := m.nodeRegistryProvider.ListNodesWithFiltersCtx(ctx, noderegistry.ListNodesWithFiltersArgs{
		ExactHostnamesFilter: hostnames,
		Page:                 1,
		PageSize:             math.MaxInt32,
	})
	if err != nil {
		return nil, fmt.Errorf("list node registry nodes for touchless pipeline: %w", err)
	}
	if result == nil {
		return nil, fmt.Errorf("list node registry nodes for touchless pipeline returned nil result")
	}

	selected := make(map[string]*noderegistry.DatacenterNode, len(hostnames))
	for _, node := range result.Nodes {
		if node == nil || node.Hostname == "" || node.DatacenterNodeID == "" {
			continue
		}
		if existing := selected[node.Hostname]; existing != nil && !preferNodeForHistory(node, existing) {
			continue
		}
		selected[node.Hostname] = node
	}

	refs := make(map[touchlessPipelineNodeRef]struct{}, len(selected))
	for _, node := range selected {
		refs[touchlessPipelineNodeRef{hostname: node.Hostname, datacenterNodeID: node.DatacenterNodeID}] = struct{}{}
	}
	return refs, nil
}

func uniqueTouchlessHostnames(refs []touchlessPipelineNodeRef) []string {
	seen := make(map[string]struct{}, len(refs))
	hostnames := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref.hostname == "" {
			continue
		}
		if _, ok := seen[ref.hostname]; ok {
			continue
		}
		seen[ref.hostname] = struct{}{}
		hostnames = append(hostnames, ref.hostname)
	}
	sort.Strings(hostnames)
	return hostnames
}

func filterTouchlessHostnamesByLiveInventory(hostnames, datacenterNodeIDs []string, liveRefs map[touchlessPipelineNodeRef]struct{}) ([]string, error) {
	if len(hostnames) != len(datacenterNodeIDs) {
		return nil, fmt.Errorf("hostname count %d does not match datacenter node ID count %d", len(hostnames), len(datacenterNodeIDs))
	}

	filtered := make([]string, 0, len(hostnames))
	for i, hostname := range hostnames {
		ref := touchlessPipelineNodeRef{hostname: hostname, datacenterNodeID: datacenterNodeIDs[i]}
		if _, ok := liveRefs[ref]; !ok {
			continue
		}
		filtered = append(filtered, hostname)
	}
	return filtered, nil
}
