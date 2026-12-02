// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for the evidence side of the tick: per-test reads into phase
// snapshots, and the delta rule over recorded stories
package touchless

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

func readerPhase() phaseSpec {
	return phaseSpec{Name: "MNST", Role: "screening", GroupingUnit: groupingUnitDomain, MinNodes: 2, MaxTestRuns: 3}
}

func readerTests() []suite {
	return []suite{
		{SuiteName: "mnst", ScriptName: "screentest", WorkflowName: "mnst"},
		{SuiteName: "mnst", ScriptName: "screentest", WorkflowName: "mnst_advisory", AdvisoryOnFailure: true},
	}
}

func TestPlanPhaseEvidenceFoldsPerNode(t *testing.T) {
	nodes := []NodeRef{
		{Hostname: "n1", DatacenterNodeID: "d1"},
		{Hostname: "n2", DatacenterNodeID: "d2"},
	}
	tests := readerTests()
	reads := []testRead{
		{Test: tests[0], Statuses: map[string]nodeTestStatus{
			"d1": {LatestEvent: EventPassed, NumberOfRuns: 1},
			"d2": {LatestEvent: EventFailed, NumberOfRuns: 2},
		}},
		{Test: tests[1], Statuses: map[string]nodeTestStatus{
			"d1": {LatestEvent: EventFailed, NumberOfRuns: 1},
			"d2": {LatestEvent: EventPassed, NumberOfRuns: 1},
		}},
	}
	snapshots, err := planPhaseEvidence(readerPhase(), nodes, reads, nil, failureRoute{}, nil)
	if err != nil {
		t.Fatalf("planPhaseEvidence: %v", err)
	}
	if len(snapshots) != 2 {
		t.Fatalf("snapshots = %+v, want one per node in order", snapshots)
	}
	// n1: required passed, advisory failed — an advisory outcome never gates
	if snapshots[0].LatestEvent != EventPassed || snapshots[0].NumberOfRuns != 1 {
		t.Errorf("n1 = %+v, want a pass: the advisory test's failure is advisory", snapshots[0])
	}
	// n2: required failed with attempts left
	if snapshots[1].LatestEvent != EventFailed || snapshots[1].NumberOfRuns != 2 {
		t.Errorf("n2 = %+v, want the required failure", snapshots[1])
	}
}

func TestPlanPhaseEvidenceAbsentTestBlocks(t *testing.T) {
	// a spec-declared required test the read could not account for must never
	// silently pass the phase
	nodes := []NodeRef{{Hostname: "n1", DatacenterNodeID: "d1"}}
	tests := readerTests()
	reads := []testRead{
		{Test: tests[0]},
		{Test: tests[1], Statuses: map[string]nodeTestStatus{"d1": {LatestEvent: EventPassed, NumberOfRuns: 1}}},
	}
	snapshots, err := planPhaseEvidence(readerPhase(), nodes, reads, nil, failureRoute{}, nil)
	if err != nil {
		t.Fatalf("planPhaseEvidence: %v", err)
	}
	if snapshots[0].LatestEvent != EventNone || snapshots[0].NumberOfRuns != 0 {
		t.Errorf("n1 = %+v, want NONE: the required test has no evidence", snapshots[0])
	}
}

