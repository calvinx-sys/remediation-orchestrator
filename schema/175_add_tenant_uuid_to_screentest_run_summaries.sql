-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add tenant_uuid to the screentest results-table cluster: screentest_run_summaries
-- and the full FK closure rooted at it. Companion to migration 165,
-- which did the same for the screentest_runs cluster.
--
-- Compound PK/FK pattern: every table gets PRIMARY KEY (tenant_uuid, <original_pk>);
-- every FK becomes (tenant_uuid, fk_col) -> parent(tenant_uuid, pk_col), so a child
-- row can never reference a parent in another tenant.
--
-- Default tenant '00000000-0000-0000-0000-000000000001' backfills all existing rows.
-- No deployed environment is multi-tenant today; this is a structural preparation step.
--
-- run_summaries is the root: migration 075 dropped its FK to screentest_runs, so its
-- run_id is an independent UNIQUE text column (child-workflow Temporal RunID), not a
-- reference into the runs cluster. screentest_dynamic_thresholds is deliberately
-- excluded (no FK into this graph).
--
-- Strategy: drop every FK in the closure first so no PK rebuild is blocked, rebuild
-- all PKs/uniques as compound, then re-add every FK as compound.

-- ============================================================
-- Phase 1: drop all FKs in the closure
-- ============================================================

ALTER TABLE screentest_run_results            DROP CONSTRAINT IF EXISTS screentest_run_results_summary_id_fkey;
ALTER TABLE screentest_run_results_nodes      DROP CONSTRAINT IF EXISTS screentest_run_results_nodes_result_id_fkey;
ALTER TABLE screentest_test_failures          DROP CONSTRAINT IF EXISTS screentest_test_failures_result_id_fkey;
ALTER TABLE screentest_overrides              DROP CONSTRAINT IF EXISTS screentest_overrides_summary_id_fkey;
ALTER TABLE screentest_overrides              DROP CONSTRAINT IF EXISTS screentest_overrides_result_id_fkey;
ALTER TABLE screentest_run_result_metrics     DROP CONSTRAINT IF EXISTS screentest_run_result_metrics_summary_id_fkey;
ALTER TABLE screentest_run_result_metrics     DROP CONSTRAINT IF EXISTS screentest_run_result_metrics_result_id_fkey;
ALTER TABLE screentest_run_artifacts          DROP CONSTRAINT IF EXISTS screentest_run_artifacts_summary_id_fkey;
ALTER TABLE screentest_run_artifacts          DROP CONSTRAINT IF EXISTS screentest_run_artifacts_result_id_fkey;
ALTER TABLE screentest_run_analyses           DROP CONSTRAINT IF EXISTS screentest_run_analyses_summary_id_fkey;
ALTER TABLE screentest_classification_corrections DROP CONSTRAINT IF EXISTS screentest_classification_corrections_failure_id_fkey;
ALTER TABLE screentest_classification_metrics DROP CONSTRAINT IF EXISTS screentest_classification_metrics_failure_id_fkey;
ALTER TABLE screentest_classification_metrics DROP CONSTRAINT IF EXISTS screentest_classification_metrics_summary_id_fkey;
ALTER TABLE screentest_failure_classifications DROP CONSTRAINT IF EXISTS screentest_failure_classifications_failure_id_fkey;

-- ============================================================
-- Phase 2: add tenant_uuid + rebuild PKs / uniques as compound
-- ============================================================

-- screentest_run_summaries (root)
ALTER TABLE screentest_run_summaries ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_run_summaries ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_run_summaries DROP CONSTRAINT IF EXISTS screentest_run_summaries_pkey;
ALTER TABLE screentest_run_summaries ADD PRIMARY KEY (tenant_uuid, id);
ALTER TABLE screentest_run_summaries DROP CONSTRAINT IF EXISTS screentest_run_summaries_run_id_key;
ALTER TABLE screentest_run_summaries ADD CONSTRAINT screentest_run_summaries_run_id_key UNIQUE (tenant_uuid, run_id);

-- screentest_run_results
ALTER TABLE screentest_run_results ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_run_results ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_run_results DROP CONSTRAINT IF EXISTS screentest_run_results_pkey;
ALTER TABLE screentest_run_results ADD PRIMARY KEY (tenant_uuid, id);

