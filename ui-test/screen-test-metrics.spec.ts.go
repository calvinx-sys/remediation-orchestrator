// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"fmt"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
)

func init() {
	RegisterBeforeEnvStartedSetup("screen-test-metrics.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithModuleConfig("screentest", `max_parallel_tests = 2
validation_timeout = "180s"`),
		}
	})

	RegisterAfterEnvStartedSetup("screen-test-metrics.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		store := results.NewStore(env.Pool, nil)
		now := time.Now()

		hostname1 := "gpu-node-001"
		hostname2 := "gpu-node-002"

		makeRun := func(runID string, age time.Duration, bwH1, bwH2, latH1, latH2, allreduce, avgLat float64) *parser.ParsedResult {
			return &parser.ParsedResult{
				Summary: &parser.ParsedSummary{
					RunID:         runID,
					TestTimestamp: now.Add(-age),
					SchemaVersion: "1.0.2",
					TestType:      "SNST",
					ResultPath:    "/results/" + runID,
					OverallPassed: true,
					TotalTests:    2,
					PassedTests:   2,
				},
				Results: []*parser.ParsedTest{
					{
						TestName: "bandwidth_test",
						Status:   "PASSED",
						Nodes: []parser.ParsedNode{
							{Hostname: hostname1, HostStatus: ptr("PASSED")},
							{Hostname: hostname2, HostStatus: ptr("PASSED")},
						},
						Metrics: []parser.ParsedMetric{
							makeMetric(&hostname1, "busbw", bwH1, "GB/s", ptr(400.0)),
							makeMetric(&hostname2, "busbw", bwH2, "GB/s", ptr(400.0)),
							makeMetric(&hostname1, "latency", latH1, "us", nil),
							makeMetric(&hostname2, "latency", latH2, "us", nil),
						},
					},
					{
						TestName: "nccl_health",
						Status:   "PASSED",
						Nodes: []parser.ParsedNode{
							{Hostname: hostname1, HostStatus: ptr("PASSED")},
							{Hostname: hostname2, HostStatus: ptr("PASSED")},
						},
						Metrics: []parser.ParsedMetric{
							makeMetric(nil, "allreduce_busbw", allreduce, "GB/s", ptr(350.0)),
							makeMetric(nil, "avg_latency", avgLat, "us", nil),
						},
					},
				},
			}
		}

		for _, run := range []*parser.ParsedResult{
			makeRun("metrics-run-001", 24*time.Hour, 450.5, 420.3, 1.2, 1.5, 380.0, 2.1),
			makeRun("metrics-run-002", 12*time.Hour, 460.1, 435.7, 1.1, 1.4, 395.0, 1.9),
		} {
			if _, err := store.StoreResult(ctx, run); err != nil {
				env.T.Fatalf("Failed to store run: %v", err)
			}
		}

		// A dedicated run carries the config tags so the metric-explorer config
		// dropdowns populate. Seeded through the production screentest.Insert
		// path (run row + tag attachment) so a screentest_runs schema change
		// surfaces here instead of silently breaking a raw insert.
		const cfgRunID = "metrics-cfg-001"
		if err := screentest.Insert(ctx, env.Pool, &screentest.ScreenTestRun{
			WorkflowID:       "wf-" + cfgRunID,
			RunID:            cfgRunID,
			ScriptName:       "test.star",
			EntrypointName:   "fn",
			NodeSelection:    &screentest.NodeSelectionConfig{},
			MaxParallelTests: 1,
			Tags:             []string{"hw_config:gb200", "sw_config:cuda-13.0"},
		}); err != nil {
			env.T.Fatalf("seed config run: %v", err)
		}

		// Active threshold for bandwidth_test/busbw only — nccl_health metrics
		// deliberately have none, so the spec can assert both the band caption
		// and the 404 no-band path.
		lo, hi := 400.0, 470.0
		mean, stddev := 440.0, 15.0
		count := 42
		if err := store.SetActiveThresholds(ctx, []*results.DynamicThreshold{
			{
				TestName:     "bandwidth_test",
				MetricName:   "busbw",
				ThresholdMin: &lo,
				ThresholdMax: &hi,
				Unit:         ptr("GB/s"),
				SampleCount:  &count,
				SampleMean:   &mean,
				SampleStdDev: &stddev,
				Active:       true,
				GeneratedAt:  now.Add(-1 * time.Hour),
				CreatedBy:    "ui-test",
			},
		}); err != nil {
			env.T.Fatalf("Failed to set active threshold: %v", err)
		}

		PassDataToPlaywrightTest(env.T, "screen-test-metrics.spec.ts", map[string]string{
			"TEST_NAME_WITH_HOST_METRICS":    "bandwidth_test",
			"TEST_NAME_WITHOUT_HOST_METRICS": "nccl_health",
			"METRIC_WITH_HOST":               "busbw",
			"METRIC_WITHOUT_HOST":            "allreduce_busbw",
			"HW_CONFIG":                      "gb200",
			"SW_CONFIG":                      "cuda-13.0",
		})

		env.T.Logf("Seeded metric explorer test data: 2 runs, 2 tests")
	})
}

func makeMetric(hostname *string, name string, value float64, unit string, thresholdMin *float64) parser.ParsedMetric {
	return parser.ParsedMetric{
		Hostname:     hostname,
		MetricName:   name,
		ValueText:    fmt.Sprintf("%g", value),
		ValueNumeric: ptr(value),
		ValueType:    "number",
		Unit:         ptr(unit),
		ThresholdMin: thresholdMin,
		Passed:       ptr(true),
	}
}

func ptr[T any](v T) *T { return &v }