// the stamp pins in both directions, like the vocabulary pin: every class is
// reachable from a fold, and the fold never stamps anything but what the
// classifier decides for the folded shape
func TestPlanPhaseEvidenceStampsTheClassifiersVerdict(t *testing.T) {
	for _, class := range allDispositions {
		shape := snapshotFor(class)
		read := testRead{Test: readerTests()[0]}
		if shape.LatestEvent != EventNone {
			read.Statuses = map[string]nodeTestStatus{shape.DatacenterNodeID: {
				LatestEvent:  shape.LatestEvent,
				NumberOfRuns: shape.NumberOfRuns,
				// a failed retest's failure postdates the reset
				LastEventAt: shape.RetestResetAt.Add(time.Second),
			}}
		}
		// remediation carries an exit when the shape wants a return answer and the
		// route carries its policy, so the fold's own returnPolicyFor answer is the
		// only thing that varies per class
		remediation := map[string]remediationEvents{}
		route := creditRoute()
		if shape.ReturnPolicy != "" {
			remediation[shape.Hostname] = remediationEvents{ExitedAt: time.Unix(1, 0)}
		}
		if shape.ReturnPolicy == returnRetestPhase {
			route = retestRoute()
		}
		// a failed retest is the exit after a routing out of the phase and a
		// reset after the exit
		var marks map[string]retestMarks
		if !shape.RetestResetAt.IsZero() {
			route = retestRoute()
			remediation[shape.Hostname] = remediationEvents{ExitedAt: shape.RetestResetAt.Add(-time.Second)}
			marks = map[string]retestMarks{shape.DatacenterNodeID: {ResetAt: shape.RetestResetAt, RoutedAt: time.Unix(1, 0)}}
		}
		snapshots, err := planPhaseEvidence(readerPhase(), []NodeRef{shape.NodeRef}, []testRead{read}, remediation, route, marks)
		if err != nil {
			t.Errorf("class %s: planPhaseEvidence: %v", class, err)
			continue
		}
		if snapshots[0].Disposition != class {
			t.Errorf("class %s: fold stamped %q, want the classifier's verdict", class, snapshots[0].Disposition)
		}
	}
}

func TestPlanPhaseEvidenceRefusesProducerBugs(t *testing.T) {
	node := []NodeRef{{Hostname: "n1", DatacenterNodeID: "d1"}}
	pair := func(first map[string]nodeTestStatus) []testRead {
		tests := readerTests()
		return []testRead{{Test: tests[0], Statuses: first}, {Test: tests[1]}}
	}
	tests := []struct {
		name  string
		nodes []NodeRef
		reads []testRead
		want  string
	}{
		{"no tests", node, nil, "no tests"},
		{"node without identity", []NodeRef{{Hostname: "n1"}}, pair(nil), "no datacenter node id"},
		{"duplicate node", []NodeRef{{Hostname: "n1", DatacenterNodeID: "d1"}, {Hostname: "n1b", DatacenterNodeID: "d1"}}, pair(nil), "twice"},
		{"unmapped event", node, pair(map[string]nodeTestStatus{"d1": {LatestEvent: "WEIRD", NumberOfRuns: 1}}), "unrecognized"},
		{"duplicate test in reads", node, func() []testRead {
			tests := readerTests()
			return []testRead{{Test: tests[0]}, {Test: tests[0]}}
		}(), "twice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := planPhaseEvidence(readerPhase(), tt.nodes, tt.reads, nil, failureRoute{}, nil)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to say %q", err, tt.want)
			}
		})
	}
}

func failedRecordAction(nodes ...NodeRef) PlannedAction {
	return newRecordAction("MNST", nodes, pipeline.NodeTransitionPhaseFailed, pipeline.PhaseStatusFailed, pipeline.ReasonCodeNone, "failed MNST")
}

// Every PlannedAction field must be deliberately compared or deliberately
// left out of the delta rule; a new field silently missing from both would
// let records differing only in it be dropped as restatements
func TestStoryFieldDecisionIsExplicit(t *testing.T) {
	decided := map[string]string{
		"TransitionType":   "compared",
		"Phase":            "compared",
		"PhaseStatus":      "compared",
		"ReasonCode":       "compared",
		"restatedByStatus": "excluded: selects the status-only comparison",
		"Reason":           "compared",
		"Kind":             "excluded: always ActionRecord where stories apply",
		"Nodes":            "excluded: identity is the comparison's key",
		"NextPhase":        "excluded: presentation-only, nothing decides off it",
		"ToRole":           "excluded: a handoff's destination is written with it, never a story of its own",
		"Group":            "excluded: effect field, not record content",
		"ResetTests":       "excluded: effect field, not record content",
		"Unit":             "excluded: effect field, not record content",
		"DomainName":       "excluded: effect field, not record content",
		"RackName":         "excluded: effect field, not record content",
		"TestScriptName":   "excluded: effect field, not record content",
		"TestWorkflowName": "excluded: effect field, not record content",
		"SuiteName":        "excluded: effect field, not record content",
		"Invocations":      "excluded: effect field, not record content",
		"RunTags":          "excluded: effect field, not record content",
		"MinLaunchable":    "excluded: effect field, not record content",
		"StaggerSeconds":   "excluded: effect field, not record content",
		"LaunchReasons":    "excluded: effect field, not record content",
	}
	fields := reflect.TypeOf(PlannedAction{})
	for i := 0; i < fields.NumField(); i++ {
		if _, ok := decided[fields.Field(i).Name]; !ok {
			t.Errorf("PlannedAction.%s has no delta-rule decision; add it to storyOf or record the exclusion here", fields.Field(i).Name)
		}
	}
	if fields.NumField() != len(decided) {
		t.Errorf("decision list has %d entries for %d fields; remove stale entries", len(decided), fields.NumField())
	}
}

