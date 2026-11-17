// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kubernetes"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// kubeCluster holds screening nodes, a failure-role node, unlabeled nodes
// and one carrying a value no role of ours binds
func kubeCluster() *fakeKubernetesAPI {
	return &fakeKubernetesAPI{nodes: []kubernetes.NodeDetail{
		kubeNode("a1", "screening"), kubeNode("a2", "screening"), kubeNode("a3", "quarantine"),
		kubeNode("b1", "screening"), kubeNode("b2", ""), kubeNode("b3", "someone-else"), kubeNode("b4", ""),
	}}
}

func TestKubeQuiesceAndResumeAreNoOps(t *testing.T) {
	t.Parallel()
	api := kubeCluster()
	placement := testKubePlacement(api, scopedAll())
	quiesced, err := placement.QuiesceNodes(nil, []string{"a1"}, "reason")
	if err != nil || !slices.Equal(quiesced.Succeeded, []string{"a1"}) || len(quiesced.Rejected)+len(quiesced.Missing) != 0 {
		t.Errorf("QuiesceNodes = %+v, %v, want success", quiesced, err)
	}
	resumed, err := placement.ResumeNodes(nil, []string{"a1"})
	if err != nil || !slices.Equal(resumed.Succeeded, []string{"a1"}) {
		t.Errorf("ResumeNodes = %+v, %v, want success", resumed, err)
	}
	owned, err := placement.EngineQuiescedNodes(nil, []string{"a1"})
	if err != nil || len(owned) != 0 {
		t.Errorf("EngineQuiescedNodes = %v, %v, want none", owned, err)
	}
	if api.lists+len(api.calls) != 0 {
		t.Errorf("lists = %d, calls = %v, want no read and no effect", api.lists, api.methods())
	}
}

// b2 is routed and unlabelled, so it is unplaced. b3 carries our key with a
// value no role binds, so it is in no role and not unplaced. b4 is unlabelled
// but nobody routed it, so it is simply not ours
func TestKubeNodesInRoles(t *testing.T) {
	t.Parallel()
	all := eligibleNodes{kind: eligibleAll}
	screening := []string{"screening"}
	tests := []struct {
		name     string
		scope    eligibleNodes
		roles    []string
		routed   []string
		byRole   map[string][]string
		unplaced []string
		err      string
		lists    int
	}{
		{
			"reads the labels", all,
			[]string{"screening", "quarantine", "healthy"},
			[]string{"b2", "b3", "ghost"},
			map[string][]string{"screening": {"a1", "a2", "b1"}, "quarantine": {"a3"}},
			[]string{"b2"},
			"", 1,
		},
		{"only requested roles", all, []string{"quarantine"}, nil, map[string][]string{"quarantine": {"a3"}}, nil, "", 1},
		{"empty role list", all, nil, nil, nil, nil, "no roles requested", 0},
		{"undeclared role", all, []string{"ghost"}, nil, nil, nil, "ghost", 0},
		{"unscoped reads nothing", eligibleNodes{kind: eligibleNone}, screening, nil, nil, nil, "", 0},
		{
			"exact names",
			eligibleNodes{kind: eligibleNamed, names: []string{"b1"}, exactNames: true},
			screening, nil,
			map[string][]string{"screening": {"b1"}},
			nil, "", 1,
		},
		{
			"substring",
			eligibleNodes{kind: eligibleNamed, names: []string{"a"}},
			screening, nil,
			map[string][]string{"screening": {"a1", "a2"}},
			nil, "", 1,
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			api := kubeCluster()
			read, err := testKubePlacement(api, fixedEligibility{scope: tc.scope}).NodesInRoles(nil, tc.roles, tc.routed, placementFresh)
			if api.lists != tc.lists {
				t.Errorf("lists = %d, want %d", api.lists, tc.lists)
			}
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Errorf("error = %v, want one containing %q", err, tc.err)
				}
				return
			}
			if err != nil || !maps.EqualFunc(read.byRole, tc.byRole, slices.Equal) {
				t.Errorf("byRole = %v, %v, want %v", read.byRole, err, tc.byRole)
			}
			if got := slices.Sorted(maps.Keys(read.unplaced.nodes)); !slices.Equal(got, tc.unplaced) {
				t.Errorf("unplaced = %v, want %v", got, tc.unplaced)
			}
		})
	}
}

