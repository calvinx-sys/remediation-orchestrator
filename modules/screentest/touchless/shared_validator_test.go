// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"slices"
	"strings"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
)

func sharedValidatorTest(suiteName string) suite {
	return suite{
		SuiteName: suiteName, ScriptName: "example.star", WorkflowName: "dispatch",
		Invocations: validDispatchBuildInput().Invocations,
	}
}

func TestDispatchSuiteIdentityPreservesLegacyNames(t *testing.T) {
	legacy := suite{SuiteName: "smoke", ScriptName: "example.star", WorkflowName: "dispatch"}
	if got := legacy.name(); got != "example.star/dispatch" {
		t.Fatalf("legacy identity = %q, want the original script/workflow identity", got)
	}
	seen := map[string]bool{legacy.name(): true}
	for _, suiteName := range []string{"smoke", "SMOKE", "full", `a[phase="b"]`, "two words"} {
		test := sharedValidatorTest(suiteName)
		if seen[test.name()] {
			t.Fatalf("suite %q reused identity %q", suiteName, test.name())
		}
		seen[test.name()] = true
		if test.validatorName() != legacy.validatorName() {
			t.Errorf("suite %q changed validator identity", suiteName)
		}
		// Changing catalog content must not create a second suite budget.
		changed := test
		changed.Invocations = test.Invocations[:1]
		if changed.name() != test.name() {
			t.Errorf("suite %q identity changed with its invocation count", suiteName)
		}
	}
}

func TestDispatchSuitesKeepIndependentTickSnapshots(t *testing.T) {
	cluster := newFakeCluster()
	module := New(cluster.deps())
	// two phases' dispatch suites on one validator, read in one tick
	snst, mnst := sharedValidatorTest("SNST"), sharedValidatorTest("MNST")
	nodes := []NodeRef{{Hostname: "node-a", DatacenterNodeID: "registry-a"}}
	cluster.withTestStatus(snst.name(), "registry-a", nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1})
	tick := &TickContext{
		scope: liveScope(t),
		deps:  cluster.deps(),
		memo:  tickMemo{testStatuses: map[string]*testStatusMemo{}},
	}
	read := func(tick *TickContext, test suite) testRead {
		t.Helper()
		reads, err := module.phaseEvidenceRaw(nil, tick, pipeline.PhaseType(test.SuiteName), []suite{test}, nodes)
		if err != nil || len(reads) != 1 {
			t.Fatalf("read %s = %+v, error = %v", test.SuiteName, reads, err)
		}
		return reads[0]
	}
	snstRead, mnstRead := read(tick, snst), read(tick, mnst)
	if snstRead.Statuses["registry-a"].LatestEvent != EventPassed || len(mnstRead.Statuses) != 0 {
		t.Fatalf("reads = %+v, %+v; want SNST passed and MNST unrun", snstRead, mnstRead)
	}
	if len(cluster.statusReads) != 2 || len(tick.memo.testStatuses) != 2 {
		t.Fatalf("reads = %v, memo entries = %d; want an independent snapshot per suite", cluster.statusReads, len(tick.memo.testStatuses))
	}
	if testNeedsRun(snst, snstRead.Statuses, nodes, 3) || !testNeedsRun(mnst, mnstRead.Statuses, nodes, 3) {
		t.Fatal("want only the unrun MNST suite to need a launch")
	}
	cluster.withTestStatus(mnst.name(), "registry-a", nodeTestStatus{LatestEvent: EventFailed, NumberOfRuns: 3})
	if within := read(tick, mnst); len(within.Statuses) != 0 || len(cluster.statusReads) != 2 {
		t.Fatalf("same-tick read = %+v; want the original unrun snapshot without another read", within)
	}
	nextTick := &TickContext{scope: liveScope(t), deps: cluster.deps(), memo: tickMemo{testStatuses: map[string]*testStatusMemo{}}}
	if next := read(nextTick, mnst); next.Statuses["registry-a"].NumberOfRuns != 3 {
		t.Fatalf("next-tick MNST read = %+v; want its refreshed attempt count", next)
	}
	if next := read(nextTick, snst); next.Statuses["registry-a"].NumberOfRuns != 1 {
		t.Fatalf("next-tick SNST read = %+v; want its own attempt count", next)
	}
}

