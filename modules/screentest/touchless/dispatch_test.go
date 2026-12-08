// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

const (
	dispatchTestRunID      = "99999999-9999-4999-8999-999999999999"
	dispatchTestResetRunID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
)

// dispatchBuildInput is one dispatch launch in touchless types
type dispatchBuildInput struct {
	RunID          string
	LaunchSequence uint64
	SentAt         time.Time
	SuiteName      string
	Nodes          []NodeRef
	Invocations    []specInvocation
}

// contractInput is the builder input the serial path must hand over for this
// launch, so its contract can be compared byte for byte with the builder's
func (in dispatchBuildInput) contractInput(nodes []NodeRef) sharedresultstore.DispatchContractInput {
	return sharedresultstore.DispatchContractInput{
		RunID: in.RunID, LaunchSequence: in.LaunchSequence, SentAt: in.SentAt, SuiteName: in.SuiteName,
		Sender: dispatchSenderTouchless, Nodes: dispatchNodes(nodes), Invocations: dispatchInvocations(in.Invocations),
	}
}

func validDispatchBuildInput() dispatchBuildInput {
	return dispatchBuildInput{
		RunID:          dispatchTestRunID,
		LaunchSequence: 1,
		SentAt:         time.Date(2026, time.October, 16, 12, 34, 56, 123000000, time.FixedZone("PDT", -7*60*60)),
		SuiteName:      "snst",
		Nodes: []NodeRef{
			{Hostname: "node-b", DatacenterNodeID: "registry-b"},
			{Hostname: "node-a", DatacenterNodeID: "registry-a"},
		},
		Invocations: []specInvocation{
			{TestEntryPoint: v3.TestEntryPoint{Reference: "snst-nvssvt:smoke", TestType: "SNST"}},
			{
				TestEntryPoint: v3.TestEntryPoint{Reference: "fast-nccl:single_node", TestType: "SNST"},
				Criteria: []v3.Criterion{{
					CriterionID: "busbw-floor",
					MetricName:  "busbw",
					Operation:   v3.OperationGE,
					Limit:       600.0,
				}},
			},
		},
	}
}

func dispatchTestModule() *fakeScreentest {
	return &fakeScreentest{declaredLaunchArgs: map[testIdentity][]string{
		{scriptName: "screen.star", workflowName: "screen_contract_dispatch_phase"}: {sharedresultstore.DispatchContractLaunchArg},
	}}
}

func executeDispatchLaunch(t *testing.T, module *fakeScreentest, input dispatchBuildInput) (v3.TestInvocationMessage, string) {
	t.Helper()
	action := newLaunchAction(
		pipeline.PhaseSNST,
		groupingUnitNode,
		input.Nodes,
		"screen.star",
		"screen_contract_dispatch_phase",
		input.SuiteName,
		"rack-a",
		1,
		0,
		nil,
		nil,
		input.Invocations,
	)

	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.SetStartTime(input.SentAt)
	testWorkflow := func(ctx workflow.Context) error {
		workflow.GetInfo(ctx).WorkflowExecution.RunID = dispatchTestRunID
		launcher := newScreentestLauncher(module, validBindings())
		if err := launcher.ResolveTests(ctx, action.Phase, []suite{{
			SuiteName: action.SuiteName, ScriptName: action.TestScriptName,
			WorkflowName: action.TestWorkflowName, Invocations: action.Invocations,
		}}); err != nil {
			return err
		}
		deps := newFakeCluster().deps()
		deps.ScreenTest = launcher
		_, err := newExecutor(deps).run(ctx, liveScope(t), 42, []PlannedAction{action}, &launchPacing{})
		return err
	}
	env.RegisterWorkflow(testWorkflow)
	env.ExecuteWorkflow(testWorkflow)
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("execute dispatch launch: %v", err)
	}
	if len(module.started) != 1 {
		t.Fatalf("launch argument calls = %d, want 1", len(module.started))
	}
	// the run records its phase's name, not the suite key
	if module.started[0].PhaseName != string(action.Phase) {
		t.Errorf("phase override = %q, want phase %q", module.started[0].PhaseName, action.Phase)
	}
	contract, ok := module.started[0].LaunchArgs[sharedresultstore.DispatchContractLaunchArg].(string)
	if !ok || contract == "" {
		t.Fatalf("launch arguments = %#v, want a string %s", module.started[0].LaunchArgs, sharedresultstore.DispatchContractLaunchArg)
	}
	var message v3.TestInvocationMessage
	if err := json.Unmarshal([]byte(contract), &message); err != nil {
		t.Fatalf("decode relayed dispatch contract: %v", err)
	}
	return message, contract
}

func TestDispatchLaunchArgsLeavesLegacyLaunchUnchanged(t *testing.T) {
	args, err := dispatchLaunchArgs(nil, LaunchRequest{SuiteName: "legacy"}, nil, 0)
	if err != nil || args != nil {
		t.Errorf("dispatchLaunchArgs legacy = %v, %v; want nil, nil", args, err)
	}
}

