// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package schema_test

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

// migration182BareIDIndexes are the companion indexes migration 175 added to
// keep bare-id lookups fast, and that migration 182 drops once the
// results-cluster query layer threads tenant_uuid.
var migration182BareIDIndexes = []string{
	"idx_screentest_run_summaries_id",
	"idx_screentest_run_results_id",
	"idx_screentest_test_failures_id",
	"idx_screentest_run_artifacts_id",
	"idx_screentest_failure_classifications_failure_id",
	"idx_screentest_classification_corrections_failure_id",
}

// TestMigrateTo182_DropsBareIDIndexes pins that migration 182 removes all six
// companion indexes once tenant_uuid is threaded — a future migration that
// re-adds a bare-id index (regressing the scoping win) trips this test.
func TestMigrateTo182_DropsBareIDIndexes(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	// Before 182 (at 181) every companion index exists.
	schematest.MigrateTo(t, pool, 181)
	for _, idx := range migration182BareIDIndexes {
		assertScreentestIndexExists(t, pool, idx)
	}

	schematest.MigrateTo(t, pool, 182)

	for _, idx := range migration182BareIDIndexes {
		if screentestIndexExists(t, pool, idx) {
			t.Errorf("index %s still exists after migration 182, want dropped", idx)
		}
	}
}

// TestMigrateTo182_DownRestoresBareIDIndexes pins that the down migration
// recreates every companion index, so a rollback to the tenant-blind query
// layer keeps bare-id lookups off seq-scan.
func TestMigrateTo182_DownRestoresBareIDIndexes(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	schematest.MigrateTo(t, pool, 182)
	for _, idx := range migration182BareIDIndexes {
		if screentestIndexExists(t, pool, idx) {
			t.Errorf("index %s exists after migration 182, want dropped", idx)
		}
	}

	schematest.MigrateTo(t, pool, 181)
	for _, idx := range migration182BareIDIndexes {
		assertScreentestIndexExists(t, pool, idx)
	}
}

// screentestIndexExists reports whether a b-tree index with the given name is
// present. It is the inverse of assertScreentestIndexExists, used to assert an
// index has been dropped.
func screentestIndexExists(t *testing.T, pool *pgxpool.Pool, indexName string) bool {
	t.Helper()
	var exists bool
	if err := pool.QueryRow(t.Context(), `
		SELECT EXISTS (
			SELECT 1 FROM pg_class WHERE relname = @index_name AND relkind = 'i'
		)
	`, pgx.NamedArgs{"index_name": indexName}).Scan(&exists); err != nil {
		t.Fatalf("query %s existence: %v", indexName, err)
	}
	return exists
}
