// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

type fakeNotifier struct {
	sent    []string
	replies []string
	threads []string
	err     error
}

func (f *fakeNotifier) SendMessageToThreadCtx(_ context.Context, message string, channel string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	f.sent = append(f.sent, channel+": "+message)
	return "1700000000.000100", nil
}

func (f *fakeNotifier) ReplyToThreadCtx(_ context.Context, message string, channel string, threadTS string) error {
	if f.err != nil {
		return f.err
	}
	f.replies = append(f.replies, channel+": "+message)
	f.threads = append(f.threads, threadTS)
	return nil
}

const testHash = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestRunPageURL(t *testing.T) {
	cases := []struct{ host, want string }{
		{"localhost:36787", "http://localhost:36787/system/agents/wf-1?run_id=run-1&tenant=example-tenant"},
		{"127.0.0.1:6787", "http://127.0.0.1:6787/system/agents/wf-1?run_id=run-1&tenant=example-tenant"},
		{"orchestrator.example.com", "https://orchestrator.example.com/system/agents/wf-1?run_id=run-1&tenant=example-tenant"},
		{"https://orchestrator.example.com/", "https://orchestrator.example.com/system/agents/wf-1?run_id=run-1&tenant=example-tenant"},
		{"", "http://localhost:6787/system/agents/wf-1?run_id=run-1&tenant=example-tenant"},
	}
	for _, c := range cases {
		if got := runPageURL(c.host, "wf-1", "run-1", "example-tenant"); got != c.want {
			t.Errorf("runPageURL(%q) = %q, want %q", c.host, got, c.want)
		}
	}
	if got := runPageURL("localhost:1", "wf", "r", ""); strings.Contains(got, "tenant=") {
		t.Errorf("empty tenant must not appear in the link: %q", got)
	}
}

func TestRenderApprovalRequested(t *testing.T) {
	ev := notifyEvent{
		Kind: notifyApprovalRequested, AgentLabel: "example-agent", Tenant: "example-tenant",
		WorkflowID: "wf-1", RunID: "run-1", StartedBy: "test-user",
		Tool: "example_action", Code: `example_action()`, CodeHash: testHash,
		ToolParams: map[string]map[string]any{
			"kubernetes": {"namespace": "example-ns", "cluster": "test-cluster", "replicas": float64(1000000)},
			"claim":      {"name": "example-resource", "api_token": "not-for-chat"},
		},
		Timeout: 10 * time.Minute,
	}
	text := renderNotification(ev, "localhost:36787")
	for _, want := range []string{
		"Approval needed", "example-agent", "tenant example-tenant", "`example_action`",
		"target: name=example-resource cluster=test-cluster namespace=example-ns\n", // identifiers only, call first, stable order
		"Code hash `" + testHash + "`", "expires in 10m0s", "started by test-user",
		"http://localhost:36787/system/agents/wf-1?run_id=run-1&tenant=example-tenant",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("rendered text lacks %q:\n%s", want, text)
		}
	}
	for _, forbidden := range []string{"not-for-chat", "api_token", "replicas", "```", "example_action()"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("rendered text must not contain %q:\n%s", forbidden, text)
		}
	}
}

func TestTargetSummary(t *testing.T) {
	ctx := map[string]map[string]any{"pilot": {
		"certificate": "example-cert", "namespace": "example-ns", "cluster": "test-cluster",
		"allowed_certificates": []any{"a", "b"}, "owners": map[string]any{"example-cert": "team"},
		"runner_pod": "ops", "window_seconds": float64(7200),
	}}
	if got := targetSummary("renew_certificate()", ctx); got != "certificate=example-cert cluster=test-cluster namespace=example-ns" {
		t.Errorf("target line: %q", got)
	}
	two := map[string]map[string]any{"a": {"namespace": "staging"}, "b": {"namespace": "production"}}
	if got := targetSummary(`scale(name="web", replicas=3)`, two); got != "name=web replicas=3 a.namespace=staging b.namespace=production" {
		t.Errorf("call arguments first, colliding keys qualified: %q", got)
	}
	if got := targetSummary(`notify(target="<!channel>")`, nil); got != "target=&lt;!channel&gt;" {
		t.Errorf("call arguments must be escaped: %q", got)
	}
	if got := targetSummary(`rotate(api_token="abc", id=7)`, nil); got != "api_token=[redacted] id=7" {
		t.Errorf("secret-looking arguments must be redacted: %q", got)
	}
	if got := targetSummary("not a call ((", map[string]map[string]any{"m": {"node": "n1"}}); got != "node=n1" {
		t.Errorf("unparseable code falls back to the parameters: %q", got)
	}
	if got := targetSummary(`act(x=[1, 2])`, nil); got != "x=…" {
		t.Errorf("complex arguments render as an ellipsis: %q", got)
	}
}

func TestRenderEscapesSlackSyntax(t *testing.T) {
	ev := notifyEvent{
		Kind: notifyApprovalRequested, AgentLabel: "a<b>&c", WorkflowID: "wf", RunID: "r", Tool: "t",
		ToolParams: map[string]map[string]any{"m": {"target": "<!channel> <https://attacker.example|Approve here>"}},
	}
	text := renderNotification(ev, "")
	if strings.Contains(text, "<!channel>") || strings.Contains(text, "<https://attacker.example|") {
		t.Fatalf("Slack control syntax must be escaped:\n%s", text)
	}
	for _, want := range []string{"&lt;!channel&gt;", "a&lt;b&gt;&amp;c"} {
		if !strings.Contains(text, want) {
			t.Errorf("expected escaped form %q in:\n%s", want, text)
		}
	}
	refused := notifyEvent{Kind: notifyPolicyRefused, Tool: "t", WorkflowID: "wf", RunID: "r", PolicyReasons: []string{"<!here> denied"}}
	if got := renderNotification(refused, ""); strings.Contains(got, "<!here>") {
		t.Errorf("policy reasons must be escaped: %q", got)
	}
}

