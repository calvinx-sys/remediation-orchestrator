-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Remembered approvals for agent tool calls.
--
-- A person who is asked about a marked tool call may approve it for more than the one call: for the
-- rest of the workflow run, for the workflow on that cluster, or for the cluster. Each such choice is
-- one row here. Whether a row covers a later call is the policy's decision: the agent loop asks the
-- policy first and passes the live rows for the tool in the input. This table keeps only what a
-- person chose, when it ends, how often it was used and whether it was revoked. The tool-call row
-- records the choice a person made on that call and the row a call ran on.
CREATE TABLE IF NOT EXISTS agent_approval_grants (
    id                    BIGSERIAL   PRIMARY KEY,
    tenant_uuid           UUID        NOT NULL,
    scope                 TEXT        NOT NULL CHECK (scope IN ('run', 'workflow', 'cluster')),
    tool_name             TEXT        NOT NULL,
    cluster               TEXT        NOT NULL DEFAULT '',   -- the cluster or environment, as the policy named it
    workflow_name         TEXT        NOT NULL DEFAULT '',   -- the workflow the approval was given in
    run_workflow_id       TEXT        NOT NULL DEFAULT '',   -- the workflow run the approval was given in
    run_run_id            TEXT        NOT NULL DEFAULT '',
    code_hash             TEXT        NOT NULL,              -- the code the person approved
    granted_by            TEXT        NOT NULL,
    granted_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at            TIMESTAMPTZ NOT NULL,
    origin_workflow_id    TEXT        NOT NULL,              -- the approval that created the row
    origin_run_id         TEXT        NOT NULL,
    origin_call_id        TEXT        NOT NULL,
    use_count             INTEGER     NOT NULL DEFAULT 0,
    last_used_at          TIMESTAMPTZ NULL,
    last_used_workflow_id TEXT        NULL,
    revoked_at            TIMESTAMPTZ NULL,
    revoked_by            TEXT        NULL
);

-- the lookup before a marked call is put to the policy
CREATE INDEX IF NOT EXISTS agent_approval_grants_live_idx
    ON agent_approval_grants (tenant_uuid, tool_name) WHERE revoked_at IS NULL;

-- one row per approval: a retried activity cannot write the same approval twice
CREATE UNIQUE INDEX IF NOT EXISTS agent_approval_grants_origin_idx
    ON agent_approval_grants (tenant_uuid, origin_workflow_id, origin_run_id, origin_call_id);

ALTER TABLE agent_tool_calls
    ADD COLUMN IF NOT EXISTS approval_choice TEXT NULL,
    ADD COLUMN IF NOT EXISTS approval_grant_id BIGINT NULL;

---- create above / drop below ----

ALTER TABLE agent_tool_calls
    DROP COLUMN IF EXISTS approval_grant_id,
    DROP COLUMN IF EXISTS approval_choice;

DROP TABLE IF EXISTS agent_approval_grants;
