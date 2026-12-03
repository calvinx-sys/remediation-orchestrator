-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add tenant_uuid to screentest_runs and all tables in its FK graph.
--
-- Compound PK pattern: every root table gets PRIMARY KEY (tenant_uuid, <original_pk>);
-- every child table gets (tenant_uuid, fk_col) → parent(tenant_uuid, pk_col).
-- screentest_node_locks PK rebuild (dropping cluster_id) deferred to a later migration.
--
-- Default tenant '00000000-0000-0000-0000-000000000001' backfills all existing rows.
-- No deployed environment is multi-tenant today; this is a structural preparation step.

-- ============================================================
-- screentest_tags
-- ============================================================

-- Drop FK from run_tag → tags so tags PK can be rebuilt.
ALTER TABLE screentest_run_tag DROP CONSTRAINT IF EXISTS screentest_run_tag_tag_id_fkey;

ALTER TABLE screentest_tags ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_tags ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_tags DROP CONSTRAINT IF EXISTS screentest_tags_pkey;
ALTER TABLE screentest_tags ADD PRIMARY KEY (tenant_uuid, id);
ALTER TABLE screentest_tags DROP CONSTRAINT IF EXISTS screentest_tags_value_key;
ALTER TABLE screentest_tags ADD CONSTRAINT screentest_tags_value_key UNIQUE (tenant_uuid, value);

-- ============================================================
-- screentest_runs
-- ============================================================

-- Drop FKs from all direct children so runs PK can be rebuilt.
ALTER TABLE screentest_run_tag DROP CONSTRAINT IF EXISTS screentest_run_tag_run_id_fkey;
ALTER TABLE screentest_runs_nodes DROP CONSTRAINT IF EXISTS screentest_runs_nodes_run_id_fkey;
ALTER TABLE screentest_subscriptions DROP CONSTRAINT IF EXISTS screentest_subscriptions_run_id_fkey;
ALTER TABLE screentest_phase_runs DROP CONSTRAINT IF EXISTS screentest_phase_runs_screentest_run_id_fkey;

ALTER TABLE screentest_runs ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_runs ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_runs DROP CONSTRAINT IF EXISTS screentest_runs_pkey;
ALTER TABLE screentest_runs ADD PRIMARY KEY (tenant_uuid, run_id);

-- ============================================================
-- screentest_run_tag
-- ============================================================

ALTER TABLE screentest_run_tag ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_run_tag ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_run_tag DROP CONSTRAINT IF EXISTS screentest_run_tag_pkey;
ALTER TABLE screentest_run_tag ADD PRIMARY KEY (tenant_uuid, run_id, tag_id);
ALTER TABLE screentest_run_tag ADD CONSTRAINT screentest_run_tag_run_id_fkey
    FOREIGN KEY (tenant_uuid, run_id) REFERENCES screentest_runs(tenant_uuid, run_id) ON DELETE CASCADE;
ALTER TABLE screentest_run_tag ADD CONSTRAINT screentest_run_tag_tag_id_fkey
    FOREIGN KEY (tenant_uuid, tag_id) REFERENCES screentest_tags(tenant_uuid, id) ON DELETE CASCADE;

-- ============================================================
-- screentest_runs_nodes
-- ============================================================

ALTER TABLE screentest_runs_nodes ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_runs_nodes ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_runs_nodes DROP CONSTRAINT IF EXISTS screentest_runs_nodes_pkey;
ALTER TABLE screentest_runs_nodes ADD PRIMARY KEY (tenant_uuid, run_id, hostname);
ALTER TABLE screentest_runs_nodes ADD CONSTRAINT screentest_runs_nodes_run_id_fkey
    FOREIGN KEY (tenant_uuid, run_id) REFERENCES screentest_runs(tenant_uuid, run_id) ON DELETE CASCADE;

-- ============================================================
-- screentest_subscriptions
-- ============================================================

ALTER TABLE screentest_subscriptions ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_subscriptions ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_subscriptions DROP CONSTRAINT IF EXISTS screentest_subscriptions_pkey;
ALTER TABLE screentest_subscriptions ADD PRIMARY KEY (tenant_uuid, user_email, run_id);
ALTER TABLE screentest_subscriptions ADD CONSTRAINT screentest_subscriptions_run_id_fkey
    FOREIGN KEY (tenant_uuid, run_id) REFERENCES screentest_runs(tenant_uuid, run_id) ON DELETE CASCADE;

-- ============================================================
-- screentest_node_locks
-- ============================================================

