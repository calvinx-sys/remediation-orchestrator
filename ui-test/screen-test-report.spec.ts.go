// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"encoding/json"
	"math/rand"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

var (
	seedNow         = time.Now()
	resultStatuses  = []string{"FAILED", "PASSED", "ERRORED", "SKIPPED", "UNKNOWN", "CANCELLED"}
	totalTestCount  = 50
	totalRuns       = 4
	runIDPrefix     = "test-run-id-"
	workflowIDConst = "test-workflow-id"
	hostnameConst   = "test-hostname"
	// Metrics report UI is only for MNST/MRST/WLST
	mnstMetricsSeedRunID = runIDPrefix + "mnst-metrics"

	// Deterministic names for metrics report Playwright coverage (per-test vs per-host + throughput matrix).
	metricsReportPerTestSeedName = "metric-report-per-test-uiv3"
	metricsReportPerHostSeedName = "metric-report-per-host-uiv3"
	// Extra screentest_run_results rows for metrics-report URLs (not in mockTests); single-node report counts these too.
	// Must match the number of insertExtraMetricsReportSeed calls below.
	metricsReportSeedExtraResultCount = 2

	// One SNST summary gets a run-level extensions payload so the report page's
	// Extensions accordion is exercised; the marker value is asserted verbatim.
	reportExtensionsMarker = "ui-test-ext-marker"
	reportExtensionsJSON   = `{"schema_version":"1","summary":{"passed":1,"failed":0},"marker":"` + reportExtensionsMarker + `"}`
)

type testResult struct {
	testName   string
	testStatus string
	startTime  time.Time
	endTime    time.Time
	metrics    []*parser.ParsedMetric
	failures   []*parser.ParsedFailure
}

func f64Ptr(f float64) *float64 { return &f }
func boolPtr(b bool) *bool      { return &b }
func strPtr(s string) *string   { return &s }

func createMetrics(testName string) []*parser.ParsedMetric {
	return []*parser.ParsedMetric{
		{MetricName: testName + "-metric-1", ValueText: "100", ValueNumeric: f64Ptr(100), ValueType: "number", Unit: strPtr("ms"), Passed: boolPtr(false), ExpectedValue: f64Ptr(200), ThresholdMin: f64Ptr(150), ThresholdMax: f64Ptr(300), ValueDelta: f64Ptr(10)},
		{MetricName: testName + "-metric-2", ValueText: "true", ValueNumeric: f64Ptr(1.0), ValueType: "boolean", Passed: boolPtr(true), ExpectedValue: f64Ptr(1.0), ThresholdMin: f64Ptr(0.5), ThresholdMax: f64Ptr(1.5), ValueDelta: f64Ptr(0.5)},
		{MetricName: testName + "-metric-3", ValueText: "string value", ValueType: "string", Passed: nil, ExpectedValue: nil, ThresholdMin: nil, ThresholdMax: nil, ValueDelta: nil},
	}
}

func createFailures(testName string) []*parser.ParsedFailure {
	return []*parser.ParsedFailure{
		{TestName: testName, TestStep: strPtr(testName + "-dgemm"), ErrorMessage: "DGEMM below threshold on socket 0", NormalizedReason: strPtr("GPU compute regression on socket 0"), FailureCategory: strPtr("GPU"), FailureSeverity: strPtr("high"), LikelyRootCause: strPtr("thermal throttling")},
		{TestName: testName, TestStep: strPtr(testName + "-nccl_all_reduce"), ErrorMessage: "NCCL error: unhandled cuda error (peer access)", NormalizedReason: strPtr("Inter-GPU collectives failed on rank 2"), FailureCategory: strPtr("NETWORK"), FailureSeverity: strPtr("critical"), LikelyRootCause: strPtr("NVLink / PCIe link degradation")},
	}
}

func createTestResult(testName, testStatus string) *testResult {
	return &testResult{
		testName:   testName,
		testStatus: testStatus,
		startTime:  seedNow,
		endTime:    seedNow.Add(time.Minute),
		metrics:    createMetrics(testName),
		failures:   createFailures(testName),
	}
}

