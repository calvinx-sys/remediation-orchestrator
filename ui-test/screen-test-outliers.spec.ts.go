// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
)

func init() {
	RegisterAfterEnvStartedSetup("screen-test-outliers.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		store := results.NewStore(env.Pool, nil)
		now := time.Now()

		const (
			testName   = "nccl_allreduce"
			metricName = "busbw"
		)

		hostname := "gpu-node-outlier"
		valueOut := 99.0

		// Seed a run > 1 day old so a lookback_days=1 query returns empty
		// (exercises the empty-state UI). The 90-day default lookback used
		// by the populated-grid test still includes it.
		oldRun := &parser.ParsedResult{
			Summary: &parser.ParsedSummary{
				RunID:         "outlier-run-001",
				TestTimestamp: now.Add(-48 * time.Hour),
				SchemaVersion: "1.0.2",
				TestType:      "SNST",
				ResultPath:    "/results/outlier-run-001",
				OverallPassed: true,
				TotalTests:    1,
				PassedTests:   1,
			},
			Results: []*parser.ParsedTest{
				{
					TestName: testName,
					Status:   "PASSED",
					Nodes: []parser.ParsedNode{
						{Hostname: hostname, HostStatus: ptr("PASSED")},
					},
					Metrics: []parser.ParsedMetric{
						makeOutlierMetric(&hostname, metricName, valueOut, "GB/s"),
					},
				},
			},
		}
		if _, err := store.StoreResult(ctx, oldRun); err != nil {
			env.T.Fatalf("Failed to store outlier run: %v", err)
		}

		// Seed enough additional outliers to exceed one page (DEFAULT_PAGE_SIZE
		// is 50), exercising the grid's client-side pagination. All are older
		// than the nccl_allreduce run above, so that run still sorts first
		// (timestamp DESC), and all are >1 day old so the lookback=1 empty-state
		// case stays empty.
		const (
			bulkTestName   = "bulk_test"
			bulkMetricName = "bulk_metric"
			bulkOutliers   = 55
		)
		for i := 0; i < bulkOutliers; i++ {
			bulkHost := fmt.Sprintf("bulk-host-%02d", i)
			bulkRun := &parser.ParsedResult{
				Summary: &parser.ParsedSummary{
					RunID:         fmt.Sprintf("bulk-outlier-%03d", i),
					TestTimestamp: now.Add(-time.Duration(3+i) * 24 * time.Hour),
					SchemaVersion: "1.0.2",
					TestType:      "SNST",
					ResultPath:    fmt.Sprintf("/results/bulk-outlier-%03d", i),
					OverallPassed: true,
					TotalTests:    1,
					PassedTests:   1,
				},
				Results: []*parser.ParsedTest{
					{
						TestName: bulkTestName,
						Status:   "PASSED",
						Nodes: []parser.ParsedNode{
							{Hostname: bulkHost, HostStatus: ptr("PASSED")},
						},
						Metrics: []parser.ParsedMetric{
							makeOutlierMetric(&bulkHost, bulkMetricName, 100.0, "GB/s"),
						},
					},
				},
			}
			if _, err := store.StoreResult(ctx, bulkRun); err != nil {
				env.T.Fatalf("Failed to store bulk outlier run %d: %v", i, err)
			}
		}

		lo, hi := -1.0, 5.0
		mean, stddev := 2.0, 1.0
		count := 100
		bulkLo, bulkHi := 0.0, 10.0
		if err := store.SetActiveThresholds(ctx, []*results.DynamicThreshold{
			{
				TestName:     testName,
				MetricName:   metricName,
				ThresholdMin: &lo,
				ThresholdMax: &hi,
				SampleCount:  &count,
				SampleMean:   &mean,
				SampleStdDev: &stddev,
				Active:       true,
				GeneratedAt:  now.Add(-1 * time.Hour),
				CreatedBy:    "ui-test",
			},
			{
				TestName:     bulkTestName,
				MetricName:   bulkMetricName,
				ThresholdMin: &bulkLo,
				ThresholdMax: &bulkHi,
				SampleCount:  &count,
				SampleMean:   &mean,
				SampleStdDev: &stddev,
				Active:       true,
				GeneratedAt:  now.Add(-1 * time.Hour),
				CreatedBy:    "ui-test",
			},
		}); err != nil {
			env.T.Fatalf("Failed to set active thresholds: %v", err)
		}

		PassDataToPlaywrightTest(env.T, "screen-test-outliers.spec.ts", map[string]string{
			"TEST_NAME_WITH_OUTLIER": testName,
			"METRIC_WITH_OUTLIER":    metricName,
			"BULK_TEST_NAME":         bulkTestName,
			"BULK_METRIC_NAME":       bulkMetricName,
			"BULK_OUTLIER_COUNT":     strconv.Itoa(bulkOutliers),
		})

		env.T.Logf("Seeded outlier dashboard test data: 1 run with metric value %g outside threshold [%g, %g]", valueOut, lo, hi)
	})
}

func makeOutlierMetric(hostname *string, name string, value float64, unit string) parser.ParsedMetric {
	return parser.ParsedMetric{
		Hostname:     hostname,
		MetricName:   name,
		ValueText:    fmt.Sprintf("%g", value),
		ValueNumeric: ptr(value),
		ValueType:    "number",
		Unit:         ptr(unit),
		Passed:       ptr(true),
	}
}
