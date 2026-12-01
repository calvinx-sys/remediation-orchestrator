// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
)

type topologySummaryHostPhase struct {
	hostname string
	phase    pipeline.PhaseType
}

// topologySummaryRollup keeps one page's node evidence in memory so every
// topology scope is reduced from the same snapshot without repeated DB reads.
type topologySummaryRollup struct {
	latestByHostPhase   map[topologySummaryHostPhase]*history.ScreenTestHistory
	lastActivityByHost  map[string]time.Time
	readinessByHostname map[string]pipeline.ProdReadiness
}

type topologySummaryCells struct {
	Phases       map[pipeline.PhaseType]domainPhaseCell
	ProdReady    string
	Healthy      any
	LastActivity time.Time
}

func (m *Module) loadTopologySummaryRollup(
	ctx context.Context,
	hostnames []string,
	resultsView screenTestResultsView,
	options history.HistoryQueryOptions,
) (*topologySummaryRollup, error) {
	if m.nodeRegistryProvider == nil {
		return nil, fmt.Errorf("topology summary requires a node registry")
	}

	// History belongs to hardware identity, not a potentially reused hostname.
	nodeIDByHostname, err := m.resolveDatacenterNodeIDsForHistory(ctx, hostnames)
	if err != nil {
		return nil, fmt.Errorf("resolve hostnames in node registry: %w", err)
	}
	hostnameByNodeID := make(map[string]string, len(nodeIDByHostname))
	nodeIDs := make([]string, 0, len(nodeIDByHostname))
	for hostname, nodeID := range nodeIDByHostname {
		hostnameByNodeID[nodeID] = hostname
		nodeIDs = append(nodeIDs, nodeID)
	}

	statuses, err := history.GetLatestStatusesPerTestKind(ctx, m.pool, nodeIDs, options)
	if err != nil {
		return nil, fmt.Errorf("get screen test statuses: %w", err)
	}

	rollup := &topologySummaryRollup{
		latestByHostPhase:   make(map[topologySummaryHostPhase]*history.ScreenTestHistory),
		lastActivityByHost:  make(map[string]time.Time),
		readinessByHostname: make(map[string]pipeline.ProdReadiness),
	}
	for _, status := range statuses {
		hostname := hostnameByNodeID[*status.DatacenterNodeID]
		if status.OccurredAt.After(rollup.lastActivityByHost[hostname]) {
			rollup.lastActivityByHost[hostname] = status.OccurredAt
		}
		phase := resultsView.phaseForRun(status.TestKind, *status.PhaseName)
		if phase == "" {
			continue
		}
		key := topologySummaryHostPhase{hostname: hostname, phase: phase}
		if current := rollup.latestByHostPhase[key]; current == nil || status.OccurredAt.After(current.OccurredAt) {
			rollup.latestByHostPhase[key] = status
		}
	}

	if scope, ok := resultsView.pipelineScope(); ok {
		rollup.readinessByHostname, err = m.pipelineNodeReadiness(ctx, scope, nodeIDs, hostnameByNodeID)
		if err != nil {
			return nil, fmt.Errorf("get node readiness: %w", err)
		}
	}
	return rollup, nil
}

func (r *topologySummaryRollup) cells(hostnames []string, phaseColumns []domainSummaryPhaseColumn) topologySummaryCells {
	cells := topologySummaryCells{
		Phases:    make(map[pipeline.PhaseType]domainPhaseCell, len(phaseColumns)),
		ProdReady: rollUpDomainProdReadiness(hostnames, r.readinessByHostname),
		Healthy:   "-",
	}
	for _, col := range phaseColumns {
		phase := col.Phase
		counts := make(map[history.EventType]int)
		for _, hostname := range hostnames {
			if status := r.latestByHostPhase[topologySummaryHostPhase{hostname: hostname, phase: phase}]; status != nil {
				counts[status.EventType]++
			}
		}
		cells.Phases[phase] = rollUpDomainPhase(counts, len(hostnames))
	}

	var clearedHostnames []string
	// Pipeline coverage can grow one scope at a time, so an untouched scope
	// keeps the no-data sentinel instead of appearing as zero nodes cleared.
	scopeHasState := false
	for _, hostname := range hostnames {
		if readiness, ok := r.readinessByHostname[hostname]; ok {
			scopeHasState = true
			if readiness == pipeline.ProdReadinessReady {
				clearedHostnames = append(clearedHostnames, hostname)
			}
		}
		if activity := r.lastActivityByHost[hostname]; activity.After(cells.LastActivity) {
			cells.LastActivity = activity
		}
	}
	if scopeHasState {
		cell := domainClearedNodesCell{Cleared: len(clearedHostnames), Total: len(hostnames)}
		if len(clearedHostnames) != 0 {
			cell.Hostlist = slurmutil.ConvertToNodeListSyntax(clearedHostnames)
		}
		cells.Healthy = cell
	}
	return cells
}