// kubeMoveWant is one request's expected answer: rejected maps each node to
// text its reason must contain, and err is text the request's error must
// contain
type kubeMoveWant struct {
	succeeded []string
	rejected  map[string]string
	missing   []string
	err       string
}

func assertKubeMove(t *testing.T, label string, got moveResult, want kubeMoveWant) {
	t.Helper()
	if want.err != "" {
		if got.Err == nil || !strings.Contains(got.Err.Error(), want.err) {
			t.Errorf("%s = %+v, want an error containing %q", label, got, want.err)
		}
		return
	}
	outcome := got.Outcome
	if got.Err != nil || !slices.Equal(outcome.Succeeded, want.succeeded) || !slices.Equal(outcome.Missing, want.missing) ||
		!slices.Equal(outcome.Rejected, slices.Sorted(maps.Keys(want.rejected))) {
		t.Errorf("%s = %+v, want %+v", label, got, want)
	}
	for name, text := range want.rejected {
		if !strings.Contains(outcome.Reasons[name], text) {
			t.Errorf("%s reason[%s] = %q, want it containing %q", label, name, outcome.Reasons[name], text)
		}
	}
}

// The fence goes on before the labels and comes off after them, so no crash
// leaves a node labelled and open. Each node answers for itself: a node whose
// step failed takes no later step, and a call that errors fails every node it
// carried while the other calls' nodes still land
func TestKubeMoveGroups(t *testing.T) {
	t.Parallel()
	unreachable := errors.New("api server unreachable")
	mixed := []moveRequest{{Hostnames: []string{"a1", "b2"}, ToRole: "quarantine"}, {Hostnames: []string{"a2", "b1"}, ToRole: "healthy"}}
	// mixedCalls is what mixed makes when every call lands
	mixedCalls := []kubeCall{addFenceCall("b2"), setLabelsCall(roleEntry("quarantine", "a1", "b2")), removeLabelsCall("a2", "b1"), liftFenceCall("a2", "b1")}
	handOff := []moveRequest{{Hostnames: []string{"a2", "a1"}, ToRole: "breakfix"}, {Hostnames: []string{"b1"}, ToRole: "healthy"}}
	// handOffCalls is what handOff makes when every call lands
	handOffCalls := []kubeCall{removeLabelsCall("a1", "a2", "b1"), liftFenceCall("a1", "a2", "b1"), maintenanceCall("a1", "a2")}
	released := []kubernetes.NodeDetail{kubeNode("a1", ""), kubeNode("a2", ""), kubeNode("b1", "")}
	requestFailed := func(cause string) kubeMoveWant {
		return kubeMoveWant{rejected: map[string]string{
			"a1": "MaintenanceRequest failed after release of a1: " + cause,
			"a2": "MaintenanceRequest failed after release of a2: " + cause,
		}}
	}
	// kubeNilAnswer is kubeFailures' refusal of a nil result
	const kubeNilAnswer = "the kubernetes module answered a write with no result; refusing a producer bug"
	tests := []struct {
		name     string
		nodes    []kubernetes.NodeDetail // nil is kubeCluster
		failures map[string]map[string]string
		errs     map[string]error
		// nilAnswers names the calls that answer no result and no error
		nilAnswers map[string]bool
		requests   []moveRequest
		calls      []kubeCall
		results    []kubeMoveWant
		// after is each named node as the moves leave it
		after []kubernetes.NodeDetail
	}{
		{
			name:     "first role is fenced then labelled",
			requests: []moveRequest{{Hostnames: []string{"b2"}, ToRole: "quarantine"}},
			calls:    []kubeCall{addFenceCall("b2"), setLabelsCall(roleEntry("quarantine", "b2"))},
			results:  []kubeMoveWant{{succeeded: []string{"b2"}}},
			after:    []kubernetes.NodeDetail{kubeNode("b2", "quarantine")},
		},
		{
			name:     "role to role relabels alone",
			requests: []moveRequest{{Hostnames: []string{"a1"}, ToRole: "quarantine"}},
			calls:    []kubeCall{setLabelsCall(roleEntry("quarantine", "a1"))},
			results:  []kubeMoveWant{{succeeded: []string{"a1"}}},
			after:    []kubernetes.NodeDetail{kubeNode("a1", "quarantine")},
		},
		{
			name:     "tainted arrival skips the taint",
			nodes:    []kubernetes.NodeDetail{staleFenceNode("c1")},
			requests: []moveRequest{{Hostnames: []string{"c1"}, ToRole: "screening"}},
			calls:    []kubeCall{setLabelsCall(roleEntry("screening", "c1"))},
			results:  []kubeMoveWant{{succeeded: []string{"c1"}}},
			after:    []kubernetes.NodeDetail{kubeNode("c1", "screening")},
		},
		{
			name:     "release unlabels then lifts the fence",
			requests: []moveRequest{{Hostnames: []string{"a2", "a1"}, ToRole: "healthy"}},
			calls:    []kubeCall{removeLabelsCall("a1", "a2"), liftFenceCall("a1", "a2")},
			results:  []kubeMoveWant{{succeeded: []string{"a1", "a2"}}},
			after:    []kubernetes.NodeDetail{kubeNode("a1", ""), kubeNode("a2", "")},
		},
		{
			// one entry per value, each node once, since the module fails the
			// whole call for a node named twice
			name: "at most one call of each kind",
			requests: []moveRequest{
				{Hostnames: []string{"b2"}, ToRole: "quarantine"},
				{Hostnames: []string{"a1", "b2"}, ToRole: "quarantine"},
				{Hostnames: []string{"b4", "a3"}, ToRole: "screening"},
				{Hostnames: []string{"a2"}, ToRole: "healthy"},
				{Hostnames: []string{"b1"}, ToRole: "healthy"},
			},
			calls: []kubeCall{
				addFenceCall("b2", "b4"),
				setLabelsCall(roleEntry("quarantine", "a1", "b2"), roleEntry("screening", "a3", "b4")),
				removeLabelsCall("a2", "b1"), liftFenceCall("a2", "b1"),
			},
			results: []kubeMoveWant{
				{succeeded: []string{"b2"}},
				{succeeded: []string{"a1", "b2"}},
				{succeeded: []string{"a3", "b4"}},
				{succeeded: []string{"a2"}},
				{succeeded: []string{"b1"}},
			},
		},
		{
			name: "unknown node or undeclared role refused before any effect",
			requests: []moveRequest{
				{Hostnames: []string{"a2", "ghost"}, ToRole: "quarantine"},
				{Hostnames: []string{"a1"}, ToRole: "nowhere"},
			},
			results: []kubeMoveWant{{missing: []string{"ghost"}}, {err: "nowhere"}},
		},
		{
			name:     "a node the fence failed on is never labelled",
			failures: map[string]map[string]string{kubeCallAddTaint: {"b2": "webhook denied"}},
			requests: []moveRequest{{Hostnames: []string{"b2", "b4"}, ToRole: "quarantine"}},
			calls:    []kubeCall{addFenceCall("b2", "b4"), setLabelsCall(roleEntry("quarantine", "b4"))},
			results:  []kubeMoveWant{{succeeded: []string{"b4"}, rejected: map[string]string{"b2": "add fence taint: webhook denied"}}},
			after:    []kubernetes.NodeDetail{kubeNode("b2", "")},
		},
		{
			name:     "a node still labelled keeps its fence",
			failures: map[string]map[string]string{kubeCallRemoveLabels: {"a1": "conflict"}},
			requests: []moveRequest{{Hostnames: []string{"a1", "a2"}, ToRole: "healthy"}},
			calls:    []kubeCall{removeLabelsCall("a1", "a2"), liftFenceCall("a2")},
			results:  []kubeMoveWant{{succeeded: []string{"a2"}, rejected: map[string]string{"a1": "remove role label: conflict"}}},
			after:    []kubernetes.NodeDetail{kubeNode("a1", "screening")},
		},
		{
			name: "taint call error", errs: map[string]error{kubeCallAddTaint: unreachable}, requests: mixed,
			calls: []kubeCall{addFenceCall("b2"), setLabelsCall(roleEntry("quarantine", "a1")), removeLabelsCall("a2", "b1"), liftFenceCall("a2", "b1")},
			results: []kubeMoveWant{
				{succeeded: []string{"a1"}, rejected: map[string]string{"b2": "add fence taint: api server unreachable"}}, {succeeded: []string{"a2", "b1"}},
			},
		},
		{
			name: "label call error", errs: map[string]error{kubeCallSetLabels: unreachable}, requests: mixed, calls: mixedCalls,
			results: []kubeMoveWant{
				{rejected: map[string]string{"a1": "set role label: api server unreachable", "b2": "set role label: api server unreachable"}},
				{succeeded: []string{"a2", "b1"}},
			},
		},
		{
			name: "label removal call error", errs: map[string]error{kubeCallRemoveLabels: unreachable}, requests: mixed, calls: mixedCalls[:3],
			results: []kubeMoveWant{
				{succeeded: []string{"a1", "b2"}},
				{rejected: map[string]string{"a2": "remove role label: api server unreachable", "b1": "remove role label: api server unreachable"}},
			},
		},
		{
			name: "fence lift call error", errs: map[string]error{kubeCallRemoveTaint: unreachable}, requests: mixed, calls: mixedCalls,
			results: []kubeMoveWant{
				{succeeded: []string{"a1", "b2"}},
				{rejected: map[string]string{"a2": "remove fence taint: api server unreachable", "b1": "remove fence taint: api server unreachable"}},
			},
		},
		{
			// the request goes after the release, so it never races
			// NVSentinel's isolation of the node
			name: "breakfix releases then requests maintenance", requests: handOff, calls: handOffCalls,
			results: []kubeMoveWant{{succeeded: []string{"a1", "a2"}}, {succeeded: []string{"b1"}}},
			after:   released,
		},
		{
			name:     "a failed request leaves its node released",
			failures: map[string]map[string]string{kubeCallRequests: {"screentest-a2-1767225600": "admission denied"}},
			requests: handOff, calls: handOffCalls,
			results: []kubeMoveWant{
				{succeeded: []string{"a1"}, rejected: map[string]string{"a2": "MaintenanceRequest failed after release of a2: admission denied"}},
				{succeeded: []string{"b1"}},
			},
			after: released,
		},
		{
			name: "request call error", errs: map[string]error{kubeCallRequests: unreachable}, requests: handOff, calls: handOffCalls,
			results: []kubeMoveWant{requestFailed("api server unreachable"), {succeeded: []string{"b1"}}},
			after:   released,
		},
		{
			name:     "no request for a node the release failed on",
			failures: map[string]map[string]string{kubeCallRemoveLabels: {"a1": "conflict"}, kubeCallRemoveTaint: {"a2": "conflict"}},
			requests: []moveRequest{{Hostnames: []string{"a1", "a2", "b1"}, ToRole: "breakfix"}},
			calls:    []kubeCall{removeLabelsCall("a1", "a2", "b1"), liftFenceCall("a2", "b1"), maintenanceCall("b1")},
			results:  []kubeMoveWant{{succeeded: []string{"b1"}, rejected: map[string]string{"a1": "remove role label: conflict", "a2": "remove fence taint: conflict"}}},
		},
		{
			name:       "a write answering no result fails its nodes",
			nilAnswers: map[string]bool{kubeCallAddTaint: true},
			requests:   []moveRequest{{Hostnames: []string{"b2"}, ToRole: "quarantine"}},
			calls:      []kubeCall{addFenceCall("b2")},
			results:    []kubeMoveWant{{rejected: map[string]string{"b2": "add fence taint: " + kubeNilAnswer}}},
		},
		{
			name:       "a request call answering no result fails its nodes",
			nilAnswers: map[string]bool{kubeCallRequests: true}, requests: handOff, calls: handOffCalls,
			results: []kubeMoveWant{requestFailed(kubeNilAnswer), {succeeded: []string{"b1"}}},
			after:   released,
		},
		{
			name:     "no request call when no node is released",
			errs:     map[string]error{kubeCallRemoveLabels: unreachable},
			requests: []moveRequest{{Hostnames: []string{"a1"}, ToRole: "breakfix"}},
			calls:    []kubeCall{removeLabelsCall("a1")},
			results:  []kubeMoveWant{{rejected: map[string]string{"a1": "remove role label: api server unreachable"}}},
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			api := kubeCluster()
			if tc.nodes != nil {
				api = &fakeKubernetesAPI{nodes: tc.nodes}
			}
			api.failures, api.errs, api.nilAnswers = tc.failures, tc.errs, tc.nilAnswers
			results := testKubePlacement(api, scopedAll()).MoveGroups(nil, tc.requests)
			assertKubeCalls(t, api.calls, tc.calls)
			for i, want := range tc.results {
				assertKubeMove(t, fmt.Sprintf("result %d", i), results[i], want)
			}
			for _, want := range tc.after {
				if got := api.node(want.Name); !maps.Equal(got.Labels, want.Labels) || !slices.EqualFunc(got.Taints, want.Taints, func(a, b *kubernetes.Taint) bool { return *a == *b }) {
					t.Errorf("%s = %+v, want labels %v and taints %v", want.Name, got, want.Labels, want.Taints)
				}
			}
		})
	}
}