func TestDispatchLaunchableNodesRefusesInvalidGateResults(t *testing.T) {
	planned := []NodeRef{
		{Hostname: "node-a", DatacenterNodeID: "registry-a"},
		{Hostname: "node-b", DatacenterNodeID: "registry-b"},
	}
	tests := []struct {
		name       string
		planned    []NodeRef
		launchable []string
		want       string
	}{
		{"empty", planned, nil, "no target nodes"},
		{"unknown", planned, []string{"node-c"}, "unplanned hostname"},
		{"duplicate gate hostname", planned, []string{"node-a", "node-a"}, "returned hostname"},
		{"duplicate planned hostname", append(planned, planned[0]), []string{"node-a"}, "planned target"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := dispatchLaunchableNodes(tt.planned, tt.launchable)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("dispatchLaunchableNodes error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestExecutorBuildsDispatchContractLaunchArgument(t *testing.T) {
	module := dispatchTestModule()
	input := validDispatchBuildInput()
	message, contract := executeDispatchLaunch(t, module, input)
	want, err := sharedresultstore.BuildDispatchContract(input.contractInput(input.Nodes))
	if err != nil {
		t.Fatalf("build expected contract: %v", err)
	}
	if contract != want {
		t.Errorf("relayed contract differs from the shared builder's for the same launch:\ngot:  %s\nwant: %s", contract, want)
	}
	if message.Kind != v3.DispatchKindTestInvocation || message.Sender != dispatchSenderTouchless {
		t.Errorf("relayed envelope = kind %q sender %q", message.Kind, message.Sender)
	}
	if len(message.TestInvocation.Invocations) != len(input.Invocations) {
		t.Errorf("relayed invocations = %d, want %d", len(message.TestInvocation.Invocations), len(input.Invocations))
	}
}

func TestExecutorBuildsDispatchTargetsFromGateSubset(t *testing.T) {
	module := dispatchTestModule()
	module.launchable = []string{"node-a"}
	message, _ := executeDispatchLaunch(t, module, validDispatchBuildInput())

	for i, invocation := range message.TestInvocation.Invocations {
		if len(invocation.Targets) != 1 {
			t.Fatalf("invocation %d targets = %+v, want the one accepted node", i, invocation.Targets)
		}
		identifiers := invocation.Targets[0].TargetIdentifiers
		if len(identifiers) != 2 || identifiers[0].TargetID != "node-a" || identifiers[1].TargetID != "registry-a" {
			t.Errorf("invocation %d target identifiers = %+v, want node-a and registry-a", i, identifiers)
		}
	}
}

func TestLauncherDispatchSequenceCountsAttemptsButNotLegacyLaunches(t *testing.T) {
	for _, firstAttempt := range []string{"accepted", "refused", "failed"} {
		t.Run(firstAttempt, func(t *testing.T) {
			module := dispatchTestModule()
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				workflow.GetInfo(ctx).WorkflowExecution.RunID = dispatchTestRunID
				launcher := newScreentestLauncher(module, validBindings())
				req := launchRequest()
				req.TestScriptName = "screen.star"
				req.TestWorkflowName = "screen_contract_dispatch_phase"
				req.SuiteName = "suite-a"
				req.Invocations = validDispatchBuildInput().Invocations
				if err := launcher.ResolveTests(ctx, req.Phase, []suite{{
					SuiteName: req.SuiteName, ScriptName: req.TestScriptName,
					WorkflowName: req.TestWorkflowName, Invocations: req.Invocations,
				}}); err != nil {
					return err
				}
				switch firstAttempt {
				case "refused":
					module.launchable = []string{"n1"}
				case "failed":
					module.launchErr = errBoom
				}
				outcome, err := launcher.Launch(ctx, liveScope(t), req)
				if firstAttempt == "failed" {
					if err == nil {
						t.Fatal("first launch should fail")
					}
				} else {
					if err != nil {
						return err
					}
					if outcome.IsRefused != (firstAttempt == "refused") {
						t.Fatalf("first launch refused = %t, attempt = %s", outcome.IsRefused, firstAttempt)
					}
				}
				module.launchable, module.launchErr = nil, nil
				legacy := launchRequest()
				if err := launcher.ResolveTests(ctx, legacy.Phase, []suite{{
					ScriptName: legacy.TestScriptName, WorkflowName: legacy.TestWorkflowName,
				}}); err != nil {
					return err
				}
				if _, err := launcher.Launch(ctx, liveScope(t), legacy); err != nil {
					return err
				}
				if _, err := launcher.Launch(ctx, liveScope(t), req); err != nil {
					return err
				}
				var message v3.TestInvocationMessage
				args := module.started[len(module.started)-1].LaunchArgs
				if err := json.Unmarshal([]byte(args[sharedresultstore.DispatchContractLaunchArg].(string)), &message); err != nil {
					return err
				}
				const wantSecondMessageID = "5ea59b10-72f0-5b56-b241-926737b55a6f"
				if message.MessageID != wantSecondMessageID {
					t.Errorf("second dispatch message ID = %s, want %s", message.MessageID, wantSecondMessageID)
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("launch workflow: %v", err)
			}
		})
	}
}