func TestDispatchWorkflowNamingUsesSuiteAndPreservesRecordedNames(t *testing.T) {
	suites := []string{"SNST", "MNST", "SNST"}
	run := func(runID string, legacyNaming bool) []startCall {
		t.Helper()
		module := &fakeScreentest{declaredLaunchArgs: map[testIdentity][]string{
			{scriptName: "example.star", workflowName: "dispatch"}: {sharedresultstore.DispatchContractLaunchArg},
		}}
		launcher := newScreentestLauncher(module, validBindings())
		env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
		if legacyNaming {
			env.OnGetVersion(dispatchWorkflowNamingChangeID, workflow.DefaultVersion, workflow.Version(1)).Return(workflow.DefaultVersion)
		}
		env.ExecuteWorkflow(func(ctx workflow.Context) error {
			workflow.GetInfo(ctx).WorkflowExecution.RunID = runID
			for _, suiteName := range suites {
				test := sharedValidatorTest(suiteName)
				if err := launcher.ResolveTests(ctx, pipeline.PhaseType(suiteName), []suite{test}); err != nil {
					return err
				}
				req := launchRequest()
				req.Phase = pipeline.PhaseType(suiteName)
				req.TestScriptName, req.TestWorkflowName = test.ScriptName, test.WorkflowName
				req.SuiteName, req.Invocations = test.SuiteName, test.Invocations
				if _, err := launcher.Launch(ctx, liveScope(t), req); err != nil {
					return err
				}
			}
			return nil
		})
		if err := env.GetWorkflowError(); err != nil {
			t.Fatalf("workflow: %v", err)
		}
		if !slices.Equal(module.resolves, []string{"example.star/dispatch"}) {
			t.Fatalf("resolved = %v, want the shared validator loaded once", module.resolves)
		}
		if len(module.started) != len(suites) {
			t.Fatalf("started = %d, want %d launch attempts", len(module.started), len(suites))
		}
		return module.started
	}
	first := run(dispatchTestRunID, false)
	legacy := run(dispatchTestRunID, true)
	for i, launch := range first {
		if launch.PhaseName != suites[i] {
			t.Errorf("attempt %d phase = %q, want %q", i, launch.PhaseName, suites[i])
		}
		if want := liveScope(t).Scope().EntrypointName; launch.WorkflowIDPipelineName != want {
			t.Errorf("attempt %d workflow ID pipeline = %q, want %q", i, launch.WorkflowIDPipelineName, want)
		}
		if legacy[i].WorkflowIDPipelineName != "" {
			t.Errorf("recorded attempt %d changed its workflow naming", i)
		}
	}
}

// suites sharing a validator are unique by (script, workflow, phase) under
// dispatch, which records the phase as the run's phase name, and by
// (script, workflow) otherwise, whose runs record no phase to read apart by;
// one validator never serves both kinds
func TestSharedValidatorUniquenessFollowsEvidenceIdentity(t *testing.T) {
	plain := func(suiteName string) suite {
		return suite{SuiteName: suiteName, ScriptName: "example.star", WorkflowName: "dispatch"}
	}
	for _, layout := range []struct {
		phases          []phaseSpec
		phaseSuiteNames [][]string
	}{
		{[]phaseSpec{{Name: pipeline.PhaseSNST}, {Name: pipeline.PhaseMNST}}, [][]string{{"SNST"}, {"MNST"}}},
	} {
		dispatch := map[string]suite{"SNST": sharedValidatorTest("SNST"), "MNST": sharedValidatorTest("MNST")}
		if err := validateSuiteCoverage("example", layout.phases, layout.phaseSuiteNames, dispatch); err != nil {
			t.Errorf("dispatch suites = %v: %v; want suites sharing a dispatch validator accepted", layout.phaseSuiteNames, err)
		}
		shared := map[string]suite{"SNST": plain("SNST"), "MNST": plain("MNST")}
		if err := validateSuiteCoverage("example", layout.phases, layout.phaseSuiteNames, shared); err == nil {
			t.Errorf("plain suites = %v: want a shared non-dispatch validator refused", layout.phaseSuiteNames)
		}
		// a non-dispatch read has no phase filter, so it would count the
		// dispatch suite's runs; refused whichever suite comes first
		for _, mixed := range []map[string]suite{
			{"SNST": sharedValidatorTest("SNST"), "MNST": plain("MNST")},
			{"SNST": plain("SNST"), "MNST": sharedValidatorTest("MNST")},
		} {
			err := validateSuiteCoverage("example", layout.phases, layout.phaseSuiteNames, mixed)
			if err == nil || !strings.Contains(err.Error(), "needs its validator to itself") {
				t.Errorf("mixed suites = %v: error = %v; want a validator shared across dispatch and non-dispatch refused", layout.phaseSuiteNames, err)
			}
		}
	}
}

func TestDispatchLaunchRequiresSuiteIdentity(t *testing.T) {
	for _, suiteName := range []string{"", " \t "} {
		req := launchRequest()
		req.SuiteName, req.Invocations = suiteName, sharedValidatorTest("smoke").Invocations
		if err := validateLaunchRequest(req); err == nil || !strings.Contains(err.Error(), "names no suite") {
			t.Errorf("suite %q: error = %v, want an unscoped dispatch refused", suiteName, err)
		}
	}
}

// a planned launch's identity is its suite's evidence identity, or paired
// planning would dispatch a different suite from the one whose evidence is due
func TestPlannedLaunchIdentityMatchesItsSuite(t *testing.T) {
	t.Parallel()
	for _, test := range []suite{sharedValidatorTest("BURN"), {SuiteName: "SNST", ScriptName: "st", WorkflowName: "snst"}} {
		action := newLaunchAction(pipeline.PhaseSNST, groupingUnitDomain, []NodeRef{{Hostname: "n1", DatacenterNodeID: "d-n1"}},
			test.ScriptName, test.WorkflowName, test.SuiteName, "dom1", 1, 0, nil, nil, test.Invocations)
		if action.testName() != test.name() {
			t.Errorf("action identity = %q, want its suite's %q", action.testName(), test.name())
		}
	}
}
