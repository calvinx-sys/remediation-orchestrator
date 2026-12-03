-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0
-- Outcomes derived from the runs themselves. For every agent run that has a target, the next run
-- with the same label on the same target (the next reading of the same kind) and a judgement:
-- 'held' when that reading agrees, 'changed' when it does not, 'changed_after_action' when a run
-- acted on the target between the two, and 'open' until both readings exist: the next run, and a
-- final choice on each side. A run that is still going, or one that ended without a choice, made
-- no reading, so its pair is neither a change nor an agreement. A run acted when one of its calls
-- reached its tool: the call was approved and the policy did not refuse it, or the call needed no
-- approval and the policy allowed it, which is how a tool that is marked for approval runs where
-- approval is off. A call that needed no approval and has no policy decision is a read and is not
-- an action. A tool that failed may still have changed the target, so
-- the call's error is not looked at. The next run of any label on the target is carried too, so an
-- action's own row can be read against the reading that followed it. The target is the
-- environment or host the run's debug_metadata names, else the parent host. A run with none of
-- them is left out: such runs share nothing, and pairing them would read unrelated runs as
-- consecutive readings of one target. The view records nothing: it is a derivation over
-- agent_runs and agent_tool_calls, cheap to drop and replace; outcome events written later by an
-- evaluator supersede it.
CREATE OR REPLACE VIEW agent_run_outcomes AS
WITH runs AS (
    SELECT r.id, r.tenant_uuid, r.agent_label, r.parent_workflow_id, r.workflow_id, r.run_id,
           COALESCE(NULLIF(r.debug_metadata->>'env', ''), NULLIF(r.debug_metadata->>'hostname', ''),
                    r.parent_host, '')                                   AS target,
           r.status, r.final_choice, r.started_at, r.completed_at,
           EXISTS (SELECT 1 FROM agent_tool_calls c
                    WHERE c.agent_run_id = r.id
                      AND ((c.approval_result = 'approved'
                            AND COALESCE(c.policy_decision, 'skipped') IN ('allow', 'skipped'))
                           OR (c.approval_result = 'not_required' AND c.policy_decision = 'allow'))) AS acted
    FROM agent_runs r
),
seq AS (
    SELECT x.*,
           LEAD(x.id)           OVER w_label  AS next_run_id,
           LEAD(x.final_choice) OVER w_label  AS next_choice,
           LEAD(x.started_at)   OVER w_label  AS next_started_at,
           LAG(x.final_choice)  OVER w_label  AS prev_choice,
           LEAD(x.id)           OVER w_target AS next_target_run_id,
           LEAD(x.agent_label)  OVER w_target AS next_target_label,
           LEAD(x.final_choice) OVER w_target AS next_target_choice,
           LEAD(x.started_at)   OVER w_target AS next_target_started_at,
           SUM(CASE WHEN x.acted THEN 1 ELSE 0 END) OVER w_target_cum   AS acted_cum
    FROM runs x
    WHERE x.target <> ''
    WINDOW w_label      AS (PARTITION BY x.tenant_uuid, x.agent_label, x.target ORDER BY x.started_at, x.id),
           w_target     AS (PARTITION BY x.tenant_uuid, x.target ORDER BY x.started_at, x.id),
           w_target_cum AS (PARTITION BY x.tenant_uuid, x.target ORDER BY x.started_at, x.id
                            ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW)
),
paired AS (
    SELECT s.*,
           LEAD(s.acted_cum) OVER w_label                             AS next_acted_cum,
           LEAD(CASE WHEN s.acted THEN 1 ELSE 0 END) OVER w_label    AS next_acted
    FROM seq s
    WINDOW w_label AS (PARTITION BY s.tenant_uuid, s.agent_label, s.target ORDER BY s.started_at, s.id)
)
SELECT p.id                                   AS agent_run_id,
       p.tenant_uuid, p.agent_label, p.target, p.parent_workflow_id, p.workflow_id, p.run_id,
       p.status, p.final_choice, p.started_at, p.completed_at, p.acted, p.prev_choice,
       p.next_run_id, p.next_choice, p.next_started_at,
       CASE WHEN p.next_started_at IS NULL THEN NULL
            ELSE (EXTRACT(EPOCH FROM (p.next_started_at - p.started_at)) / 60)::int END   AS minutes_to_next,
       CASE WHEN p.next_run_id IS NULL THEN NULL
            ELSE GREATEST(p.next_acted_cum - p.acted_cum - p.next_acted, 0)::int END      AS actions_between,
       CASE WHEN p.next_run_id IS NULL OR p.final_choice IS NULL
                 OR p.next_choice IS NULL                                     THEN 'open'
            WHEN p.next_choice = p.final_choice                                THEN 'held'
            WHEN GREATEST(p.next_acted_cum - p.acted_cum - p.next_acted, 0) > 0 THEN 'changed_after_action'
            ELSE 'changed' END                                                             AS judgement,
       p.next_target_run_id, p.next_target_label, p.next_target_choice, p.next_target_started_at
FROM paired p;
---- create above / drop below ----
DROP VIEW IF EXISTS agent_run_outcomes;
