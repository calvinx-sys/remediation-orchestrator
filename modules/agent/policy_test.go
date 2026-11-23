// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/agentpolicy"
)

func TestCodeHashIsStableAndContentBound(t *testing.T) {
	a := codeHash("renew_certificate()")
	if a != codeHash("renew_certificate()") {
		t.Fatal("hash must be deterministic")
	}
	if a == codeHash("renew_certificate() ") {
		t.Fatal("hash must change when the code changes")
	}
	if !strings.HasPrefix(a, "sha256:") || len(a) != len("sha256:")+64 {
		t.Fatalf("unexpected hash format %q", a)
	}
}

func TestEvaluatePolicy(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	file := filepath.Join(dir, "data.json")
	doc := `{"cdc":{"tenants":{"t":{"tools":["mark"],"envs":["test-rig"],"approvers":["alice"]}},"envs":{"test-rig":{"production":false,"allow_all":true,"repair_armed":true}},"ddl_allowlist":[]}}`
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	mod := &Module{}
	engine, err := mod.policyEngineFor(file, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := mod.policyEngineFor(file, "", ""); again != engine {
		t.Fatal("the engine for a data file is created once")
	}
	if _, err = mod.policyEngineFor("", "", ""); err == nil {
		t.Fatal("an empty data file must be an error")
	}

	now := time.Now().UTC()
	approved := approvalOutcome{Result: approvalResultApproved, Approver: "alice", ApprovedAt: now.Add(-time.Minute), ExpiresAt: now.Add(10 * time.Minute), CodeHash: "sha256:1"}
	req := policyInputBuilder{Tenant: "t", Tool: "mark", CodeHash: "sha256:1", Approval: approved, ToolParams: map[string]map[string]any{"mark": {"env": "test-rig"}}, Now: now}

	res, err := evaluatePolicy(ctx, engine, policyEvalArgs{Request: req})
	if err != nil || !res.Allow || len(res.DenyReasons) != 0 {
		t.Fatalf("allow: got %+v, %v", res, err)
	}
	if res.DecisionID == "" || !strings.HasPrefix(res.Revision, "policy:") || !strings.Contains(res.Revision, " data:") {
		t.Fatalf("a decision carries an id and the revision of policy and data, got %+v", res)
	}

	// A marked call that did not wait carries no approval: the compiled-in rules refuse it.
	unwaited := req
	unwaited.Approval = approvalOutcome{Result: approvalResultNotRequired}
	res, err = evaluatePolicy(ctx, engine, policyEvalArgs{Request: unwaited})
	if err != nil || res.Allow || !slices.Contains(res.DenyReasons, "no approval") {
		t.Fatalf("a call without an approval must be refused, got %+v, %v", res, err)
	}

	other := req
	other.Tool = "drop_everything"
	res, err = evaluatePolicy(ctx, engine, policyEvalArgs{Request: other})
	if err != nil || res.Allow || !slices.Contains(res.DenyReasons, "tool is not a reviewed cdc operation") {
		t.Fatalf("deny: got %+v, %v", res, err)
	}

	stale := req
	stale.Approval.ExpiresAt = now.Add(-time.Second)
	res, err = evaluatePolicy(ctx, engine, policyEvalArgs{Request: stale})
	if err != nil || res.Allow || !slices.Contains(res.DenyReasons, "approval expired") {
		t.Fatalf("expired: got %+v, %v", res, err)
	}

	missing, err := agentpolicy.NewEngine(policyDecisionQuery, filepath.Join(dir, "missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = evaluatePolicy(ctx, missing, policyEvalArgs{Request: req, Timeout: time.Second}); err == nil {
		t.Fatal("a missing data file must be an error so the caller fails closed")
	}
	undefined, err := agentpolicy.NewEngine("data.maestro.nothing.decision", file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = evaluatePolicy(ctx, undefined, policyEvalArgs{Request: req}); !errors.Is(err, agentpolicy.ErrNoDecision) {
		t.Fatalf("an undefined decision document must be an error, got %v", err)
	}
	if _, err = evaluatePolicy(ctx, nil, policyEvalArgs{Request: req}); err == nil {
		t.Fatal("no engine must be an error")
	}

	// A rules directory replaces the embedded rules: the same files decide the
	// same way, an extra rule in the directory is enforced, and the engine for
	// the pair is distinct from the embedded one.
	rules := filepath.Join(dir, "rules")
	if err = os.MkdirAll(rules, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, src := range agentpolicy.Modules() {
		if err = os.WriteFile(filepath.Join(rules, filepath.Base(name)), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	overridden, err := mod.policyEngineFor(file, rules, "")
	if err != nil || overridden == engine {
		t.Fatalf("an engine per (data file, rules directory): %v", err)
	}
	res, err = evaluatePolicy(ctx, overridden, policyEvalArgs{RulesDir: rules, Request: req})
	if err != nil || !res.Allow {
		t.Fatalf("the embedded files in a directory allow the same call: %+v, %v", res, err)
	}
	extra := "package maestro.cdc\n\ndeny_reason contains \"override: mark is refused here\" if input.tool == \"mark\"\n"
	if err = os.WriteFile(filepath.Join(rules, "override.rego"), []byte(extra), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = evaluatePolicy(ctx, overridden, policyEvalArgs{RulesDir: rules, Request: req})
	if err != nil || res.Allow || !slices.Contains(res.DenyReasons, "override: mark is refused here") {
		t.Fatalf("a rule added to the directory is enforced at the next decision: %+v, %v", res, err)
	}
}

func TestPolicyAppliesToAMarkedCallThatDidNotWait(t *testing.T) {
	tools := map[string]*RegisteredTool{
		"mark": {Name: "mark", ApprovalRequired: true},
		"read": {Name: "read"},
	}
	for _, tc := range []struct {
		name   string
		result string
		tool   string
		want   bool
	}{
		{"an approved call", approvalResultApproved, "mark", true},
		{"a marked call that did not wait", approvalResultNotRequired, "mark", true},
		{"an unmarked call", approvalResultNotRequired, "read", false},
		{"a call of no registered tool", approvalResultNotRequired, "other", false},
		{"a denied call", approvalResultDenied, "mark", false},
		{"an expired call", approvalResultExpired, "mark", false},
	} {
		if got := policyApplies(approvalOutcome{Result: tc.result}, tc.tool, tools); got != tc.want {
			t.Errorf("%s: policyApplies = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPolicyInputBuilder(t *testing.T) {
	now := time.Date(2026, 10, 14, 1, 2, 3, 0, time.UTC)
	b := policyInputBuilder{
		Tenant: "cert-pilot", TenantUUID: "u1", AgentLabel: "cert_expiry_pilot",
		WorkflowID: "wf", RunID: "run", ParentID: "parent", StartedBy: "operator",
		Tool: "renew_certificate", Code: "renew_certificate()", CodeHash: "sha256:abc",
		Approval:   approvalOutcome{Result: approvalResultApproved, Approver: "jdoe", ApprovedAt: now.Add(-time.Minute), ExpiresAt: now.Add(29 * time.Minute), CodeHash: "sha256:abc"},
		ToolParams: map[string]map[string]any{"ctx": {"namespace": "cert-pilot", "cluster": "kind-dev"}},
		Now:        now,
	}
	in := b.build()
	params, _ := in["params"].(map[string]any)
	if params["namespace"] != "cert-pilot" || params["cluster"] != "kind-dev" {
		t.Fatalf("params must be flattened for the policy: %v", in["params"])
	}
	appr, _ := in["approval"].(map[string]any)
	if appr["approver"] != "jdoe" || appr["code_hash"] != "sha256:abc" || appr["expires_at"] != "2026-10-14T01:31:03Z" {
		t.Fatalf("approval not carried: %v", appr)
	}
	if in["now"] != "2026-10-14T01:02:03Z" || in["started_by"] != "operator" || in["tenant"] != "cert-pilot" {
		t.Fatalf("context fields missing: %v", in)
	}

	b.Approval = approvalOutcome{Result: approvalResultNotRequired}
	if _, ok := b.build()["approval"]; ok {
		t.Fatal("no approval block when the call did not require approval")
	}
}

// From approvalPolicyVersionStrict on, a function-tool call is name() and nothing
// else. Anything nested in it would be evaluated beside the tool and under the
// tool's name: outside the approval wait and the policy check. The looser check
// stays for histories recorded with it, and this test pins what it lets through.
func TestValidateAgentCodeStrictRefusesAnythingBesideTheToolCall(t *testing.T) {
	tools := map[string]*RegisteredTool{
		"pipeline_state": {Name: "pipeline_state", ToolType: ToolTypeFunction},
		"stop_pipeline":  {Name: "stop_pipeline", ToolType: ToolTypeFunction, ApprovalRequired: true},
	}
	names := []string{"pipeline_state", "stop_pipeline"}
	choices := map[string]string{"DONE": "the work is done"}
	for _, code := range []string{
		`pipeline_state(lakehouse.cdc_stop())`,
		`pipeline_state(kv.set("c", "k", 1))`,
		`pipeline_state(x = lakehouse.cdc_start())`,
		`pipeline_state(1)`,
		`lakehouse.pipeline_state()`,
	} {
		loose, err := ValidateAgentCode(code, names, tools, choices)
		if err != nil || loose.Command != "pipeline_state" {
			t.Errorf("%s: the looser check accepts this as the read tool (what the strict check closes); got result=%+v err=%v", code, loose, err)
		}
		if res, err := ValidateAgentCodeStrict(code, names, tools, choices); err == nil {
			t.Errorf("%s: strict validation accepted it as %q", code, res.Command)
		}
	}
	for _, tc := range []struct{ code, want string }{
		{`pipeline_state()`, "pipeline_state"},
		{`stop_pipeline()`, "stop_pipeline"},
		{`(pipeline_state())`, "pipeline_state"},
		{`choose("DONE", "every step was taken")`, "choose"},
	} {
		res, err := ValidateAgentCodeStrict(tc.code, names, tools, choices)
		if err != nil || res.Command != tc.want {
			t.Errorf("%s: strict validation: result=%+v err=%v, want command %q", tc.code, res, err, tc.want)
		}
	}
}
