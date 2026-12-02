// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Judges evidence per member and per group into the actions a tick batches,
// so a launch, a route, or a hold is decided once and stays that decision
// for the rest of the tick
package touchless

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

type memberJudgment struct {
	actions   []PlannedAction
	graduated bool
	routedOut bool
	// cappedTests names the tests whose blocking evidence exhausted a routed
	// member; the cap condition carries them beside the hostname
	cappedTests        []string
	unrunAdvisoryTests []string
}

// blockingTestNames names the required tests whose evidence blocks the node —
// the same event classes routing settles as exhausted failure — so the cap
// condition can say which test spent the attempts, not just who left
func blockingTestNames(reads []testRead, datacenterNodeID string) []string {
	names := make([]string, 0, len(reads))
	for _, read := range reads {
		if read.Test.AdvisoryOnFailure {
			continue
		}
		status, ran := read.Statuses[datacenterNodeID]
		if !ran {
			continue
		}
		if blockingTerminalEvents[status.LatestEvent] {
			names = append(names, read.Test.name())
		}
	}
	return names
}

// hostnameWithDetail is the shared "hostname (detail)" entry shape every
// per-node condition list renders a name against
func hostnameWithDetail(hostname, detail string) string {
	if detail == "" {
		return hostname
	}
	return hostname + " (" + detail + ")"
}

// cappedEntry is the cap condition's per-node entry, naming the tests that
// spent the node's attempts
func cappedEntry(hostname string, cappedTests []string) string {
	return hostnameWithDetail(hostname, strings.Join(cappedTests, ", "))
}

// judgeMember buckets one member's disposition into the tick summary and
// routes settled evidence. Group readiness never gates this — a verdict acts
// the tick it settles, wherever its group stands. Pass graduation is the one
// exception: it waits for the group to resolve
func (t *tickRun) judgeMember(snapshot nodePhaseSnapshot, reads []testRead, groupOwesResolution bool, verdict memberVerdict) (memberJudgment, error) {
	judgment := memberJudgment{}
	decided := snapshot.Disposition
	// a credit or a member the walk moved on owes this phase no launch and no
	// record; a superseded pass still graduates
	switch verdict.State {
	case stateMovedOn:
		if !verdict.supersededPass(decided) {
			return judgment, nil
		}
	case stateSettled:
		if decided == dispositionSettledCredited {
			return judgment, nil
		}
	case stateIgnored:
		if late, isLate := t.settleLateReturn(snapshot.NodeRef, verdict); isLate {
			judgment.actions = late
			return judgment, nil
		}
	case stateDue, stateComing, stateParked:
	default:
		return judgment, refuseState(snapshot.Hostname, verdict, "settlement")
	}
	if !decided.concluded() {
		if t.reconcileReporting {
			judgment.actions = planReportReconciliation(t.phase.Name, snapshot)
		}
		if bucketErr := bucketDisposition(t.outcome, snapshot.Hostname, decided, routedPlan{}); bucketErr != nil {
			return judgment, bucketErr
		}
		return judgment, nil
	}
	routed, routeErr := routeResult(t.phase, snapshot, perTestSettlement(reads, snapshot.DatacenterNodeID), verdict.leavingRoute(t.failureRoute), t.graduationWaits(snapshot.Hostname, groupOwesResolution))
	if routeErr != nil {
		return judgment, routeErr
	}
	judgment.actions = routed.actions
	if bucketErr := bucketDisposition(t.outcome, snapshot.Hostname, decided, routed); bucketErr != nil {
		return judgment, bucketErr
	}
	if decided == dispositionSettledPass {
		// movement defers, the verdict does not: the pass row is planned the
		// tick it settles, byte-identical to graduation's, so the late-verdict
		// rule lands it once. A deferred graduation leaves the node settled,
		// not graduated, not routed out, held until a tick finds its group
		// resolved
		if !routed.graduationDeferred {
			t.outcome.Graduated = append(t.outcome.Graduated, snapshot.Hostname)
			judgment.graduated = true
			for _, name := range unrunAdvisoryTests(reads, snapshot.DatacenterNodeID) {
				judgment.unrunAdvisoryTests = append(judgment.unrunAdvisoryTests, hostnameWithDetail(snapshot.Hostname, name))
			}
		}
		return judgment, nil
	}
	judgment.routedOut = routed.routedTo != ""
	if judgment.routedOut {
		judgment.cappedTests = blockingTestNames(reads, snapshot.DatacenterNodeID)
	}
	return judgment, nil
}

