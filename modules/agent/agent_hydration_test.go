// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestAgentHydrationVisibilityQuery(t *testing.T) {
	tenantUUID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	for _, tc := range []struct {
		name       string
		tenantUUID uuid.UUID
		want       string
	}{
		{
			name:       "default tenant includes legacy workflows",
			tenantUUID: tenant.DefaultTenantUUID,
			want:       "(WorkflowType = 'agent-workflow' OR WorkflowType = 'agent/agent-workflow')",
		},
		{
			name:       "non-default tenant requires explicit ownership",
			tenantUUID: tenantUUID,
			want:       `(WorkflowType = 'agent-workflow' OR WorkflowType = 'agent/agent-workflow') AND TenantUUID = "11111111-1111-1111-1111-111111111111"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := agentHydrationVisibilityQuery(tc.tenantUUID); got != tc.want {
				t.Fatalf("agentHydrationVisibilityQuery() = %q, want %q", got, tc.want)
			}
		})
	}
}

// For a history without index_tool_call events, hydration counts every
// completed activity as a tool call unless it is one the agent loop runs for
// itself, so the loop's policy, remembered-approval, notification and
// reflection activities must be on that list.
func TestIsAgentInternalActivity(t *testing.T) {
	for _, tc := range []struct {
		activity string
		want     bool
	}{
		{"agent/generate_code", true},
		{"agent/get_all_feature_flags", true},
		{"agent/index_run", true},
		{"agent/index_message", true},
		{"agent/index_tool_call", true},
		{"agent/index_state_update", true},
		{"agent/index_complete", true},
		{"agent/index_reflections", true},
		{"agent/evaluate_policy", true},
		{"agent/load_approval_grants", true},
		{"agent/save_approval_grant", true},
		{"agent/use_approval_grant", true},
		{"agent/notify_approval", true},
		{"example/run_tool", false},
		{"agent", false},
		{"", false},
	} {
		if got := isAgentInternalActivity(tc.activity); got != tc.want {
			t.Errorf("isAgentInternalActivity(%q) = %v, want %v", tc.activity, got, tc.want)
		}
	}
}

// The converter carries every field of the indexed payload, so a row rebuilt
// from history holds the approval and policy records the live path stored.
func TestToolCallRecordFromArgsCarriesEveryField(t *testing.T) {
	text := func(s string) *string { return &s }
	duration, grant := 1200, int64(41)
	approvedAt := time.Date(2026, 10, 14, 1, 2, 3, 0, time.UTC)
	args := indexToolCallArgs{
		WorkflowID: "wf", RunID: "run", SequenceID: 3, Iteration: 2, ToolName: "start_repair",
		ToolInput: text("in"), ToolOutput: text("out"), Error: text("failed"), DurationMs: &duration,
		ApprovalResult: text(approvalResultApproved), ApprovedBy: text("operator"), ApprovedAt: &approvedAt, ApprovalCodeHash: text("sha256:abc"),
		PolicyDecision: text(policyDecisionAllow), PolicyReasons: []string{"reason"}, PolicyDecisionID: text("decision-1"), PolicyBundleRev: text("policy:1 data:2"),
		ApprovalChoice: text(approvalChoiceRun), ApprovalGrantID: &grant,
	}
	want := reflect.ValueOf(args)
	got := reflect.ValueOf(toolCallRecordFromArgs(args))
	for i := 0; i < want.NumField(); i++ {
		name := want.Type().Field(i).Name
		if want.Field(i).IsZero() {
			t.Fatalf("the test leaves %s unset", name)
		}
		field := got.FieldByName(name)
		if !field.IsValid() || !reflect.DeepEqual(field.Interface(), want.Field(i).Interface()) {
			t.Errorf("%s is not carried into the record", name)
		}
	}
}
