// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package insights

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"go.temporal.io/api/enums/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

const maintenanceOwnershipConflictReason = "maintenance_ownership_conflict"

var irregularitySet = map[string]bool{
	"UNATTENDED":                             true, // an unattended node is undergoing a breakfix workflow
	"HEALTHY":                                true, // an ALLOCATED/MIXED/IDLE node is undergoing a breakfix workflow
	"NO_WORKFLOW":                            true, // history records suggest the node is undergoung a workflow, but a Temporal workflow was not found to be running
	"RESIDUAL_WORKFLOW":                      true, // history records suggest the node is not undergoung a workflow, but a Temporal workflow was found to be running
	"PROTRACTED":                             true, // a node is assigned to AUTOMATION for more than 12 hours
	"NO_REASON_TAG":                          true, // a node is undergoing a breakfix workflow but is missing the configured automation marker in the Slurm drain reason
	"NOT_PICKED_UP":                          true, // a DOWN node hasn't been picked up for more than 3 hour
	"RESIDUAL_REASON_TAG":                    true, // a node has the configured automation marker, but it is not undergoing a breakfix workflow
	IrregularityMaintenanceOwnershipConflict: true, // GCP maintenance is ongoing while another Slurm tag owns the node

	"ALLOCATED":       true, // deprecated
	"CLOSED_WORKFLOW": true, // deprecated
}

// IrregularHost indicates irregularities in the host's Slurm data, history records or workflow.
type IrregularHost struct {
	ClusterID    string `json:"clusterID"`
	Hostname     string `json:"hostname"`
	Irregularity string `json:"irregularity"`
	Ticket       string `json:"ticket"`

	// ClassificationPath is irregular.<broken|not_broken>.<IRREGULARITY>.<optional_subpath>
	// (distinct code paths can share the same Irregularity string).
	ClassificationPath   string `json:"classificationPath,omitempty"`
	ClassificationDetail string `json:"classificationDetail,omitempty"`

	Partitions    []string  `json:"partitions"`
	Reservations  []string  `json:"reservations"`
	Reason        string    `json:"reason"`
	State         []string  `json:"state"`
	LastBusy      time.Time `json:"last_busy"`
	ReasonChanged time.Time `json:"reason_changed"`
}