func TestDropRestatedRecordsDropsRestatedNodes(t *testing.T) {
	parked := NodeRef{DatacenterNodeID: "d1", Hostname: "n1"}
	fresh := NodeRef{DatacenterNodeID: "d2", Hostname: "n2"}
	action := failedRecordAction(parked, fresh)
	recorded := map[string]RecordedStory{
		"d1": storyOf(action),
	}

	thinned := dropRestatedRecords([]PlannedAction{action}, recorded)
	if len(thinned) != 1 || len(thinned[0].Nodes) != 1 || thinned[0].Nodes[0].Hostname != "n2" {
		t.Errorf("kept = %+v, want only n2: n1's projection already tells this story", thinned)
	}
}

// only a status-asserting record may ignore its reason; any other record
// differing by reason alone is a new story
func TestDropRestatedRecordsStatusAssertingIgnoresReason(t *testing.T) {
	t.Parallel()
	node := NodeRef{DatacenterNodeID: "d1", Hostname: "n1"}
	recorded := map[string]RecordedStory{"d1": {
		Phase: "SNST", Transition: pipeline.NodeTransitionPhaseStarted, Status: pipeline.PhaseStatusInProgress, Reason: "started snst",
	}}
	plain := newRecordAction("SNST", []NodeRef{node}, pipeline.NodeTransitionPhaseStarted, pipeline.PhaseStatusInProgress, pipeline.ReasonCodeNone, "attempt 2 of 3")
	asserting := plain
	asserting.restatedByStatus = true
	for _, tc := range []struct {
		name     string
		action   PlannedAction
		wantKept bool
	}{
		{"status-asserting record dropped", asserting, false},
		{"plain record differing by reason kept", plain, true},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			kept := dropRestatedRecords([]PlannedAction{tc.action}, recorded)
			if (len(kept) == 1) != tc.wantKept {
				t.Errorf("kept = %+v, want kept = %v", kept, tc.wantKept)
			}
		})
	}
}

func TestDropRestatedRecordsKeepsChangedStories(t *testing.T) {
	node := NodeRef{DatacenterNodeID: "d1", Hostname: "n1"}
	tests := []struct {
		name     string
		recorded RecordedStory
	}{
		{"different transition", RecordedStory{Transition: pipeline.NodeTransitionPhasePassed, Phase: "MNST", Status: pipeline.PhaseStatusFailed, Reason: "failed MNST"}},
		{"different phase", RecordedStory{Transition: pipeline.NodeTransitionPhaseFailed, Phase: "SNST", Status: pipeline.PhaseStatusFailed, Reason: "failed MNST"}},
		{"different status", RecordedStory{Transition: pipeline.NodeTransitionPhaseFailed, Phase: "MNST", Status: pipeline.PhaseStatusErrored, Reason: "failed MNST"}},
		{"different reason", RecordedStory{Transition: pipeline.NodeTransitionPhaseFailed, Phase: "MNST", Status: pipeline.PhaseStatusFailed, Reason: "failed MNST attempt 2"}},
		{"different reason code", RecordedStory{Transition: pipeline.NodeTransitionPhaseFailed, Phase: "MNST", Status: pipeline.PhaseStatusFailed, ReasonCode: pipeline.ReasonCodeType("OPERATOR"), Reason: "failed MNST"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kept := dropRestatedRecords([]PlannedAction{failedRecordAction(node)}, map[string]RecordedStory{"d1": tt.recorded})
			if len(kept) != 1 || len(kept[0].Nodes) != 1 {
				t.Errorf("kept = %+v, want the record kept: any changed field re-records", kept)
			}
		})
	}
}

