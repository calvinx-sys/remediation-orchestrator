-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Approval and policy records for agent tool calls.
--
-- A tool call that requires approval now records who approved it, when, and the
-- hash of the exact code approved, plus the policy engine's decision for the
-- call. The run records the model that produced the final choice and the hash
-- of the code currently waiting for approval, so the approval panel can show it.
ALTER TABLE agent_runs
    ADD COLUMN IF NOT EXISTS model TEXT NULL,
    ADD COLUMN IF NOT EXISTS pending_code_hash TEXT NULL;

ALTER TABLE agent_tool_calls
    ADD COLUMN IF NOT EXISTS approval_result TEXT NULL,
    ADD COLUMN IF NOT EXISTS approved_by TEXT NULL,
    ADD COLUMN IF NOT EXISTS approved_at TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS approval_code_hash TEXT NULL,
    ADD COLUMN IF NOT EXISTS policy_decision TEXT NULL,
    ADD COLUMN IF NOT EXISTS policy_reasons JSONB NULL,
    ADD COLUMN IF NOT EXISTS policy_decision_id TEXT NULL,
    ADD COLUMN IF NOT EXISTS policy_bundle_rev TEXT NULL;

---- create above / drop below ----

ALTER TABLE agent_tool_calls
    DROP COLUMN IF EXISTS policy_bundle_rev,
    DROP COLUMN IF EXISTS policy_decision_id,
    DROP COLUMN IF EXISTS policy_reasons,
    DROP COLUMN IF EXISTS policy_decision,
    DROP COLUMN IF EXISTS approval_code_hash,
    DROP COLUMN IF EXISTS approved_at,
    DROP COLUMN IF EXISTS approved_by,
    DROP COLUMN IF EXISTS approval_result;

ALTER TABLE agent_runs
    DROP COLUMN IF EXISTS pending_code_hash,
    DROP COLUMN IF EXISTS model;
