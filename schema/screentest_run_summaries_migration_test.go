// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package schema_test

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

// Migration 175 rebuilds the partial unique indexes on
// screentest_classification_metrics to include tenant_uuid in the key.
// This test pins both halves:
//  1. The run-level index actually rebuilt under the same name (so we
//     didn't accidentally leave the pre-175 non-tenant version behind).
//  2. After the rebuild, the index's key includes tenant_uuid — proving
//     tenant scoping is actually in effect for the failure_id-IS-NULL
//     branch (the bug that the original migration draft risked
//     introducing if the DROP name had drifted from the CREATE name).
//
// Note: the source name `uniq_screentest_classification_metrics_per_summary_step_runlevel`
// is 64 bytes, one over Postgres's default NAMEDATALEN-1 = 63. Postgres
// silently truncates and stores the index under the 63-byte name ending
// in `_runleve`. The SQL author writes the full name; pg_class reports
// the truncated one. We assert against the stored (truncated) name.
func TestMigrateTo175_RebuildsClassificationMetricsRunLevelUniqueIndex(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	// Postgres truncates the run-level index name at 63 bytes — see the
	// godoc above.
	const storedName = "uniq_screentest_classification_metrics_per_summary_step_runleve"

	// Pre-state: migration 162 created the run-level index with no
	// tenant scoping. Verify it exists before 175 runs so we know we
	// are exercising the rebuild path, not creating from scratch.
	schematest.MigrateTo(t, pool, 172)
	assertScreentestIndexExists(t, pool, storedName)
	assertScreentestIndexColumns(t, pool, storedName, "summary_id, step")

	schematest.MigrateTo(t, pool, 175)

	// After 175 the same name still resolves to a single index — no
	// drifted-name sibling left behind by a DROP/CREATE mismatch — and
	// the key now includes tenant_uuid so cross-tenant inserts of the
	// same (summary_id, step) no longer collide.
	assertScreentestIndexExists(t, pool, storedName)
	assertScreentestIndexColumns(t, pool, storedName, "tenant_uuid, summary_id, step")

	// Phase 4 companion indexes: the compound PK can no longer serve
	// the bare WHERE id = / WHERE failure_id = paths in results/store.go
	// and failure_classification_store.go. These six indexes pin those
	// paths off seq-scan until query parameterization threads tenant_uuid through every
	// call site. Asserting them here catches a future migration that
	// drops one accidentally.
	for _, idx := range []string{
		"idx_screentest_run_summaries_id",
		"idx_screentest_run_results_id",
		"idx_screentest_test_failures_id",
		"idx_screentest_run_artifacts_id",
		"idx_screentest_failure_classifications_failure_id",
		"idx_screentest_classification_corrections_failure_id",
	} {
		assertScreentestIndexExists(t, pool, idx)
	}
}
