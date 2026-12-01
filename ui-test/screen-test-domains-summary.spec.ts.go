// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/slacksim"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// domainsSummaryDomain is the single domain used to compare Touchless, spec, and
// unscoped ScreenTest results from the results-view selector.
const (
	domainsSummaryDomain   = "dsumm001"
	domainsSummaryHostname = "dsumm001-N01"
	// cluster01 is the slurm module's default configured cluster_id in this
	// test harness (see [modules.slurm] in ui_test_config.toml); the seeded
	// topology block's cluster_id must match it or GetTopologyCtx's
	// tenant_uuid+cluster_id-scoped query never finds the row.
	domainsSummaryClusterID = "cluster01"
	domainsSummaryDCNID     = "dcn-dsumm001-N01"
)

func init() {
	registerDomainsSummarySetup("screen-test-domains-summary.spec.ts")
	registerDomainsSummarySetup("screen-test-rack-notification-actions.spec.ts")
}

func registerDomainsSummarySetup(testFile string) {
	RegisterBeforeEnvStartedSetup(testFile, func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithTestUserRole("admin"),
			integration.WithSimulator("slack", slacksim.NewSlackSimulator()),
			integration.WithScript("domain-summary-notifications.star", `
def seed_notifications(domain, hostname, script_name, entrypoint_name, label):
    """Create scoped notifications for the summary page.

    Args:
        domain: string, the parent domain and rack name
        hostname: string, the shared affected node
        script_name: string, notification owner's script
        entrypoint_name: string, notification owner's entrypoint
        label: string, pipeline label used to verify isolation
    """
    for key, rack in [("domain-action", ""), ("rack-action", domain)]:
        scope = label + ": " + ("Rack " + rack if rack else "Domain " + domain)
        screentest.send_pipeline_notification(
            "#alerts", script_name, entrypoint_name,
            1, "SNST" if rack else "MNST", "snst_test_suite" if rack else "mnst_test_suite", [hostname],
            notification_key = key, domain_name = domain, rack_name = rack,
            reason = (
                scope + " has 1 node that failed SNST: " + hostname + " reported an uncorrectable GPU memory error"
                if rack else
                scope + " has insufficient nodes for MNST: 1/12 viable nodes (0 running, 1 waiting)"
            ),
            action = (
                "Inspect the GPU diagnostics for " + hostname + ", repair or replace the affected component, and rerun SNST before returning the node to screening"
                if rack else
                "Restore the domain to at least 12 viable nodes before E2E can continue"
            ),
        )
        for nodes in [[hostname], []]:
            screentest.send_pipeline_notification(
                "#alerts", script_name, entrypoint_name,
                2, "MRST", "mrst_test_suite", nodes,
                notification_key = key + "-cleared", domain_name = domain, rack_name = rack,
                reason = (
                    label + ": MRST passed after the fabric link was restored; no nodes require operator action"
                    if not nodes else
                    scope + " has 1 node that failed MRST: " + hostname + " could not establish a fabric link after retry"
                ),
                action = "" if not nodes else "Inspect the fabric link and switch port, restore connectivity, and rerun MRST",
            )

register_workflow(seed_notifications)
`),
			integration.WithModuleConfig("screentest", ``),
			integration.WithModuleConfig("history", ``),
			integration.WithModuleConfig("noderegistry", ``),
			integration.WithAdditionalConfig("slurm", `
topology_enabled = true

[rack_naming_pattern]
node_id_pattern = "(dsumm\\d+)-N(\\d+)"
rack_name_match_group = 1
node_index_match_group = 2
nodes_per_rack = 1
`),
		}
	})

	RegisterAfterEnvStartedSetup(testFile, func(env *integration.TestEnvironment) {
		ctx := tenant.NewContext(context.Background(), &tenant.TenantContext{
			SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID},
		})

		// No standalone production function inserts topology blocks outside of
		// slurm sync (same note as screen-test.spec.ts.go's fixture).
		if _, err := env.Pool.Exec(ctx, `
			INSERT INTO slurm_topology_blocks (tenant_uuid, cluster_id, index, name, pattern, size)
			VALUES ($1, $2, $3, $4, $5, $6)
		`, tenant.DefaultTenantUUID, domainsSummaryClusterID, 0, domainsSummaryDomain, domainsSummaryHostname, 1); err != nil {
			env.T.Fatalf("failed to insert topology block: %v", err)
		}

		nrStore := noderegistry.NewNodeRegistryStore(env.Pool, nil)
		if _, err := nrStore.SetNodeIdentifiers(ctx, noderegistry.SetNodeIdentifiersArgs{
			Nodes: []*noderegistry.DatacenterNode{{
				DatacenterNodeID: domainsSummaryDCNID,
				ClusterID:        domainsSummaryClusterID,
				Hostname:         domainsSummaryHostname,
			}},
			SyncSource: "ui-test-seed",
		}); err != nil {
			env.T.Fatalf("failed to insert noderegistry node: %v", err)
		}

		hostname := domainsSummaryHostname
		nodeID := domainsSummaryDCNID
		now := time.Now().UTC()
		insertPipelineResults := func(orchestrationID int64, name, entrypoint string, tags []string, occurredAt time.Time, statuses map[string]history.EventType) {
			env.T.Helper()
			rootWorkflowID := "ui-test-" + name + "-root-workflow"
			rootRunID := "ui-test-" + name + "-root-run"
			if err := screentest.Insert(ctx, env.Pool, &screentest.ScreenTestRun{
				WorkflowID:       rootWorkflowID,
				RunID:            rootRunID,
				ScriptName:       pipeline.TouchlessPipelineScriptName,
				EntrypointName:   entrypoint,
				NodeSelection:    &screentest.NodeSelectionConfig{},
				MaxParallelTests: 1,
				Tags:             tags,
				CreatedAt:        occurredAt,
				UpdatedAt:        occurredAt,
			}); err != nil {
				env.T.Fatalf("failed to insert %s root run: %v", name, err)
			}
			if err := history.Insert(ctx, env.Pool, &history.ScreenTestHistory{
				OccurredAt:      occurredAt,
				OrchestrationID: orchestrationID,
				TestKind:        "screen_test_orchestration",
				EventType:       history.EventTypePassed,
				WorkflowID:      rootWorkflowID,
				RunID:           rootRunID,
			}); err != nil {
				env.T.Fatalf("failed to insert %s root history: %v", name, err)
			}
			for testKind, eventType := range statuses {
				if err := history.Insert(ctx, env.Pool, &history.ScreenTestHistory{
					OccurredAt:       occurredAt,
					OrchestrationID:  orchestrationID,
					Hostname:         &hostname,
					DatacenterNodeID: &nodeID,
					TestKind:         testKind,
					EventType:        eventType,
					WorkflowID:       "ui-test-" + name + "-child-workflow",
					RunID:            "ui-test-" + name + "-child-run",
				}); err != nil {
					env.T.Fatalf("failed to insert %s history event %s: %v", name, testKind, err)
				}
			}
		}

		insertPipelineResults(1, "main", pipeline.TouchlessPipelineEntrypointName,
			[]string{screentest.E2ETouchlessPipelineTag}, now.Add(-10*time.Minute),
			map[string]history.EventType{"screen_test_snst_phase": history.EventTypePassed})
		insertPipelineResults(2, "spec", pipeline.TouchlessPipelineSpecEntrypointName,
			[]string{pipeline.E2ETouchlessSpecPipelineTag}, now.Add(-8*time.Minute),
			map[string]history.EventType{
				"screen_test_fast_in_domain_phase":    history.EventTypePassed,
				"screen_test_fast_cross_domain_phase": history.EventTypePassed,
			})

		for _, reset := range []struct {
			scope   pipeline.PipelineScope
			resetAt time.Time
		}{
			{scope: pipeline.TouchlessPipelineScope(), resetAt: now.Add(-9 * time.Minute)},
			{scope: pipeline.TouchlessPipelineSpecScope(), resetAt: now.Add(-7 * time.Minute)},
		} {
			if err := pipeline.ResetPipelineDomain(ctx, env.Pool, "ui-test", pipeline.ResetPipelineDomainArgs{
				Scope:             reset.scope,
				DomainName:        domainsSummaryDomain,
				DatacenterNodeIDs: []string{nodeID},
				DatacenterNodeHostnames: map[string]string{
					nodeID: hostname,
				},
				ResetAt: reset.resetAt,
			}); err != nil {
				env.T.Fatalf("failed to reset seeded domain for %s: %v", reset.scope.EntrypointName, err)
			}
		}

		if err := history.Insert(ctx, env.Pool, &history.ScreenTestHistory{
			OccurredAt:       now.Add(-6 * time.Minute),
			OrchestrationID:  2,
			Hostname:         &hostname,
			DatacenterNodeID: &nodeID,
			TestKind:         "screen_test_snst_phase",
			EventType:        history.EventTypeFailed,
			WorkflowID:       "ui-test-spec-post-reset-workflow",
			RunID:            "ui-test-spec-post-reset-run",
		}); err != nil {
			env.T.Fatalf("failed to insert spec post-reset history event: %v", err)
		}

		// the manual view's columns are the phase names its runs record
		manualPhaseName := "SNST"
		if err := history.Insert(ctx, env.Pool, &history.ScreenTestHistory{
			OccurredAt:       now.Add(-time.Minute),
			OrchestrationID:  3,
			Hostname:         &hostname,
			DatacenterNodeID: &nodeID,
			TestKind:         "screen_test_snst_phase",
			EventType:        history.EventTypeCanceled,
			PhaseName:        &manualPhaseName,
			WorkflowID:       "ui-test-manual-workflow",
			RunID:            "ui-test-manual-run",
		}); err != nil {
			env.T.Fatalf("failed to insert manual history event: %v", err)
		}

		if err := registerUITestPipelines(ctx, env.Pool); err != nil {
			env.T.Fatal(err)
		}
		for _, registered := range pipeline.RegisteredPipelines() {
			run := env.RunWorkflow("domain-summary-notifications.star", "seed_notifications", map[string]any{
				"domain": domainsSummaryDomain, "hostname": domainsSummaryHostname,
				"script_name": registered.Scope.ScriptName, "entrypoint_name": registered.Scope.EntrypointName,
				"label": registered.RunSelectionTags[0],
			})
			if err := run.Get(ctx, nil); err != nil {
				env.T.Fatalf("failed to seed %s notifications: %v", registered.ID, err)
			}
		}

		if _, err := pipeline.CreatePipelineDomainThresholdOverride(ctx, env.Pool, "ui-test@example.com", pipeline.CreatePipelineDomainThresholdOverrideArgs{
			Scope: pipeline.TouchlessPipelineScope(), DomainName: domainsSummaryDomain,
			Phases: []pipeline.PhaseType{pipeline.PhaseMRST}, MinNodes: 1,
			OverrideReason: "Summary navigation preview", CreatedAt: now,
		}); err != nil {
			env.T.Fatalf("failed to seed threshold override: %v", err)
		}

		if _, err := pipeline.CreatePipelineDomainThresholdOverride(ctx, env.Pool, "ui-test@example.com", pipeline.CreatePipelineDomainThresholdOverrideArgs{
			Scope: pipeline.TouchlessPipelineSpecScope(), DomainName: domainsSummaryDomain,
			Phases: []pipeline.PhaseType{pipeline.PhaseMNST}, MinNodes: 1,
			OverrideReason: "Pipeline-isolated summary approval", CreatedAt: now,
		}); err != nil {
			env.T.Fatalf("seed pipeline summary override: %v", err)
		}

		PassDataToPlaywrightTest(env.T, testFile, map[string]string{
			"DOMAIN": domainsSummaryDomain,
			"NODE":   domainsSummaryHostname,
		})
	})
}

