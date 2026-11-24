-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Spec-driven pipelines register here as they tick, so readers without the spec in hand
-- (results views, the domains summary, store validation) stop carrying their own copy
-- of each pipeline's phases, roles and tags

-- One row per registered pipeline. A pipeline is its workflow, the same pair its engine
-- state is keyed by, so tweaking a spec never makes a new pipeline. run_selection_tag
-- stays a column because readers find a pipeline's runs by it across pipelines, without
-- reading any spec. Rows are never deleted, so a pipeline that stops ticking keeps its
-- name and its tag
CREATE TABLE screentest_pipelines (
    tenant_uuid       UUID        NOT NULL,
    script_name       TEXT        NOT NULL,
    entrypoint_name   TEXT        NOT NULL,
    name              TEXT        NOT NULL,
    run_selection_tag TEXT        NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_uuid, script_name, entrypoint_name)
);

-- The name is the handle a page selects a pipeline by
CREATE UNIQUE INDEX uq_screentest_pipelines_name
    ON screentest_pipelines (tenant_uuid, name);

-- The tag is the only thing a pipeline's evidence reads select by. Keep this index plain,
-- never partial on a retirement column: runs keep their tag forever, so a reused tag would
-- inherit another pipeline's evidence
CREATE UNIQUE INDEX uq_screentest_pipelines_run_selection_tag
    ON screentest_pipelines (tenant_uuid, run_selection_tag);

-- The composite key spec rows reference, so the schema rejects a spec row whose script
-- belongs to another tenant. id is already the primary key, so this always holds
ALTER TABLE scripts
    ADD CONSTRAINT uq_scripts_tenant_uuid_id UNIQUE (tenant_uuid, id);

-- A workflow can run more than one spec (the same pipeline with different knobs per
-- schedule), so each script version records one row per spec it ticked with. A spec row
-- is the raw dict the script passed, written once and never re-parsed into a stored
-- form, so a parser change cannot leave a row describing a shape the engine no longer
-- runs. Rows point at their pipeline by its key rather than its name, so a renamed
-- pipeline keeps its history and a reused name never claims another pipeline's specs
CREATE TABLE screentest_pipeline_specs (
    tenant_uuid     UUID        NOT NULL,
    script_id       UUID        NOT NULL,
    script_name     TEXT        NOT NULL,
    entrypoint_name TEXT        NOT NULL,
    spec_digest     TEXT        NOT NULL,
    spec            JSONB       NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_uuid, script_id, entrypoint_name, spec_digest),
    FOREIGN KEY (tenant_uuid, script_id)
        REFERENCES scripts (tenant_uuid, id),
    FOREIGN KEY (tenant_uuid, script_name, entrypoint_name)
        REFERENCES screentest_pipelines (tenant_uuid, script_name, entrypoint_name)
);

---- create above / drop below ----

DROP TABLE IF EXISTS screentest_pipeline_specs;
DROP TABLE IF EXISTS screentest_pipelines;
ALTER TABLE scripts DROP CONSTRAINT IF EXISTS uq_scripts_tenant_uuid_id;
