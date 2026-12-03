// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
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
	return newApprovalWorkflowFixtureAt(t, workflow.DefaultVersion, codes...)
}

// newApprovalWorkflowFixtureAt builds the fixture with the run's own indexing
// at the given version: workflow.DefaultVersion leaves it off, 1 turns it on
// (see indexing).
func newApprovalWorkflowFixtureAt(t *testing.T, indexingVersion workflow.Version, codes ...string) *approvalWorkflowFixture {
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
	f.env.OnGetVersion("agent-self-indexing", workflow.DefaultVersion, 1).Return(indexingVersion)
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

// stubIndexActivity registers an index write of the fixture as an activity that
// succeeds at once.
func stubIndexActivity[A any](f *approvalWorkflowFixture, name string) temporalutil.ExecuteActivityFunc[A, struct{}] {
	write := func(context.Context, A) (*struct{}, error) { return &struct{}{}, nil }
	f.env.RegisterActivityWithOptions(write, activity.RegisterOptions{Name: ModuleName + "/" + name})
	return temporalutil.NewExecuteActivityFunc(ModuleName, name, write, temporalutil.DefaultFastTimeout)
}

// indexing gives a fixture built with indexing on its index writes. Each one
// succeeds at once, except the row update that clears the waiting state after
// a person's decision, which takes the given time, as an update does that
// waits in a queue or is retried.
func (f *approvalWorkflowFixture) indexing(clear time.Duration) {
	f.mod.indexRun = stubIndexActivity[indexRunArgs](f, "approval_test_index_run")
	f.mod.indexMessage = stubIndexActivity[indexMessageArgs](f, "approval_test_index_message")
	f.mod.indexToolCall = stubIndexActivity[indexToolCallArgs](f, "approval_test_index_tool_call")
	f.mod.indexStateUpdate = stubIndexActivity[indexStateUpdateArgs](f, "approval_test_index_state_update")
	f.mod.indexComplete = stubIndexActivity[indexCompleteArgs](f, "approval_test_index_complete")
	f.mod.indexReflections = stubIndexActivity[indexReflectionsArgs](f, "approval_test_index_reflections")
	cleared := mock.MatchedBy(func(args indexStateUpdateArgs) bool {
		return !args.WaitingForApproval && args.PendingCodeHash == "" && args.LastError == nil
	})
	f.env.OnActivity(ModuleName+"/approval_test_index_state_update", mock.Anything, cleared).Return(&struct{}{}, nil).After(clear)
	f.env.OnActivity(ModuleName+"/approval_test_index_state_update", mock.Anything, mock.Anything).Return(&struct{}{}, nil)
}

// Without a policy the approval is still compared with the clock right before
// the call. The row update that follows a person's decision is an activity,
// and an approval for the one call that ends while it runs does not run the
// call: the run goes on to its next iteration with one refused call.
func TestAgentApprovalThatEndsBeforeTheCallDoesNotRunWithoutAPolicy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		clear   time.Duration
		effects int
		errors  int
	}{
		{name: "the row update returns within the approval's life", clear: time.Second, effects: 1},
		{name: "the approval ends during the row update", clear: 15 * time.Second, effects: 0, errors: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newApprovalWorkflowFixtureAt(t, 1, "act()", `choose("DONE", "Done")`)
			f.mod.config.ApprovalTimeout = 10 * time.Second
			f.indexing(tc.clear)
			f.env.RegisterDelayedCallback(func() { f.vote(f.state().Pending.CallID, "approve") }, time.Second)
			result := f.execute()
			if result.Choice != "DONE" || f.effects != tc.effects || result.TotalErrors != tc.errors {
				t.Fatalf("result=%+v effects=%d; want DONE with %d executed calls and %d errors", result, f.effects, tc.effects, tc.errors)
			}
		})
	}
}