// settleLateReturn is a present late-returned member's settlement: nothing
// routes, and only the phase it owes records it
func (t *tickRun) settleLateReturn(node NodeRef, verdict memberVerdict) ([]PlannedAction, bool) {
	if verdict.Ignored != ignoredReturnedLate {
		return nil, false
	}
	if !verdict.owedHere(t.phase) {
		return nil, true
	}
	return []PlannedAction{returnedLateRecord(t.phase, node)}, true
}

// graduationWaits is the graduation rule: a settled pass is recorded where it
// settles, and its move waits while the group still owes resolution or live
// state holds the member
func (t *tickRun) graduationWaits(hostname string, groupOwesResolution bool) bool {
	return groupOwesResolution || t.classificationByHostname[hostname].Launchability == Resolving
}

// settleOutOfCohort plans the evidence of a member live state keeps out of
// the cohort: a pass the graduation rule holds waits like a counted member's,
// and the rest settle as excluded evidence
func (t *tickRun) settleOutOfCohort(snapshot nodePhaseSnapshot, reads []testRead, verdict memberVerdict) (routedPlan, error) {
	settlement := perTestSettlement(reads, snapshot.DatacenterNodeID)
	var routed routedPlan
	var err error
	if snapshot.Disposition == dispositionSettledPass && t.graduationWaits(snapshot.Hostname, false) {
		routed, err = routeResult(t.phase, snapshot, settlement, verdict.leavingRoute(t.failureRoute), true)
	} else {
		routed, err = planExcludedSettlement(t.phase, snapshot, settlement, verdict.leavingRoute(t.failureRoute))
	}
	if err != nil {
		return routed, err
	}
	// reporting rides beside settlement and never changes what it records
	if t.reconcileReporting {
		routed.actions = append(routed.actions, planReportReconciliation(t.phase.Name, snapshot)...)
	}
	return routed, nil
}

// bucketDisposition files one node's disposition into the tick's outcome
// buckets — total and fail-closed so a new class cannot silently vanish,
// and shared so every settlement pass this tick dispatches the same way
func bucketDisposition(outcome *PhaseOutcome, hostname string, disposition disposition, routed routedPlan) error {
	switch {
	case disposition == dispositionWaitRunning:
		outcome.Running = append(outcome.Running, hostname)
	case disposition.due():
		// due work; it surfaces as Launched if the dispatch happens
	case disposition == dispositionSettledPass:
		outcome.Passed = append(outcome.Passed, hostname)
	case disposition.exhausted():
		if routed.routedTo != "" {
			outcome.RoutedOut[hostname] = routed.routedTo
		}
		outcome.Failed = append(outcome.Failed, hostname)
	case disposition == dispositionSkipCanceled:
		outcome.Canceled = append(outcome.Canceled, hostname)
	case disposition == dispositionRetestPending:
		// the unit's rerun owns it: nothing settled, so nothing to bucket
	case disposition == dispositionSettledCredited:
		// credit settles with no bucket of its own: the successor phase's
		// gate and reconcile carry the node forward
	default:
		return fmt.Errorf("node %s got unmapped disposition %q; refusing to summarize over it", hostname, disposition)
	}
	return nil
}

// groupJudgment is one group's tick verdict, folded from its members: the
// counts the two stages turn into their own group folds
type groupJudgment struct {
	actions []PlannedAction
	// due is the members a pair's partner wait names
	due []NodeRef
	// allGraduated reports every counted member graduated out; an empty
	// group never completes a campaign
	allGraduated bool
}

