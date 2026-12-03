// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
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

	// evaluate builds the input document the way the activity does and asks the engine.
	evaluate := func(e *agentpolicy.Engine, args policyEvalArgs) (*policyEvalResult, error) {
		_, input, _, buildErr := policyInputJSON(args.Request)
		if buildErr != nil {
			return nil, buildErr
		}
		return evaluatePolicy(ctx, e, input, args.Timeout)
	}

	res, err := evaluate(engine, policyEvalArgs{Request: req})
	if err != nil || !res.Allow || len(res.DenyReasons) != 0 {
		t.Fatalf("allow: got %+v, %v", res, err)
	}
	if res.DecisionID == "" || !strings.HasPrefix(res.Revision, "policy:") || !strings.Contains(res.Revision, " data:") {
		t.Fatalf("a decision carries an id and the revision of policy and data, got %+v", res)
	}

	// A marked call that did not wait carries no approval: the compiled-in rules refuse it.
	unwaited := req
	unwaited.Approval = approvalOutcome{Result: approvalResultNotRequired}
	res, err = evaluate(engine, policyEvalArgs{Request: unwaited})
	if err != nil || res.Allow || !slices.Contains(res.DenyReasons, "no approval") {
		t.Fatalf("a call without an approval must be refused, got %+v, %v", res, err)
	}

	other := req
	other.Tool = "drop_everything"
	res, err = evaluate(engine, policyEvalArgs{Request: other})
	if err != nil || res.Allow || !slices.Contains(res.DenyReasons, "tool is not a reviewed cdc operation") {
		t.Fatalf("deny: got %+v, %v", res, err)
	}

	stale := req
	stale.Approval.ExpiresAt = now.Add(-time.Second)
	res, err = evaluate(engine, policyEvalArgs{Request: stale})
	if err != nil || res.Allow || !slices.Contains(res.DenyReasons, "approval expired") {
		t.Fatalf("expired: got %+v, %v", res, err)
	}

	missing, err := agentpolicy.NewEngine(policyDecisionQuery, filepath.Join(dir, "missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = evaluate(missing, policyEvalArgs{Request: req, Timeout: time.Second}); err == nil {
		t.Fatal("a missing data file must be an error so the caller fails closed")
	}
	undefined, err := agentpolicy.NewEngine("data.maestro.nothing.decision", file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = evaluate(undefined, policyEvalArgs{Request: req}); !errors.Is(err, agentpolicy.ErrNoDecision) {
		t.Fatalf("an undefined decision document must be an error, got %v", err)
	}
	if _, err = evaluate(nil, policyEvalArgs{Request: req}); err == nil {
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
	res, err = evaluate(overridden, policyEvalArgs{RulesDir: rules, Request: req})
	if err != nil || !res.Allow {
		t.Fatalf("the embedded files in a directory allow the same call: %+v, %v", res, err)
	}
	extra := "package maestro.cdc\n\ndeny_reason contains \"override: mark is refused here\" if input.tool == \"mark\"\n"
	if err = os.WriteFile(filepath.Join(rules, "override.rego"), []byte(extra), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = evaluate(overridden, policyEvalArgs{RulesDir: rules, Request: req})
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
		Tenant: "cdc-ops", TenantUUID: "u1", AgentLabel: "cdc_recovery",
		WorkflowID: "wf", RunID: "run", ParentID: "parent", StartedBy: "operator",
		Tool: "renew_certificate", Code: "renew_certificate()", CodeHash: "sha256:abc",
		Approval:   approvalOutcome{Result: approvalResultApproved, Approver: "jdoe", ApprovedAt: now.Add(-time.Minute), ExpiresAt: now.Add(29 * time.Minute), CodeHash: "sha256:abc"},
		ToolParams: map[string]map[string]any{"ctx": {"namespace": "example-ns", "cluster": "test-cluster"}},
		Now:        now,
	}
	in, omitted := b.build()
	if len(omitted) != 0 {
		t.Fatalf("one module's parameters leave nothing out, got %v", omitted)
	}
	params, _ := in["params"].(map[string]any)
	if params["namespace"] != "example-ns" || params["cluster"] != "test-cluster" {
		t.Fatalf("params must be flattened for the policy: %v", in["params"])
	}
	appr, _ := in["approval"].(map[string]any)
	if appr["approver"] != "jdoe" || appr["code_hash"] != "sha256:abc" || appr["expires_at"] != "2026-10-14T01:31:03Z" {
		t.Fatalf("approval not carried: %v", appr)
	}
	if in["now"] != "2026-10-14T01:02:03Z" || in["started_by"] != "operator" || in["tenant"] != "cdc-ops" {
		t.Fatalf("context fields missing: %v", in)
	}

	b.Approval = approvalOutcome{Result: approvalResultNotRequired}
	in, _ = b.build()
	if _, ok := in["approval"]; ok {
		t.Fatal("no approval block when the call did not require approval")
	}
}

// The flat params view keeps a key that several modules pass with one value
// and leaves out a key they pass with different values, so the policy never
// decides on the value of an arbitrary module; tool_params keeps every group.
// The document is the same at every build.
func TestPolicyInputLeavesOutConflictingFlatParams(t *testing.T) {
	b := policyInputBuilder{
		Tenant: "t", Tool: "mark",
		ToolParams: map[string]map[string]any{
			"alpha": {"env": "test-rig", "cluster": "c1", "only_alpha": "a"},
			"beta":  {"env": "test-rig", "cluster": "c2"},
			"gamma": {"cluster": "c1", "only_gamma": true},
		},
		Now: time.Date(2026, 10, 14, 1, 2, 3, 0, time.UTC),
	}
	first, input, omitted, err := policyInputJSON(b)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"cluster"}; !slices.Equal(omitted, want) {
		t.Fatalf("left out = %v, want %v", omitted, want)
	}
	wantParams := map[string]any{"env": "test-rig", "only_alpha": "a", "only_gamma": true}
	if params, _ := input["params"].(map[string]any); !reflect.DeepEqual(params, wantParams) {
		t.Fatalf("params = %v, want %v", input["params"], wantParams)
	}
	groups, _ := input["tool_params"].(map[string]any)
	alpha, _ := groups["alpha"].(map[string]any)
	beta, _ := groups["beta"].(map[string]any)
	if len(groups) != 3 || alpha["cluster"] != "c1" || beta["cluster"] != "c2" {
		t.Fatalf("tool_params must carry every group as passed, got %v", input["tool_params"])
	}
	if got := b.param("cluster"); got != "" {
		t.Fatalf("a parameter left out reads as empty in the log line, got %q", got)
	}
	if got := b.param("env"); got != "test-rig" {
		t.Fatalf("param(env) = %q, want test-rig", got)
	}
	for i := 0; i < 200; i++ {
		raw, _, again, buildErr := policyInputJSON(b)
		if buildErr != nil {
			t.Fatal(buildErr)
		}
		if !bytes.Equal(raw, first) || !slices.Equal(again, omitted) {
			t.Fatalf("build %d differs: %s (left out %v), first %s (left out %v)", i, raw, again, first, omitted)
		}
	}
}

// A call whose parameter groups disagree on a key is refused before the rules
// are asked. The rules would allow this call on either group's value and on
// the flat view that leaves the key out, so the refusal is the activity's.
func TestEvaluatePolicyActivityRefusesParametersTheGroupsDisagreeOn(t *testing.T) {
	file := filepath.Join(t.TempDir(), "data.json")
	doc := `{"cdc":{"tenants":{"t":{"tools":["mark"],"envs":["test-rig"],"approvers":["alice"]}},"envs":{"test-rig":{"production":false,"allow_all":true,"repair_armed":true}},"ddl_allowlist":[]}}`
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	mod := &Module{logger: slog.New(slog.NewJSONHandler(io.Discard, nil))}
	now := time.Now().UTC()
	req := policyInputBuilder{
		Tenant: "t", Tool: "mark", CodeHash: "sha256:1", Now: now,
		Approval: approvalOutcome{Result: approvalResultApproved, Approver: "alice", ApprovedAt: now.Add(-time.Minute), ExpiresAt: now.Add(10 * time.Minute), CodeHash: "sha256:1"},
	}
	for _, groups := range []map[string]map[string]any{
		{"ctx": {"env": "test-rig"}, "facts": {"run_can_continue": true}},
		{"ctx": {"env": "test-rig"}, "facts": {"run_can_continue": false}},
		{"ctx": {"env": "test-rig"}},
	} {
		req.ToolParams = groups
		res, err := mod.evaluatePolicyActivity(context.Background(), policyEvalArgs{DataFile: file, Request: req})
		if err != nil || !res.Allow || res.DecisionID == "" {
			t.Fatalf("the rules allow the call with the groups %v, got %+v, %v", groups, res, err)
		}
	}
	req.ToolParams = map[string]map[string]any{
		"ctx":   {"env": "test-rig", "run_can_continue": false, "manager_running": false},
		"facts": {"run_can_continue": true, "manager_running": true},
	}
	res, err := mod.evaluatePolicyActivity(context.Background(), policyEvalArgs{DataFile: file, Request: req})
	if err != nil {
		t.Fatal(err)
	}
	want := "parameter groups pass different values for: manager_running, run_can_continue"
	if res.Allow || res.Answer != policyAnswerRefuse || !slices.Equal(res.DenyReasons, []string{want}) {
		t.Fatalf("the call must be refused with %q, got %+v", want, res)
	}
	if res.DecisionID != "" || res.Revision != "" {
		t.Fatalf("the rules must not have been asked, got decision %q of %q", res.DecisionID, res.Revision)
	}
}

// The activity builds the input once: a parameter the modules disagree on is
// named in a WARN line, the call is refused for it, and the debug line records
// the document that was refused.
func TestEvaluatePolicyActivityLogsTheInputItDecidedOn(t *testing.T) {
	file := filepath.Join(t.TempDir(), "data.json")
	doc := `{"cdc":{"tenants":{"t":{"tools":["mark"],"envs":["test-rig"],"approvers":["alice"]}},"envs":{"test-rig":{"production":false,"allow_all":true,"repair_armed":true}},"ddl_allowlist":[]}}`
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	mod := &Module{logger: slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	now := time.Now().UTC()
	req := policyInputBuilder{
		Tenant: "t", Tool: "mark", CodeHash: "sha256:1", Now: now,
		Approval:   approvalOutcome{Result: approvalResultApproved, Approver: "alice", ApprovedAt: now.Add(-time.Minute), ExpiresAt: now.Add(10 * time.Minute), CodeHash: "sha256:1"},
		ToolParams: map[string]map[string]any{"alpha": {"env": "test-rig"}, "beta": {"env": "other"}},
	}
	res, err := mod.evaluatePolicyActivity(context.Background(), policyEvalArgs{DataFile: file, Request: req})
	if err != nil || res.Allow || !slices.Equal(res.DenyReasons, []string{"parameter groups pass different values for: env"}) {
		t.Fatalf("a call whose modules disagree on env must be refused for it, got %+v, %v", res, err)
	}
	raw, _, _, err := policyInputJSON(req)
	if err != nil {
		t.Fatal(err)
	}
	var warned, recorded bool
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var entry struct {
			Level  string   `json:"level"`
			Msg    string   `json:"msg"`
			Params []string `json:"params"`
			Input  string   `json:"input"`
		}
		if decodeErr := json.Unmarshal([]byte(line), &entry); decodeErr != nil {
			t.Fatalf("log line %q: %v", line, decodeErr)
		}
		if entry.Level == "WARN" && slices.Equal(entry.Params, []string{"env"}) {
			warned = true
		}
		if entry.Msg == "policy input" && entry.Input == string(raw) {
			recorded = true
		}
	}
	if !warned || !recorded {
		t.Fatalf("warned = %v, input recorded = %v; log:\n%s", warned, recorded, logs.String())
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