// A call that runs on a remembered approval is compared with that approval's
// end right before it runs. The claim is an activity: an approval that was
// live when it was claimed and ended before the claim returned does not run
// the call, and the run goes on to its next iteration with one refused call.
// Nobody votes here, so a run that waited for a person would end in a timeout.
func TestAgentRememberedApprovalThatEndsAfterItsClaimDoesNotRun(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		claim   time.Duration
		effects int
		errors  int
	}{
		{name: "the claim returns within the approval's life", claim: time.Second, effects: 1},
		{name: "the approval ends during the claim", claim: 15 * time.Second, effects: 0, errors: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newApprovalWorkflowFixture(t, "act()", `choose("DONE", "Done")`)
			f.env.SetStartTime(start)
			f.mod.config.PolicyFirst = true
			f.mod.config.PolicyDataFile = "/etc/config/agent-policy/data.json"
			grant := policyGrant{ID: "7", Scope: "workflow", Tool: "act", GrantedBy: "operator", GrantedAt: start.Add(-time.Hour).Format(time.RFC3339), ExpiresAt: start.Add(10 * time.Second).Format(time.RFC3339)}
			loadGrants := func(context.Context, loadGrantsArgs) (*loadGrantsResult, error) {
				return &loadGrantsResult{Grants: []policyGrant{grant}}, nil
			}
			f.mod.loadApprovalGrants = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_load_grants", loadGrants, temporalutil.DefaultFastTimeout)
			f.env.RegisterActivityWithOptions(loadGrants, activity.RegisterOptions{Name: ModuleName + "/approval_test_load_grants"})
			evaluate := func(context.Context, policyEvalArgs) (*policyEvalResult, error) {
				return &policyEvalResult{Allow: true, Answer: policyAnswerAllow, GrantLayer: grantLayerRemembered, GrantID: grant.ID, GrantScope: grant.Scope, GrantedBy: grant.GrantedBy, GrantedAt: grant.GrantedAt, GrantExpiresAt: grant.ExpiresAt}, nil
			}
			f.mod.evaluatePolicy = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_evaluate_policy", evaluate, temporalutil.DefaultFastTimeout)
			f.env.RegisterActivityWithOptions(evaluate, activity.RegisterOptions{Name: ModuleName + "/approval_test_evaluate_policy"})
			claim := func(context.Context, useGrantArgs) (*useGrantResult, error) {
				return &useGrantResult{Used: true}, nil
			}
			f.mod.useApprovalGrant = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_use_grant", claim, temporalutil.DefaultFastTimeout)
			f.env.RegisterActivityWithOptions(claim, activity.RegisterOptions{Name: ModuleName + "/approval_test_use_grant"})
			f.env.OnActivity(ModuleName+"/approval_test_use_grant", mock.Anything, mock.Anything).Return(&useGrantResult{Used: true}, nil).After(tc.claim)
			result := f.execute()
			if result.Choice != "DONE" || f.effects != tc.effects || result.TotalErrors != tc.errors {
				t.Fatalf("result=%+v effects=%d; want DONE with %d executed calls and %d errors", result, f.effects, tc.effects, tc.errors)
			}
		})
	}
}

