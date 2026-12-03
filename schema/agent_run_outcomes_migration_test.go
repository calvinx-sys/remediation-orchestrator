// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package schema_test

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

// 276 adds agent_run_outcomes: every run paired with the next run of its label on its target, and a
// judgement. Four readings on one target, with an approved action between the second and the third:
// the first changed with no action, the second changed after the action, the third held, the fourth
// is open; the action's own row carries the reading that followed it.
func TestMigrateTo276_AgentRunOutcomesPairsReadingsAndActions(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 276)
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO agent_runs (tenant_uuid, workflow_id, run_id, agent_label, initial_prompt, status, final_choice, started_at, debug_metadata, indexed_by_version)
		VALUES
			('00000000-0000-0000-0000-000000000001', 'w1', 'r1', 'reading', 'p', 'COMPLETED', 'HEALTHY', '2026-10-30 10:00+00', '{"env":"e1"}', 1),
			('00000000-0000-0000-0000-000000000001', 'w2', 'r2', 'reading', 'p', 'COMPLETED', 'STOPPED', '2026-10-30 10:10+00', '{"env":"e1"}', 1),
			('00000000-0000-0000-0000-000000000001', 'w3', 'r3', 'action',  'p', 'COMPLETED', 'REPAIR',  '2026-10-30 10:12+00', '{"env":"e1"}', 1),
			('00000000-0000-0000-0000-000000000001', 'w4', 'r4', 'reading', 'p', 'COMPLETED', 'HEALTHY', '2026-10-30 10:20+00', '{"env":"e1"}', 1),
			('00000000-0000-0000-0000-000000000001', 'w5', 'r5', 'reading', 'p', 'COMPLETED', 'HEALTHY', '2026-10-30 10:30+00', '{"env":"e1"}', 1),
			('00000000-0000-0000-0000-000000000001', 'w6', 'r6', 'reading', 'p', 'COMPLETED', 'STOPPED', '2026-10-30 10:15+00', '{"env":"e2"}', 1)`); err != nil {
		t.Fatalf("insert runs: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO agent_tool_calls (agent_run_id, sequence_id, iteration, tool_name, approval_result, policy_decision)
		SELECT id, 1, 1, 'start_repair', 'approved', 'allow' FROM agent_runs WHERE workflow_id = 'w3'`); err != nil {
		t.Fatalf("insert the approved call: %v", err)
	}

	type row struct {
		judgement, nextChoice, thenLabel, thenChoice string
		actions                                      int
	}
	got := map[string]row{}
	rows, err := pool.Query(t.Context(), `
		SELECT workflow_id, judgement, COALESCE(next_choice, ''), COALESCE(actions_between, -1),
		       COALESCE(next_target_label, ''), COALESCE(next_target_choice, '')
		FROM agent_run_outcomes WHERE target = 'e1'`)
	if err != nil {
		t.Fatalf("read the view: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var wf string
		var r row
		if err := rows.Scan(&wf, &r.judgement, &r.nextChoice, &r.actions, &r.thenLabel, &r.thenChoice); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got[wf] = r
	}
	want := map[string]row{
		"w1": {judgement: "changed", nextChoice: "STOPPED", actions: 0, thenLabel: "reading", thenChoice: "STOPPED"},
		"w2": {judgement: "changed_after_action", nextChoice: "HEALTHY", actions: 1, thenLabel: "action", thenChoice: "REPAIR"},
		"w3": {judgement: "open", nextChoice: "", actions: -1, thenLabel: "reading", thenChoice: "HEALTHY"},
		"w4": {judgement: "held", nextChoice: "HEALTHY", actions: 0, thenLabel: "reading", thenChoice: "HEALTHY"},
		"w5": {judgement: "open", nextChoice: "", actions: -1, thenLabel: "", thenChoice: ""},
	}
	if len(got) != len(want) {
		t.Fatalf("rows on e1 = %d, want %d (%v)", len(got), len(want), got)
	}
	for wf, w := range want {
		if got[wf] != w {
			t.Errorf("%s = %+v, want %+v", wf, got[wf], w)
		}
	}
	var e2 string
	if err := pool.QueryRow(t.Context(), `SELECT judgement FROM agent_run_outcomes WHERE target = 'e2'`).Scan(&e2); err != nil || e2 != "open" {
		t.Errorf("the other target: judgement %q, err %v; want open and no cross-target pairing", e2, err)
	}
}

