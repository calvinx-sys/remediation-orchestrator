// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package schema_test

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

// 277 adds the remembered approvals: one row per approval a person gave for more than one call, with a
// reach of run, workflow or cluster, written once per approval; and on the tool-call row the choice a
// person made and the remembered approval a call ran on.
func TestMigrateTo277_RememberedApprovalsAreOneRowPerApproval(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 277)

	const insert = `
		INSERT INTO agent_approval_grants (tenant_uuid, scope, tool_name, cluster, workflow_name, code_hash, granted_by, expires_at,
			origin_workflow_id, origin_run_id, origin_call_id)
		VALUES ('00000000-0000-0000-0000-000000000001', $1, 'start_repair', 'e1', 'cdc_recovery', 'sha256:abc', 'operator',
			now() + interval '1 hour', 'w1', 'r1', $2)`
	for _, scope := range []string{"run", "workflow", "cluster"} {
		if _, err := pool.Exec(t.Context(), insert, scope, "call-"+scope); err != nil {
			t.Fatalf("insert a %s approval: %v", scope, err)
		}
	}
	if _, err := pool.Exec(t.Context(), insert, "once", "call-once"); err == nil {
		t.Fatal("the one call was stored as a remembered approval")
	}
	if _, err := pool.Exec(t.Context(), insert, "cluster", "call-run"); err == nil {
		t.Fatal("the same approval was stored twice")
	}

	if _, err := pool.Exec(t.Context(), `
		INSERT INTO agent_runs (tenant_uuid, workflow_id, run_id, agent_label, initial_prompt, status, started_at, indexed_by_version)
		VALUES ('00000000-0000-0000-0000-000000000001', 'w1', 'r1', 'cdc_recovery', 'p', 'RUNNING', now(), 1)`); err != nil {
		t.Fatalf("insert a run: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO agent_tool_calls (agent_run_id, sequence_id, iteration, tool_name, approval_result, approval_choice, approval_grant_id)
		SELECT r.id, s.seq, s.seq, 'start_repair', 'approved', s.choice, s.ran_on
		FROM agent_runs r, (VALUES (1, 'cluster', NULL::bigint), (2, NULL, 3::bigint)) AS s(seq, choice, ran_on)
		WHERE r.workflow_id = 'w1'`); err != nil {
		t.Fatalf("insert the tool calls: %v", err)
	}
	var executed int
	if err := pool.QueryRow(t.Context(), `
		SELECT count(*) FROM decision_records d, jsonb_array_elements(d.mutating_calls) c
		WHERE d.workflow_id = 'w1' AND (c->>'executed')::boolean`).Scan(&executed); err != nil {
		t.Fatalf("read the decision record: %v", err)
	}
	if executed != 2 {
		t.Fatalf("the decision record counts %d executed calls, want the approved one and the one that ran on the remembered approval", executed)
	}
}