// A call runs only on a remembered approval that the policy was given and whose
// end can be read: that end is what is compared with the clock before the call.
// A policy that names any other row is refused before a use is counted on it,
// and the run goes on to its next iteration with one refused call. Nobody
// votes here, so a run that waited for a person would end in a timeout.
func TestAgentPolicyThatNamesARememberedApprovalWithNoKnownEndIsRefused(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		given policyGrant
		named string
	}{
		{name: "the row is not among those the policy was given", given: policyGrant{ID: "7", Scope: "workflow", Tool: "act", ExpiresAt: start.Add(time.Hour).Format(time.RFC3339)}, named: "9"},
		{name: "the row's end cannot be read", given: policyGrant{ID: "7", Scope: "workflow", Tool: "act", ExpiresAt: "soon"}, named: "7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newApprovalWorkflowFixture(t, "act()", `choose("DONE", "Done")`)
			f.env.SetStartTime(start)
			f.mod.config.PolicyFirst = true
			f.mod.config.PolicyDataFile = "/etc/config/agent-policy/data.json"
			loadGrants := func(context.Context, loadGrantsArgs) (*loadGrantsResult, error) {
				return &loadGrantsResult{Grants: []policyGrant{tc.given}}, nil
			}
			f.mod.loadApprovalGrants = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_load_grants", loadGrants, temporalutil.DefaultFastTimeout)
			f.env.RegisterActivityWithOptions(loadGrants, activity.RegisterOptions{Name: ModuleName + "/approval_test_load_grants"})
			evaluate := func(context.Context, policyEvalArgs) (*policyEvalResult, error) {
				return &policyEvalResult{Allow: true, Answer: policyAnswerAllow, GrantLayer: grantLayerRemembered, GrantID: tc.named, GrantScope: "workflow", GrantedBy: "operator"}, nil
			}
			f.mod.evaluatePolicy = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_evaluate_policy", evaluate, temporalutil.DefaultFastTimeout)
			f.env.RegisterActivityWithOptions(evaluate, activity.RegisterOptions{Name: ModuleName + "/approval_test_evaluate_policy"})
			var claims atomic.Int32
			claim := func(context.Context, useGrantArgs) (*useGrantResult, error) {
				claims.Add(1)
				return &useGrantResult{Used: true}, nil
			}
			f.mod.useApprovalGrant = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_use_grant", claim, temporalutil.DefaultFastTimeout)
			f.env.RegisterActivityWithOptions(claim, activity.RegisterOptions{Name: ModuleName + "/approval_test_use_grant"})
			result := f.execute()
			if result.Choice != "DONE" || f.effects != 0 || result.TotalErrors != 1 || claims.Load() != 0 {
				t.Fatalf("result=%+v effects=%d claims=%d; want DONE after one refused call that neither executed nor counted a use", result, f.effects, claims.Load())
			}
		})
	}
}

// A store of remembered approvals that fails refuses the call like a consult
// that failed: a read that fails does not reach the policy, a count of a use
// that fails does not run the call, and in both the run goes on to its next
// iteration with one refused call. Nobody votes here, so a run that waited for
// a person would end in a timeout.
func TestAgentRememberedApprovalStoreFailureRefusesWithoutAsking(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	grant := policyGrant{ID: "7", Scope: "workflow", Tool: "act", GrantedBy: "operator", GrantedAt: start.Add(-time.Hour).Format(time.RFC3339), ExpiresAt: start.Add(time.Hour).Format(time.RFC3339)}
	unreachable := temporal.NewNonRetryableApplicationError("index store unreachable", "StoreUnavailable", nil)
	for _, tc := range []struct {
		name     string
		readErr  error
		countErr error
		consults int32
		counts   int32
	}{
		{name: "the remembered approvals cannot be read", readErr: unreachable},
		{name: "the use cannot be counted", countErr: unreachable, consults: 1, counts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newApprovalWorkflowFixture(t, "act()", `choose("DONE", "Done")`)
			f.env.SetStartTime(start)
			f.mod.config.PolicyFirst = true
			f.mod.config.PolicyDataFile = "/etc/config/agent-policy/data.json"
			loadGrants := func(context.Context, loadGrantsArgs) (*loadGrantsResult, error) {
				if tc.readErr != nil {
					return nil, tc.readErr
				}
				return &loadGrantsResult{Grants: []policyGrant{grant}}, nil
			}
			f.mod.loadApprovalGrants = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_load_grants", loadGrants, temporalutil.DefaultFastTimeout)
			f.env.RegisterActivityWithOptions(loadGrants, activity.RegisterOptions{Name: ModuleName + "/approval_test_load_grants"})
			var consults, counts atomic.Int32
			evaluate := func(context.Context, policyEvalArgs) (*policyEvalResult, error) {
				consults.Add(1)
				return &policyEvalResult{Allow: true, Answer: policyAnswerAllow, GrantLayer: grantLayerRemembered, GrantID: grant.ID, GrantScope: grant.Scope, GrantedBy: grant.GrantedBy, GrantedAt: grant.GrantedAt, GrantExpiresAt: grant.ExpiresAt}, nil
			}
			f.mod.evaluatePolicy = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_evaluate_policy", evaluate, temporalutil.DefaultFastTimeout)
			f.env.RegisterActivityWithOptions(evaluate, activity.RegisterOptions{Name: ModuleName + "/approval_test_evaluate_policy"})
			count := func(context.Context, useGrantArgs) (*useGrantResult, error) {
				counts.Add(1)
				if tc.countErr != nil {
					return nil, tc.countErr
				}
				return &useGrantResult{Used: true}, nil
			}
			f.mod.useApprovalGrant = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_use_grant", count, temporalutil.DefaultFastTimeout)
			f.env.RegisterActivityWithOptions(count, activity.RegisterOptions{Name: ModuleName + "/approval_test_use_grant"})
			result := f.execute()
			if result.Choice != "DONE" || f.effects != 0 || result.TotalErrors != 1 || consults.Load() != tc.consults || counts.Load() != tc.counts {
				t.Fatalf("result=%+v effects=%d consults=%d counts=%d; want DONE after one refused call that did not execute, with %d consults and %d counts", result, f.effects, consults.Load(), counts.Load(), tc.consults, tc.counts)
			}
		})
	}
}

