// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for launch composition: lifting due launches into one dispatch per launch unit or pair, and the floor it enforces
package touchless

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

// a pair dispatch in available mode has floor one over the combined cohort
func TestPlanDispatchPairFloor(t *testing.T) {
	phase := phaseSpec{Name: "MNST", Role: "screening", LaunchMode: pipeline.LaunchModeAvailable, LaunchCombine: 2}
	tests := []suite{{SuiteName: "mnst", ScriptName: "st", WorkflowName: "mnst"}}
	first := &dueLaunches{
		cohort:        []NodeRef{{Hostname: "n1"}, {Hostname: "n2"}},
		testNames:     map[string]bool{tests[0].name(): true},
		launchReasons: map[string]string{"n1": "retry"},
	}
	second := &dueLaunches{
		cohort:        []NodeRef{{Hostname: "n3"}},
		testNames:     map[string]bool{tests[0].name(): true},
		launchReasons: map[string]string{"n3": "first launch"},
	}

	due := map[string]*dueLaunches{"g1": first, "g2": second}
	batch, err := planDispatch(phase, tests, []string{"g1", "g2"}, []string{"g1", "g2"}, due, 30)
	if err != nil {
		t.Fatalf("planDispatch: %v", err)
	}
	if batch.label != "g1"+engineLabelMarker+"g2" {
		t.Errorf("label = %q, want the pair label", batch.label)
	}
	if got, want := batch.groups, []string{"g1", "g2"}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("groups = %v, want %v", got, want)
	}
	if len(batch.actions) != 1 {
		t.Fatalf("actions = %d, want one launch for the pair", len(batch.actions))
	}
	for _, action := range batch.actions {
		if action.MinLaunchable != 1 {
			t.Errorf("floor = %d, want one: quorum is judged at the gate, not at dispatch", action.MinLaunchable)
		}
		if len(action.Nodes) != 3 {
			t.Errorf("combined cohort = %d nodes, want all 3 from both groups", len(action.Nodes))
		}
		if action.LaunchReasons["n1"] != "retry" || action.LaunchReasons["n3"] != "first launch" {
			t.Errorf("launch reasons = %v, want both groups' reasons merged", action.LaunchReasons)
		}
	}
}

// a test neither partner owes never launches for the pair
func TestPlanDispatchPairSkipsUnownedTest(t *testing.T) {
	phase := phaseSpec{Name: "MNST", Role: "screening", LaunchMode: pipeline.LaunchModeAvailable, LaunchCombine: 2}
	tests := []suite{{SuiteName: "mnst", ScriptName: "st", WorkflowName: "mnst"}}
	first := &dueLaunches{cohort: []NodeRef{{Hostname: "n1"}}, testNames: map[string]bool{}}
	second := &dueLaunches{cohort: []NodeRef{{Hostname: "n2"}}, testNames: map[string]bool{}}

	due := map[string]*dueLaunches{"g1": first, "g2": second}
	batch, err := planDispatch(phase, tests, []string{"g1", "g2"}, []string{"g1", "g2"}, due, 0)
	if err != nil {
		t.Fatalf("planDispatch: %v", err)
	}
	if len(batch.actions) != 0 {
		t.Errorf("actions = %d, want none when neither partner owes the test", len(batch.actions))
	}
}

// two due groups launch as one flat pair: one dispatch over both cohorts
func TestExecuteTestRoundsPairsDueGroups(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster()
	module, spec, phase, discovered, selected := pairFixture(t, cluster, map[string][]string{
		"dom-a": {"n1", "n2"}, "dom-b": {"n3", "n4"},
	})
	outcome, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, discovered, selected)
	if err != nil {
		t.Fatalf("executeTestRounds: %v", err)
	}
	launches := make([]string, 0)
	for _, call := range cluster.calls {
		if strings.HasPrefix(call, "launch:") {
			launches = append(launches, call)
		}
	}
	if len(launches) != 1 || launches[0] != "launch:n1,n2,n3,n4:st/snst" {
		t.Fatalf("launches = %v, want one flat combined dispatch", launches)
	}
	if len(outcome.Launched) != 4 {
		t.Errorf("launched = %v, want all four pair members", outcome.Launched)
	}
	started := 0
	for _, record := range cluster.recorded {
		if record.TransitionType == pipeline.NodeTransitionPhaseStarted {
			started += len(record.Nodes)
		}
	}
	if started != 4 {
		t.Errorf("started receipts cover %d nodes, want 4", started)
	}
}

