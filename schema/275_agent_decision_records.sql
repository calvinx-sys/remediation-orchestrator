-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Decision records for agent runs: who decided, what it saw, what it concluded
-- and what it caused, as one row per run over the existing tables. Evidence is
-- by reference (message and tool-call ids), never copied. started_by records
-- the identity that started the run.
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS started_by TEXT NULL;

CREATE OR REPLACE VIEW decision_records AS
SELECT
    r.id                                    AS agent_run_id,
    r.tenant_uuid,
    r.workflow_id,
    r.run_id,
    r.parent_workflow_id,
    -- who decided
    r.agent_label,
    r.model,
    r.started_by,
    (SELECT c.approved_by FROM agent_tool_calls c
      WHERE c.agent_run_id = r.id AND c.approval_result = 'approved'
      ORDER BY c.sequence_id DESC LIMIT 1)  AS approver,
    -- what it saw, by reference
    r.debug_metadata                        AS context,
    (SELECT COALESCE(array_agg(m.id ORDER BY m.sequence_id), '{}'::bigint[])
       FROM agent_messages m WHERE m.agent_run_id = r.id)   AS message_ids,
    (SELECT COALESCE(array_agg(c.id ORDER BY c.sequence_id), '{}'::bigint[])
       FROM agent_tool_calls c WHERE c.agent_run_id = r.id) AS tool_call_ids,
    -- what it concluded
    r.status,
    r.final_choice,
    r.final_description                     AS verdict,
    (SELECT f.payload FROM agent_run_reflections f
      WHERE f.agent_run_id = r.id AND f.kind = 'handoff'
      ORDER BY f.id DESC LIMIT 1)           AS recommendation,
    r.started_at,
    r.completed_at,
    -- what it caused
    (SELECT COALESCE(jsonb_agg(jsonb_build_object(
            'tool_call_id', c.id,
            'tool', c.tool_name,
            'iteration', c.iteration,
            'approval_result', c.approval_result,
            'approved_by', c.approved_by,
            'approved_at', c.approved_at,
            'code_hash', c.approval_code_hash,
            'policy_decision', c.policy_decision,
            'policy_decision_id', c.policy_decision_id,
            'policy_bundle_rev', c.policy_bundle_rev,
            -- executed: the call reached the tool (approved and not refused by the policy);
            -- succeeded: executed and no error recorded; error: the failure or refusal reason.
            'executed', (c.approval_result = 'approved'
                         AND COALESCE(c.policy_decision, 'skipped') IN ('allow', 'skipped')),
            'succeeded', (c.approval_result = 'approved'
                          AND COALESCE(c.policy_decision, 'skipped') IN ('allow', 'skipped')
                          AND c.error IS NULL),
            'error', c.error) ORDER BY c.sequence_id), '[]'::jsonb)
       FROM agent_tool_calls c
      WHERE c.agent_run_id = r.id
        AND c.approval_result IS NOT NULL
        AND c.approval_result <> 'not_required') AS mutating_calls
FROM agent_runs r;

---- create above / drop below ----

DROP VIEW IF EXISTS decision_records;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS started_by;