func TestDropRestatedRecordsRecordsNodesWithoutStories(t *testing.T) {
	node := NodeRef{DatacenterNodeID: "d1", Hostname: "n1"}
	kept := dropRestatedRecords([]PlannedAction{failedRecordAction(node)}, map[string]RecordedStory{})
	if len(kept) != 1 {
		t.Errorf("kept = %+v, want the record kept: an absent story has nothing to restate", kept)
	}
}

func TestDropRestatedRecordsDropsEmptiedActionsWhole(t *testing.T) {
	node := NodeRef{DatacenterNodeID: "d1", Hostname: "n1"}
	action := failedRecordAction(node)
	move := newMoveAction("MNST", []NodeRef{node}, "breakfix", "failed MNST")

	kept := dropRestatedRecords([]PlannedAction{action, move}, map[string]RecordedStory{"d1": storyOf(action)})
	if len(kept) != 1 || kept[0].Kind != ActionMove {
		t.Errorf("kept = %+v, want only the move: a record with no nodes left drops whole, effects never thin", kept)
	}
}

// a records burst: many nodes changing state in one tick must produce
// writes only for the nodes whose recorded story actually changed — a
// thinned restatement writes nothing, whatever the cohort's size
func TestDropRestatedRecordsBurstWritesOnlyChangedStories(t *testing.T) {
	const cohort = 40
	nodes := make([]NodeRef, cohort)
	recorded := map[string]RecordedStory{}
	action := failedRecordAction()
	wantChanged := make(map[string]bool, cohort/2)
	for i := 0; i < cohort; i++ {
		node := NodeRef{DatacenterNodeID: fmt.Sprintf("d%d", i), Hostname: fmt.Sprintf("n%d", i)}
		nodes[i] = node
		if i%2 == 0 {
			// already tells this exact story: a thinned restatement
			recorded[node.DatacenterNodeID] = storyOf(action)
			continue
		}
		// every other node's projection disagrees, so it re-records
		recorded[node.DatacenterNodeID] = RecordedStory{Transition: pipeline.NodeTransitionPhasePassed, Phase: "MNST", Status: pipeline.PhaseStatusPassed}
		wantChanged[node.Hostname] = true
	}
	action = failedRecordAction(nodes...)

	kept := dropRestatedRecords([]PlannedAction{action}, recorded)
	if len(kept) != 1 || len(kept[0].Nodes) != cohort/2 {
		t.Fatalf("kept = %+v, want exactly the %d changed nodes written", kept, cohort/2)
	}
	for _, node := range kept[0].Nodes {
		if !wantChanged[node.Hostname] {
			t.Errorf("wrote a restated node %s; thinning must not touch it", node.Hostname)
		}
	}
}

// evidence is classified once, at the fold: a second decideDisposition call
// site is the re-derivation disease the stamp exists to prevent, and it is a
// static property of the source, so it pins here rather than at runtime
func TestClassifierHasOneCallSite(t *testing.T) {
	entries, err := packageSources.ReadDir(".")
	if err != nil {
		t.Fatalf("read embedded sources: %v", err)
	}
	callers := make([]string, 0, 1)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, readErr := packageSources.ReadFile(name)
		if readErr != nil {
			t.Fatalf("read %s: %v", name, readErr)
		}
		for _, line := range strings.Split(string(source), "\n") {
			if strings.Contains(line, "decideDisposition(") && !strings.Contains(line, "func decideDisposition(") {
				callers = append(callers, name)
			}
		}
	}
	if len(callers) != 1 || callers[0] != "evidence.go" {
		t.Errorf("decideDisposition call sites = %v, want exactly one, in the fold", callers)
	}
}

func TestPerTestSettlement(t *testing.T) {
	tests := readerTests()
	reads := []testRead{
		{Test: tests[0], Statuses: map[string]nodeTestStatus{
			"d1": {LatestEvent: EventFailed, NumberOfRuns: 3},
		}},
		{Test: tests[1]},
	}
	got := perTestSettlement(reads, "d1")
	want := "screentest/mnst: FAILED after 3 run(s), screentest/mnst_advisory: no recorded run"
	if got != want {
		t.Errorf("settlement = %q, want %q: read order, every test accounted", got, want)
	}
}

