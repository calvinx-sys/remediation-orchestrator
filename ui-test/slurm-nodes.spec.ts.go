// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmseed"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

type slurmBulkTestNodes struct {
	activeCancelNodeID       string
	activeCancelClusterID    string
	activeCancelReasonFilter string
	activeCancelWorkflowID   string
	activeRestartNodeID      string
	activeRestartClusterID   string
	unresolvedNodeID         string
	unresolvedClusterID      string
}

func init() {
	RegisterBeforeEnvStartedSetup("slurm-nodes.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithTestUserRole("maintainer"),
			func(env *integration.TestEnvironment) {
				previousHook := env.Config.SetupEnvBeforeServerListenHook
				env.Config.SetupEnvBeforeServerListenHook = func(env *integration.TestEnvironment) {
					slurmseed.RegisterStubBreakfixWorkflow(env.TemporalWorker)
					if previousHook != nil {
						previousHook(env)
					}
				}
			},
		}
	})

	RegisterAfterEnvStartedSetup("slurm-nodes.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()

		// Seed slurm nodes using PrepopulateDB which creates a mix of:
		// - CPU nodes: cpu- and cpu1- prefixes (40% of nodes)
		// - GPU nodes: gpu-, gpu1-, and pool01- prefixes (60% of nodes)
		// This tests that the "Not CPU" filter (using !cpu) properly excludes
		// both cpu- and cpu1- prefixed nodes.
		nodeCount := 100
		partitionCount := 3
		reservationCount := 5
		nvl72Racks := false
		syncToNodeRegistry := false

		created, err := slurm.PrepopulateDB(ctx, env.Pool, nodeCount, partitionCount, reservationCount, nvl72Racks, syncToNodeRegistry, true)
		if err != nil {
			env.T.Fatalf("Failed to prepopulate slurm database: %v", err)
		}
		env.T.Logf("Seeded %d slurm nodes for slurm-nodes tests", created)

		historyCount, err := history.PrepopulateDB(ctx, env.Pool, 0, nodeCount, false)
		if err != nil {
			env.T.Fatalf("Failed to prepopulate history database: %v", err)
		}
		env.T.Logf("Seeded %d history rows for slurm-nodes tests", historyCount)

		if seedErr := seedSlurmBulkActionHistory(ctx, env); seedErr != nil {
			env.T.Fatalf("Failed to seed Slurm bulk action history: %v", seedErr)
		}

		stubWorkflowCount, err := slurmseed.SeedStubWorkflowsForActiveHistory(
			ctx,
			env.Pool,
			env.TemporalService.GetClient(),
			env.TemporalWorker.TaskQueue(),
			env.TenantWorkflowExecutor,
		)
		if err != nil {
			env.T.Fatalf("Failed to seed Slurm breakfix stub workflows: %v", err)
		}
		env.T.Logf("Seeded %d Slurm breakfix stub workflows for slurm-nodes tests", stubWorkflowCount)

		bulkTestNodes, err := querySlurmBulkTestNodes(ctx, env)
		if err != nil {
			env.T.Fatalf("Failed to find slurm bulk action test nodes: %v", err)
		}
		PassDataToPlaywrightTest(env.T, "slurm-nodes.spec.ts", map[string]string{
			"SLURM_BULK_ACTIVE_CANCEL_NODE":          bulkTestNodes.activeCancelNodeID,
			"SLURM_BULK_ACTIVE_CANCEL_CLUSTER":       bulkTestNodes.activeCancelClusterID,
			"SLURM_BULK_ACTIVE_CANCEL_REASON_FILTER": bulkTestNodes.activeCancelReasonFilter,
			"SLURM_BULK_ACTIVE_RESTART_NODE":         bulkTestNodes.activeRestartNodeID,
			"SLURM_BULK_ACTIVE_RESTART_CLUSTER":      bulkTestNodes.activeRestartClusterID,
			"SLURM_BULK_UNRESOLVED_NODE":             bulkTestNodes.unresolvedNodeID,
			"SLURM_BULK_UNRESOLVED_CLUSTER":          bulkTestNodes.unresolvedClusterID,
		})

		// The Go server outlives Playwright retries, and bulk cancel ends the seeded workflow,
		// so each attempt restarts it.
		env.MaestroMux.HandleFunc("POST /test/slurm/bulk-cancel/fixture", func(w http.ResponseWriter, r *http.Request) {
			err := slurmseed.RestartStubWorkflow(
				r.Context(),
				env.Pool,
				env.TemporalService.GetClient(),
				env.TemporalWorker.TaskQueue(),
				env.TenantWorkflowExecutor,
				bulkTestNodes.activeCancelWorkflowID,
			)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	})
}