// snapshotsFor resolves hostnames to their evidence snapshots: member refs,
// the phase's evidence read, then the fold into per-node dispositions — the
// one sequence every settlement pass this tick needs. The memo behind the
// read makes it happen once; judging the snapshots is left to the caller
func (t *tickRun) snapshotsFor(ctx workflow.Context, hostnames []string) ([]NodeRef, []testRead, []nodePhaseSnapshot, error) {
	members, refErr := t.memberRefs(hostnames)
	if refErr != nil {
		return nil, nil, nil, refErr
	}
	reads, snapshots, foldErr := t.m.readPhaseSnapshots(ctx, t.tick, t.phase, members)
	if foldErr != nil {
		return nil, nil, nil, foldErr
	}
	return members, reads, snapshots, nil
}

// memberVerdicts reads every discovered member's state from the record the
// readiness gate judged, so settlement and launch planning judge that state
func (t *tickRun) memberVerdicts(snapshots []nodePhaseSnapshot) (map[string]memberVerdict, error) {
	verdicts := make(map[string]memberVerdict, len(snapshots))
	for _, snapshot := range snapshots {
		if !t.members.facts[snapshot.Hostname].Discovered {
			return nil, fmt.Errorf("node %s reached settlement at %s undiscovered; refusing a producer bug", snapshot.Hostname, t.phase.Name)
		}
		verdict, err := t.members.verdict(t.tick.spec, snapshot.Hostname)
		if err != nil {
			return nil, err
		}
		verdicts[snapshot.Hostname] = verdict
	}
	return verdicts, nil
}

// judgeGroup is the one judgment a withheld and a ready group share: a hold
// gates launches only, so a withheld group's evidence must settle alike
func (t *tickRun) judgeGroup(ctx workflow.Context, group GroupReadiness) (groupJudgment, []PlannedAction, error) {
	_, reads, snapshots, err := t.snapshotsFor(ctx, group.Members)
	if err != nil {
		return groupJudgment{}, nil, err
	}
	verdicts, verdictErr := t.memberVerdicts(snapshots)
	if verdictErr != nil {
		return groupJudgment{}, nil, verdictErr
	}
	owesRuns, owesErr := groupOwesResolution(snapshots, verdicts)
	if owesErr != nil {
		return groupJudgment{}, nil, owesErr
	}
	// a held or absent peer's own owed work still lands here or at the
	// prerequisite, per the walk — the same answer a stray's deferral reads
	heldOwes, heldOwesErr := planGroupOwesPhase(t.tick.spec, t.members, slices.Sorted(maps.Keys(group.HoldReasons)), t.phase.PrerequisitePhase)
	if heldOwesErr != nil {
		return groupJudgment{}, nil, heldOwesErr
	}
	owesRuns = owesRuns || heldOwes
	judgment := groupJudgment{allGraduated: len(snapshots) > 0}
	var advisoryGaps []string
	for _, snapshot := range snapshots {
		verdict := verdicts[snapshot.Hostname]
		judged, judgeErr := t.judgeMember(snapshot, reads, owesRuns, verdict)
		if judgeErr != nil {
			return groupJudgment{}, nil, judgeErr
		}
		judgment.actions = append(judgment.actions, judged.actions...)
		advisoryGaps = append(advisoryGaps, judged.unrunAdvisoryTests...)
		if verdict.State == stateDue {
			judgment.due = append(judgment.due, snapshot.NodeRef)
		}
		if !judged.graduated {
			judgment.allGraduated = false
		}
		if judged.routedOut {
			t.group(group.Group).routedAtCap = append(t.group(group.Group).routedAtCap, cappedEntry(snapshot.Hostname, judged.cappedTests))
		}
	}
	// a park withholds launches only, so the planner's observation records still land here
	observed, launches, launchErr := planPhaseLaunches(t.phase, group.Group, snapshots, reads, group.EffectiveQuorum, verdicts, t.tick.repairingHoldsChange)
	if launchErr != nil {
		return groupJudgment{}, nil, launchErr
	}
	judgment.actions = append(judgment.actions, observed...)
	if len(advisoryGaps) > 0 {
		t.conditions = append(t.conditions, advisoryUnrunCondition(t.phase, group.Group, advisoryGaps))
	}
	return judgment, launches, nil
}