// mustDropSuperseded and mustPlannedHoldSeats keep the table tests on their
// verdicts: a classification refusal here is a test-setup bug
func mustDropSuperseded(t *testing.T, actions []PlannedAction, recorded map[string]RecordedStory, advancesTo func(from, to pipeline.PhaseType) bool, liveHolds map[holdSeat]bool) []PlannedAction {
	t.Helper()
	kept, err := dropSupersededRecords(actions, recorded, advancesTo, liveHolds)
	if err != nil {
		t.Fatalf("dropSupersededRecords: %v", err)
	}
	return kept
}

func mustPlannedHoldSeats(t *testing.T, actions []PlannedAction) map[holdSeat]bool {
	t.Helper()
	seats, err := plannedHoldSeats(actions, map[holdSeat]bool{})
	if err != nil {
		t.Fatalf("plannedHoldSeats: %v", err)
	}
	return seats
}

// a stored completion supersedes the terminal pass that produced it: both
// live at the terminal phase, where the advancesTo walk cannot order them,
// and a node discoverable after completing (the in-place terminal) would
// otherwise re-record its pass. The verdict set is the primary refusal; the
// completion arm stands as the backstop for a read that lost the set
func TestDropSupersededRecordsCompletionSupersedesPass(t *testing.T) {
	node := NodeRef{DatacenterNodeID: "d1", Hostname: "n1"}
	pass := newRecordAction("MNST", []NodeRef{node}, pipeline.NodeTransitionPhasePassed, pipeline.PhaseStatusPassed, pipeline.ReasonCodeNone, "passed MNST")
	failed := failedRecordAction(node)
	advances := func(from, to pipeline.PhaseType) bool { return false }
	completedStory := RecordedStory{
		Transition: pipeline.NodeTransitionMovedToHealthy,
		Phase:      "MNST",
		Status:     pipeline.PhaseStatusPassed,
		Reason:     "completed the pipeline at MNST",
	}
	// the consistent read: the completion's own plan landed the pass verdict
	withVerdict := completedStory
	withVerdict.PassedPhases = map[pipeline.PhaseType]bool{"MNST": true}
	completed := map[string]RecordedStory{"d1": withVerdict}
	if kept := mustDropSuperseded(t, []PlannedAction{pass}, completed, advances, nil); len(kept) != 0 {
		t.Errorf("kept = %+v, want the pass dropped: the verdict is already on the record", kept)
	}
	// the backstop: a read that lost the verdict set still cannot re-open a
	// recorded completion with a restated terminal pass
	verdictless := map[string]RecordedStory{"d1": completedStory}
	if kept := mustDropSuperseded(t, []PlannedAction{pass}, verdictless, advances, nil); len(kept) != 0 {
		t.Errorf("kept = %+v, want the pass dropped: the stored completion is its later restatement", kept)
	}
	// only the pass thins: any other record on a completed node is news
	if kept := mustDropSuperseded(t, []PlannedAction{failed}, completed, advances, nil); len(kept) != 1 {
		t.Errorf("kept = %+v, want the failure kept: completion supersedes only the pass", kept)
	}
}