// a lone due group waits for a partner, exactly once: the wait re-derives
// every tick and the delta rule drops the restatement

func TestExecuteTestRoundsRecordsPairWaitOnce(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster()
	module, spec, phase, discovered, selected := pairFixture(t, cluster, map[string][]string{
		"dom-a": {"n1", "n2"},
	})
	waits := func() int {
		count := 0
		for _, record := range cluster.recorded {
			if record.TransitionType == pipeline.NodeTransitionPhaseSkipped && strings.Contains(record.Reason, "partner") {
				count += len(record.Nodes)
			}
		}
		return count
	}
	if _, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, discovered, selected); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	if waits() != 2 {
		t.Fatalf("wait records cover %d nodes after tick 1, want the due cohort (2)", waits())
	}
	if len(cluster.launched()) != 0 {
		t.Fatalf("launches = %v, want none: a lone group never launches alone", cluster.launched())
	}
	if _, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, discovered, selected); err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	if waits() != 2 {
		t.Errorf("wait records cover %d nodes after tick 2, want no restatement", waits())
	}
}

// a partner wait names the due members only: a passed peer riding along in
// the cohort keeps its pass as its last word
func TestExecuteTestRoundsPairWaitSkipsSettledPeer(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster().
		withTestStatus("st/snst", "d-n1", nodeTestStatus{LatestEvent: EventFailed, NumberOfRuns: 1}).
		withTestStatus("st/snst", "d-n2", nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1})
	module, tick, phase, discovered, selected := pairFixture(t, cluster, map[string][]string{"dom-a": {"n1", "n2"}})
	if _, _, err := module.executeTestRounds(nil, tick, phase, discovered, selected); err != nil {
		t.Fatalf("executeTestRounds: %v", err)
	}
	if countSkipsWithReason(cluster.recorded, "d-n1", "too few partner groups ready") != 1 ||
		countSkipsWithReason(cluster.recorded, "d-n2", "too few partner groups ready") != 0 {
		t.Errorf("recorded = %+v, want the partner wait on retrying n1 alone", cluster.recorded)
	}
}

// a pair is one batch: the first pair's dispatch failure is collected and
// named, and the second pair still gets its turn

func TestExecuteTestRoundsQuarantinesFailedPairs(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster()
	cluster.launchErr = errBoom
	module, spec, phase, discovered, selected := pairFixture(t, cluster, map[string][]string{
		"dom-a": {"n1", "n2"}, "dom-b": {"n3", "n4"}, "dom-c": {"n5", "n6"}, "dom-d": {"n7", "n8"},
	})
	outcome, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, discovered, selected)
	if err != nil {
		t.Fatalf("executeTestRounds: %v", err)
	}
	reported := strings.Join(outcome.Errors, "; ")
	pairsNamed := 0
	for _, label := range []string{"dom-a", "dom-b", "dom-c", "dom-d"} {
		if strings.Contains(reported, label) {
			pairsNamed++
		}
	}
	if pairsNamed != 4 {
		t.Errorf("outcome errors = %v, want both pairs attempted and named despite the first failing", outcome.Errors)
	}
}

// a pair's refusal fans its raise out to both member groups, but the
// platform refused one launch: the counter must not double it
func TestExecuteTestRoundsRefusedPairCountsOnce(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster()
	cluster.refuseLaunches = true
	module, tick, phase, discovered, selected := pairFixture(t, cluster, map[string][]string{
		"dom-a": {"n1", "n2"}, "dom-b": {"n3", "n4"},
	})
	if _, _, err := module.executeTestRounds(nil, tick, phase, discovered, selected); err != nil {
		t.Fatalf("executeTestRounds: %v", err)
	}
	if got := strings.Count(strings.Join(cluster.calls, ","), "metric:touchless_launches_refused"); got != 1 {
		t.Errorf("refusal increments = %d, want the one refused pair launch counted once, not once per member group", got)
	}
}

