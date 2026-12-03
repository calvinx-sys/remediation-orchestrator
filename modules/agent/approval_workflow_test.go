// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

type queriedApprovalState struct {
	ProtocolVersion int `json:"protocol_version"`
	Pending         *struct {
		CallID    string `json:"call_id"`
		ToolName  string `json:"tool_name"`
		Code      string `json:"code"`
		Iteration int    `json:"iteration"`
	} `json:"pending"`
}

type approvalWorkflowFixture struct {
	t       *testing.T
	env     *testsuite.TestWorkflowEnvironment
	mod     *Module
	args    AgentWorkflowArgs
	effects int
}

func newApprovalWorkflowFixture(t *testing.T, codes ...string) *approvalWorkflowFixture {
	t.Helper()
	f := &approvalWorkflowFixture{t: t, env: (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()}
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithBuiltin(scriptrt.ModuleFunc("effect counter", func(_ *scriptrt.Session, _ *slog.Logger) scriptrt.StarDict {
		return scriptrt.StarDict{"effect": scriptrt.MakeStarFn("Count actual tool executions", nil, nil, func(_ workflow.Context) error { f.effects++; return nil })}
	}))))
	f.mod = &Module{config: ModuleConfig{MaxIterations: len(codes), RequireApproval: true, WorkflowTimeout: 10 * time.Minute}, runtime: rt}
	generate := func(_ context.Context, args generateCodeArgs) (*generateCodeResult, error) {
		iteration := (len(args.Messages) - 2) / 2
		return &generateCodeResult{StarlarkCode: codes[iteration]}, nil
	}
	f.mod.generateCode = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_generate", generate, temporalutil.DefaultFastTimeout)
	f.env.RegisterActivityWithOptions(generate, activity.RegisterOptions{Name: ModuleName + "/approval_test_generate"})
	f.env.OnGetVersion("agent-self-indexing", workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	f.env.OnGetVersion(agentAmbientFeatureFlagsVersionKey, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	f.args = AgentWorkflowArgs{Choices: map[string]string{"DONE": "Done"}, Tools: []RegisteredTool{{Name: "act", ToolType: ToolTypeFunction, ApprovalRequired: true, Source: "def act():\n    effect()\n"}}}
	return f
}

func (f *approvalWorkflowFixture) state() queriedApprovalState {
	f.t.Helper()
	value, err := f.env.QueryWorkflow("agent-approval-state")
	if err != nil {
		f.t.Fatal(err)
	}
	var state queriedApprovalState
	if err := value.Get(&state); err != nil {
		f.t.Fatal(err)
	}
	return state
}

func (f *approvalWorkflowFixture) vote(id, decision string) {
	f.env.SignalWorkflow("approve-deny-call", map[string]string{"call_id": id, "decision": decision})
}

func (f *approvalWorkflowFixture) execute() AgentWorkflowResults {
	f.t.Helper()
	f.env.ExecuteWorkflow(f.mod.AgentWorkflow, f.args)
	if err := f.env.GetWorkflowError(); err != nil {
		f.t.Fatal(err)
	}
	var result AgentWorkflowResults
	if err := f.env.GetWorkflowResult(&result); err != nil {
		f.t.Fatal(err)
	}
	if state := f.state(); state.Pending != nil {
		f.t.Fatalf("pending after completion: %+v", state)
	}
	return result
}

func TestAgentCallApprovalWaitDenyAndApproveEffects(t *testing.T) {
	for _, decision := range []string{"approve", "deny"} {
		t.Run(decision, func(t *testing.T) {
			f := newApprovalWorkflowFixture(t, "act()", `choose("DONE", "Done")`)
			f.env.RegisterDelayedCallback(func() {
				if f.effects != 0 {
					t.Fatalf("waiting executed %d effects", f.effects)
				}
				state := f.state()
				if state.ProtocolVersion != 1 || state.Pending == nil || state.Pending.CallID == "" || state.Pending.ToolName != "act" || state.Pending.Code != "act()" || state.Pending.Iteration != 1 {
					t.Fatalf("invalid approval state: %+v", state)
				}
				f.vote(state.Pending.CallID, decision)
			}, time.Second)
			result := f.execute()
			want := 0
			if decision == "approve" {
				want = 1
			}
			if f.effects != want || result.Choice != "DONE" {
				t.Fatalf("effects=%d want=%d result=%+v", f.effects, want, result)
			}
		})
	}
}

func TestAgentCallApprovalFreshIDRejectsOldAndMalformedVotes(t *testing.T) {
	f := newApprovalWorkflowFixture(t, "act()", "act()", `choose("DONE", "Done")`)
	var first string
	f.env.RegisterDelayedCallback(func() {
		first = f.state().Pending.CallID
		f.vote("wrong", "approve")
		f.env.SignalWorkflow("approve-deny-call", "approve")
		f.env.SignalWorkflow("approve-deny-call", map[string]any{"call_id": 17, "decision": "approve"})
		f.vote(first, "APPROVE")
		f.env.SignalWorkflow(approveOrDenySignalName, "approve")
	}, time.Second)
	f.env.RegisterDelayedCallback(func() {
		if f.effects != 0 {
			t.Fatalf("invalid votes executed %d effects", f.effects)
		}
		f.vote(first, "approve")
		f.vote(first, "approve")
	}, 2*time.Second)
	f.env.RegisterDelayedCallback(func() {
		state := f.state()
		if state.Pending == nil || state.Pending.CallID == first || state.Pending.Code != "act()" || state.Pending.Iteration != 2 || f.effects != 1 {
			t.Fatalf("second state=%+v effects=%d", state, f.effects)
		}
		f.vote(first, "approve")
		f.vote(state.Pending.CallID, "deny")
	}, 3*time.Second)
	f.execute()
	if f.effects != 1 {
		t.Fatalf("effects=%d want=1", f.effects)
	}
}

func TestAgentCallApprovalDeadlineDoesNotExtendForInvalidVotes(t *testing.T) {
	f := newApprovalWorkflowFixture(t, "act()")
	f.mod.config.WorkflowTimeout = 5 * time.Second
	for _, delay := range []time.Duration{time.Second, 3 * time.Second, 5 * time.Second} {
		f.env.RegisterDelayedCallback(func() { f.vote("wrong", "approve") }, delay)
	}
	result := f.execute()
	if result.Choice != "TIMEOUT" || f.effects != 0 {
		t.Fatalf("result=%+v effects=%d", result, f.effects)
	}
}

func TestAgentCallApprovalDeadlineWinsApproval(t *testing.T) {
	for _, delay := range []time.Duration{5 * time.Second, 6 * time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			f := newApprovalWorkflowFixture(t, "act()")
			f.mod.config.WorkflowTimeout = 5 * time.Second
			var id string
			f.env.RegisterDelayedCallback(func() { id = f.state().Pending.CallID }, time.Second)
			f.env.RegisterDelayedCallback(func() { f.vote(id, "approve") }, delay)
			result := f.execute()
			if result.Choice != "TIMEOUT" || f.effects != 0 {
				t.Fatalf("result=%+v effects=%d", result, f.effects)
			}
		})
	}
}

