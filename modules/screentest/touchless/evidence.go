// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// What recorded state means for a tick, decided where a table test can pin
// it. Deliberately not part of the recorder: deciding which writes are new
// information is a planner rule, not a write path's
package touchless

import (
	"fmt"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

// suite is one declared suite: the one validator it runs, resolved from its
// name at load so the reader holds no catalog knowledge. An advisory suite's
// failure never blocks the phase
type suite struct {
	SuiteName         string
	ScriptName        string
	WorkflowName      string
	AdvisoryOnFailure bool
	// Caller tags describe launches but cannot change which evidence counts;
	// only the pipeline's identity and recorded phase name scope the reads.
	Tags []string
	// Dispatch launches select their suite name on phase-scoped evidence reads; otherwise
	// another suite using the same validator could satisfy this test.
	Invocations []specInvocation
}

// evidencePhaseName isolates dispatch suites sharing a validator without changing legacy reads.
func (t suite) evidencePhaseName() string {
	if len(t.Invocations) == 0 {
		return ""
	}
	return t.SuiteName
}

// specInvocation is the part of a 3.0.0 dispatch invocation a spec can
// declare: invocation_id and targets name one launch, so they are minted then
type specInvocation struct {
	TestEntryPoint v3.TestEntryPoint
	Criteria       []v3.Criterion
}

// name keeps dispatch suites separate in tick caches and launch plans even
// when they resolve to the same validator. Legacy evidence remains unscoped.
func (t suite) name() string {
	name := t.validatorName()
	if phaseName := t.evidencePhaseName(); phaseName != "" {
		return fmt.Sprintf("%s[phase=%q]", name, phaseName)
	}
	return name
}

func (t suite) validatorName() string {
	return t.ScriptName + "/" + t.WorkflowName
}

// nodeTestStatus is one node's read status for one test, already mapped into
// the package's event vocabulary — the reader never sees a test framework's
// own status strings. LastEventAt is what the on_return fold compares a
// breakfix-exit attestation against
type nodeTestStatus struct {
	LatestEvent  history.EventType
	LastEventAt  time.Time
	NumberOfRuns int
	RunsByEvent  map[history.EventType]int
}

// remediationEvents is one hostname's newest breakfix round-trip: the newest
// ENTERED_BREAKFIX and EXITED_BREAKFIX node-history events on record. Zero
// means the event never happened — read as older than everything, the same
// "missing reads as -infinity" rule the fold applies throughout
type remediationEvents struct {
	EnteredAt time.Time
	ExitedAt  time.Time
}

// exited reports a usable round-trip: an exit on record, newer than the
// entry (or no entry at all — a missing ENTERED reads as -infinity, older
// than everything, so it never blocks a real exit from counting)
func (r remediationEvents) exited() bool {
	return !r.ExitedAt.IsZero() && r.ExitedAt.After(r.EnteredAt)
}

// remediating reports an entry newer than the last exit
func (r remediationEvents) remediating() bool {
	return !r.EnteredAt.IsZero() && !r.exited()
}

// retestMarks is what the store says about a node's retest at a phase, counting
// only what postdates the node's newest pipeline-wide cutoff: its newest reset
// there, whoever wrote it, and its newest routing out of it
type retestMarks struct {
	ResetAt  time.Time
	RoutedAt time.Time
}

// resetAfterReturn says the node was reset after its return: the exit follows
// the routing out of this phase, a reset follows the exit, and the blocking test has
// not passed since. It answers the reset and the exit it compared, zero otherwise
func resetAfterReturn(route failureRoute, remediation remediationEvents, marks retestMarks, runsByEvent map[history.EventType]int) (resetAt, returnedAt time.Time) {
	if !route.retestsOnReturn() || marks.RoutedAt.IsZero() || !returnedSince(route, marks.RoutedAt, remediation) ||
		!marks.ResetAt.After(remediation.ExitedAt) || runsByEvent[EventPassed] > 0 {
		return time.Time{}, time.Time{}
	}
	return marks.ResetAt, remediation.ExitedAt
}

// returnPolicyFor is the policy a node's return answers its blocking evidence
// with, "" when nothing answers it
func returnPolicyFor(route failureRoute, status nodeTestStatus, remediation remediationEvents) returnPolicy {
	if !blockingTerminalEvents[status.LatestEvent] || !returnedSince(route, status.LastEventAt, remediation) {
		return ""
	}
	return route.onReturn
}

// returnedSince says the node came back through the route after the anchor:
// only a stale exit older than it settles nothing, so a second routing judges
// its own evidence
func returnedSince(route failureRoute, anchor time.Time, remediation remediationEvents) bool {
	return route.awaitsReturn() && remediation.exited() && remediation.ExitedAt.After(anchor)
}

// timelyReturns drops every late exit, so it credits and reruns nothing.
// The memo's map is shared, so the answer is a copy
func timelyReturns(nodes []NodeRef, remediation map[string]remediationEvents, participation map[string]runParticipant, route failureRoute) map[string]remediationEvents {
	out := make(map[string]remediationEvents, len(nodes))
	for _, node := range nodes {
		events, row := remediation[node.Hostname], participation[node.Hostname]
		if returnedLate(row.RepairWindowStart, row.ReturnedAt, route) {
			events.ExitedAt = time.Time{}
		}
		out[node.Hostname] = events
	}
	return out
}

// dropReturnedCancels reads a cancel the node returned after as no run, so
// the fold and the launch planner both owe that test a fresh attempt. The
// reads' maps are the tick memo's, so a changed one is copied
func dropReturnedCancels(reads []testRead, nodes []NodeRef, remediation map[string]remediationEvents, route failureRoute) []testRead {
	out := make([]testRead, len(reads))
	for i, read := range reads {
		out[i] = read
		copied := false
		for _, node := range nodes {
			status, ok := read.Statuses[node.DatacenterNodeID]
			if !ok || status.LatestEvent != EventCanceled || !returnedSince(route, status.LastEventAt, remediation[node.Hostname]) {
				continue
			}
			if !copied {
				// the memo spans every node the tick read; copying it whole per group
				// would cost the whole population each time
				trimmed := make(map[string]nodeTestStatus, len(nodes))
				for _, asked := range nodes {
					if recorded, ok := read.Statuses[asked.DatacenterNodeID]; ok {
						trimmed[asked.DatacenterNodeID] = recorded
					}
				}
				out[i].Statuses, copied = trimmed, true
			}
			delete(out[i].Statuses, node.DatacenterNodeID)
		}
	}
	return out
}

// mapTestEvent maps a recorded status into the package vocabulary, failing
// closed on anything history does not store
func mapTestEvent(eventType string, runs int) (history.EventType, int, error) {
	event := history.EventType(eventType)
	switch {
	case event == EventUnknown && runs == 0:
		// the read spells "nothing recorded" as UNKNOWN with no runs; reading
		// it as blocking evidence would wrongly hold phases whose tests
		// simply have not launched
		return EventNone, 0, nil
	case event.Valid():
		return event, runs, nil
	default:
		return "", 0, fmt.Errorf("unmappable recorded event %q; refusing to plan over it", eventType)
	}
}

// testRead pairs one test with its read statuses keyed by node identity, so
// a read can never be attributed to the wrong test or the wrong node
type testRead struct {
	Test     suite
	Statuses map[string]nodeTestStatus
}

// unrunAdvisoryTests names the advisory tests a node carries no run for —
// absent and NONE are the same fact: the advisory test never ran
func unrunAdvisoryTests(reads []testRead, datacenterNodeID string) []string {
	var names []string
	for _, read := range reads {
		if !read.Test.AdvisoryOnFailure {
			continue
		}
		status, ran := read.Statuses[datacenterNodeID]
		if !ran || status.LatestEvent == EventNone {
			names = append(names, read.Test.name())
		}
	}
	return names
}

// planPhaseEvidence folds each node's per-test statuses into its phase
// snapshot; an absent test reads as no recorded history, so it can never
// silently pass
func planPhaseEvidence(phase phaseSpec, nodes []NodeRef, reads []testRead, remediation map[string]remediationEvents, route failureRoute, marks map[string]retestMarks) ([]nodePhaseSnapshot, error) {
	if len(reads) == 0 {
		return nil, fmt.Errorf("phase %s resolved no tests; a phase with no tests has no evidence to read", phase.Name)
	}

	seen := make(map[string]bool, len(nodes))
	snapshots := make([]nodePhaseSnapshot, 0, len(nodes))
	for _, node := range nodes {
		if node.DatacenterNodeID == "" {
			return nil, fmt.Errorf("node %s has no datacenter node id; refusing a producer bug", node.Hostname)
		}
		if seen[node.DatacenterNodeID] {
			return nil, fmt.Errorf("node %s appears twice in the cohort; refusing a producer bug", node.Hostname)
		}
		seen[node.DatacenterNodeID] = true

		evidence := make([]testEvidence, 0, len(reads))
		for _, read := range reads {
			entry := testEvidence{
				TestName:          read.Test.name(),
				LatestEvent:       EventNone,
				AdvisoryOnFailure: read.Test.AdvisoryOnFailure,
			}
			if status, ok := read.Statuses[node.DatacenterNodeID]; ok {
				entry.LatestEvent = status.LatestEvent
				entry.NumberOfRuns = status.NumberOfRuns
				entry.RunsByEvent = status.RunsByEvent
				entry.ReturnPolicy = returnPolicyFor(route, status, remediation[node.Hostname])
			}
			evidence = append(evidence, entry)
		}
		verdict, runs, runsByEvent, policy, err := foldPhaseEvidence(evidence, phase.MaxTestRuns, route.routed)
		if err != nil {
			return nil, fmt.Errorf("fold evidence for node %s at phase %s: %w", node.Hostname, phase.Name, err)
		}
		snapshot := nodePhaseSnapshot{
			NodeRef:      node,
			LatestEvent:  verdict,
			NumberOfRuns: runs,
			RunsByEvent:  runsByEvent,
			ReturnPolicy: policy,
		}
		snapshot.RetestResetAt, snapshot.RetestReturnedAt = resetAfterReturn(route, remediation[node.Hostname], marks[node.DatacenterNodeID], runsByEvent)
		snapshot.Disposition, err = decideDisposition(snapshot, phase.MaxTestRuns)
		if err != nil {
			return nil, fmt.Errorf("classify evidence for node %s at phase %s: %w", node.Hostname, phase.Name, err)
		}
		snapshots = append(snapshots, snapshot)
	}
	return snapshots, nil
}

// perTestSettlement renders one node's per-test evidence for a once-fired
// settlement record; never for the dedup-collapsed failure record, where run
// counts would mint a new row every attempt
func perTestSettlement(reads []testRead, datacenterNodeID string) string {
	parts := make([]string, 0, len(reads))
	for _, read := range reads {
		status, ok := read.Statuses[datacenterNodeID]
		if !ok {
			parts = append(parts, read.Test.name()+": no recorded run")
			continue
		}
		parts = append(parts, fmt.Sprintf("%s: %s after %d run(s)", read.Test.name(), status.LatestEvent, status.NumberOfRuns))
	}
	return strings.Join(parts, ", ")
}

// RecordedStory is the projection's current claim about one node, in exactly
// the fields a record action states, plus the phases whose pass verdict is
// already on the record inside the node's current epoch
type RecordedStory struct {
	Transition pipeline.NodeTransitionType
	Phase      pipeline.PhaseType
	Status     pipeline.PhaseStatusType
	ReasonCode pipeline.ReasonCodeType
	Reason     string
	// PassedPhases: a pass verdict is the one record class that can be buried
	// under later wait rows (a movement-deferred pass), so only passes need
	// memory beyond the story's last word
	PassedPhases map[pipeline.PhaseType]bool
}

// storyContentEquals compares the fields a record action states, excluding
// PassedPhases: the verdict set is memory beside the story, not itself part
// of what a restated record is judged against
func (r RecordedStory) storyContentEquals(other RecordedStory) bool {
	return r.Transition == other.Transition && r.Phase == other.Phase &&
		r.Status == other.Status && r.ReasonCode == other.ReasonCode && r.Reason == other.Reason
}

// runParticipant is one hostname's latest recorded run participation:
// fleet-shaped evidence that nominates nodes no placement may still hold,
// plus the clock status evidence cannot carry. Verdicts about a participant
// always re-derive from the evidence fold
type runParticipant struct {
	NodeRef
	// LastActiveAt is the hostname's latest recorded run activity. Routing
	// follows settlement within a tick, so it dates a repair window's start;
	// status evidence carries no clock, run history does
	LastActiveAt time.Time
	// RepairWindowStart is the clock a repair's wait counts from: the newest
	// breakfix-entry attestation when it postdates LastActiveAt, else
	// LastActiveAt itself — a slow manual routing must not spend the window
	// before repair actually starts
	RepairWindowStart time.Time
	// ReturnedAt is the remediation exit when one is on record, zero otherwise
	ReturnedAt time.Time
	// OpenRemediationEntry says an open entry newer than the node's last run, if it ran
	OpenRemediationEntry bool
}

// storyOf pins which of a record action's fields the delta rule compares; a
// field added to record actions joins the comparison here or is deliberately
// left out
func storyOf(action PlannedAction) RecordedStory {
	return RecordedStory{
		Transition: action.TransitionType,
		Phase:      action.Phase,
		Status:     action.PhaseStatus,
		ReasonCode: action.ReasonCode,
		Reason:     action.Reason,
	}
}

// recordedNodeIDs appends the distinct datacenter node IDs a plan's record
// actions state; callers accumulate across several plans so one stories
// read can cover them all
func recordedNodeIDs(actions []PlannedAction, seen map[string]bool, ids []string) []string {
	for _, action := range actions {
		if action.Kind != ActionRecord {
			continue
		}
		for _, node := range action.Nodes {
			if node.DatacenterNodeID == "" || seen[node.DatacenterNodeID] {
				continue
			}
			seen[node.DatacenterNodeID] = true
			ids = append(ids, node.DatacenterNodeID)
		}
	}
	return ids
}

// thinRecords is the delta rule and its cross-phase companion applied over
// one plan against already-read stories; the read itself stays with the
// callers, who decide which recorded world a plan thins against. liveHolds
// is the tick's planned hold seats, computed by callers across every batch
func thinRecords(spec *pipelineSpec, actions []PlannedAction, stories map[string]RecordedStory, liveHolds map[holdSeat]bool) ([]PlannedAction, error) {
	superseded, err := dropSupersededRecords(actions, stories, spec.phaseAdvancesTo, liveHolds)
	if err != nil {
		return nil, err
	}
	return dropRestatedRecords(superseded, stories), nil
}

// plannedHoldSeats collects a tick's own hold-record seats, the signal the
// same-phase carve keys on; seats threads through so one set spans batches
func plannedHoldSeats(actions []PlannedAction, seats map[holdSeat]bool) (map[holdSeat]bool, error) {
	for _, action := range actions {
		if action.Kind != ActionRecord {
			continue
		}
		class, err := classOfTransition(action.TransitionType)
		if err != nil {
			return nil, err
		}
		if class != classHold {
			continue
		}
		for _, node := range action.Nodes {
			seats[holdSeat{NodeID: node.DatacenterNodeID, Phase: action.Phase}] = true
		}
	}
	return seats, nil
}

// holdSeat is one node's planned hold at one phase
type holdSeat struct {
	NodeID string
	Phase  pipeline.PhaseType
}

// planReportReconciliation repairs the projection from the evidence the phase
// already waits on: a launch whose acknowledgement was lost may be running
func planReportReconciliation(phase pipeline.PhaseType, snapshot nodePhaseSnapshot) []PlannedAction {
	if snapshot.Disposition != dispositionWaitRunning {
		return nil
	}
	record := newRecordAction(phase, []NodeRef{snapshot.NodeRef}, pipeline.NodeTransitionPhaseStarted,
		pipeline.PhaseStatusInProgress, pipeline.ReasonCodeNone, "observed running test")
	record.NextPhase = phase
	record.restatedByStatus = true
	return []PlannedAction{record}
}

// statusEquals compares only what a status-asserting record states: phase,
// transition and status
func (r RecordedStory) statusEquals(other RecordedStory) bool {
	return r.Phase == other.Phase && r.Transition == other.Transition && r.Status == other.Status
}

// dropRestatedRecords is the delta rule: a record whose story the node's
// projection already tells is not re-emitted, per node — the store's dedup
// is per pipeline run and every tick mints its own run, so a parked node's
// settled story would otherwise land one duplicate row per tick. Stories
// compare on the fields a record states, never on PassedPhases, except that a
// status-asserting record compares only phase, transition and status; effects
// pass through untouched
func dropRestatedRecords(actions []PlannedAction, recorded map[string]RecordedStory) []PlannedAction {
	out := make([]PlannedAction, 0, len(actions))
	for _, action := range actions {
		if action.Kind != ActionRecord {
			out = append(out, action)
			continue
		}
		story := storyOf(action)
		kept := make([]NodeRef, 0, len(action.Nodes))
		for _, node := range action.Nodes {
			if current, ok := recorded[node.DatacenterNodeID]; ok && (current.storyContentEquals(story) || action.restatedByStatus && current.statusEquals(story)) {
				continue
			}
			kept = append(kept, node)
		}
		if len(kept) == 0 {
			continue
		}
		action.Nodes = kept
		out = append(out, action)
	}
	return out
}

// recordClass names what a record's transition states about its node — the
// vocabulary the supersede arms judge over
type recordClass string

const (
	// classFailure: a settled verdict against the node at its phase
	classFailure recordClass = "failure"
	// classHold: observes where the node waits, not how far it got
	classHold recordClass = "hold"
	// classPass: the settled pass at a phase
	classPass recordClass = "pass"
	// classCompletion: the terminal move a pass produces
	classCompletion recordClass = "completion"
	// classWriteOff: the policy route out of the pipeline to unhealthy
	classWriteOff recordClass = "write_off"
	// classOther: no supersede arm keys on it
	classOther recordClass = "other"
)

// recordClasses declares a class for the full transition vocabulary; the
// supersede arms compare classes, never raw transitions, so a new transition
// must take a stance here before any record plan can carry it
var recordClasses = map[pipeline.NodeTransitionType]recordClass{
	pipeline.NodeTransitionPhaseFailed:                 classFailure,
	pipeline.NodeTransitionPhaseErrored:                classFailure,
	pipeline.NodeTransitionPhaseSkipped:                classHold,
	pipeline.NodeTransitionExcluded:                    classHold,
	pipeline.NodeTransitionPhasePassed:                 classPass,
	pipeline.NodeTransitionMovedToHealthy:              classCompletion,
	pipeline.NodeTransitionRoutedToUnhealthy:           classWriteOff,
	pipeline.NodeTransitionRoutedToBreakfix:            classOther,
	pipeline.NodeTransitionMovedToNextPhaseReservation: classOther,
	pipeline.NodeTransitionPhaseStarted:                classOther,
	pipeline.NodeTransitionPhaseCanceled:               classOther,
	pipeline.NodeTransitionReset:                       classOther,
}

// classOfTransition is total and fail-closed over recordClasses: an
// undeclared transition refuses the plan rather than classifying by omission
func classOfTransition(transition pipeline.NodeTransitionType) (recordClass, error) {
	class, declared := recordClasses[transition]
	if !declared {
		return "", fmt.Errorf("record transition %q has not declared its supersede class; refusing a producer bug", transition)
	}
	return class, nil
}

// dropSupersededRecords is the delta rule's cross-phase companion: a record
// for a phase the node's current story has already advanced beyond restates
// superseded history — re-emitting it would walk the projection backward and
// re-open a settled phase every tick. Effects are never thinned, and a story
// at an unknown or earlier phase keeps the record
func dropSupersededRecords(actions []PlannedAction, recorded map[string]RecordedStory, advancesTo func(from, to pipeline.PhaseType) bool, liveHolds map[holdSeat]bool) ([]PlannedAction, error) {
	kept := make([]PlannedAction, 0, len(actions))
	for _, action := range actions {
		if action.Kind != ActionRecord {
			kept = append(kept, action)
			continue
		}
		actionClass, err := classOfTransition(action.TransitionType)
		if err != nil {
			return nil, err
		}
		nodes := make([]NodeRef, 0, len(action.Nodes))
		for _, node := range action.Nodes {
			story, has := recorded[node.DatacenterNodeID]
			storyClass := classOther
			if has {
				if storyClass, err = classOfTransition(story.Transition); err != nil {
					return nil, err
				}
			}
			// a verdict writes the tick it settles: absent from the verdict set
			// is late evidence, not a backward walk; already in it is a restatement
			if actionClass == classPass {
				if has && story.PassedPhases[action.Phase] {
					continue
				}
				// a completion can stand without its pass when that pass's write
				// failed in the tick that completed it; nothing writes the pass
				// later, so refusing here would fail every tick after
				if has && storyClass == classCompletion {
					continue
				}
				nodes = append(nodes, node)
				continue
			}
			if has && advancesTo(action.Phase, story.Phase) &&
				(actionClass != classFailure || storyClass != classHold) {
				// the carved-out pair: a hold observation at a later phase is
				// where the node sits, not how far it got, so it must not
				// swallow the failure verdict the earlier phase still owes
				// the log — a gate can hold a node forward of a phase whose
				// evidence has not settled yet
				continue
			}
			// a same-phase hold outranks a failure restatement only while the
			// hold is this tick's own word — recording the failure over it
			// would alternate the two rows every tick. A hold story with no
			// live hold beside it is stale: suppressing on it would let a
			// node held at tick N permanently swallow its own failure at N+1
			if has && storyClass == classHold && story.Phase == action.Phase &&
				actionClass == classFailure &&
				liveHolds[holdSeat{NodeID: node.DatacenterNodeID, Phase: action.Phase}] {
				continue
			}
			// a written-off node's story is told once: routing's policy-derived
			// row and reconcile's write-off observation state the same verdict
			// in different words, and re-emitting either would alternate rows
			if has && storyClass == classWriteOff && actionClass == classWriteOff &&
				story.Phase == action.Phase {
				continue
			}
			nodes = append(nodes, node)
		}
		if len(nodes) == 0 {
			continue
		}
		action.Nodes = nodes
		kept = append(kept, action)
	}
	return kept, nil
}