-- screentest_test_failures
ALTER TABLE screentest_test_failures ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_test_failures ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_test_failures DROP CONSTRAINT IF EXISTS screentest_test_failures_pkey;
ALTER TABLE screentest_test_failures ADD PRIMARY KEY (tenant_uuid, id);

-- screentest_run_results_nodes
ALTER TABLE screentest_run_results_nodes ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_run_results_nodes ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_run_results_nodes DROP CONSTRAINT IF EXISTS screentest_run_results_nodes_pkey;
ALTER TABLE screentest_run_results_nodes ADD PRIMARY KEY (tenant_uuid, id);

-- screentest_run_result_metrics
ALTER TABLE screentest_run_result_metrics ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_run_result_metrics ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_run_result_metrics DROP CONSTRAINT IF EXISTS screentest_run_result_metrics_pkey;
ALTER TABLE screentest_run_result_metrics ADD PRIMARY KEY (tenant_uuid, id);

-- screentest_overrides
ALTER TABLE screentest_overrides ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_overrides ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_overrides DROP CONSTRAINT IF EXISTS screentest_overrides_pkey;
ALTER TABLE screentest_overrides ADD PRIMARY KEY (tenant_uuid, id);

-- screentest_run_artifacts
ALTER TABLE screentest_run_artifacts ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_run_artifacts ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_run_artifacts DROP CONSTRAINT IF EXISTS screentest_run_artifacts_pkey;
ALTER TABLE screentest_run_artifacts ADD PRIMARY KEY (tenant_uuid, id);

-- screentest_run_analyses
ALTER TABLE screentest_run_analyses ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_run_analyses ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_run_analyses DROP CONSTRAINT IF EXISTS screentest_run_analyses_pkey;
ALTER TABLE screentest_run_analyses ADD PRIMARY KEY (tenant_uuid, id);
ALTER TABLE screentest_run_analyses DROP CONSTRAINT IF EXISTS screentest_run_analyses_summary_id_key;
ALTER TABLE screentest_run_analyses ADD CONSTRAINT screentest_run_analyses_summary_id_key UNIQUE (tenant_uuid, summary_id);

-- screentest_classification_corrections
ALTER TABLE screentest_classification_corrections ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_classification_corrections ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_classification_corrections DROP CONSTRAINT IF EXISTS screentest_classification_corrections_pkey;
ALTER TABLE screentest_classification_corrections ADD PRIMARY KEY (tenant_uuid, id);
ALTER TABLE screentest_classification_corrections DROP CONSTRAINT IF EXISTS screentest_classification_corrections_failure_id_key;
ALTER TABLE screentest_classification_corrections ADD CONSTRAINT screentest_classification_corrections_failure_id_key UNIQUE (tenant_uuid, failure_id);

-- screentest_classification_metrics
ALTER TABLE screentest_classification_metrics ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_classification_metrics ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_classification_metrics DROP CONSTRAINT IF EXISTS screentest_classification_metrics_pkey;
ALTER TABLE screentest_classification_metrics ADD PRIMARY KEY (tenant_uuid, id);
-- Widen the partial unique indexes that back the ON CONFLICT upserts.
DROP INDEX IF EXISTS uniq_screentest_classification_metrics_per_failure_step;
CREATE UNIQUE INDEX uniq_screentest_classification_metrics_per_failure_step
    ON screentest_classification_metrics (tenant_uuid, failure_id, step) WHERE (failure_id IS NOT NULL);
DROP INDEX IF EXISTS uniq_screentest_classification_metrics_per_summary_step_runlevel;
CREATE UNIQUE INDEX uniq_screentest_classification_metrics_per_summary_step_runlevel
    ON screentest_classification_metrics (tenant_uuid, summary_id, step) WHERE (failure_id IS NULL);

-- screentest_failure_classifications (PK becomes (tenant_uuid, failure_id); failure_id is the FK to test_failures)
ALTER TABLE screentest_failure_classifications ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_failure_classifications ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_failure_classifications DROP CONSTRAINT IF EXISTS screentest_failure_classifications_pkey;
ALTER TABLE screentest_failure_classifications ADD PRIMARY KEY (tenant_uuid, failure_id);

