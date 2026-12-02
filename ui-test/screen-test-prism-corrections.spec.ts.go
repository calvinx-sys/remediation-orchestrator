// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
)

func init() {
	RegisterBeforeEnvStartedSetup("screen-test-prism-corrections.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			// The corrections endpoint sits behind the manage scope.
			integration.WithTestUserRole("admin"),
			integration.WithModuleConfig("screentest", `max_parallel_tests = 2
validation_timeout = "180s"
failure_classification_enabled = true
failure_classification_regex_enabled = true
correction_capture_enabled = true`),
		}
	})

	RegisterAfterEnvStartedSetup("screen-test-prism-corrections.spec.ts", func(env *integration.TestEnvironment) {
		// The Go server outlives Playwright retries, so each attempt needs its own records.
		var sequence atomic.Int64
		env.MaestroMux.HandleFunc("POST /test/screen-test/prism-corrections/fixture", func(w http.ResponseWriter, r *http.Request) {
			data, err := seedPrismCorrections(r.Context(), env, sequence.Add(1))
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(data); err != nil {
				env.Logger().Error("write correction fixture", "error", err)
			}
		})
	})
}

func seedPrismCorrections(ctx context.Context, env *integration.TestEnvironment, fixtureID int64) (map[string]string, error) {
	workflowID := fmt.Sprintf("prism-corrections-%d", fixtureID)
	now := time.Now()
	data := map[string]string{"PRISM_WORKFLOW_ID": workflowID}
	store := results.NewStore(env.Pool, nil)
	classifications := screentest.NewFailureClassificationStore(env.Pool)
	phase := 1
	hostname := workflowID + "-host"
	historyRows := []*history.ScreenTestHistory{{
		OccurredAt:      now,
		OrchestrationID: fixtureID,
		TestKind:        "prism-corrections",
		EventType:       history.EventTypeFailed,
		WorkflowID:      workflowID,
		RunID:           workflowID + "-mnst",
		Tags:            map[string]string{},
	}}
	type failureFixture struct{ key, step, category string }
	for _, run := range []struct {
		kind, testName string
		failures       []failureFixture
	}{
		{results.TestTypeMNST, "nccl_all_reduce", []failureFixture{
			{"CONFIRM", "all_reduce_perf", "NETWORK"},
			{"EDIT", "all_reduce_bandwidth", "GPU"},
			{"ERROR", "reduce_scatter_latency", "GPU"},
		}},
		{results.TestTypeSNST, "memory_health", []failureFixture{
			{"SNST", "memory_health_check", "NETWORK"},
			{"SNST_UNCLASSIFIED", "memory_health_unmatched", ""},
		}},
	} {
		runID := workflowID + "-" + strings.ToLower(run.kind)
		if err := screentest.Insert(ctx, env.Pool, &screentest.ScreenTestRun{
			WorkflowID:       workflowID,
			RunID:            runID,
			ScriptName:       "prism-corrections.star",
			EntrypointName:   "prism-corrections",
			NodeSelection:    &screentest.NodeSelectionConfig{ExplicitNodes: []string{hostname}},
			MaxParallelTests: 1,
			RequestedBy:      "ui-test",
			CreatedAt:        now,
			UpdatedAt:        now,
		}); err != nil {
			return nil, fmt.Errorf("insert %s run: %w", run.kind, err)
		}
		// The analysis list resolves summaries through phase and node-group ancestry.
		phaseWorkflowID := "phase-" + runID
		if _, err := screentest.InsertPhaseRun(ctx, env.Pool, screentest.InsertPhaseRunArgs{
			ScreenTestRunID: runID,
			WorkflowID:      phaseWorkflowID,
			RunID:           phaseWorkflowID + "-run",
			PhaseNumber:     phase,
			PhaseName:       "validation",
			StartedAt:       now,
			Input:           []byte("{}"),
		}); err != nil {
			return nil, fmt.Errorf("insert %s phase: %w", run.kind, err)
		}
		if _, err := screentest.InsertNodeGroupRunsBatch(ctx, env.Pool, screentest.InsertNodeGroupRunsBatchArgs{
			PhaseRunID: phaseWorkflowID,
			Rows: []screentest.NodeGroupRunRow{{
				WorkflowID:    "child-" + runID,
				RunID:         runID,
				NodeHostnames: []string{hostname},
				GroupID:       "group-" + runID,
				GroupType:     "fpt_random",
				Status:        screentest.ScreenTestRunStatusNotStarted,
				TestStatus:    screentest.HostStatusScheduled,
			}},
		}); err != nil {
			return nil, fmt.Errorf("insert %s node group: %w", run.kind, err)
		}
		// Reports join orchestration history to group history to find their summaries.
		historyRows = append(historyRows, &history.ScreenTestHistory{
			OccurredAt:      now,
			OrchestrationID: fixtureID,
			PhaseNumber:     &phase,
			GroupID:         &runID,
			Hostname:        &hostname,
			TestKind:        run.kind,
			EventType:       history.EventTypeFailed,
			WorkflowID:      workflowID,
			RunID:           runID,
			Tags:            map[string]string{},
		})
		var failures []parser.ParsedFailure
		for _, failure := range run.failures {
			failures = append(failures, parser.ParsedFailure{
				TestName:     run.testName,
				TestStep:     strPtr(failure.step),
				ErrorMessage: "test failed",
			})
		}
		summaryID, err := store.StoreResult(ctx, &parser.ParsedResult{
			Summary: &parser.ParsedSummary{
				RunID:         runID,
				TestTimestamp: now,
				SchemaVersion: "2.0.0",
				TestType:      run.kind,
				ResultPath:    "/results/" + runID,
				TotalTests:    1,
				FailedTests:   1,
			},
			Results: []*parser.ParsedTest{{
				TestName: run.testName,
				Status:   results.StatusFailed,
				Nodes:    []parser.ParsedNode{{Hostname: hostname, HostStatus: strPtr(results.StatusFailed)}},
				Failures: failures,
			}},
		})
		if err != nil {
			return nil, fmt.Errorf("store %s result: %w", run.kind, err)
		}
		data["PRISM_"+run.kind+"_SUMMARY_ID"] = strconv.FormatInt(summaryID, 10)
		storedFailures, err := store.GetFailuresBySummaryID(ctx, summaryID)
		if err != nil {
			return nil, fmt.Errorf("read %s failures: %w", run.kind, err)
		}
		failureIDs := make(map[string]int64)
		for _, failure := range storedFailures {
			if failure.TestStep != nil {
				failureIDs[*failure.TestStep] = failure.ID
			}
		}
		for _, failure := range run.failures {
			id, ok := failureIDs[failure.step]
			if !ok {
				return nil, fmt.Errorf("missing seeded failure %s", failure.step)
			}
			data["PRISM_"+failure.key+"_FAILURE_ID"] = strconv.FormatInt(id, 10)
			if failure.category == "" {
				if err := classifications.MarkRegexUnmatched(ctx, id); err != nil {
					return nil, fmt.Errorf("mark failure %d unmatched: %w", id, err)
				}
				continue
			}
			// A settled classification enables the review controls.
			if err := classifications.WriteRegexClassification(ctx, screentest.WriteRegexClassificationArgs{
				FailureID:        id,
				Category:         failure.category,
				Severity:         "high",
				NormalizedReason: "test failed",
				LikelyRootCause:  "requires review",
				Confidence:       0.85,
			}); err != nil {
				return nil, fmt.Errorf("classify failure %d: %w", id, err)
			}
		}
	}
	tx, err := env.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin history transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := history.BatchInsert(ctx, tx, historyRows); err != nil {
		return nil, fmt.Errorf("insert history: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit history: %w", err)
	}
	return data, nil
}