// the cross-phase companion to the delta rule: once a node's story advances
// to a later phase, re-asserting the earlier phase's settled evidence would
// walk the projection backward every tick. Pass records carve out of the
// backward-walk rule (verdicts write when they settle; only movement defers):
// a first PHASE_PASSED at a phase with no recorded pass verdict is a late
// verdict — admitted once even under a later phase's story — while a phase
// already in the verdict set refuses the restatement
func TestDropSupersededRecordsDropsEarlierPhaseRestatements(t *testing.T) {
	node := NodeRef{DatacenterNodeID: "d1", Hostname: "n1"}
	pass := newRecordAction("SNST", []NodeRef{node}, pipeline.NodeTransitionPhasePassed, pipeline.PhaseStatusPassed, pipeline.ReasonCodeNone, "passed SNST")
	started := newRecordAction("SNST", []NodeRef{node}, pipeline.NodeTransitionPhaseStarted, pipeline.PhaseStatusInProgress, pipeline.ReasonCodeNone, "started SNST")
	move := newMoveAction("SNST", []NodeRef{node}, "breakfix", "failed SNST")
	advances := func(from, to pipeline.PhaseType) bool { return from == "SNST" && to == "MNST" }
	atMNSTStory := RecordedStory{Phase: "MNST", Transition: pipeline.NodeTransitionPhaseStarted, Status: pipeline.PhaseStatusInProgress}

	// the recorded SNST verdict makes the pass a restatement; the STARTED
	// observation still thins under the advanced story, and effects never do
	atMNSTStoryPassed := atMNSTStory
	atMNSTStoryPassed.PassedPhases = map[pipeline.PhaseType]bool{"SNST": true}
	atMNSTPassed := map[string]RecordedStory{"d1": atMNSTStoryPassed}
	kept := mustDropSuperseded(t, []PlannedAction{pass, started, move}, atMNSTPassed, advances, nil)
	if len(kept) != 1 || kept[0].Kind != ActionMove {
		t.Errorf("kept = %+v, want only the move: records thin, effects never do", kept)
	}

	// no SNST verdict on the record: the pass is a late verdict, admitted
	// under the later-phase story instead of read as a backward walk
	atMNST := map[string]RecordedStory{"d1": atMNSTStory}
	if kept := mustDropSuperseded(t, []PlannedAction{pass}, atMNST, advances, nil); len(kept) != 1 {
		t.Errorf("kept = %+v, want the late pass verdict admitted once", kept)
	}

	// a story at the record's own phase, an earlier phase, or absent keeps it
	for name, stories := range map[string]map[string]RecordedStory{
		"same phase": {"d1": {Phase: "SNST", Transition: pipeline.NodeTransitionPhaseStarted, Status: pipeline.PhaseStatusInProgress}},
		"no story":   {},
	} {
		kept := mustDropSuperseded(t, []PlannedAction{pass}, stories, advances, nil)
		if len(kept) != 1 {
			t.Errorf("%s: kept = %+v, want the record kept", name, kept)
		}
	}
}

// the late-verdict carve pinned both ways across three ticks: the deferred
// pass lands exactly once, the wait keeps narrating after it, and no
// pass/wait alternation is reachable — the verdict set only grows within an
// epoch while the story churns beneath it
func TestDropSupersededRecordsLateVerdictCannotAlternate(t *testing.T) {
	node := NodeRef{DatacenterNodeID: "d1", Hostname: "n1"}
	pass := newRecordAction("SNST", []NodeRef{node}, pipeline.NodeTransitionPhasePassed, pipeline.PhaseStatusPassed, pipeline.ReasonCodeNone, "passed SNST")
	wait := newRecordAction("MNST", []NodeRef{node}, pipeline.NodeTransitionPhaseSkipped, pipeline.PhaseStatusSkipped, pipeline.ReasonCodeNone, "waiting on 1 member(s)")
	advances := func(from, to pipeline.PhaseType) bool { return from == "SNST" && to == "MNST" }

	// the wait at the successor boundary landed a prior tick; no SNST verdict yet
	current := storyOf(wait)
	current.PassedPhases = map[pipeline.PhaseType]bool{}
	var landed []PlannedAction
	for tick := 1; tick <= 3; tick++ {
		plan := []PlannedAction{pass, wait}
		superseded, err := dropSupersededRecords(plan, map[string]RecordedStory{"d1": current}, advances, mustPlannedHoldSeats(t, plan))
		if err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		kept := dropRestatedRecords(superseded, map[string]RecordedStory{"d1": current})
		landed = append(landed, kept...)
		// the store's projection: each landed row becomes the current story,
		// and a landed pass joins the verdict set
		for _, action := range kept {
			passed := current.PassedPhases
			current = storyOf(action)
			current.PassedPhases = passed
			if action.TransitionType == pipeline.NodeTransitionPhasePassed {
				current.PassedPhases[action.Phase] = true
			}
		}
	}
	if len(landed) != 2 ||
		landed[0].TransitionType != pipeline.NodeTransitionPhasePassed ||
		landed[1].TransitionType != pipeline.NodeTransitionPhaseSkipped {
		t.Errorf("landed = %+v, want the late pass admitted once, the wait re-landing after it, then silence", landed)
	}
}