func TestAgentCallApprovalCancellationHasNoEffects(t *testing.T) {
	for _, delay := range []time.Duration{0, time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			f := newApprovalWorkflowFixture(t, "act()")
			f.env.RegisterDelayedCallback(func() { f.env.CancelWorkflow() }, delay)
			f.env.ExecuteWorkflow(f.mod.AgentWorkflow, f.args)
			if err := f.env.GetWorkflowError(); !temporal.IsCanceledError(err) {
				t.Fatalf("error=%v want cancellation", err)
			}
			if f.effects != 0 {
				t.Fatalf("canceled workflow executed %d effects", f.effects)
			}
			if state := f.state(); state.Pending != nil {
				t.Fatalf("pending after cancellation: %+v", state)
			}
		})
	}
}

// Asked first, a policy that cannot be consulted refuses the call and nobody is
// asked: the run goes on to its next iteration. Nobody votes here, so a run
// that waited for a person would end in a timeout instead.
func TestAgentPolicyFirstConsultFailureRefusesWithoutAsking(t *testing.T) {
	f := newApprovalWorkflowFixture(t, "act()", `choose("DONE", "Done")`)
	f.mod.config.PolicyFirst = true
	f.mod.config.PolicyDataFile = "/etc/config/agent-policy/data.json"
	loadGrants := func(context.Context, loadGrantsArgs) (*loadGrantsResult, error) {
		return &loadGrantsResult{}, nil
	}
	f.mod.loadApprovalGrants = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_load_grants", loadGrants, temporalutil.DefaultFastTimeout)
	f.env.RegisterActivityWithOptions(loadGrants, activity.RegisterOptions{Name: ModuleName + "/approval_test_load_grants"})
	evaluate := func(context.Context, policyEvalArgs) (*policyEvalResult, error) {
		return nil, temporal.NewNonRetryableApplicationError("policy engine unreachable", "PolicyUnavailable", nil)
	}
	f.mod.evaluatePolicy = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_evaluate_policy", evaluate, temporalutil.DefaultFastTimeout)
	f.env.RegisterActivityWithOptions(evaluate, activity.RegisterOptions{Name: ModuleName + "/approval_test_evaluate_policy"})
	result := f.execute()
	if result.Choice != "DONE" || f.effects != 0 || result.TotalErrors != 1 {
		t.Fatalf("result=%+v effects=%d; want DONE after one refused call that did not execute", result, f.effects)
	}
}

