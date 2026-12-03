-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

---- tern: disable-tx ----

-- Drop the bare-id companion indexes migration 175 added to keep
-- WHERE id = $1 / JOIN ON parent.id = child.fk lookups off seq-scan while the
-- results-cluster query layer was still tenant-blind. A later change threaded
-- tenant_uuid through every one of those call sites, so the lookups now lead
-- with tenant_uuid and are served by the compound PK (tenant_uuid, id) — or, for
-- classification_corrections, by the UNIQUE (tenant_uuid, failure_id). The
-- single-column indexes are dead weight once no query keys on the bare id.
--
-- CONCURRENTLY + disable-tx (matching migration 177 on screentest_history): an
-- ordinary DROP INDEX takes ACCESS EXCLUSIVE on each hot results table, stalling
-- live screentest traffic during rollout. disable-tx trades the migration's
-- atomicity for non-blocking DDL; IF EXISTS keeps a re-run after a partial
-- failure safe.

DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_run_summaries_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_run_results_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_test_failures_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_run_artifacts_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_failure_classifications_failure_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_classification_corrections_failure_id;

---- create above / drop below ----

-- Restore the companion indexes so a rollback to the tenant-blind query layer
-- keeps bare-id lookups fast. Plain (non-CONCURRENTLY) CREATE: tern honors
-- disable-tx only for the apply direction and runs reverts inside a transaction,
-- where CREATE INDEX CONCURRENTLY is illegal (SQLSTATE 25001). Rollback is an
-- exceptional path, so the brief SHARE lock during each rebuild is acceptable.
CREATE INDEX IF NOT EXISTS idx_screentest_run_summaries_id ON screentest_run_summaries (id);
CREATE INDEX IF NOT EXISTS idx_screentest_run_results_id ON screentest_run_results (id);
CREATE INDEX IF NOT EXISTS idx_screentest_test_failures_id ON screentest_test_failures (id);
CREATE INDEX IF NOT EXISTS idx_screentest_run_artifacts_id ON screentest_run_artifacts (id);
CREATE INDEX IF NOT EXISTS idx_screentest_failure_classifications_failure_id ON screentest_failure_classifications (failure_id);
CREATE INDEX IF NOT EXISTS idx_screentest_classification_corrections_failure_id ON screentest_classification_corrections (failure_id);