// retestResetFor plans the group's retest reset
func (t *tickRun) retestResetFor(group GroupReadiness) ([]PlannedAction, error) {
	hostnames := t.members.inGroup(group.Group)
	unit := make([]retestCandidate, 0, len(hostnames))
	for _, hostname := range hostnames {
		verdict, err := t.members.verdict(t.tick.spec, hostname)
		if err != nil {
			return nil, err
		}
		unit = append(unit, retestCandidate{ref: t.members.refs[hostname], verdict: verdict})
	}
	return planRetestReset(t.phase, unit, group.Waiting)
}

// judgeWithheldGroups: a hold gates launches, never observation or
// consequence — a withheld group's evidence still records what already
// happened, and its settled evidence still acts
func (t *tickRun) judgeWithheldGroups(ctx workflow.Context, selected *SelectResult) error {
	if err := t.enterStage(stageWithheldObservations); err != nil {
		return err
	}
	groupBatches := make([]groupBatch, 0, len(selected.Withheld))
	for _, group := range selected.Withheld {
		var actions []PlannedAction
		if len(group.Members) > 0 {
			judgment, _, judgeErr := t.judgeGroup(ctx, group)
			if judgeErr != nil {
				return judgeErr
			}
			actions = judgment.actions
		}
		retest, retestErr := t.retestResetFor(group)
		if retestErr != nil {
			return retestErr
		}
		actions = append(actions, retest...)
		if len(actions) > 0 {
			// the group's own batch: its routing moves must quarantine this
			// group alone, and its conditions key on the real label
			batch, batchErr := newGroupBatch(group.Group, coalesceEffects(actions), []string{group.Group})
			if batchErr != nil {
				return batchErr
			}
			groupBatches = append(groupBatches, batch)
		}
	}
	t.batches = append(t.batches, groupBatches...)
	// the wait batch lands after the groups' observations, so on a member
	// still owed work the wait is the story's last word: the next tick's
	// restated under-cap failure yields to it
	if len(selected.HoldRecords) > 0 {
		batch, batchErr := newGroupBatch(batchWithheld, selected.HoldRecords, nil)
		if batchErr != nil {
			return batchErr
		}
		t.batches = append(t.batches, batch)
	}
	return nil
}