// a move drops the tick's read, so the next phase's read and classification
// see the node in its new role
func TestKubeMoveGroupsRereadsAfterAnEffect(t *testing.T) {
	t.Parallel()
	api := kubeCluster()
	placement := testKubePlacement(api, scopedAll())
	if _, err := placement.NodesInRoles(nil, []string{"screening"}, nil, placementFresh); err != nil {
		t.Fatalf("NodesInRoles: %v", err)
	}
	if result := placement.MoveGroups(nil, []moveRequest{{Hostnames: []string{"a1"}, ToRole: "quarantine"}})[0]; result.Err != nil {
		t.Fatalf("MoveGroups = %+v", result)
	}
	read, err := placement.NodesInRoles(nil, []string{"screening", "quarantine"}, nil, placementFresh)
	if err != nil || strings.Join(read.byRole["quarantine"], ",") != "a1,a3" || strings.Join(read.byRole["screening"], ",") != "a2,b1" {
		t.Errorf("read = %+v, %v, want a1 read in quarantine", read, err)
	}
}

func TestKubeVerifyRoleContract(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		api   *fakeKubernetesAPI
		roles []string
		err   string
	}{
		{"needs the listing", &fakeKubernetesAPI{listErr: errors.New("forbidden")}, []string{"screening"}, "forbidden"},
		{"undeclared role", kubeCluster(), []string{"ghost"}, "ghost"},
		{"declared roles", kubeCluster(), []string{"screening", "healthy"}, ""},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := testKubePlacement(tc.api, scopedAll()).VerifyRoleContract(nil, tc.roles)
			if tc.err == "" && err != nil {
				t.Errorf("VerifyRoleContract: %v", err)
			}
			if tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Errorf("error = %v, want one containing %q", err, tc.err)
			}
		})
	}
}