// a hold observation at a later phase says where the node waits, not how far
// it got: it must not swallow the failure verdict an earlier phase still owes
// the log, while an advancing story still supersedes it
func TestDropSupersededRecordsLaterHoldDoesNotSupersedeFailure(t *testing.T) {
	node := NodeRef{DatacenterNodeID: "d1", Hostname: "n1"}
	failed := newRecordAction("SNST", []NodeRef{node}, pipeline.NodeTransitionPhaseFailed, pipeline.PhaseStatusFailed, pipeline.ReasonCodeNone, "failed SNST")
	advances := func(from, to pipeline.PhaseType) bool { return from == "SNST" && to == "MNST" }

	heldAtMNST := map[string]RecordedStory{"d1": {Phase: "MNST", Transition: pipeline.NodeTransitionPhaseSkipped, Status: pipeline.PhaseStatusSkipped}}
	if kept := mustDropSuperseded(t, []PlannedAction{failed}, heldAtMNST, advances, nil); len(kept) != 1 {
		t.Errorf("kept = %+v, want the failure kept past the later-phase hold", kept)
	}
	advancedToMNST := map[string]RecordedStory{"d1": {Phase: "MNST", Transition: pipeline.NodeTransitionPhaseStarted, Status: pipeline.PhaseStatusInProgress}}
	if kept := mustDropSuperseded(t, []PlannedAction{failed}, advancedToMNST, advances, nil); len(kept) != 0 {
		t.Errorf("kept = %+v, want the failure dropped: the story genuinely advanced", kept)
	}
}

// a same-phase hold story outranks a failure restatement only while the
// tick's own plan states the hold beside it; the two-tick shape below is the
// cross-tick trap: a node held at tick N whose hold lapses must not have its
// tick-N+1 failure verdict swallowed by the stale hold row forever
func TestDropSupersededRecordsHoldOutranksRestatedSamePhaseFailure(t *testing.T) {
	node := NodeRef{DatacenterNodeID: "d1", Hostname: "n1"}
	failed := newRecordAction("SNST", []NodeRef{node}, pipeline.NodeTransitionPhaseFailed, pipeline.PhaseStatusFailed, pipeline.ReasonCodeNone, "failed SNST")
	hold := newRecordAction("SNST", []NodeRef{node}, pipeline.NodeTransitionPhaseSkipped, pipeline.PhaseStatusSkipped, pipeline.ReasonCodeNone, "waiting on 1 member(s)")
	advances := func(from, to pipeline.PhaseType) bool { return false }
	heldAtSNST := map[string]RecordedStory{"d1": {Phase: "SNST", Transition: pipeline.NodeTransitionPhaseSkipped, Status: pipeline.PhaseStatusSkipped, Reason: "waiting on 1 member(s)"}}

	// tick N: the plan restates the hold beside the failure
	planN := []PlannedAction{hold, failed}
	kept := mustDropSuperseded(t, planN, heldAtSNST, advances, mustPlannedHoldSeats(t, planN))
	for _, action := range kept {
		if action.TransitionType == pipeline.NodeTransitionPhaseFailed {
			t.Errorf("kept = %+v, want the restated failure dropped while its hold is live", kept)
		}
	}

	// tick N+1: the hold lapsed — the emitters stopped planning it
	planN1 := []PlannedAction{failed}
	if kept := mustDropSuperseded(t, planN1, heldAtSNST, advances, mustPlannedHoldSeats(t, planN1)); len(kept) != 1 {
		t.Errorf("kept = %+v, want the failure kept once no live hold rides the plan", kept)
	}

	// a live hold at another phase orders nothing within this one
	heldElsewhere := []PlannedAction{newRecordAction("WLST", []NodeRef{node}, pipeline.NodeTransitionPhaseSkipped, pipeline.PhaseStatusSkipped, pipeline.ReasonCodeNone, "waiting"), failed}
	if kept := mustDropSuperseded(t, []PlannedAction{failed}, heldAtSNST, advances, mustPlannedHoldSeats(t, heldElsewhere[:1])); len(kept) != 1 {
		t.Errorf("kept = %+v, want the failure kept: the live hold lives at another phase", kept)
	}
}