// allowingPolicy makes the fixture's policy consult an activity that allows the
// call and takes the given time, as a consult does that waits in a queue or is
// retried.
func (f *approvalWorkflowFixture) allowingPolicy(consult time.Duration) {
	f.mod.config.PolicyDataFile = "/etc/config/agent-policy/data.json"
	evaluate := func(context.Context, policyEvalArgs) (*policyEvalResult, error) {
		return &policyEvalResult{Allow: true}, nil
	}
	f.mod.evaluatePolicy = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_evaluate_policy", evaluate, temporalutil.DefaultFastTimeout)
	f.env.RegisterActivityWithOptions(evaluate, activity.RegisterOptions{Name: ModuleName + "/approval_test_evaluate_policy"})
	f.env.OnActivity(ModuleName+"/approval_test_evaluate_policy", mock.Anything, mock.Anything).Return(&policyEvalResult{Allow: true}, nil).After(consult)
}

// The policy consult runs after the deadline check that follows the approval
// gate. A call the policy allows only after the run's deadline has passed does
// not start. The tool is marked and require_approval is off, so the call goes
// to the policy without waiting for a person.
func TestAgentCallDeadlineDuringPolicyConsultBlocksExecution(t *testing.T) {
	for _, tc := range []struct {
		name    string
		consult time.Duration
		choice  string
		effects int
	}{
		{name: "the consult returns before the deadline", consult: time.Second, choice: "DONE", effects: 1},
		{name: "the deadline passes during the consult", consult: 6 * time.Second, choice: "TIMEOUT", effects: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newApprovalWorkflowFixture(t, "act()", `choose("DONE", "Done")`)
			f.mod.config.RequireApproval = false
			f.mod.config.WorkflowTimeout = 5 * time.Second
			f.allowingPolicy(tc.consult)
			result := f.execute()
			if result.Choice != tc.choice || f.effects != tc.effects {
				t.Fatalf("result=%+v effects=%d; want %s with %d executed calls", result, f.effects, tc.choice, tc.effects)
			}
		})
	}
}

// The policy compares an approval's expiry with the clock at the time the
// consult was scheduled. An approval for the one call that ends before the
// consult returns does not run the call: the run goes on to its next iteration
// with one refused call.
func TestAgentApprovalThatEndsDuringThePolicyConsultDoesNotRun(t *testing.T) {
	for _, tc := range []struct {
		name    string
		consult time.Duration
		effects int
		errors  int
	}{
		{name: "the consult returns within the approval's life", consult: time.Second, effects: 1},
		{name: "the approval ends during the consult", consult: 15 * time.Second, effects: 0, errors: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newApprovalWorkflowFixture(t, "act()", `choose("DONE", "Done")`)
			f.mod.config.ApprovalTimeout = 10 * time.Second
			f.allowingPolicy(tc.consult)
			f.env.RegisterDelayedCallback(func() { f.vote(f.state().Pending.CallID, "approve") }, time.Second)
			result := f.execute()
			if result.Choice != "DONE" || f.effects != tc.effects || result.TotalErrors != tc.errors {
				t.Fatalf("result=%+v effects=%d; want DONE with %d executed calls and %d errors", result, f.effects, tc.effects, tc.errors)
			}
		})
	}
}

// The policy decides on the tenant, so a run that cannot resolve its tenant
// ends with an error when a policy is configured. Without a policy the tenant
// only labels notifications and the run goes on.
func TestAgentRunWithoutTenantIdentityFailsOnlyWithAPolicy(t *testing.T) {
	for _, tc := range []struct {
		name     string
		dataFile string
		want     string
	}{
		{name: "policy configured", dataFile: "/etc/config/agent-policy/data.json", want: "ERROR"},
		{name: "no policy", want: "DONE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newApprovalWorkflowFixture(t, `choose("DONE", "Done")`)
			// A multitenant executor finds no tenant in the test environment's context.
			f.mod.tenantWorkflowExecutor = workflowexec.NewTenantExecutor(workflowexec.ModeMulti)
			f.mod.config.PolicyDataFile = tc.dataFile
			result := f.execute()
			if result.Choice != tc.want {
				t.Fatalf("result=%+v, want %s", result, tc.want)
			}
			if tc.want == "ERROR" && !strings.Contains(result.Description, "tenant identity") {
				t.Fatalf("the error must name its cause, got %q", result.Description)
			}
		})
	}
}

func TestAgentCallApprovalExemptToolExecutesWithoutVote(t *testing.T) {
	f := newApprovalWorkflowFixture(t, "act()", `choose("DONE", "Done")`)
	f.args.Tools[0].ApprovalRequired = false
	result := f.execute()
	if result.Choice != "DONE" || f.effects != 1 {
		t.Fatalf("result=%+v effects=%d", result, f.effects)
	}
}