// uiTestPipelinePhases are the phases each cataloged pipeline's spec ticks
// with, in spec order, each running the suite named by the test kind its runs
// record, so the pages file the seeded runs under their phases
var uiTestPipelinePhases = func() map[pipeline.PipelineScope][]pipeline.SpecPhase {
	phase := func(name pipeline.PhaseType, level pipeline.ScopeLevel, testKind string) pipeline.SpecPhase {
		return pipeline.SpecPhase{Name: name, ScopeLevel: level, Runs: []pipeline.SpecRun{{TestKind: testKind}}}
	}
	domain := func(name pipeline.PhaseType, testKind string) pipeline.SpecPhase {
		return phase(name, pipeline.ScopeLevelDomain, testKind)
	}
	return map[pipeline.PipelineScope][]pipeline.SpecPhase{
		pipeline.TouchlessPipelineScope(): {
			domain(pipeline.PhaseSNST, "screen_test_snst_phase"),
			domain(pipeline.PhaseMNST, "screen_test_mnst_phase"),
			domain(pipeline.PhaseMRST, "screen_test_multi_rack_screen_test"),
			domain(pipeline.PhaseWLST, "screen_test_wlst_phase"),
		},
		pipeline.TouchlessPipelineSpecScope(): {
			domain(pipeline.PhaseSNST, "screen_test_snst_phase"),
			phase(pipeline.PhaseFastInRack, pipeline.ScopeLevelRack, "screen_test_fast_in_rack_phase"),
			domain(pipeline.PhaseMNST, "screen_test_mnst_phase"),
			domain(pipeline.PhaseMRST, "screen_test_multi_rack_screen_test"),
			domain(pipeline.PhaseFastInDomain, "screen_test_fast_in_domain_phase"),
			domain(pipeline.PhaseFastCrossDomain, "screen_test_fast_cross_domain_phase"),
			domain(pipeline.PhaseWLST, "screen_test_wlst_phase"),
		},
	}
}()