-- ============================================================
-- Phase 3: re-add all FKs as compound (parents now have (tenant_uuid, pk))
-- ============================================================

ALTER TABLE screentest_run_results ADD CONSTRAINT screentest_run_results_summary_id_fkey
    FOREIGN KEY (tenant_uuid, summary_id) REFERENCES screentest_run_summaries(tenant_uuid, id) ON DELETE CASCADE;

ALTER TABLE screentest_run_results_nodes ADD CONSTRAINT screentest_run_results_nodes_result_id_fkey
    FOREIGN KEY (tenant_uuid, result_id) REFERENCES screentest_run_results(tenant_uuid, id) ON DELETE CASCADE;

ALTER TABLE screentest_test_failures ADD CONSTRAINT screentest_test_failures_result_id_fkey
    FOREIGN KEY (tenant_uuid, result_id) REFERENCES screentest_run_results(tenant_uuid, id) ON DELETE CASCADE;

ALTER TABLE screentest_overrides ADD CONSTRAINT screentest_overrides_summary_id_fkey
    FOREIGN KEY (tenant_uuid, summary_id) REFERENCES screentest_run_summaries(tenant_uuid, id) ON DELETE CASCADE;
ALTER TABLE screentest_overrides ADD CONSTRAINT screentest_overrides_result_id_fkey
    FOREIGN KEY (tenant_uuid, result_id) REFERENCES screentest_run_results(tenant_uuid, id) ON DELETE CASCADE;

ALTER TABLE screentest_run_result_metrics ADD CONSTRAINT screentest_run_result_metrics_summary_id_fkey
    FOREIGN KEY (tenant_uuid, summary_id) REFERENCES screentest_run_summaries(tenant_uuid, id) ON DELETE CASCADE;
ALTER TABLE screentest_run_result_metrics ADD CONSTRAINT screentest_run_result_metrics_result_id_fkey
    FOREIGN KEY (tenant_uuid, result_id) REFERENCES screentest_run_results(tenant_uuid, id) ON DELETE CASCADE;

ALTER TABLE screentest_run_artifacts ADD CONSTRAINT screentest_run_artifacts_summary_id_fkey
    FOREIGN KEY (tenant_uuid, summary_id) REFERENCES screentest_run_summaries(tenant_uuid, id) ON DELETE CASCADE;
-- result_id keeps ON DELETE SET NULL semantics. The column-list form nulls only
-- result_id, never tenant_uuid (which is NOT NULL). Requires PostgreSQL 15+.
ALTER TABLE screentest_run_artifacts ADD CONSTRAINT screentest_run_artifacts_result_id_fkey
    FOREIGN KEY (tenant_uuid, result_id) REFERENCES screentest_run_results(tenant_uuid, id) ON DELETE SET NULL (result_id);

ALTER TABLE screentest_run_analyses ADD CONSTRAINT screentest_run_analyses_summary_id_fkey
    FOREIGN KEY (tenant_uuid, summary_id) REFERENCES screentest_run_summaries(tenant_uuid, id) ON DELETE CASCADE;

ALTER TABLE screentest_classification_corrections ADD CONSTRAINT screentest_classification_corrections_failure_id_fkey
    FOREIGN KEY (tenant_uuid, failure_id) REFERENCES screentest_test_failures(tenant_uuid, id) ON DELETE CASCADE;

ALTER TABLE screentest_classification_metrics ADD CONSTRAINT screentest_classification_metrics_failure_id_fkey
    FOREIGN KEY (tenant_uuid, failure_id) REFERENCES screentest_test_failures(tenant_uuid, id) ON DELETE CASCADE;
ALTER TABLE screentest_classification_metrics ADD CONSTRAINT screentest_classification_metrics_summary_id_fkey
    FOREIGN KEY (tenant_uuid, summary_id) REFERENCES screentest_run_summaries(tenant_uuid, id) ON DELETE CASCADE;

ALTER TABLE screentest_failure_classifications ADD CONSTRAINT screentest_failure_classifications_failure_id_fkey
    FOREIGN KEY (tenant_uuid, failure_id) REFERENCES screentest_test_failures(tenant_uuid, id) ON DELETE CASCADE;