func optionalStr(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func insertResult(ctx context.Context, env *integration.TestEnvironment, summaryID int64, testName, artifactPath, failureReason string, mt *testResult) int64 {
	var rid int64
	err := env.Pool.QueryRow(ctx, `
		INSERT INTO screentest_run_results (
			tenant_uuid, summary_id, test_name, artifact_path, status, failure_reason, start_time, end_time
		) VALUES (
			@tenant_uuid, @summary_id, @test_name, @artifact_path, @status::screentest_test_status, @failure_reason, @start_time, @end_time
		) RETURNING id`,
		pgx.NamedArgs{
			"tenant_uuid":    tenant.DefaultTenantUUID,
			"summary_id":     summaryID,
			"test_name":      testName,
			"artifact_path":  artifactPath,
			"status":         mt.testStatus,
			"failure_reason": failureReason,
			"start_time":     mt.startTime,
			"end_time":       mt.endTime,
		}).Scan(&rid)
	if err != nil {
		env.T.Fatalf("insert screentest_run_results (%s): %v", testName, err)
	}
	return rid
}

func insertResultNode(ctx context.Context, env *integration.TestEnvironment, resultID int64, testName, hostname, hostStatus string) {
	_, err := env.Pool.Exec(ctx, `
		INSERT INTO screentest_run_results_nodes (tenant_uuid, result_id, hostname, host_status)
		VALUES (@tenant_uuid, @result_id, @hostname, @host_status::screentest_test_status)`,
		pgx.NamedArgs{
			"tenant_uuid": tenant.DefaultTenantUUID,
			"result_id":   resultID,
			"hostname":    hostname,
			"host_status": hostStatus,
		})
	if err != nil {
		env.T.Fatalf("insert screentest_run_results_nodes (%s): %v", testName, err)
	}
}

// hostname is optional: when non-nil, the metric row is scoped to that host (pairwise / per-host metrics).
func insertMetric(ctx context.Context, env *integration.TestEnvironment, resultID, summaryID int64, testName string, hostname *string, m *parser.ParsedMetric) {
	var sql string
	args := pgx.NamedArgs{
		"tenant_uuid":   tenant.DefaultTenantUUID,
		"result_id":     resultID,
		"summary_id":    summaryID,
		"metric_name":   m.MetricName,
		"value_text":    m.ValueText,
		"value_numeric": m.ValueNumeric,
		"value_type":    m.ValueType,
		"unit":          m.Unit,
		"threshold_min": m.ThresholdMin,
		"threshold_max": m.ThresholdMax,
		"value_delta":   m.ValueDelta,
		"passed":        m.Passed,
	}
	if hostname != nil {
		sql = `
		INSERT INTO screentest_run_result_metrics (
			tenant_uuid, result_id, summary_id, hostname, metric_name, value_text, value_numeric, value_type, unit,
			threshold_min, threshold_max, value_delta, passed
		) VALUES (
			@tenant_uuid, @result_id, @summary_id, @hostname, @metric_name, @value_text, @value_numeric, @value_type, @unit,
			@threshold_min, @threshold_max, @value_delta, @passed
		)`
		args["hostname"] = *hostname
	} else {
		sql = `
		INSERT INTO screentest_run_result_metrics (
			tenant_uuid, result_id, summary_id, metric_name, value_text, value_numeric, value_type, unit,
			threshold_min, threshold_max, value_delta, passed
		) VALUES (
			@tenant_uuid, @result_id, @summary_id, @metric_name, @value_text, @value_numeric, @value_type, @unit,
			@threshold_min, @threshold_max, @value_delta, @passed
		)`
	}
	_, err := env.Pool.Exec(ctx, sql, args)
	if err != nil {
		env.T.Fatalf("insert screentest_run_result_metrics (%s %s): %v", testName, m.MetricName, err)
	}
}

func insertFailure(ctx context.Context, env *integration.TestEnvironment, resultID int64, testName string, f *parser.ParsedFailure) {
	_, err := env.Pool.Exec(ctx, `
		INSERT INTO screentest_test_failures (
			tenant_uuid, result_id, test_name, test_step, error_message, normalized_reason,
			failure_category, failure_severity, likely_root_cause
		) VALUES (
			@tenant_uuid, @result_id, @test_name, @test_step, @error_message, @normalized_reason,
			@failure_category, @failure_severity, @likely_root_cause
		)`,
		pgx.NamedArgs{
			"tenant_uuid":       tenant.DefaultTenantUUID,
			"result_id":         resultID,
			"test_name":         testName,
			"test_step":         optionalStr(f.TestStep),
			"error_message":     f.ErrorMessage,
			"normalized_reason": optionalStr(f.NormalizedReason),
			"failure_category":  optionalStr(f.FailureCategory),
			"failure_severity":  optionalStr(f.FailureSeverity),
			"likely_root_cause": optionalStr(f.LikelyRootCause),
		})
	if err != nil {
		env.T.Fatalf("insert screentest_test_failures (%s): %v", testName, err)
	}
}

func init() {
	RegisterBeforeEnvStartedSetup("screen-test-report.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithModuleConfig("screentest", `max_parallel_tests = 2
validation_timeout = "180s"`),
			integration.WithModuleConfig("slurm", `
sync_interval = "5m"
breakfix_batch_size = 5
scontrol_node_tag = "scontrol-host"
managed_cluster_ids = ["test-cluster-1"]`),
			integration.WithModuleConfig("history", ``),
			integration.WithModuleConfig("noderegistry", ``),
		}
	})

	RegisterAfterEnvStartedSetup("screen-test-report.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		now := time.Now()
		var err error

		// Main SNST report rows are only SNST summaries; MNST metrics seed is separate.
		screenTestReportTotalRows := totalTestCount
		passedTestRows := totalTestCount / 2
		failedTestRows := totalTestCount / 4
		skippedTestRows := screenTestReportTotalRows - passedTestRows - failedTestRows

		mockTests := make(map[string]*testResult, totalTestCount)
		testRunIdx := make([]int, totalTestCount)
		for i := range totalTestCount {
			testName := "test-" + strconv.Itoa(i)
			st := resultStatuses[rand.Intn(len(resultStatuses))]
			mockTests[testName] = createTestResult(testName, st)
			testRunIdx[i] = rand.Intn(totalRuns)
		}

		runIDs := make([]string, totalRuns)
		for i := range totalRuns {
			runIDs[i] = runIDPrefix + strconv.Itoa(i)
		}

		scriptName := "test-script.star"
		entrypointName := "test-entrypoint"
		nodeSelection := `{"cluster_id": "test-cluster"}`
		maxParallelTests := 1
		requestedBy := "test-user"
		for i := range totalRuns {
			_, err = env.Pool.Exec(ctx, `
				INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, requested_by)
				VALUES (@tenant_uuid, @workflow_id, @run_id, @script_name, @entrypoint_name, @node_selection, @max_parallel_tests, @requested_by)`,
				pgx.NamedArgs{
					"tenant_uuid":        tenant.DefaultTenantUUID,
					"workflow_id":        workflowIDConst,
					"run_id":             runIDs[i],
					"script_name":        scriptName,
					"entrypoint_name":    entrypointName,
					"node_selection":     nodeSelection,
					"max_parallel_tests": maxParallelTests,
					"requested_by":       requestedBy,
				})
			if err != nil {
				env.T.Fatalf("insert screentest_runs: %v", err)
			}
		}
		_, err = env.Pool.Exec(ctx, `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, requested_by)
			VALUES (@tenant_uuid, @workflow_id, @run_id, @script_name, @entrypoint_name, @node_selection, @max_parallel_tests, @requested_by)`,
			pgx.NamedArgs{
				"tenant_uuid":        tenant.DefaultTenantUUID,
				"workflow_id":        workflowIDConst,
				"run_id":             mnstMetricsSeedRunID,
				"script_name":        scriptName,
				"entrypoint_name":    entrypointName,
				"node_selection":     nodeSelection,
				"max_parallel_tests": maxParallelTests,
				"requested_by":       requestedBy,
			})
		if err != nil {
			env.T.Fatalf("insert screentest_runs (MNST metrics seed): %v", err)
		}

		schemaVersion := "2.0.0"
		testType := "SNST"
		resultPath := "s3://maestro/test-result-path"
		summaryIDs := make([]int64, totalRuns)
		for i := range totalRuns {
			passed := rand.Intn(2) == 1
			err = env.Pool.QueryRow(ctx, `
				INSERT INTO screentest_run_summaries (
					tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed,
					total_tests, passed_tests, failed_tests, skipped_tests
				) VALUES (
					@tenant_uuid, @run_id, @test_timestamp, @schema_version, @test_type, @result_path, @overall_passed,
					@total_tests, @passed_tests, @failed_tests, @skipped_tests
				) RETURNING id`,
				pgx.NamedArgs{
					"tenant_uuid":    tenant.DefaultTenantUUID,
					"run_id":         runIDs[i],
					"test_timestamp": now,
					"schema_version": schemaVersion,
					"test_type":      testType,
					"result_path":    resultPath,
					"overall_passed": passed,
					"total_tests":    screenTestReportTotalRows,
					"passed_tests":   passedTestRows,
					"failed_tests":   failedTestRows,
					"skipped_tests":  skippedTestRows,
				}).Scan(&summaryIDs[i])
			if err != nil {
				env.T.Fatalf("insert screentest_run_summaries: %v", err)
			}
		}

		_, err = env.Pool.Exec(ctx, `
			UPDATE screentest_run_summaries SET extensions = @extensions::jsonb WHERE id = @id`,
			pgx.NamedArgs{
				"extensions": reportExtensionsJSON,
				"id":         summaryIDs[0],
			})
		if err != nil {
			env.T.Fatalf("update screentest_run_summaries extensions: %v", err)
		}

		var mnstMetricsSummaryID int64
		err = env.Pool.QueryRow(ctx, `
			INSERT INTO screentest_run_summaries (
				tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed,
				total_tests, passed_tests, failed_tests, skipped_tests
			) VALUES (
				@tenant_uuid, @run_id, @test_timestamp, @schema_version, @test_type, @result_path, @overall_passed,
				@total_tests, @passed_tests, @failed_tests, @skipped_tests
			) RETURNING id`,
			pgx.NamedArgs{
				"tenant_uuid":    tenant.DefaultTenantUUID,
				"run_id":         mnstMetricsSeedRunID,
				"test_timestamp": now,
				"schema_version": schemaVersion,
				"test_type":      "MNST",
				"result_path":    resultPath,
				"overall_passed": true,
				"total_tests":    metricsReportSeedExtraResultCount,
				"passed_tests":   metricsReportSeedExtraResultCount,
				"failed_tests":   0,
				"skipped_tests":  0,
			}).Scan(&mnstMetricsSummaryID)
		if err != nil {
			env.T.Fatalf("insert screentest_run_summaries (MNST metrics seed): %v", err)
		}

		artifactPath := "s3://maestro/test-artifact-path"
		failureReason := "test-failure-reason"
		resultIDs := make([]int64, totalTestCount)
		for i := range totalTestCount {
			testName := "test-" + strconv.Itoa(i)
			mt := mockTests[testName]
			sid := summaryIDs[testRunIdx[i]]
			resultIDs[i] = insertResult(ctx, env, sid, testName, artifactPath, failureReason, mt)
		}

		orchestrationID := int64(1)
		testKind := "test-test-kind"
		groupID := "test-group-id"
		eventType := "PASSED"
		phaseNumber := 1
		orchestrationRunID := runIDs[0]

		historyArgs := func(entityType string, runID string) pgx.NamedArgs {
			return pgx.NamedArgs{
				"tenant_uuid":      tenant.DefaultTenantUUID,
				"orchestration_id": orchestrationID,
				"entity_type":      entityType,
				"test_kind":        testKind,
				"event_type":       eventType,
				"workflow_id":      workflowIDConst,
				"run_id":           runID,
				"phase_number":     phaseNumber,
				"group_id":         groupID,
				"hostname":         hostnameConst,
			}
		}

		_, err = env.Pool.Exec(ctx, `
			INSERT INTO screentest_history (
				tenant_uuid, orchestration_id, entity_type, test_kind, event_type, workflow_id, run_id, phase_number, group_id, hostname
			) VALUES (
				@tenant_uuid, @orchestration_id, @entity_type::screentest_entity_type, @test_kind, @event_type::screentest_event_type,
				@workflow_id, @run_id, @phase_number, @group_id, @hostname
			)`,
			historyArgs("orchestration", orchestrationRunID))
		if err != nil {
			env.T.Fatalf("insert screentest_history orchestration: %v", err)
		}
		for i := range totalRuns {
			_, err = env.Pool.Exec(ctx, `
				INSERT INTO screentest_history (
					tenant_uuid, orchestration_id, entity_type, test_kind, event_type, workflow_id, run_id, phase_number, group_id, hostname
				) VALUES (
					@tenant_uuid, @orchestration_id, @entity_type::screentest_entity_type, @test_kind, @event_type::screentest_event_type,
					@workflow_id, @run_id, @phase_number, @group_id, @hostname
				)`,
				historyArgs("group", runIDs[i]))
			if err != nil {
				env.T.Fatalf("insert screentest_history group: %v", err)
			}
		}
		_, err = env.Pool.Exec(ctx, `
			INSERT INTO screentest_history (
				tenant_uuid, orchestration_id, entity_type, test_kind, event_type, workflow_id, run_id, phase_number, group_id, hostname
			) VALUES (
				@tenant_uuid, @orchestration_id, @entity_type::screentest_entity_type, @test_kind, @event_type::screentest_event_type,
				@workflow_id, @run_id, @phase_number, @group_id, @hostname
			)`,
			historyArgs("group", mnstMetricsSeedRunID))
		if err != nil {
			env.T.Fatalf("insert screentest_history group (MNST metrics seed): %v", err)
		}

		for i := range totalTestCount {
			testName := "test-" + strconv.Itoa(i)
			mt := mockTests[testName]
			insertResultNode(ctx, env, resultIDs[i], testName, hostnameConst, mt.testStatus)
		}

		for i := range totalTestCount {
			testName := "test-" + strconv.Itoa(i)
			mt := mockTests[testName]
			rid := resultIDs[i]
			sid := summaryIDs[testRunIdx[i]]
			for _, m := range mt.metrics {
				insertMetric(ctx, env, rid, sid, testName, nil, m)
			}
		}

		for i := range totalTestCount {
			testName := "test-" + strconv.Itoa(i)
			mt := mockTests[testName]
			rid := resultIDs[i]
			for _, f := range mt.failures {
				insertFailure(ctx, env, rid, testName, f)
			}
		}

		insertExtraMetricsReportSeed := func(testName string, perHostPairwise bool) {
			sid := mnstMetricsSummaryID
			mt := createTestResult(testName, "PASSED")
			rid := insertResult(ctx, env, sid, testName, artifactPath, failureReason, mt)
			insertResultNode(ctx, env, rid, testName, hostnameConst, mt.testStatus)
			if perHostPairwise {
				pairwise := "nvl-a → nvl-b"
				passedRx := true
				passedTx := true
				for _, row := range []struct {
					metric string
					val    float64
					passed *bool
				}{
					{"rx_bits_per_second", 9.5e8, &passedRx},
					{"tx_bits_per_second", 8.8e8, &passedTx},
				} {
					val := row.val
					insertMetric(ctx, env, rid, sid, testName, &pairwise, &parser.ParsedMetric{
						MetricName:   row.metric,
						ValueText:    strconv.FormatFloat(row.val, 'g', -1, 64),
						ValueNumeric: &val,
						ValueType:    "number",
						Unit:         strPtr("bit/s"),
						ThresholdMin: f64Ptr(1e8),
						ThresholdMax: f64Ptr(2e9),
						ValueDelta:   f64Ptr(0),
						Passed:       row.passed,
					})
				}
				// Pairwise rows use a host label; add aggregate (NULL-hostname) metrics so the grid still has test-level rows.
				for _, m := range createMetrics(testName) {
					insertMetric(ctx, env, rid, sid, testName, nil, m)
				}
				for _, f := range mt.failures {
					insertFailure(ctx, env, rid, testName, f)
				}
				return
			}
			for _, m := range mt.metrics {
				insertMetric(ctx, env, rid, sid, testName, nil, m)
			}
			for _, f := range mt.failures {
				insertFailure(ctx, env, rid, testName, f)
			}
		}
		insertExtraMetricsReportSeed(metricsReportPerTestSeedName, false)
		insertExtraMetricsReportSeed(metricsReportPerHostSeedName, true)

		// Seed a v2 run-level artifact linked to test-0's result row via
		// result_id. The Playwright test asserts the accordion header
		// equals the test name, pinning the report template's
		// $group.Label binding to the linked test result.
		const artifactGroupLabel = "test-0"
		artifactLocation := "s3://maestro/test-runs/run-0/" + hostnameConst + "/" + artifactGroupLabel + "/output.log"
		_, err = env.Pool.Exec(ctx, `
			INSERT INTO screentest_run_artifacts (
				tenant_uuid, summary_id, artifact_id, name, location, type, result_id
			) VALUES (
				@tenant_uuid, @summary_id, @artifact_id, @name, @location, @type, @result_id
			)`,
			pgx.NamedArgs{
				"tenant_uuid": tenant.DefaultTenantUUID,
				"summary_id":  summaryIDs[testRunIdx[0]],
				"artifact_id": "seed-artifact-test-0",
				"name":        "output.log",
				"location":    artifactLocation,
				"type":        "log",
				"result_id":   resultIDs[0],
			})
		if err != nil {
			env.T.Fatalf("insert screentest_run_artifacts: %v", err)
		}

		mockTestJSON, err := json.Marshal(mockTests)
		if err != nil {
			env.T.Fatalf("marshal mock tests: %v", err)
		}
		PassDataToPlaywrightTest(env.T, "screen-test-report.spec.ts", map[string]string{
			"SCREEN_TEST_WORKFLOW_ID":       workflowIDConst,
			"SCREEN_TEST_HOSTNAME":          hostnameConst,
			"TEST_RESULTS":                  string(mockTestJSON),
			"TOTAL_TESTS":                   strconv.Itoa(screenTestReportTotalRows),
			"METRICS_REPORT_PER_TEST_NAME":  metricsReportPerTestSeedName,
			"METRICS_REPORT_PER_HOST_NAME":  metricsReportPerHostSeedName,
			"EXPECTED_ARTIFACT_GROUP_LABEL": artifactGroupLabel,
			"SCREEN_TEST_EXTENSIONS_MARKER": reportExtensionsMarker,
		})
	})
}