// registerUITestPipelines registers every cataloged pipeline for ctx's tenant
// the way its tick does, so the pages read its phases from the registry and
// the store accepts its pipeline-scoped writes. It returns an error rather
// than failing the test so an HTTP handler can call it
func registerUITestPipelines(ctx context.Context, pool *pgxpool.Pool) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContext(ctx)
	if tenantUUID == nil {
		return fmt.Errorf("register ui-test pipelines: no tenant in context")
	}
	for _, registered := range pipeline.RegisteredPipelines() {
		scope := registered.Scope
		if len(registered.RunSelectionTags) != 1 {
			return fmt.Errorf("register %s: catalog entry has %d run-selection tags, want 1", registered.ID, len(registered.RunSelectionTags))
		}
		// the registry records a spec under the script version that ticked
		// with it, so each registration gets a version of its own
		var scriptID uuid.UUID
		if err := pool.QueryRow(ctx, `
			INSERT INTO scripts (tenant_uuid, name, contents) VALUES (@tenant_uuid, @name, @contents) RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": *tenantUUID, "name": scope.ScriptName, "contents": "# " + uuid.NewString()},
		).Scan(&scriptID); err != nil {
			return fmt.Errorf("register %s: insert script: %w", registered.ID, err)
		}
		rawPhases := make([]any, 0, len(uiTestPipelinePhases[scope]))
		suites := map[string]any{}
		for _, phase := range uiTestPipelinePhases[scope] {
			// each seeded run records no phase name, so its suite is a
			// workflow suite named by its test kind
			suiteNames := make([]any, 0, len(phase.Runs))
			for _, run := range phase.Runs {
				suites[run.TestKind] = map[string]any{"script_name": "screen.star", "workflow_name": run.TestKind}
				suiteNames = append(suiteNames, run.TestKind)
			}
			rawPhases = append(rawPhases, map[string]any{"name": string(phase.Name), "grouping": map[string]any{"unit": string(phase.ScopeLevel)}, "suites": suiteNames})
		}
		name := registered.RunSelectionTags[0]
		spec, err := pipeline.EncodeSpec(map[string]any{"name": name, "suites": suites, "phases": rawPhases})
		if err != nil {
			return fmt.Errorf("register %s: %w", registered.ID, err)
		}
		if err = pipeline.RegisterPipeline(ctx, pool, pipeline.RegisterPipelineArgs{
			Scope: scope, ScriptID: scriptID, Name: name, Spec: spec,
		}); err != nil {
			return fmt.Errorf("register %s: %w", registered.ID, err)
		}
	}
	return nil
}
