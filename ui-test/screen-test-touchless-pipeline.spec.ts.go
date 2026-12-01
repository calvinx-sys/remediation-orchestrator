// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// screen-test-touchless-pipeline.spec.ts.go seeds a real (non-mocked) backend for the
// reservation-reconciliation test in screen-test-touchless-pipeline.spec.ts. Two nodes get an
// identical MNST-ready pipeline projection; only one is placed in the reservation the pipeline
// tracks for MNST. The state-summary endpoint is hit with no route mocking.
package uitest

import (
	"context"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// Independent copies of the reservation names touchlessPipelineTopology (screentest package)
// uses, not imports -- so a drift in the production name breaks this test instead of hiding.
const (
	touchlessReconciliationSNSTMNSTReservation = "oos_val_screentest_reservation"
	touchlessReconciliationMRSTWLSTReservation = "oos_val_multirack_screentest_reservation"

	touchlessReconciliationClusterID   = "touchless-reconciliation-cluster"
	touchlessReconciliationLiveNodeID  = "dcn-touchless-reconcile-live"
	touchlessReconciliationStaleNodeID = "dcn-touchless-reconcile-stale"
	touchlessReconciliationLiveHost    = "touchless-reconcile-live-host"
	touchlessReconciliationStaleHost   = "touchless-reconcile-stale-host"
	touchlessReconciliationSNSTNodeID  = "dcn-touchless-reconcile-snst"
	touchlessReconciliationSNSTHost    = "touchless-reconcile-snst-host"
	touchlessReconciliationMRSTNodeID  = "dcn-touchless-reconcile-mrst"
	touchlessReconciliationMRSTHost    = "touchless-reconcile-mrst-host"
)

func init() {
	RegisterBeforeEnvStartedSetup("screen-test-touchless-pipeline.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithModuleConfig("screentest", `max_parallel_tests = 2
validation_timeout = "180s"`),
			integration.WithModuleConfig("noderegistry", ``),
			integration.WithModuleConfig("slurm", `
sync_interval = "5m"
breakfix_batch_size = 5
scontrol_node_tag = "scontrol-host"
managed_cluster_ids = ["`+touchlessReconciliationClusterID+`"]
`),
		}
	})

	RegisterAfterEnvStartedSetup("screen-test-touchless-pipeline.spec.ts", func(env *integration.TestEnvironment) {
		ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), tenant.DefaultTenantUUID.String())

		var scriptWorkflowRunID int64
		if err := env.Pool.QueryRow(ctx, `
			INSERT INTO script_workflow_runs (
				tenant_uuid, workflow_id, run_id, script_name, script_sha256,
				started_at, status, indexed_by_version
			)
			VALUES (@tenant_uuid, @workflow_id, @run_id, @script_name, 'sha', NOW(), 'COMPLETED', 1)
			RETURNING id
		`, pgx.NamedArgs{
			"tenant_uuid": tenant.DefaultTenantUUID,
			"workflow_id": "wf-touchless-reconciliation",
			"run_id":      "run-touchless-reconciliation",
			"script_name": pipeline.TouchlessPipelineScriptName,
		}).Scan(&scriptWorkflowRunID); err != nil {
			env.T.Fatalf("insert script_workflow_runs: %v", err)
		}

		pipelineRun, err := pipeline.GetOrCreatePipelineRun(ctx, env.Pool, pipeline.GetOrCreatePipelineRunArgs{
			ScriptWorkflowRunID: scriptWorkflowRunID,
			Scope:               pipeline.TouchlessPipelineScope(),
		})
		if err != nil {
			env.T.Fatalf("GetOrCreatePipelineRun: %v", err)
		}

		recordReady := func(nodeID, hostname string, phase pipeline.PhaseType) {
			if _, _, err := pipeline.ApplyNodeTransition(ctx, env.Pool, pipeline.NodeTransitionArgs{
				PipelineRunID:    pipelineRun.ID,
				DatacenterNodeID: nodeID,
				Hostname:         &hostname,
				TransitionType:   pipeline.NodeTransitionMovedToNextPhaseReservation,
				Phase:            phase,
				ReasonCode:       pipeline.ReasonCodeNone,
			}, pipeline.NodeStateArgs{
				DatacenterNodeID:   nodeID,
				Hostname:           &hostname,
				CurrentPhase:       phase,
				CurrentPhaseStatus: pipeline.PhaseStatusDiscovered,
				NextStep:           phase,
			}); err != nil {
				env.T.Fatalf("ApplyNodeTransition %s: %v", nodeID, err)
			}
		}
		recordReady(touchlessReconciliationLiveNodeID, touchlessReconciliationLiveHost, pipeline.PhaseMNST)
		recordReady(touchlessReconciliationStaleNodeID, touchlessReconciliationStaleHost, pipeline.PhaseMNST)
		// Decorative nodes so the page isn't a degenerate single-node state.
		recordReady(touchlessReconciliationSNSTNodeID, touchlessReconciliationSNSTHost, pipeline.PhaseSNST)
		recordReady(touchlessReconciliationMRSTNodeID, touchlessReconciliationMRSTHost, pipeline.PhaseMRST)

		nrStore := noderegistry.NewNodeRegistryStore(env.Pool, nil)
		if _, err := nrStore.SetNodeIdentifiers(ctx, noderegistry.SetNodeIdentifiersArgs{
			Nodes: []*noderegistry.DatacenterNode{
				{
					DatacenterNodeID: touchlessReconciliationLiveNodeID,
					ClusterID:        touchlessReconciliationClusterID,
					Hostname:         touchlessReconciliationLiveHost,
					IP:               netip.MustParseAddr("10.0.1.1"),
				},
				{
					DatacenterNodeID: touchlessReconciliationStaleNodeID,
					ClusterID:        touchlessReconciliationClusterID,
					Hostname:         touchlessReconciliationStaleHost,
					IP:               netip.MustParseAddr("10.0.1.2"),
				},
				{
					DatacenterNodeID: touchlessReconciliationSNSTNodeID,
					ClusterID:        touchlessReconciliationClusterID,
					Hostname:         touchlessReconciliationSNSTHost,
					IP:               netip.MustParseAddr("10.0.1.3"),
				},
				{
					DatacenterNodeID: touchlessReconciliationMRSTNodeID,
					ClusterID:        touchlessReconciliationClusterID,
					Hostname:         touchlessReconciliationMRSTHost,
					IP:               netip.MustParseAddr("10.0.1.4"),
				},
			},
			SyncSource: "touchless-reconciliation-test-seed",
		}); err != nil {
			env.T.Fatalf("register nodes in noderegistry: %v", err)
		}

		// SetSlurmDB is the same writer the real slurm sync workflow uses, so this goes through
		// production code instead of hand-rolled SQL. The stale node is deliberately left out
		// of NodeRows -- it must not appear ready.
		now := time.Now()
		if err := slurm.SetSlurmDB(ctx, env.Pool, slurm.SlurmDBRowsContent{
			ClusterID: touchlessReconciliationClusterID,
			ReservationRows: []slurm.ReservationRowContent{
				{ClusterID: touchlessReconciliationClusterID, Name: touchlessReconciliationSNSTMNSTReservation, StartTime: now.Add(-time.Hour), EndTime: now.Add(24 * time.Hour)},
				{ClusterID: touchlessReconciliationClusterID, Name: touchlessReconciliationMRSTWLSTReservation, StartTime: now.Add(-time.Hour), EndTime: now.Add(24 * time.Hour)},
			},
			NodeRows: []slurm.NodeRowContent{
				{ClusterID: touchlessReconciliationClusterID, NodeID: touchlessReconciliationLiveHost, ScontrolState: []string{"IDLE"}, Reservations: []string{touchlessReconciliationSNSTMNSTReservation}},
				{ClusterID: touchlessReconciliationClusterID, NodeID: touchlessReconciliationSNSTHost, ScontrolState: []string{"IDLE"}, Reservations: []string{touchlessReconciliationSNSTMNSTReservation}},
				{ClusterID: touchlessReconciliationClusterID, NodeID: touchlessReconciliationMRSTHost, ScontrolState: []string{"IDLE"}, Reservations: []string{touchlessReconciliationMRSTWLSTReservation}},
			},
		}); err != nil {
			env.T.Fatalf("SetSlurmDB: %v", err)
		}

		// the page's log links name the touchless pipeline, and the log refuses
		// a pipeline the tenant has not registered; its tick registers it
		if err := registerUITestPipelines(ctx, env.Pool); err != nil {
			env.T.Fatal(err)
		}

		PassDataToPlaywrightTest(env.T, "screen-test-touchless-pipeline.spec.ts", map[string]string{
			"RECONCILE_LIVE_HOST":  touchlessReconciliationLiveHost,
			"RECONCILE_STALE_HOST": touchlessReconciliationStaleHost,
		})
	})
}