-- ============================================================
-- Phase 4: preserve bare-id lookups. The compound PK (tenant_uuid, id) can no
-- longer serve WHERE id = $1 or JOIN ON parent.id = child.fk (id is non-leading).
-- These tables are looked up / joined by bare id (or bare failure_id) in
-- results/store.go and failure_classification_store.go; companion indexes
-- keep those paths off seq-scan until query parameterization
-- threads tenant_uuid through every call site.
-- ============================================================
CREATE INDEX IF NOT EXISTS idx_screentest_run_summaries_id ON screentest_run_summaries (id);
CREATE INDEX IF NOT EXISTS idx_screentest_run_results_id ON screentest_run_results (id);
CREATE INDEX IF NOT EXISTS idx_screentest_test_failures_id ON screentest_test_failures (id);
CREATE INDEX IF NOT EXISTS idx_screentest_run_artifacts_id ON screentest_run_artifacts (id);
CREATE INDEX IF NOT EXISTS idx_screentest_failure_classifications_failure_id ON screentest_failure_classifications (failure_id);
CREATE INDEX IF NOT EXISTS idx_screentest_classification_corrections_failure_id ON screentest_classification_corrections (failure_id);

---- create above / drop below ----

-- ============================================================
-- Rollback. Drop compound FKs, restore single-column PKs/uniques/indexes,
-- restore original FKs (with original ON DELETE semantics), drop tenant_uuid.
-- Children restored before parents only matters for FK re-add; we drop all FKs
-- first, revert every table, then re-add original FKs last.
-- ============================================================

DROP INDEX IF EXISTS idx_screentest_run_summaries_id;
DROP INDEX IF EXISTS idx_screentest_run_results_id;
DROP INDEX IF EXISTS idx_screentest_test_failures_id;
DROP INDEX IF EXISTS idx_screentest_run_artifacts_id;
DROP INDEX IF EXISTS idx_screentest_failure_classifications_failure_id;
DROP INDEX IF EXISTS idx_screentest_classification_corrections_failure_id;

-- Drop compound FKs
ALTER TABLE screentest_run_results            DROP CONSTRAINT IF EXISTS screentest_run_results_summary_id_fkey;
ALTER TABLE screentest_run_results_nodes      DROP CONSTRAINT IF EXISTS screentest_run_results_nodes_result_id_fkey;
ALTER TABLE screentest_test_failures          DROP CONSTRAINT IF EXISTS screentest_test_failures_result_id_fkey;
ALTER TABLE screentest_overrides              DROP CONSTRAINT IF EXISTS screentest_overrides_summary_id_fkey;
ALTER TABLE screentest_overrides              DROP CONSTRAINT IF EXISTS screentest_overrides_result_id_fkey;
ALTER TABLE screentest_run_result_metrics     DROP CONSTRAINT IF EXISTS screentest_run_result_metrics_summary_id_fkey;
ALTER TABLE screentest_run_result_metrics     DROP CONSTRAINT IF EXISTS screentest_run_result_metrics_result_id_fkey;
ALTER TABLE screentest_run_artifacts          DROP CONSTRAINT IF EXISTS screentest_run_artifacts_summary_id_fkey;
ALTER TABLE screentest_run_artifacts          DROP CONSTRAINT IF EXISTS screentest_run_artifacts_result_id_fkey;
ALTER TABLE screentest_run_analyses           DROP CONSTRAINT IF EXISTS screentest_run_analyses_summary_id_fkey;
ALTER TABLE screentest_classification_corrections DROP CONSTRAINT IF EXISTS screentest_classification_corrections_failure_id_fkey;
ALTER TABLE screentest_classification_metrics DROP CONSTRAINT IF EXISTS screentest_classification_metrics_failure_id_fkey;
ALTER TABLE screentest_classification_metrics DROP CONSTRAINT IF EXISTS screentest_classification_metrics_summary_id_fkey;
ALTER TABLE screentest_failure_classifications DROP CONSTRAINT IF EXISTS screentest_failure_classifications_failure_id_fkey;