// The view judges only what it can read. Runs without a target are left out, so two unrelated
// runs of one label are not paired. A pair is open unless both sides have a final choice: a next
// reading that is still running is not a change, and two runs that ended without a choice did not
// agree. A call that reached its tool counts as an action even when the tool then failed.
func TestMigrateTo276_AgentRunOutcomesJudgesOnlyWhatItCanRead(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 276)
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO agent_runs (tenant_uuid, workflow_id, run_id, agent_label, initial_prompt, status, final_choice, started_at, debug_metadata, indexed_by_version)
		VALUES
			('00000000-0000-0000-0000-000000000001', 'n1', 'r1', 'reading', 'p', 'COMPLETED', 'HEALTHY', '2026-10-30 10:00+00', '{}', 1),
			('00000000-0000-0000-0000-000000000001', 'n2', 'r2', 'reading', 'p', 'COMPLETED', 'STOPPED', '2026-10-30 10:10+00', '{}', 1),
			('00000000-0000-0000-0000-000000000001', 'a1', 'r1', 'reading', 'p', 'COMPLETED', 'HEALTHY', '2026-10-30 10:00+00', '{"env":"e3"}', 1),
			('00000000-0000-0000-0000-000000000001', 'a2', 'r2', 'reading', 'p', 'RUNNING',   NULL,      '2026-10-30 10:10+00', '{"env":"e3"}', 1),
			('00000000-0000-0000-0000-000000000001', 'b1', 'r1', 'reading', 'p', 'FAILED',    NULL,      '2026-10-30 10:00+00', '{"env":"e4"}', 1),
			('00000000-0000-0000-0000-000000000001', 'b2', 'r2', 'reading', 'p', 'FAILED',    NULL,      '2026-10-30 10:10+00', '{"env":"e4"}', 1),
			('00000000-0000-0000-0000-000000000001', 'c1', 'r1', 'reading', 'p', 'COMPLETED', 'HEALTHY', '2026-10-30 10:00+00', '{"env":"e5"}', 1),
			('00000000-0000-0000-0000-000000000001', 'c2', 'r2', 'action',  'p', 'COMPLETED', 'REPAIR',  '2026-10-30 10:05+00', '{"env":"e5"}', 1),
			('00000000-0000-0000-0000-000000000001', 'c3', 'r3', 'reading', 'p', 'COMPLETED', 'STOPPED', '2026-10-30 10:10+00', '{"env":"e5"}', 1),
			('00000000-0000-0000-0000-000000000001', 'd1', 'r1', 'reading', 'p', 'COMPLETED', 'HEALTHY', '2026-10-30 10:00+00', '{"env":"e6"}', 1),
			('00000000-0000-0000-0000-000000000001', 'd2', 'r2', 'action',  'p', 'COMPLETED', 'REPAIR',  '2026-10-30 10:05+00', '{"env":"e6"}', 1),
			('00000000-0000-0000-0000-000000000001', 'd3', 'r3', 'reading', 'p', 'COMPLETED', 'STOPPED', '2026-10-30 10:10+00', '{"env":"e6"}', 1)`); err != nil {
		t.Fatalf("insert runs: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO agent_tool_calls (agent_run_id, sequence_id, iteration, tool_name, approval_result, policy_decision, error)
		SELECT id, 1, 1, 'start_repair', 'approved', 'allow', 'the tool failed' FROM agent_runs WHERE workflow_id = 'c2'`); err != nil {
		t.Fatalf("insert the approved call that failed: %v", err)
	}
	// A call that needed no approval counts only when the policy allowed it: a read carries no policy decision.
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO agent_tool_calls (agent_run_id, sequence_id, iteration, tool_name, approval_result, policy_decision)
		SELECT id, 1, 1, CASE workflow_id WHEN 'd2' THEN 'start_repair' ELSE 'pipeline_state' END, 'not_required',
		       CASE workflow_id WHEN 'd2' THEN 'allow' END
		FROM agent_runs WHERE workflow_id IN ('d1', 'd2')`); err != nil {
		t.Fatalf("insert the calls that needed no approval: %v", err)
	}

	var targetless int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM agent_run_outcomes WHERE workflow_id IN ('n1', 'n2')`).Scan(&targetless); err != nil || targetless != 0 {
		t.Errorf("runs without a target in the view: %d, err %v; want none", targetless, err)
	}

	type row struct {
		judgement string
		acted     bool
		actions   int
	}
	got := map[string]row{}
	rows, err := pool.Query(t.Context(), `
		SELECT workflow_id, judgement, acted, COALESCE(actions_between, -1)
		FROM agent_run_outcomes WHERE target IN ('e3', 'e4', 'e5', 'e6')`)
	if err != nil {
		t.Fatalf("read the view: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var wf string
		var r row
		if err := rows.Scan(&wf, &r.judgement, &r.acted, &r.actions); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got[wf] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the view: %v", err)
	}
	want := map[string]row{
		// The next reading has no choice yet.
		"a1": {judgement: "open", actions: 0},
		"a2": {judgement: "open", actions: -1},
		// Neither run made a reading.
		"b1": {judgement: "open", actions: 0},
		"b2": {judgement: "open", actions: -1},
		// The failed call still counts as the action between the two readings.
		"c1": {judgement: "changed_after_action", actions: 1},
		"c2": {judgement: "open", acted: true, actions: -1},
		"c3": {judgement: "open", actions: -1},
		// A marked call that did not wait and that the policy allowed is an action; the read before it is not.
		"d1": {judgement: "changed_after_action", actions: 1},
		"d2": {judgement: "open", acted: true, actions: -1},
		"d3": {judgement: "open", actions: -1},
	}
	if len(got) != len(want) {
		t.Fatalf("rows = %d, want %d (%v)", len(got), len(want), got)
	}
	for wf, w := range want {
		if got[wf] != w {
			t.Errorf("%s = %+v, want %+v", wf, got[wf], w)
		}
	}
}