// judgeUnlaunchablePass settles every present member live state keeps out of
// the launch cohort: a pass is recorded and its move held for a human, and
// exhausted evidence still routes, since routing is evidence-driven
func (t *tickRun) judgeUnlaunchablePass(ctx workflow.Context, discovered *DiscoverResult) error {
	if err := t.enterStage(stageUnlaunchablePass); err != nil {
		return err
	}
	heldPassByGroup := map[string][]string{}
	unlaunchableHostnames := append(discovered.NonLaunchable(), discovered.Resolving()...)
	if len(unlaunchableHostnames) > 0 {
		_, reads, snapshots, err := t.snapshotsFor(ctx, unlaunchableHostnames)
		if err != nil {
			return err
		}
		var excludedActions []PlannedAction
		verdicts, verdictErr := t.memberVerdicts(snapshots)
		if verdictErr != nil {
			return verdictErr
		}
		for _, snapshot := range snapshots {
			verdict := verdicts[snapshot.Hostname]
			switch verdict.State {
			case stateMovedOn:
				// a superseded pass still graduates, so it settles here; any
				// other moved-on member routes nowhere and parks nothing
				if !verdict.supersededPass(snapshot.Disposition) {
					continue
				}
			case stateIgnored:
				if late, isLate := t.settleLateReturn(snapshot.NodeRef, verdict); isLate {
					excludedActions = append(excludedActions, late...)
					continue
				}
			case stateSettled, stateParked, stateComing, stateHeldByOthers:
			default:
				return refuseState(snapshot.Hostname, verdict, "unlaunchable settlement")
			}
			routed, planErr := t.settleOutOfCohort(snapshot, reads, verdict)
			if planErr != nil {
				return planErr
			}
			if verdict.Ignored == ignoredExcluded && verdict.owedHere(t.phase) && len(routed.actions) == 0 {
				// due evidence settles nothing here, but without a record the
				// gate's non-launchable drop stays invisible; only the owed
				// phase records it, so a shared role cannot pull it ahead
				classification := t.classificationByHostname[snapshot.Hostname]
				record := newRecordAction(t.phase.Name, []NodeRef{snapshot.NodeRef}, pipeline.NodeTransitionExcluded,
					pipeline.PhaseStatusSkipped, exclusionReasonCode(classification), "excluded: "+nonLaunchableReason(classification))
				record.NextPhase = t.phase.Name
				routed.actions = append(routed.actions, record)
			}
			excludedActions = append(excludedActions, routed.actions...)
			if bucketErr := bucketDisposition(t.outcome, snapshot.Hostname, snapshot.Disposition, routed); bucketErr != nil {
				return bucketErr
			}
			group := t.classificationByHostname[snapshot.Hostname].Group
			switch verdict.State {
			case stateSettled, stateMovedOn:
				if snapshot.Disposition == dispositionSettledPass && !routed.graduationDeferred {
					heldPassByGroup[group] = append(heldPassByGroup[group], snapshot.Hostname)
				}
			case stateComing, stateIgnored:
				if routed.routedTo != "" {
					t.group(group).routedAtCap = append(t.group(group).routedAtCap, cappedEntry(snapshot.Hostname, blockingTestNames(reads, snapshot.DatacenterNodeID)))
				}
			}
		}
		if len(excludedActions) > 0 {
			batch, batchErr := newGroupBatch(batchUnlaunchable, coalesceEffects(excludedActions), nil)
			if batchErr != nil {
				return batchErr
			}
			t.batches = append(t.batches, batch)
		}
	}
	// graduation_held is data-only: only a held pass raises it, and nothing
	// ever clears it
	for _, group := range slices.Sorted(maps.Keys(heldPassByGroup)) {
		held := heldPassByGroup[group]
		slices.Sort(held)
		t.conditions = append(t.conditions, raiseCondition(conditionGraduationHeld, t.phase.Name, group, held,
			"passed nodes are not launchable; graduation held for review"))
	}
	return nil
}

// the launches lift out of the group's batch: composition decides who dispatches together
func (t *tickRun) judgeReadyGroups(ctx workflow.Context, selected *SelectResult) error {
	if err := t.enterStage(stageReadyGroups); err != nil {
		return err
	}
	for _, group := range selected.Ready {
		judgment, launches, judgeErr := t.judgeGroup(ctx, group)
		if judgeErr != nil {
			return judgeErr
		}
		actions := judgment.actions
		retest, retestErr := t.retestResetFor(group)
		if retestErr != nil {
			return retestErr
		}
		actions = append(actions, retest...)
		for _, action := range launches {
			plan := t.group(group.Group).due
			if plan == nil {
				plan = &dueLaunches{testNames: map[string]bool{}}
				t.group(group.Group).due = plan
				t.dueGroups = append(t.dueGroups, group.Group)
			}
			if len(plan.cohort) > 0 && !slices.Equal(plan.cohort, action.Nodes) {
				return fmt.Errorf("group %s launch plan got two cohorts; refusing a producer bug", group.Group)
			}
			plan.cohort, plan.waiting = action.Nodes, judgment.due
			plan.launchReasons = action.LaunchReasons
			plan.testNames[action.testName()] = true
		}
		// a group whose every counted member settled passed has completed the
		// campaign its threshold override admitted; empty groups never
		// complete one
		g := t.group(group.Group)
		g.allGraduated = judgment.allGraduated
		g.batchIndex = len(t.batches)
		batch, batchErr := newGroupBatch(group.Group, coalesceEffects(actions), []string{group.Group})
		if batchErr != nil {
			return batchErr
		}
		t.batches = append(t.batches, batch)
	}
	return nil
}