-- Revert PKs / uniques / indexes and drop tenant_uuid
ALTER TABLE screentest_failure_classifications DROP CONSTRAINT IF EXISTS screentest_failure_classifications_pkey;
ALTER TABLE screentest_failure_classifications ADD PRIMARY KEY (failure_id);
ALTER TABLE screentest_failure_classifications ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_failure_classifications DROP COLUMN IF EXISTS tenant_uuid;

DROP INDEX IF EXISTS uniq_screentest_classification_metrics_per_failure_step;
DROP INDEX IF EXISTS uniq_screentest_classification_metrics_per_summary_step_runlevel;
ALTER TABLE screentest_classification_metrics DROP CONSTRAINT IF EXISTS screentest_classification_metrics_pkey;
ALTER TABLE screentest_classification_metrics ADD PRIMARY KEY (id);
ALTER TABLE screentest_classification_metrics ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_classification_metrics DROP COLUMN IF EXISTS tenant_uuid;
CREATE UNIQUE INDEX uniq_screentest_classification_metrics_per_failure_step
    ON screentest_classification_metrics (failure_id, step) WHERE (failure_id IS NOT NULL);
CREATE UNIQUE INDEX uniq_screentest_classification_metrics_per_summary_step_runlevel
    ON screentest_classification_metrics (summary_id, step) WHERE (failure_id IS NULL);

ALTER TABLE screentest_classification_corrections DROP CONSTRAINT IF EXISTS screentest_classification_corrections_failure_id_key;
ALTER TABLE screentest_classification_corrections DROP CONSTRAINT IF EXISTS screentest_classification_corrections_pkey;
ALTER TABLE screentest_classification_corrections ADD PRIMARY KEY (id);
ALTER TABLE screentest_classification_corrections ADD CONSTRAINT screentest_classification_corrections_failure_id_key UNIQUE (failure_id);
ALTER TABLE screentest_classification_corrections ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_classification_corrections DROP COLUMN IF EXISTS tenant_uuid;

ALTER TABLE screentest_run_analyses DROP CONSTRAINT IF EXISTS screentest_run_analyses_summary_id_key;
ALTER TABLE screentest_run_analyses DROP CONSTRAINT IF EXISTS screentest_run_analyses_pkey;
ALTER TABLE screentest_run_analyses ADD PRIMARY KEY (id);
ALTER TABLE screentest_run_analyses ADD CONSTRAINT screentest_run_analyses_summary_id_key UNIQUE (summary_id);
ALTER TABLE screentest_run_analyses ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_run_analyses DROP COLUMN IF EXISTS tenant_uuid;

ALTER TABLE screentest_run_artifacts DROP CONSTRAINT IF EXISTS screentest_run_artifacts_pkey;
ALTER TABLE screentest_run_artifacts ADD PRIMARY KEY (id);
ALTER TABLE screentest_run_artifacts ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_run_artifacts DROP COLUMN IF EXISTS tenant_uuid;

ALTER TABLE screentest_overrides DROP CONSTRAINT IF EXISTS screentest_overrides_pkey;
ALTER TABLE screentest_overrides ADD PRIMARY KEY (id);
ALTER TABLE screentest_overrides ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_overrides DROP COLUMN IF EXISTS tenant_uuid;

ALTER TABLE screentest_run_result_metrics DROP CONSTRAINT IF EXISTS screentest_run_result_metrics_pkey;
ALTER TABLE screentest_run_result_metrics ADD PRIMARY KEY (id);
ALTER TABLE screentest_run_result_metrics ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_run_result_metrics DROP COLUMN IF EXISTS tenant_uuid;

ALTER TABLE screentest_run_results_nodes DROP CONSTRAINT IF EXISTS screentest_run_results_nodes_pkey;
ALTER TABLE screentest_run_results_nodes ADD PRIMARY KEY (id);
ALTER TABLE screentest_run_results_nodes ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_run_results_nodes DROP COLUMN IF EXISTS tenant_uuid;

ALTER TABLE screentest_test_failures DROP CONSTRAINT IF EXISTS screentest_test_failures_pkey;
ALTER TABLE screentest_test_failures ADD PRIMARY KEY (id);
ALTER TABLE screentest_test_failures ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_test_failures DROP COLUMN IF EXISTS tenant_uuid;

