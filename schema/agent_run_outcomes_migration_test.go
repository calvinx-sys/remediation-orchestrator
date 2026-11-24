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