// A count that answers "not used" is not a failure: the remembered approval
// was revoked or ended since it was read. The call does not run on it and a
// person is asked, whose approval runs the call.
func TestAgentRememberedApprovalNoLongerLiveAtItsCountAsksAPerson(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	f := newApprovalWorkflowFixture(t, "act()", `choose("DONE", "Done")`)
	f.env.SetStartTime(start)
	f.mod.config.PolicyFirst = true
	f.mod.config.PolicyDataFile = "/etc/config/agent-policy/data.json"
	grant := policyGrant{ID: "7", Scope: "workflow", Tool: "act", GrantedBy: "operator", GrantedAt: start.Add(-time.Hour).Format(time.RFC3339), ExpiresAt: start.Add(time.Hour).Format(time.RFC3339)}
	loadGrants := func(context.Context, loadGrantsArgs) (*loadGrantsResult, error) {
		return &loadGrantsResult{Grants: []policyGrant{grant}}, nil
	}
	f.mod.loadApprovalGrants = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_load_grants", loadGrants, temporalutil.DefaultFastTimeout)
	f.env.RegisterActivityWithOptions(loadGrants, activity.RegisterOptions{Name: ModuleName + "/approval_test_load_grants"})
	// Asked first, the policy names the remembered approval; asked again with
	// the person's approval in its input, it allows the call.
	evaluate := func(_ context.Context, args policyEvalArgs) (*policyEvalResult, error) {
		if args.Request.Approval.Result == approvalResultApproved {
			return &policyEvalResult{Allow: true}, nil
		}
		return &policyEvalResult{Allow: true, Answer: policyAnswerAllow, GrantLayer: grantLayerRemembered, GrantID: grant.ID, GrantScope: grant.Scope, GrantedBy: grant.GrantedBy, GrantedAt: grant.GrantedAt, GrantExpiresAt: grant.ExpiresAt}, nil
	}
	f.mod.evaluatePolicy = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_evaluate_policy", evaluate, temporalutil.DefaultFastTimeout)
	f.env.RegisterActivityWithOptions(evaluate, activity.RegisterOptions{Name: ModuleName + "/approval_test_evaluate_policy"})
	count := func(context.Context, useGrantArgs) (*useGrantResult, error) {
		return &useGrantResult{}, nil
	}
	f.mod.useApprovalGrant = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_use_grant", count, temporalutil.DefaultFastTimeout)
	f.env.RegisterActivityWithOptions(count, activity.RegisterOptions{Name: ModuleName + "/approval_test_use_grant"})
	asked := false
	f.env.RegisterDelayedCallback(func() {
		state := f.state()
		if state.Pending == nil || f.effects != 0 {
			t.Fatalf("state=%+v effects=%d; want a pending question and no executed call", state, f.effects)
		}
		asked = true
		f.vote(state.Pending.CallID, "approve")
	}, time.Second)
	result := f.execute()
	if result.Choice != "DONE" || f.effects != 1 || result.TotalErrors != 0 || !asked {
		t.Fatalf("result=%+v effects=%d asked=%v; want DONE after a person approved the one call", result, f.effects, asked)
	}
}