ALTER TABLE screentest_run_results DROP CONSTRAINT IF EXISTS screentest_run_results_pkey;
ALTER TABLE screentest_run_results ADD PRIMARY KEY (id);
ALTER TABLE screentest_run_results ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_run_results DROP COLUMN IF EXISTS tenant_uuid;

ALTER TABLE screentest_run_summaries DROP CONSTRAINT IF EXISTS screentest_run_summaries_run_id_key;
ALTER TABLE screentest_run_summaries DROP CONSTRAINT IF EXISTS screentest_run_summaries_pkey;
ALTER TABLE screentest_run_summaries ADD PRIMARY KEY (id);
ALTER TABLE screentest_run_summaries ADD CONSTRAINT screentest_run_summaries_run_id_key UNIQUE (run_id);
ALTER TABLE screentest_run_summaries ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_run_summaries DROP COLUMN IF EXISTS tenant_uuid;

-- Restore original single-column FKs (original ON DELETE semantics)
ALTER TABLE screentest_run_results ADD CONSTRAINT screentest_run_results_summary_id_fkey
    FOREIGN KEY (summary_id) REFERENCES screentest_run_summaries(id) ON DELETE CASCADE;
ALTER TABLE screentest_run_results_nodes ADD CONSTRAINT screentest_run_results_nodes_result_id_fkey
    FOREIGN KEY (result_id) REFERENCES screentest_run_results(id) ON DELETE CASCADE;
ALTER TABLE screentest_test_failures ADD CONSTRAINT screentest_test_failures_result_id_fkey
    FOREIGN KEY (result_id) REFERENCES screentest_run_results(id) ON DELETE CASCADE;
ALTER TABLE screentest_overrides ADD CONSTRAINT screentest_overrides_summary_id_fkey
    FOREIGN KEY (summary_id) REFERENCES screentest_run_summaries(id) ON DELETE CASCADE;
ALTER TABLE screentest_overrides ADD CONSTRAINT screentest_overrides_result_id_fkey
    FOREIGN KEY (result_id) REFERENCES screentest_run_results(id) ON DELETE CASCADE;
ALTER TABLE screentest_run_result_metrics ADD CONSTRAINT screentest_run_result_metrics_summary_id_fkey
    FOREIGN KEY (summary_id) REFERENCES screentest_run_summaries(id) ON DELETE CASCADE;
ALTER TABLE screentest_run_result_metrics ADD CONSTRAINT screentest_run_result_metrics_result_id_fkey
    FOREIGN KEY (result_id) REFERENCES screentest_run_results(id) ON DELETE CASCADE;
ALTER TABLE screentest_run_artifacts ADD CONSTRAINT screentest_run_artifacts_summary_id_fkey
    FOREIGN KEY (summary_id) REFERENCES screentest_run_summaries(id) ON DELETE CASCADE;
ALTER TABLE screentest_run_artifacts ADD CONSTRAINT screentest_run_artifacts_result_id_fkey
    FOREIGN KEY (result_id) REFERENCES screentest_run_results(id) ON DELETE SET NULL;
ALTER TABLE screentest_run_analyses ADD CONSTRAINT screentest_run_analyses_summary_id_fkey
    FOREIGN KEY (summary_id) REFERENCES screentest_run_summaries(id) ON DELETE CASCADE;
ALTER TABLE screentest_classification_corrections ADD CONSTRAINT screentest_classification_corrections_failure_id_fkey
    FOREIGN KEY (failure_id) REFERENCES screentest_test_failures(id) ON DELETE CASCADE;
ALTER TABLE screentest_classification_metrics ADD CONSTRAINT screentest_classification_metrics_failure_id_fkey
    FOREIGN KEY (failure_id) REFERENCES screentest_test_failures(id) ON DELETE CASCADE;
ALTER TABLE screentest_classification_metrics ADD CONSTRAINT screentest_classification_metrics_summary_id_fkey
    FOREIGN KEY (summary_id) REFERENCES screentest_run_summaries(id) ON DELETE CASCADE;
ALTER TABLE screentest_failure_classifications ADD CONSTRAINT screentest_failure_classifications_failure_id_fkey
    FOREIGN KEY (failure_id) REFERENCES screentest_test_failures(id) ON DELETE CASCADE;