// checkAllHostsForIrregularities analyzes Slurm, history and workflow data about a host and identifies hosts with an irregularity.
// It pushed appropriate metrics to the OpenTelemetry collector.
// drainedNodes is the set of "clusterID hostname" keys for nodes that the breakfix getDrainedNodes query would return,
// used to determine NOT_PICKED_UP eligibility without duplicating the query's state filter logic.
// When nil (query unavailable), the NOT_PICKED_UP check falls back to isDown().
func (mod *Module) checkAllHostsForIrregularities(ctx context.Context, slurmNodes []*slurm.Node, recentBreakfixes map[int][]*history.NodeHistory, drainedNodes map[string]bool) (result []*IrregularHost) {
	// Func for converting clusterID+space+hostname to fullHostname
	const hostSeparator = " "
	fuseHostname := func(clusterID, hostname string) (fullHostname string) {
		return clusterID + hostSeparator + hostname
	}

	// Index Slurm data by full hostname
	slurmNodeIndex := map[string]*slurm.Node{}
	hostToClusterID := map[string]string{} // For workaround below
	for _, node := range slurmNodes {
		hostname := node.NodeID
		clusterID := node.ClusterID
		hostToClusterID[hostname] = clusterID
		fullHostname := fuseHostname(clusterID, hostname)
		slurmNodeIndex[fullHostname] = node
	}

	// Get IDs of all currently running workflows
	openWorkflowsOK := false
	openWorkflows := map[string]bool{}
	if workflowClient := temporalutil.ClientFromContext(ctx); workflowClient != nil {
		tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
		query := fmt.Sprintf("WorkflowType = '%s' AND ExecutionStatus = %d", core.ScriptWorkflowName, enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
		if tenantClause := core.WorkflowTenantVisibilityQueryClause(tenantUUID); tenantClause != "" {
			query += " AND " + tenantClause
		}
		workflowExecutions, err := temporalutil.ListAllWorkflowExecutions(ctx, workflowClient, query)
		if err == nil {
			openWorkflowsOK = true
			for _, e := range workflowExecutions {
				if !core.WorkflowExecutionMatchesTenant(e, tenantUUID) {
					continue
				}
				openWorkflows[e.Execution.WorkflowId] = true // runID can change if the workflow is restarted, so we ignore it
			}
			mod.logger.Info("List open workflows",
				"count", len(openWorkflows),
			)
		} else {
			mod.logger.Error("Failed to list open workflows",
				"error", err,
			)
		}
	}

	// Nodes in broken history...
	knownToBeBroken := map[string]bool{}        // cluster_id + hostname -> t/f
	mostRecentWorkflowID := map[string]string{} // cluster_id + hostname -> workflow ID
	for _, recentHistory := range recentBreakfixes {
		if len(recentHistory) == 0 {
			// Safety check, should not happen
			continue
		}

		// Sort events in reverse chronological order (latest first)
		sort.Slice(recentHistory, func(i, j int) bool {
			return recentHistory[i].OccurredAt.After(recentHistory[j].OccurredAt)
		})
		latestEvent := recentHistory[0]
		firstEvent := recentHistory[len(recentHistory)-1]

		// Keep track of the ID of the last known workflow that executed (or is executing) on each node
		knownWorkflowID := ""
		for _, h := range recentHistory {
			// Ignore REPL workflows that are executed manually by the user
			if strings.HasPrefix(h.WorkflowID, "repl_") {
				continue
			}
			knownWorkflowID = h.WorkflowID
			break
		}
		// Fallback: if no workflowID found in recent history, search for a running workflow containing this hostname.
		// Note: This heuristic may return an incorrect workflowID if the same hostname exists across multiple clusters.
		if knownWorkflowID == "" {
			for workflowID := range openWorkflows {
				if strings.Contains(workflowID, latestEvent.Hostname) {
					knownWorkflowID = workflowID
					break
				}
			}
		}
		if knownWorkflowID != "" {
			mostRecentWorkflowID[fuseHostname(latestEvent.ClusterID, latestEvent.Hostname)] = knownWorkflowID
		}

		// Process only nodes that are currently broken
		exitedBreakfix := false
		for _, h := range recentHistory {
			if h.EventType == history.EXITED_BREAKFIX {
				exitedBreakfix = true
				break
			}
		}
		if exitedBreakfix {
			// Not currently broken
			continue
		}
		knownToBeBroken[fuseHostname(latestEvent.ClusterID, latestEvent.Hostname)] = true

		var irr *IrregularHost
		node := slurmNodeIndex[fuseHostname(latestEvent.ClusterID, latestEvent.Hostname)]
		if node == nil {
			// The node is unknown to Slurm at the moment
			// This is common in OCI so it's not flagged as an irregularity
			irr = &IrregularHost{
				ClusterID: latestEvent.ClusterID,
				Hostname:  latestEvent.Hostname,
			}
		} else {
			irr = &IrregularHost{
				ClusterID:     node.ClusterID,
				Hostname:      node.NodeID,
				Partitions:    node.Partitions,
				Reservations:  node.ActiveReservations,
				Reason:        node.Reason,
				State:         node.ScontrolState,
				LastBusy:      node.LastBusyAt,
				ReasonChanged: node.ReasonChangedAt,
			}
		}
		owner, ticket := ownerOfBrokenNode(recentHistory)
		irr.Ticket = ticket

		// Node is reserved for future use, skip
		if node != nil && slices.Contains(node.ScontrolState, "FUTURE") {
			continue
		}

		// An explicit maintenance ownership conflict takes precedence over the
		// generic workflow and attendance classifications below. The maintenance
		// listener records this marker without changing the existing Slurm owner.
		if conflict := maintenanceOwnershipConflict(recentHistory); conflict != nil {
			irr.Irregularity = IrregularityMaintenanceOwnershipConflict
			irr.ClassificationPath = "irregular.broken." + IrregularityMaintenanceOwnershipConflict + ".history_marker"
			irr.ClassificationDetail = conflict.Tags["ownership_tags"]
			result = append(result, irr)
			continue
		}

		// ... Should have a running workflow
		nodeWorkflowID := mostRecentWorkflowID[fuseHostname(latestEvent.ClusterID, latestEvent.Hostname)]
		if openWorkflowsOK && !openWorkflows[nodeWorkflowID] {
			irr.Irregularity = "NO_WORKFLOW"
			irr.ClassificationPath = "irregular.broken.NO_WORKFLOW.temporal_not_running"
			irr.ClassificationDetail = nodeWorkflowID
			result = append(result, irr)
			continue
		}

		// ... Should be attended
		if node != nil && !node.Stale {
			if d, ok := mod.urs.Evaluate(node); ok && d != "" {
				irr.Irregularity = "UNATTENDED"
				irr.ClassificationPath = "irregular.broken.UNATTENDED.unattended_ruleset"
				irr.ClassificationDetail = strings.ToUpper(d)
				result = append(result, irr)
				continue
			}
		}

		// ... Should not be ALLOCATED, MIXED or IDLE
		if node != nil && !node.Stale && time.Since(firstEvent.OccurredAt) >= 10*time.Minute { // grace period
			if !isDown(node) {
				irr.Irregularity = "HEALTHY"
				irr.ClassificationPath = "irregular.broken.HEALTHY.slurm_not_down"
				result = append(result, irr)
				continue
			}
		}

		// ... Should not be assigned to AUTOMATION for more than 12 hours
		if owner == "AUTOMATION" {
			durationInAutomation := time.Since(recentHistory[0].OccurredAt)
			for i := 1; i < len(recentHistory); i++ {
				prevOwner, _ := ownerOfBrokenNode(recentHistory[i:])
				if prevOwner != "AUTOMATION" {
					break
				}
				durationInAutomation = time.Since(recentHistory[i].OccurredAt)
			}
			if durationInAutomation >= 12*time.Hour {
				irr.Irregularity = "PROTRACTED"
				irr.ClassificationPath = "irregular.broken.PROTRACTED.automation_duration"
				result = append(result, irr)
				continue
			}
		}

		// ... Should have a configured automation marker in the drain reason
		if node != nil && !node.Stale && !slices.Contains(node.ScontrolState, "FUTURE") && time.Since(firstEvent.OccurredAt) >= 10*time.Minute { // exclude future nodes and add a grace period
			if mod.hasReasonMarkers() && !mod.hasReasonMarker(node.Reason) {
				irr.Irregularity = "NO_REASON_TAG"
				irr.ClassificationPath = "irregular.broken.NO_REASON_TAG.missing_reason_marker"
				result = append(result, irr)
				continue
			}
		}
	}

	// Attended nodes that are not known to be broken...
	for _, node := range slurmNodes {
		if knownToBeBroken[fuseHostname(node.ClusterID, node.NodeID)] {
			// Already handled in the previous loop
			continue
		}
		if node.Stale {
			// Wait for the next Slurm data sync
			continue
		}
		if d, ok := mod.urs.Evaluate(node); ok && d != "" {
			// Node is unattended, skip
			continue
		}
		if slices.Contains(node.ScontrolState, "FUTURE") {
			// Node is reserved for future use, skip
			continue
		}
		shouldMarkNotPickedUp := mod.reasonEligible(node.Reason)

		irr := &IrregularHost{
			ClusterID:     node.ClusterID,
			Hostname:      node.NodeID,
			Partitions:    node.Partitions,
			Reservations:  node.ActiveReservations,
			Reason:        node.Reason,
			State:         node.ScontrolState,
			LastBusy:      node.LastBusyAt,
			ReasonChanged: node.ReasonChangedAt,
		}

		// ... Should not have a running workflow
		workflowID := mostRecentWorkflowID[fuseHostname(node.ClusterID, node.NodeID)]
		if openWorkflowsOK && openWorkflows[workflowID] {
			irr.Irregularity = "RESIDUAL_WORKFLOW"
			irr.ClassificationPath = "irregular.not_broken.RESIDUAL_WORKFLOW.open_temporal"
			irr.ClassificationDetail = workflowID
			result = append(result, irr)
			continue
		}

		// ... Should not be down for more than 3h without being picked up by automation
		// Only mark as NOT_PICKED_UP if the node has only allowed tags or no tags
		cutoff := node.LastBusyAt
		if node.ReasonChangedAt.After(cutoff) {
			cutoff = node.ReasonChangedAt
		}
		nodeEligible := drainedNodes[fuseHostname(node.ClusterID, node.NodeID)]
		if drainedNodes == nil {
			nodeEligible = isDown(node)
		}
		if nodeEligible && time.Since(cutoff) >= 3*time.Hour && shouldMarkNotPickedUp { // grace period
			irr.Irregularity = "NOT_PICKED_UP"
			switch {
			case len(mod.allowedReasonTags()) > 0:
				irr.ClassificationPath = "irregular.broken.NOT_PICKED_UP.allowed_slurm_tags"
			case mod.cfg != nil && len(mod.cfg.AutomationPolicy.ExcludedReasonPrefixes) > 0:
				irr.ClassificationPath = "irregular.broken.NOT_PICKED_UP.excluded_reason_prefix"
			default:
				irr.ClassificationPath = "irregular.broken.NOT_PICKED_UP.no_reason_policy"
			}
			irr.ClassificationDetail = fmt.Sprintf("last_busy=%s reason_changed=%s", node.LastBusyAt.Format(time.RFC3339), node.ReasonChangedAt.Format(time.RFC3339))
			result = append(result, irr)
			continue
		}

		// ... Should not have a configured automation marker if it's been in production for a while
		// Only flag this if the node has only allowed tags (meaning it could have been picked up by automation)
		if mod.hasReasonMarker(node.Reason) && shouldMarkNotPickedUp {
			irr.Irregularity = "RESIDUAL_REASON_TAG"
			irr.ClassificationPath = "irregular.not_broken.RESIDUAL_REASON_TAG.without_breakfix_history"
			result = append(result, irr)
			continue
		}
	}

	// Note: the broken node history is accurate to the second that a history is recorded.
	// The Slurm data on the other hand can come with a delay because it is refreshed only once every 5 min.
	// A grace period is used in some cases to smooth out ephemeral irregularities resulting from this.
	// This should go away when insights are produced on a callback from the Slurm module rather than on their own schedule.

	return result
}

func (mod *Module) filterIrregularHosts(hosts []*IrregularHost) []*IrregularHost {
	if mod.cfg != nil && mod.cfg.SkipNoWorkflow {
		return slices.DeleteFunc(hosts, func(host *IrregularHost) bool {
			return host.Irregularity == IrregularityNoWorkflow
		})
	}
	return hosts
}

func maintenanceOwnershipConflict(events []*history.NodeHistory) *history.NodeHistory {
	for _, event := range events {
		if event.Tags["reason"] == maintenanceOwnershipConflictReason {
			return event
		}
	}
	return nil
}

// isDown indicates if the node is down.
func isDown(node *slurm.Node) (down bool) {
	if slices.Contains(node.ScontrolState, "ALLOCATED") ||
		slices.Contains(node.ScontrolState, "MIXED") {
		return false
	}
	if slices.Contains(node.ScontrolState, "DOWN") ||
		slices.Contains(node.ScontrolState, "ERROR") ||
		slices.Contains(node.ScontrolState, "UNKNOWN") ||
		slices.Contains(node.ScontrolState, "FUTURE") {
		return true
	}
	if slices.Contains(node.ScontrolState, "IDLE") {
		if slices.Contains(node.ScontrolState, "MAINTENANCE") ||
			slices.Contains(node.ScontrolState, "INVALID_REG") ||
			slices.Contains(node.ScontrolState, "NOT_RESPONDING") ||
			slices.Contains(node.ScontrolState, "DRAIN") {
			return true
		}
	}
	if node.Reason != "" {
		return true
	}
	return false
}