// quorum is judged at the gate, so an available dispatch demands one node,
// alone or paired, whatever the gates' quorums were
func TestExecuteTestRoundsAvailableLaunchFloorIsOne(t *testing.T) {
	t.Parallel()
	module, spec, phase := engineFixture(t, newFakeCluster())
	phase.LaunchMode = pipeline.LaunchModeAvailable
	outcome, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, engineDiscovery("n1", "n2"), engineSelect(2, "n1", "n2"))
	if err != nil {
		t.Fatalf("executeTestRounds: %v", err)
	}
	floors := launchFloors(outcome.Actions)
	if len(floors) != 1 || floors[0] != 1 {
		t.Errorf("floors = %v, want one", floors)
	}

	cluster := newFakeCluster()
	module, tick, pairPhase, discovered, selected := pairFixture(t, cluster, map[string][]string{
		"dom-a": {"n1", "n2"}, "dom-b": {"n3", "n4"},
	})
	pairPhase.LaunchMode = pipeline.LaunchModeAvailable
	outcome, _, err = module.executeTestRounds(nil, tick, pairPhase, discovered, selected)
	if err != nil {
		t.Fatalf("pair executeTestRounds: %v", err)
	}
	floors = launchFloors(outcome.Actions)
	if len(floors) != 1 || floors[0] != 1 {
		t.Errorf("pair floors = %v, want one over the combined cohort", floors)
	}
}

func launchFloors(actions []PlannedAction) []int {
	floors := make([]int, 0)
	for _, action := range actions {
		if action.Kind == ActionLaunch {
			floors = append(floors, action.MinLaunchable)
		}
	}
	return floors
}

// launchUnitFixture judges every node alone and launches by domain, the
// SNST shape: one ready group per hostname, its domain on the ref
func launchUnitFixture(t *testing.T, cluster *fakeCluster, nodesByDomain map[string][]string) (*Module, *TickContext, phaseSpec, *DiscoverResult, *SelectResult) {
	t.Helper()
	module, spec, phase := engineFixture(t, cluster)
	phase.GroupingUnit = groupingUnitNode
	phase.LaunchUnit = groupingUnitDomain
	phase.MinNodes = 1
	discovered := &DiscoverResult{Phase: phase.Name}
	selected := &SelectResult{Phase: phase.Name}
	for _, domain := range slices.Sorted(maps.Keys(nodesByDomain)) {
		for _, hostname := range nodesByDomain[domain] {
			cluster.nodeIDs[hostname] = "d-" + hostname
			discovered.Nodes = append(discovered.Nodes, NodeClassification{
				NodeRef:       NodeRef{Hostname: hostname, DatacenterNodeID: "d-" + hostname, Domain: domain},
				Group:         hostname,
				Launchability: Launchable,
			})
			selected.Ready = append(selected.Ready, GroupReadiness{
				Group: hostname, Ready: true, EffectiveQuorum: 1, Members: []string{hostname},
			})
		}
	}
	return module, retick(t, module, spec), phase, discovered, selected
}

func launchCalls(cluster *fakeCluster) []string {
	var calls []string
	for _, call := range cluster.calls {
		if strings.HasPrefix(call, "launch:") {
			calls = append(calls, call)
		}
	}
	return calls
}