// A policy that refuses an approved call writes the refusal's message and state
// only when the run indexes itself. A run from before that marker has no rows
// to write to, and the refusal issues no index activity: the fixture registers
// none, so a write would fail the run.
func TestAgentPolicyRefusalAfterApprovalWritesNoIndexRowsWithoutIndexing(t *testing.T) {
	f := newApprovalWorkflowFixture(t, "act()", `choose("DONE", "Done")`)
	f.mod.config.PolicyDataFile = "/etc/config/agent-policy/data.json"
	evaluate := func(context.Context, policyEvalArgs) (*policyEvalResult, error) {
		return &policyEvalResult{DenyReasons: []string{"not a reviewed operation"}}, nil
	}
	f.mod.evaluatePolicy = temporalutil.NewExecuteActivityFunc(ModuleName, "approval_test_evaluate_policy", evaluate, temporalutil.DefaultFastTimeout)
	f.env.RegisterActivityWithOptions(evaluate, activity.RegisterOptions{Name: ModuleName + "/approval_test_evaluate_policy"})
	f.env.RegisterDelayedCallback(func() { f.vote(f.state().Pending.CallID, "approve") }, time.Second)
	result := f.execute()
	if result.Choice != "DONE" || f.effects != 0 || result.TotalErrors != 1 {
		t.Fatalf("result=%+v effects=%d; want DONE after one approved call the policy refused", result, f.effects)
	}
}

// approvalEnded compares the right end with the clock: the remembered
// approval's when the call runs on one, the wait's otherwise, and none when no
// end is known.
func TestApprovalEndedComparesTheEndTheCallRunsOn(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		expires  time.Time
		grantEnd time.Time
		want     string
	}{
		{name: "a call that waited for nobody carries no end"},
		{name: "the wait's end is ahead", expires: now.Add(time.Second)},
		{name: "the wait's end is now", expires: now, want: "the approval ended before the call could run"},
		{name: "the wait's end has passed", expires: now.Add(-time.Second), want: "the approval ended before the call could run"},
		{name: "a remembered approval that is live covers a wait that ended", expires: now.Add(-time.Second), grantEnd: now.Add(time.Hour)},
		{name: "a remembered approval that ended", grantEnd: now.Add(-time.Second), want: "the remembered approval ended before the call could run"},
	} {
		if got := approvalEnded(approvalOutcome{Result: approvalResultApproved, ExpiresAt: tc.expires}, tc.grantEnd, now); got != tc.want {
			t.Errorf("%s: approvalEnded = %q, want %q", tc.name, got, tc.want)
		}
	}
	grants := []policyGrant{{ID: "7", ExpiresAt: "2026-01-02T03:04:05Z"}, {ID: "8", ExpiresAt: "soon"}}
	if got := grantEndOf(grants, "7"); !got.Equal(now) {
		t.Errorf("grantEndOf(7) = %v, want %v", got, now)
	}
	for _, id := range []string{"8", "9", ""} {
		if got := grantEndOf(grants, id); !got.IsZero() {
			t.Errorf("grantEndOf(%q) = %v, want no end", id, got)
		}
	}
}