-- FK is NOT VALID: run_id was added to screentest_node_locks in migration 066 (2026-01-08);
-- rows written before that have NULL run_id. Postgres exempts NULL FK columns from enforcement,
-- so VALIDATE CONSTRAINT would pass, but those rows are not fully referentially intact.
-- PK rebuild (dropping cluster_id) deferred to a later migration.
ALTER TABLE screentest_node_locks ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_node_locks ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_node_locks ADD CONSTRAINT screentest_node_locks_run_id_fkey
    FOREIGN KEY (tenant_uuid, run_id) REFERENCES screentest_runs(tenant_uuid, run_id) NOT VALID;

-- ============================================================
-- screentest_phase_runs
-- ============================================================

-- Drop FK from node_group_runs → phase_runs so phase_runs PK can be rebuilt.
ALTER TABLE screentest_node_group_runs DROP CONSTRAINT IF EXISTS screentest_node_group_runs_phase_run_id_fkey;

ALTER TABLE screentest_phase_runs ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_phase_runs ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_phase_runs DROP CONSTRAINT IF EXISTS screentest_phase_runs_pkey;
ALTER TABLE screentest_phase_runs ADD PRIMARY KEY (tenant_uuid, id);
ALTER TABLE screentest_phase_runs DROP CONSTRAINT IF EXISTS uq_screentest_phase_runs_run_phase;
ALTER TABLE screentest_phase_runs ADD CONSTRAINT uq_screentest_phase_runs_run_phase
    UNIQUE (tenant_uuid, screentest_run_id, phase_number);
ALTER TABLE screentest_phase_runs ADD CONSTRAINT screentest_phase_runs_screentest_run_id_fkey
    FOREIGN KEY (tenant_uuid, screentest_run_id) REFERENCES screentest_runs(tenant_uuid, run_id) ON DELETE CASCADE;

-- ============================================================
-- screentest_node_group_runs
-- ============================================================

ALTER TABLE screentest_node_group_runs ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_node_group_runs ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_node_group_runs DROP CONSTRAINT IF EXISTS screentest_node_group_runs_pkey;
ALTER TABLE screentest_node_group_runs ADD PRIMARY KEY (tenant_uuid, id);
ALTER TABLE screentest_node_group_runs DROP CONSTRAINT IF EXISTS uq_screentest_node_group_runs_phase_group;
ALTER TABLE screentest_node_group_runs ADD CONSTRAINT uq_screentest_node_group_runs_phase_group
    UNIQUE (tenant_uuid, phase_run_id, group_id);
ALTER TABLE screentest_node_group_runs ADD CONSTRAINT screentest_node_group_runs_phase_run_id_fkey
    FOREIGN KEY (tenant_uuid, phase_run_id) REFERENCES screentest_phase_runs(tenant_uuid, id) ON DELETE CASCADE;

---- create above / drop below ----

-- ============================================================
-- screentest_node_group_runs
-- ============================================================

ALTER TABLE screentest_node_group_runs DROP CONSTRAINT IF EXISTS screentest_node_group_runs_phase_run_id_fkey;
ALTER TABLE screentest_node_group_runs DROP CONSTRAINT IF EXISTS uq_screentest_node_group_runs_phase_group;
ALTER TABLE screentest_node_group_runs ADD CONSTRAINT uq_screentest_node_group_runs_phase_group UNIQUE (phase_run_id, group_id);
ALTER TABLE screentest_node_group_runs DROP CONSTRAINT IF EXISTS screentest_node_group_runs_pkey;
ALTER TABLE screentest_node_group_runs ADD PRIMARY KEY (id);
ALTER TABLE screentest_node_group_runs ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_node_group_runs DROP COLUMN IF EXISTS tenant_uuid;

-- ============================================================
-- screentest_phase_runs
-- ============================================================

ALTER TABLE screentest_phase_runs DROP CONSTRAINT IF EXISTS screentest_phase_runs_screentest_run_id_fkey;
ALTER TABLE screentest_phase_runs DROP CONSTRAINT IF EXISTS uq_screentest_phase_runs_run_phase;
ALTER TABLE screentest_phase_runs ADD CONSTRAINT uq_screentest_phase_runs_run_phase UNIQUE (screentest_run_id, phase_number);
ALTER TABLE screentest_phase_runs DROP CONSTRAINT IF EXISTS screentest_phase_runs_pkey;
ALTER TABLE screentest_phase_runs ADD PRIMARY KEY (id);
ALTER TABLE screentest_phase_runs ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_phase_runs DROP COLUMN IF EXISTS tenant_uuid;
-- Restore original FK from node_group_runs → phase_runs.
ALTER TABLE screentest_node_group_runs ADD CONSTRAINT screentest_node_group_runs_phase_run_id_fkey
    FOREIGN KEY (phase_run_id) REFERENCES screentest_phase_runs(id) ON DELETE CASCADE;