// routing's class-derived row and reconcile's write-off observation state
// the same written-off verdict in different words: whichever landed first,
// the later one is a restatement and writes nothing
func TestDropSupersededRecordsWriteoffVerdictToldOnce(t *testing.T) {
	node := NodeRef{DatacenterNodeID: "d1", Hostname: "n1"}
	advances := func(from, to pipeline.PhaseType) bool { return false }
	routedStory := map[string]RecordedStory{"d1": {
		Transition: pipeline.NodeTransitionRoutedToUnhealthy,
		Phase:      "SNST",
		Status:     pipeline.PhaseStatusFailed,
		Reason:     "routed to quarantine (st/snst: FAILED after 2 run(s))",
	}}
	observation := newRecordAction("SNST", []NodeRef{node}, pipeline.NodeTransitionRoutedToUnhealthy,
		pipeline.PhaseStatusFailed, pipeline.ReasonCodeNone, "written off to quarantine")
	if kept := mustDropSuperseded(t, []PlannedAction{observation}, routedStory, advances, nil); len(kept) != 0 {
		t.Errorf("kept = %+v, want reconcile's differently-worded write-off row dropped", kept)
	}
	// a write-off verdict at another phase is that phase's own news
	elsewhere := newRecordAction("MNST", []NodeRef{node}, pipeline.NodeTransitionRoutedToUnhealthy,
		pipeline.PhaseStatusFailed, pipeline.ReasonCodeNone, "written off to quarantine")
	if kept := mustDropSuperseded(t, []PlannedAction{elsewhere}, routedStory, advances, nil); len(kept) != 1 {
		t.Errorf("kept = %+v, want the other phase's verdict kept", kept)
	}
}

// the classification's totality tripwire: every transition the pipeline
// package declares must name its supersede class, and the map carries no
// key outside that vocabulary
func TestRecordClassesCoverTheTransitionVocabulary(t *testing.T) {
	for _, transition := range pipeline.NodeTransitionTypes {
		if _, err := classOfTransition(transition); err != nil {
			t.Errorf("transition %q has no declared record class: %v", transition, err)
		}
	}
	if len(recordClasses) != len(pipeline.NodeTransitionTypes) {
		t.Errorf("recordClasses has %d entries for %d declared transitions; the map names a transition the pipeline package does not",
			len(recordClasses), len(pipeline.NodeTransitionTypes))
	}
	if _, err := classOfTransition(pipeline.NodeTransitionType("martian")); err == nil {
		t.Error("an undeclared transition was classified instead of refused")
	}
}

// the fold: a required blocking test a usable exit postdates is pending
// under retest_phase and credited under credit, never both; an advisory
// failure never triggers a retest
func TestPlanPhaseEvidenceFoldsAReturnByPolicy(t *testing.T) {
	failedAt := time.Unix(1000, 0)
	remediation := map[string]remediationEvents{"n1": {ExitedAt: failedAt.Add(time.Hour)}}
	node := []NodeRef{{Hostname: "n1", DatacenterNodeID: "d1"}}
	failed := nodeTestStatus{LatestEvent: EventFailed, LastEventAt: failedAt, NumberOfRuns: 2}
	cases := []struct {
		name  string
		route failureRoute
		reads []testRead
		want  disposition
	}{
		{"a required failure the exit postdates is pending a retest", retestRoute(), []testRead{{Test: readerTests()[0], Statuses: map[string]nodeTestStatus{"d1": failed}}}, dispositionRetestPending},
		{"a required failure the exit postdates is credited under credit", creditRoute(), []testRead{{Test: readerTests()[0], Statuses: map[string]nodeTestStatus{"d1": failed}}}, dispositionSettledCredited},
		{"an advisory failure triggers nothing", retestRoute(), []testRead{
			{Test: readerTests()[0], Statuses: map[string]nodeTestStatus{"d1": {LatestEvent: EventPassed, NumberOfRuns: 1}}},
			{Test: readerTests()[1], Statuses: map[string]nodeTestStatus{"d1": failed}},
		}, dispositionSettledPass},
		{"a pass is no returnee", retestRoute(), []testRead{{Test: readerTests()[0], Statuses: map[string]nodeTestStatus{"d1": {LatestEvent: EventPassed, LastEventAt: failedAt, NumberOfRuns: 1}}}}, dispositionSettledPass},
		{"a failure after the exit is its own", retestRoute(), []testRead{{Test: readerTests()[0], Statuses: map[string]nodeTestStatus{"d1": {LatestEvent: EventFailed, LastEventAt: failedAt.Add(2 * time.Hour), NumberOfRuns: 3}}}}, dispositionSettledExhausted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snapshots, err := planPhaseEvidence(readerPhase(), node, tc.reads, remediation, tc.route, nil)
			if err != nil || snapshots[0].Disposition != tc.want {
				t.Errorf("disposition = %v, %v, want %s", snapshots, err, tc.want)
			}
		})
	}
}