// node groups judged apart still dispatch by domain: three due nodes of one
// domain launch in one run, the other domain's node in its own
func TestExecuteTestRoundsBatchesDueNodeGroupsByDomain(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster()
	module, tick, phase, discovered, selected := launchUnitFixture(t, cluster, map[string][]string{
		"dom-a": {"n1", "n2", "n3"}, "dom-b": {"n4"},
	})
	var outcome *PhaseOutcome
	inWorkflow(t, func(ctx workflow.Context) error {
		var err error
		outcome, _, err = module.executeTestRounds(ctx, tick, phase, discovered, selected)
		return err
	})
	if got, want := launchCalls(cluster), []string{"launch:n1,n2,n3:st/snst", "launch:n4:st/snst"}; !slices.Equal(got, want) {
		t.Fatalf("launches = %v, want one dispatch per domain %v", got, want)
	}
	if got, want := cluster.launchFloors, []int{3, 1}; !slices.Equal(got, want) {
		t.Errorf("floors = %v, want each all-or-nothing dispatch's whole cohort %v", got, want)
	}
	if len(outcome.Launched) != 4 {
		t.Errorf("launched = %v, want all four nodes", outcome.Launched)
	}
}

// a late node is due on its own: its passed domain-mates are settled in
// their own groups, so it dispatches alone and nobody reruns beside it
func TestExecuteTestRoundsLateNodeDispatchesAlone(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster().
		withTestStatus("st/snst", "d-n1", nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1}).
		withTestStatus("st/snst", "d-n2", nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1})
	module, tick, phase, discovered, selected := launchUnitFixture(t, cluster, map[string][]string{
		"dom-a": {"n1", "n2", "n3"},
	})
	if _, _, err := module.executeTestRounds(nil, tick, phase, discovered, selected); err != nil {
		t.Fatalf("executeTestRounds: %v", err)
	}
	if got, want := launchCalls(cluster), []string{"launch:n3:st/snst"}; !slices.Equal(got, want) {
		t.Errorf("launches = %v, want the late node alone %v", got, want)
	}
}

// composition reads labels only: a rack-labeled launch unit batches and
// pairs through the same step with no unit named anywhere
func TestPlanDispatchesComposesAnyLabel(t *testing.T) {
	tests := []suite{{SuiteName: "fast_in_rack", ScriptName: "st", WorkflowName: "fast_in_rack"}}
	due := map[string]*dueLaunches{}
	for _, group := range []string{"g1", "g2", "g3"} {
		due[group] = &dueLaunches{cohort: []NodeRef{{Hostname: "h-" + group, Rack: "rk-" + group}}, testNames: map[string]bool{tests[0].name(): true}}
	}
	labelOf := map[string]string{"g1": "rack-r1", "g2": "rack-r1", "g3": "rack-r2"}
	phase := phaseSpec{Name: "FAST_IN_RACK", LaunchMode: pipeline.LaunchModeAvailable, LaunchCombine: 1, LaunchUnit: groupingUnitRack, Suites: tests}

	batches, waiting, err := planDispatches(phase, []string{"g3", "g2", "g1"}, labelOf, due, 1)
	if err != nil {
		t.Fatalf("single: %v", err)
	}
	if len(batches) != 2 || len(waiting) != 0 ||
		batches[0].label != "rack-r1" || !slices.Equal(batches[0].groups, []string{"g1", "g2"}) ||
		!slices.Equal(hostnamesOf(batches[0].actions[0].Nodes), []string{"h-g1", "h-g2"}) ||
		batches[1].label != "rack-r2" || !slices.Equal(batches[1].groups, []string{"g3"}) {
		t.Fatalf("single batches = %+v waiting = %v, want rack-r1 carrying g1+g2 and rack-r2 carrying g3", batches, waiting)
	}
	if tags := batches[0].actions[0].RunTags; !slices.Contains(tags, "rk-g1") || !slices.Contains(tags, "rk-g2") {
		t.Errorf("single run tags = %v, want the racks tagged", tags)
	}

	phase.LaunchCombine = 2
	labelOf["g3"] = "rack-r3"
	labelOf["g2"] = "rack-r2"
	batches, waiting, err = planDispatches(phase, []string{"g1", "g2", "g3"}, labelOf, due, 0)
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	if len(batches) != 1 || len(waiting) != 1 || len(batches[0].groups) != 2 || len(waiting[0].groups) != 1 ||
		!strings.Contains(batches[0].label, engineLabelMarker) || !strings.HasPrefix(waiting[0].label, "rack-") {
		t.Errorf("pair batches = %+v waiting = %+v, want one rack pair and one rack waiting for a partner", batches, waiting)
	}
	// a combined launch would overflow the run tag cap with a tag per rack
	if tags := batches[0].actions[0].RunTags; slices.ContainsFunc(tags, func(tag string) bool { return strings.HasPrefix(tag, "rk-") }) {
		t.Errorf("combined run tags = %v, want no rack tags", tags)
	}
}