func TestAgentCallApprovalPrequeuedVotesHaveNoEffects(t *testing.T) {
	f := newApprovalWorkflowFixture(t, "act()")
	f.mod.config.WorkflowTimeout = 3 * time.Second
	f.env.RegisterDelayedCallback(func() {
		f.vote("old-call", "approve")
		f.env.SignalWorkflow("approve-deny-call", "approve")
		f.env.SignalWorkflow(approveOrDenySignalName, "approve")
	}, 0)
	result := f.execute()
	if result.Choice != "TIMEOUT" || f.effects != 0 {
		t.Fatalf("result=%+v effects=%d", result, f.effects)
	}
}

func TestAgentCallApprovalGlobalDisableExecutesWithoutVote(t *testing.T) {
	f := newApprovalWorkflowFixture(t, "act()", `choose("DONE", "Done")`)
	f.mod.config.RequireApproval = false
	result := f.execute()
	if result.Choice != "DONE" || f.effects != 1 {
		t.Fatalf("result=%+v effects=%d", result, f.effects)
	}
}

func TestAgentCallApprovalRepeatedValidToolsExhaustIterations(t *testing.T) {
	f := newApprovalWorkflowFixture(t, "act()", "act()")
	f.mod.config.RequireApproval = false
	result := f.execute()
	if !result.MaxIterationsReached || result.IterationsToChoice != 2 || f.effects != 2 {
		t.Fatalf("result=%+v effects=%d", result, f.effects)
	}
}

func TestAgentCallApprovalCancellationImmediatelyAfterVote(t *testing.T) {
	f := newApprovalWorkflowFixture(t, "act()")
	f.env.RegisterDelayedCallback(func() {
		f.env.SignalWorkflowSkippingWorkflowTask("approve-deny-call", map[string]string{"call_id": f.state().Pending.CallID, "decision": "approve"})
		f.env.CancelWorkflow()
	}, time.Second)
	f.env.ExecuteWorkflow(f.mod.AgentWorkflow, f.args)
	if err := f.env.GetWorkflowError(); !temporal.IsCanceledError(err) {
		t.Fatalf("error=%v want cancellation", err)
	}
	if f.effects != 0 {
		t.Fatalf("canceled workflow executed %d effects", f.effects)
	}
	if state := f.state(); state.Pending != nil {
		t.Fatalf("pending after cancellation: %+v", state)
	}
}

func TestAgentCallApprovalCancellationAfterGenerationBeforeExecution(t *testing.T) {
	f := newApprovalWorkflowFixture(t, "act()")
	f.args.Tools[0].ApprovalRequired = false
	f.env.ExecuteWorkflow(func(ctx workflow.Context) (*AgentWorkflowResults, error) {
		ctx, cancel := workflow.WithCancel(ctx)
		generate := f.mod.generateCode
		var waitErr error
		f.mod.generateCode = func(ctx workflow.Context, args generateCodeArgs, options ...temporalutil.ActivityOption) temporalutil.Future[generateCodeResult] {
			future := generate(ctx, args, options...)
			if err := workflow.Await(ctx, future.IsReady); err != nil {
				waitErr = err
				return future
			}
			// Make the successful generation ready before delivering cancellation.
			cancel()
			return future
		}
		result, err := f.mod.AgentWorkflow(ctx, f.args)
		if waitErr != nil {
			return nil, waitErr
		}
		return result, err
	})
	if err := f.env.GetWorkflowError(); !temporal.IsCanceledError(err) {
		t.Fatalf("error=%v want cancellation", err)
	}
	if f.effects != 0 {
		t.Fatalf("canceled workflow executed %d effects", f.effects)
	}
	if state := f.state(); state.Pending != nil {
		t.Fatalf("pending after cancellation: %+v", state)
	}
}

func TestAgentCallApprovalDeadlineAfterGenerationBlocksExemptAndChoose(t *testing.T) {
	for _, code := range []string{"act()", `choose("DONE", "Done")`} {
		t.Run(code, func(t *testing.T) {
			f := newApprovalWorkflowFixture(t, code)
			f.args.Tools[0].ApprovalRequired = false
			f.mod.config.WorkflowTimeout = 5 * time.Second
			f.env.OnActivity(ModuleName+"/approval_test_generate", mock.Anything, mock.Anything).Return(&generateCodeResult{StarlarkCode: code}, nil).After(5 * time.Second)
			result := f.execute()
			if result.Choice != "TIMEOUT" || f.effects != 0 {
				t.Fatalf("result=%+v effects=%d", result, f.effects)
			}
		})
	}
}