-- ============================================================
-- screentest_runs  (parent — must precede children that FK to run_id)
-- ============================================================

ALTER TABLE screentest_runs DROP CONSTRAINT IF EXISTS screentest_runs_pkey;
ALTER TABLE screentest_runs ADD PRIMARY KEY (run_id);
ALTER TABLE screentest_runs ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_runs DROP COLUMN IF EXISTS tenant_uuid;
-- Restore original FK from phase_runs → runs.
ALTER TABLE screentest_phase_runs ADD CONSTRAINT screentest_phase_runs_screentest_run_id_fkey
    FOREIGN KEY (screentest_run_id) REFERENCES screentest_runs(run_id) ON DELETE CASCADE;

-- ============================================================
-- screentest_tags  (parent — must precede screentest_run_tag which FKs to id)
-- ============================================================

ALTER TABLE screentest_tags DROP CONSTRAINT IF EXISTS screentest_tags_pkey;
ALTER TABLE screentest_tags ADD PRIMARY KEY (id);
ALTER TABLE screentest_tags DROP CONSTRAINT IF EXISTS screentest_tags_value_key;
ALTER TABLE screentest_tags ADD CONSTRAINT screentest_tags_value_key UNIQUE (value);
ALTER TABLE screentest_tags ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_tags DROP COLUMN IF EXISTS tenant_uuid;

-- ============================================================
-- screentest_node_locks
-- ============================================================

ALTER TABLE screentest_node_locks DROP CONSTRAINT IF EXISTS screentest_node_locks_run_id_fkey;
ALTER TABLE screentest_node_locks ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_node_locks DROP COLUMN IF EXISTS tenant_uuid;

-- ============================================================
-- screentest_subscriptions
-- ============================================================

ALTER TABLE screentest_subscriptions DROP CONSTRAINT IF EXISTS screentest_subscriptions_run_id_fkey;
ALTER TABLE screentest_subscriptions DROP CONSTRAINT IF EXISTS screentest_subscriptions_pkey;
ALTER TABLE screentest_subscriptions ADD PRIMARY KEY (user_email, run_id);
ALTER TABLE screentest_subscriptions ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_subscriptions DROP COLUMN IF EXISTS tenant_uuid;
-- Restore original FK.
ALTER TABLE screentest_subscriptions ADD CONSTRAINT screentest_subscriptions_run_id_fkey
    FOREIGN KEY (run_id) REFERENCES screentest_runs(run_id) ON DELETE CASCADE;

-- ============================================================
-- screentest_runs_nodes
-- ============================================================

ALTER TABLE screentest_runs_nodes DROP CONSTRAINT IF EXISTS screentest_runs_nodes_run_id_fkey;
ALTER TABLE screentest_runs_nodes DROP CONSTRAINT IF EXISTS screentest_runs_nodes_pkey;
ALTER TABLE screentest_runs_nodes ADD PRIMARY KEY (run_id, hostname);
ALTER TABLE screentest_runs_nodes ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_runs_nodes DROP COLUMN IF EXISTS tenant_uuid;
-- Restore original FK.
ALTER TABLE screentest_runs_nodes ADD CONSTRAINT screentest_runs_nodes_run_id_fkey
    FOREIGN KEY (run_id) REFERENCES screentest_runs(run_id) ON DELETE CASCADE;

-- ============================================================
-- screentest_run_tag
-- ============================================================

ALTER TABLE screentest_run_tag DROP CONSTRAINT IF EXISTS screentest_run_tag_run_id_fkey;
ALTER TABLE screentest_run_tag DROP CONSTRAINT IF EXISTS screentest_run_tag_tag_id_fkey;
ALTER TABLE screentest_run_tag DROP CONSTRAINT IF EXISTS screentest_run_tag_pkey;
ALTER TABLE screentest_run_tag ADD PRIMARY KEY (run_id, tag_id);
ALTER TABLE screentest_run_tag ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_run_tag DROP COLUMN IF EXISTS tenant_uuid;
-- Restore original FKs.
ALTER TABLE screentest_run_tag ADD CONSTRAINT screentest_run_tag_run_id_fkey
    FOREIGN KEY (run_id) REFERENCES screentest_runs(run_id) ON DELETE CASCADE;
ALTER TABLE screentest_run_tag ADD CONSTRAINT screentest_run_tag_tag_id_fkey
    FOREIGN KEY (tag_id) REFERENCES screentest_tags(id) ON DELETE CASCADE;