// a batched test runs only on the groups owing it, so batching never reruns
// a settled test; a paired test still runs over the whole pair
func TestPlanDispatchCarriesATestOnlyToItsOwners(t *testing.T) {
	tests := []suite{{
		SuiteName: "SNST", ScriptName: "st", WorkflowName: "dispatch",
		Invocations: []specInvocation{
			{
				TestEntryPoint: v3.TestEntryPoint{Reference: "node-check:extended", TestType: "SNST"},
				Criteria: []v3.Criterion{{
					CriterionID: "throughput-floor", MetricName: "throughput", Operation: v3.OperationGE, Limit: 80.0,
				}},
			},
			{TestEntryPoint: v3.TestEntryPoint{Reference: "node-check:baseline", TestType: "SNST"}},
		},
	}}
	due := map[string]*dueLaunches{
		"a": {cohort: []NodeRef{{Hostname: "a"}}, testNames: map[string]bool{}},
		"b": {cohort: []NodeRef{{Hostname: "b"}}, testNames: map[string]bool{tests[0].name(): true}},
	}
	cohort := func(combine int) []string {
		phase := phaseSpec{Name: "SNST", LaunchMode: pipeline.LaunchModeAvailable, LaunchCombine: combine}
		batch, err := planDispatch(phase, tests, []string{"dom-a"}, []string{"a", "b"}, due, 0)
		if err != nil {
			t.Fatalf("planDispatch combine %d: %v", combine, err)
		}
		if len(batch.actions) != 1 {
			t.Fatalf("combine %d actions = %d, want 1", combine, len(batch.actions))
		}
		action := batch.actions[0]
		if !reflect.DeepEqual(action.Invocations, tests[0].Invocations) {
			t.Errorf("combine %d invocations = %#v, want %#v", combine, action.Invocations, tests[0].Invocations)
		}
		return hostnamesOf(action.Nodes)
	}
	if got := cohort(1); !slices.Equal(got, []string{"b"}) {
		t.Errorf("single cohort = %v, want b alone", got)
	}
	if got := cohort(2); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("pair cohort = %v, want the whole pair", got)
	}
}

func TestLaunchLabel(t *testing.T) {
	nodeJudgedDomainLaunched := phaseSpec{Name: "SNST", GroupingUnit: groupingUnitNode, LaunchUnit: groupingUnitDomain}
	tests := []struct {
		name   string
		phase  phaseSpec
		cohort []NodeRef
		want   string
		err    string
	}{
		{"same unit is the group itself", phaseSpec{GroupingUnit: groupingUnitDomain, LaunchUnit: groupingUnitDomain}, []NodeRef{{Hostname: "n1", Domain: "other"}}, "g", ""},
		{"coarser unit reads the node's label", nodeJudgedDomainLaunched, []NodeRef{{Hostname: "n1", Domain: "dom-a"}}, "dom-a", ""},
		{"an unnamed launch unit is refused", nodeJudgedDomainLaunched, []NodeRef{{Hostname: "n1"}}, "", "no domain label to launch under"},
		{"a rack launch with no rack is refused", phaseSpec{Name: "SRST", GroupingUnit: groupingUnitNode, LaunchUnit: groupingUnitRack}, []NodeRef{{Hostname: "n1", Domain: "d1"}}, "", "no rack label to launch under"},
		{"a group across two launch units is refused", nodeJudgedDomainLaunched, []NodeRef{{Hostname: "n1", Domain: "dom-a"}, {Hostname: "n2", Domain: "dom-b"}}, "", "spans launch units"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := launchLabel(tt.phase, "g", tt.cohort)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Errorf("error = %v, want containing %q", err, tt.err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("launchLabel = (%q, %v), want %q", got, err, tt.want)
			}
		})
	}
}