func seedSlurmBulkActionHistory(ctx context.Context, env *integration.TestEnvironment) error {
	mod, err := history.NewModule(&history.ModuleConfig{}, "/", env.Pool, worker.NewMockWorker(), env.Logger())
	if err != nil {
		return fmt.Errorf("create history module: %w", err)
	}

	now := time.Now()
	return mod.BatchInsert(ctx, []*history.NodeHistory{
		activeSlurmBulkActionHistory("cpu-00001", "wf-slurm-bulk-cancel", now),
		activeSlurmBulkActionHistory("cpu1-00002", "wf-slurm-bulk-restart", now.Add(time.Second)),
	})
}

func activeSlurmBulkActionHistory(hostname string, workflowID string, occurredAt time.Time) *history.NodeHistory {
	return &history.NodeHistory{
		CreatedAt:  occurredAt,
		OccurredAt: occurredAt,
		Hostname:   hostname,
		ClusterID:  "cluster01",
		WorkflowID: workflowID,
		EventType:  history.ENTERED_BREAKFIX,
		Tags: map[string]string{
			"reason": "UI test bulk workflow",
		},
	}
}

func querySlurmBulkTestNodes(ctx context.Context, env *integration.TestEnvironment) (slurmBulkTestNodes, error) {
	var nodes slurmBulkTestNodes
	err := env.Pool.QueryRow(ctx, `
			WITH latest_breakfix AS (
				SELECT hostname, cluster_id, MAX(breakfix_id) AS breakfix_id
				FROM node_history
				WHERE tenant_uuid = @tenant_uuid
					AND breakfix_id != 0
					AND event_type = @entered_breakfix
				GROUP BY hostname, cluster_id
			),
			active_breakfix AS (
				SELECT lb.hostname, lb.cluster_id, lb.breakfix_id
				FROM latest_breakfix lb
				WHERE NOT EXISTS (
					SELECT 1
					FROM node_history nh
					WHERE nh.tenant_uuid = @tenant_uuid
						AND nh.hostname = lb.hostname
						AND nh.cluster_id = lb.cluster_id
						AND nh.breakfix_id = lb.breakfix_id
						AND nh.event_type = @exited_breakfix
				)
			),
			active_slurm_nodes AS (
				SELECT
					n.node_id,
					n.cluster_id,
					n.reason,
					ab.breakfix_id
				FROM slurm_nodes n
				JOIN active_breakfix ab ON ab.hostname = n.node_id AND ab.cluster_id = n.cluster_id
			),
			active_cancel_node AS (
				SELECT
					node_id,
					cluster_id,
					'\[T\]' AS reason_filter,
					(
						SELECT nh.workflow_id
						FROM node_history nh
						WHERE nh.tenant_uuid = @tenant_uuid
							AND nh.hostname = active_slurm_nodes.node_id
							AND nh.cluster_id = active_slurm_nodes.cluster_id
							AND nh.breakfix_id = active_slurm_nodes.breakfix_id
						ORDER BY nh.occurred_at DESC, nh.id DESC
						LIMIT 1
					) AS workflow_id
				FROM active_slurm_nodes
				WHERE reason ~ '\[T\]'
				ORDER BY node_id, cluster_id
				LIMIT 1
			),
			active_restart_node AS (
				SELECT restart_node.node_id, restart_node.cluster_id
				FROM active_slurm_nodes restart_node
				CROSS JOIN active_cancel_node cancel_node
				WHERE restart_node.node_id != cancel_node.node_id
					OR restart_node.cluster_id != cancel_node.cluster_id
				ORDER BY restart_node.node_id, restart_node.cluster_id
				LIMIT 1
			),
			unresolved_slurm_node AS (
				SELECT n.node_id, n.cluster_id
				FROM slurm_nodes n
				WHERE NOT EXISTS (
					SELECT 1
					FROM active_breakfix ab
					WHERE ab.hostname = n.node_id AND ab.cluster_id = n.cluster_id
				)
				ORDER BY n.node_id, n.cluster_id
				LIMIT 1
			)
			SELECT
				cancel_node.node_id,
				cancel_node.cluster_id,
				cancel_node.reason_filter,
				cancel_node.workflow_id,
				restart_node.node_id,
				restart_node.cluster_id,
				unresolved_node.node_id,
				unresolved_node.cluster_id
			FROM active_cancel_node cancel_node
			JOIN active_restart_node restart_node ON TRUE
			JOIN unresolved_slurm_node unresolved_node ON TRUE
		`, pgx.NamedArgs{
		"tenant_uuid":      tenant.DefaultTenantUUID,
		"entered_breakfix": history.ENTERED_BREAKFIX,
		"exited_breakfix":  history.EXITED_BREAKFIX,
	}).Scan(
		&nodes.activeCancelNodeID,
		&nodes.activeCancelClusterID,
		&nodes.activeCancelReasonFilter,
		&nodes.activeCancelWorkflowID,
		&nodes.activeRestartNodeID,
		&nodes.activeRestartClusterID,
		&nodes.unresolvedNodeID,
		&nodes.unresolvedClusterID,
	)
	return nodes, err
}