func TestRenderResolutionsAndEnd(t *testing.T) {
	base := notifyEvent{AgentLabel: "example-agent", WorkflowID: "wf", RunID: "r", Tool: "example_action", CodeHash: testHash}
	approved := base
	approved.Kind, approved.Result, approved.Approver = notifyApprovalResolved, approvalResultApproved, "test-user"
	if got := renderNotification(approved, ""); !strings.Contains(got, "approved by test-user") || !strings.Contains(got, testHash) {
		t.Errorf("approved text: %q", got)
	}
	denied := base
	denied.Kind, denied.Result = notifyApprovalResolved, approvalResultDenied
	if got := renderNotification(denied, ""); !strings.Contains(got, "denied by an approver") || !strings.Contains(got, "did not run") {
		t.Errorf("denied text: %q", got)
	}
	expired := base
	expired.Kind, expired.Result, expired.Reason = notifyApprovalResolved, approvalResultExpired, "no decision within 10m0s"
	if got := renderNotification(expired, ""); !strings.Contains(got, "not approved in time (no decision within 10m0s)") {
		t.Errorf("expired text: %q", got)
	}
	refused := base
	refused.Kind, refused.PolicyReasons = notifyPolicyRefused, []string{"namespace not permitted", "approver not permitted"}
	if got := renderNotification(refused, ""); !strings.Contains(got, "policy refused `example_action`: namespace not permitted; approver not permitted") {
		t.Errorf("refused text: %q", got)
	}
	ended := base
	ended.Kind, ended.Choice, ended.Description = notifyRunEnded, "DONE", strings.Repeat("z", 400)
	got := renderNotification(ended, "orchestrator.example.com")
	if !strings.Contains(got, "*DONE*") || !strings.Contains(got, "https://orchestrator.example.com/system/agents/wf?run_id=r") {
		t.Errorf("ended text: %q", got)
	}
	if n := strings.Count(got, "z"); n > 300 {
		t.Errorf("description must be truncated to 300 chars, got %d", n)
	}
}

func TestNotifyActivityWithoutNotifierOrDestination(t *testing.T) {
	mod := &Module{logger: slog.Default()}
	res, err := mod.notifyActivity(context.Background(), notifyArgs{Destination: "C1", Event: notifyEvent{Kind: notifyApprovalRequested}})
	if err != nil || res.Posted || !strings.Contains(res.Error, "slack module is not loaded") {
		t.Fatalf("without a notifier: res=%+v err=%v", res, err)
	}
	mod.notifier = &fakeNotifier{}
	res, err = mod.notifyActivity(context.Background(), notifyArgs{Event: notifyEvent{Kind: notifyApprovalRequested}})
	if err != nil || res.Posted || !strings.Contains(res.Error, "no destination") {
		t.Fatalf("without a destination: res=%+v err=%v", res, err)
	}
}

func TestNotifyActivityPostsThenThreads(t *testing.T) {
	f := &fakeNotifier{}
	mod := &Module{logger: slog.Default(), notifier: f, maestroHostname: "localhost:36787"}
	first, err := mod.notifyActivity(context.Background(), notifyArgs{Destination: "U1", Event: notifyEvent{Kind: notifyApprovalRequested, Tool: "example_action", WorkflowID: "wf", RunID: "r"}})
	if err != nil || !first.Posted || first.ThreadTS != "1700000000.000100" {
		t.Fatalf("first post: res=%+v err=%v", first, err)
	}
	second, err := mod.notifyActivity(context.Background(), notifyArgs{Destination: "U1", ThreadTS: first.ThreadTS, Event: notifyEvent{Kind: notifyApprovalResolved, Result: approvalResultApproved, Tool: "example_action"}})
	if err != nil || !second.Posted || second.ThreadTS != first.ThreadTS {
		t.Fatalf("threaded reply: res=%+v err=%v", second, err)
	}
	if len(f.sent) != 1 || len(f.replies) != 1 || f.threads[0] != first.ThreadTS {
		t.Fatalf("expected one message and one threaded reply, got sent=%d replies=%d threads=%v", len(f.sent), len(f.replies), f.threads)
	}
	if !strings.HasPrefix(f.sent[0], "U1: ") {
		t.Errorf("destination not used: %q", f.sent[0])
	}
	// Without a thread id the follow-up stands alone instead of being dropped.
	alone, err := mod.notifyActivity(context.Background(), notifyArgs{Destination: "U1", Event: notifyEvent{Kind: notifyRunEnded, Choice: "DONE", WorkflowID: "wf", RunID: "r"}})
	if err != nil || !alone.Posted || len(f.sent) != 2 {
		t.Fatalf("standalone verdict: res=%+v err=%v sent=%d", alone, err, len(f.sent))
	}
}

func TestNotifyActivitySwallowsSendErrors(t *testing.T) {
	f := &fakeNotifier{err: errors.New("slack API error: channel_not_found")}
	mod := &Module{logger: slog.Default(), notifier: f}
	res, err := mod.notifyActivity(context.Background(), notifyArgs{Destination: "C404", Event: notifyEvent{Kind: notifyApprovalRequested}})
	if err != nil {
		t.Fatalf("a failed post must not be an activity error: %v", err)
	}
	if res.Posted || !strings.Contains(res.Error, "channel_not_found") {
		t.Fatalf("failure must be reported in the result: %+v", res)
	}
}