// a node released to breakfix comes back unlabelled. The engine's own return
// path nominates it by the routing record, the kubernetes read reports it
// unplaced, and reconcile sets it into the role it owes: the next phase's
// under credit, and under retest_phase the failed phase's, once a first tick
// has reset the unit's test
func TestKubeReturnedNodeIsReconciledIntoItsOwedRole(t *testing.T) {
	t.Parallel()
	tests := []struct {
		onReturn   string
		phase      pipeline.PhaseType
		value      string
		resetFirst bool
	}{
		{"retest_phase", "SNST", "snst", true},
		{"credit", "MNST", "mnst", false},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.onReturn, func(t *testing.T) {
			t.Parallel()
			cluster := routedAway()
			api := &fakeKubernetesAPI{nodes: []kubernetes.NodeDetail{kubeNode("a", "")}}
			deps := cluster.deps()
			deps.Placement = kubePlacementWith(api, cluster, pipelineBindings{
				roleBindings:     map[string]string{"snst_role": "snst", "mnst_role": "mnst"},
				releaseRoles:     map[string]bool{"breakfix": true, "healthy": true},
				roleIntakePolicy: map[string]IntakeState{"breakfix": IntakeMaintenanceRequest, "healthy": IntakeNone},
				platform:         kubernetesBindings{roleByValue: map[string]string{"snst": "snst_role", "mnst": "mnst_role"}, fenceTaintKey: testKubeFenceKey},
			})
			dict := twoRoleDict()
			dict["phases"].([]any)[0].(map[string]any)["on_fail"] = map[string]any{"node": map[string]any{"to_role": "breakfix", "on_return": tc.onReturn}}
			module := New(deps)
			spec, err := module.resolveSpec(dict)
			if err != nil {
				t.Fatalf("resolveSpec: %v", err)
			}
			phase, err := spec.phaseByName(tc.phase)
			if err != nil {
				t.Fatalf("phaseByName: %v", err)
			}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			testWf := func(ctx workflow.Context) error {
				now := workflow.Now(ctx)
				cluster.participation = nil
				cluster.seedParticipant("a", "dom1", now.Add(-30*time.Minute))
				cluster.remediationByHostname = map[string]remediationEvents{"a": repairedOnce(now)}
				if tc.resetFirst {
					if err := resetReturneeUnit(ctx, t, module, spec, phase); err != nil {
						return err
					}
					if len(cluster.resetCalls) != 1 || len(api.calls) != 0 {
						t.Errorf("resets = %+v, calls = %v, want the unit reset before any move", cluster.resetCalls, api.methods())
					}
					// what the reset leaves: the test's runs gone, and its mark
					delete(cluster.statusesByTest["st/snst"], "d-a")
					cluster.retestMarks = map[string]time.Time{"d-a": now}
				}
				tick, err := module.beginTick(ctx, spec, liveScope(t), false)
				if err != nil {
					return err
				}
				_, _, err = module.reconcilePlacement(ctx, tick, phase, engineDiscoveryFor(tc.phase))
				return err
			}
			env.RegisterWorkflow(testWf)
			env.ExecuteWorkflow(testWf)
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow: %v", err)
			}
			assertKubeCalls(t, api.calls, []kubeCall{addFenceCall("a"), setLabelsCall(roleEntry(tc.value, "a"))})
		})
	}
}

// resetReturneeUnit runs one tick of the phase's rounds, which is where a
// retest_phase returnee's unit is reset
func resetReturneeUnit(ctx workflow.Context, t *testing.T, module *Module, spec *pipelineSpec, phase phaseSpec) error {
	tick, err := module.beginTick(ctx, spec, liveScope(t), false)
	if err != nil {
		return err
	}
	discovered, _, err := module.discoverAndClassify(ctx, tick, phase)
	if err != nil {
		return err
	}
	selected, _, err := module.selectReady(ctx, tick, phase, discovered)
	if err != nil {
		return err
	}
	_, _, err = module.executeTestRounds(ctx, tick, phase, discovered, selected)
	return err
}
