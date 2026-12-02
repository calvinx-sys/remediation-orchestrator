// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// This file pins the return types of the touchless orchestration primitives and
// their Starlark projections
//
// NOTE: every type a Starlark binding returns implements Attrs() with
// snake_case field names and is registered in the module's StarTypes().
// Input/member types carry no Attrs(): their content crosses the boundary
// only through the result types' projections, which keeps payloads bounded
//
// Registration is NOT optional - a type carrying Attrs() but absent from StarTypes()
// compiles cleanly and then fails at runtime when the engine first calls the binding
package touchless

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// Launchability is the classifier's three-way launch decision.
// Three-way because "not launchable" hides two different situations:
// 1. a node that is temporarily busy and will come back on its own --> this should hold the group
// 2. a node that is really broken --> this should be excluded from the launch cohort, no amount of waiting can save it
//
// NOTE: how a node maps into these classes is per-platform
//   - Slurm: derived from node state tokens (e.g. ALLOCATED, IDLE, DOWN, NOT_RESPONDING, ...)
//   - K8s: node conditions plus pod occupancy — counting only application pods,
//     since DaemonSet-managed infrastructure pods make every node look busy
type Launchability string

const (

	// Launchable means the pipeline may start a test on the node
	Launchable Launchability = "LAUNCHABLE"

	// Resolving means the node is temporarily busy
	Resolving Launchability = "RESOLVING"

	// NonLaunchable means the node is excluded from its cohort — the
	// fail-closed decision bucket (broken state, unrecognized state, or
	// unaccounted-for); the classification's Reason carries why
	NonLaunchable Launchability = "NON_LAUNCHABLE"
)

// Valid reports whether l is a known launchability class
func (l Launchability) Valid() bool {
	switch l {
	case Launchable, Resolving, NonLaunchable:
		return true
	}
	return false
}

// ActionKind names a world-mutating step a planner asked for
//
// Planners are pure:
// - never call the platform scheduler (Slurm, K8s, ...)
// - never write the DB
// - never touch Temporal
// - return these actions in a list, describing what should happen
// Executors are dumb:
// - iterate the list
// - switch on Kind
// - perform each through the capability layer
//
// NOTE: Why the split:
// decisions are where the risk lives, so they must be table-testable without
// standing up Slurm/DB/Temporal — a planner's output is plain data you can
// compare in a unit test. It also makes Temporal determinism structural
// (planners can't do anything effectful, so only the thin executors need
// policing), lets dry-run mode be "plan without executing" rather than a
// second code path, and keeps this enum the closed, greppable list of
// everything the engine may ever do to the world
//
// Executors must fail closed on an ActionKind they do not recognize - skipping
// an unknown action silently would turn a planner/executor version skew into
// missing world mutations
type ActionKind string

const (

	// ActionMove relocates a node to another role's bound placement —
	// whatever the cluster config bound the role to (a Slurm reservation, a
	// K8s label set or tenant scope). On a platform where placement never
	// changes, specs simply declare no moves and this is never emitted
	ActionMove ActionKind = "MOVE"

	// ActionQuiesce stops new work from landing on a node while running work
	// finishes, e.g. before a handoff. The name is deliberately platform-neutral
	// (same principle as role indirection: planners speak intent, wrappers bind
	// the platform verb): the Slurm wrapper drains; a K8s wrapper cordons — never
	// `kubectl drain`, which additionally evicts. This action never evicts
	// anything
	ActionQuiesce ActionKind = "QUIESCE"
	// ActionResume lifts the quiesce, e.g. on return from repair
	// (Slurm: resume/undrain; K8s: uncordon)
	ActionResume ActionKind = "RESUME"

	// ActionLaunch starts a screen test for a group
	ActionLaunch ActionKind = "LAUNCH"
	// ActionRecord writes a node transition. Notifications and metrics are
	// deliberately not action kinds: conditions are recomputed facts that
	// flush once per tick, and counters are observations — both travel as
	// data to their capabilities, never as plan steps
	ActionRecord ActionKind = "RECORD"

	// ActionResetPhaseTest is the retest_phase return policy's effect
	ActionResetPhaseTest ActionKind = "RESET_PHASE_TEST"
)

// allActionKinds is the vocabulary's canonical list. Consumer tripwire tests
// range over it, so a new kind cannot land without every consumer switch
// meeting it
var allActionKinds = []ActionKind{ActionMove, ActionQuiesce, ActionResume, ActionLaunch, ActionRecord, ActionResetPhaseTest}

// placementEffects marks the kinds whose node sets merge by (kind, phase,
// role, reason)
// records already flush in one write and launches are cohort-shaped, so neither merges
var placementEffects = map[ActionKind]bool{
	ActionMove: true, ActionQuiesce: true, ActionResume: true,
}

// NodeRef pairs the durable identity recorded rows key on with the
// operator-facing hostname; hostnames get reassigned and never key anything.
type NodeRef struct {
	DatacenterNodeID string
	Hostname         string
	// Domain and Rack are best-effort labels: the row they decorate always
	// lands, they may be blank when naming cannot say. Flat topologies make
	// them coincide
	Domain string
	Rack   string
}

func hostnamesOf(refs []NodeRef) []string {
	if len(refs) == 0 {
		return nil
	}
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		out = append(out, ref.Hostname)
	}
	return out
}

func idsOf(refs []NodeRef) []string {
	if len(refs) == 0 {
		return nil
	}
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		out = append(out, ref.DatacenterNodeID)
	}
	return out
}

// PlannedAction is one world-mutating step a planner produced. The fields are a
// union across action kinds; an executor reads only the ones its kind uses.
type PlannedAction struct {
	Kind ActionKind
	// Nodes is the node set the action applies to
	Nodes []NodeRef

	// ToRole is a role name, never a reservation/label name. The config binds
	// roles to real placements so a placement-mechanism swap does not reach
	// into planners; on a handoff record the recorder resolves it the same way
	ToRole string

	// Phase is the phase the action belongs to — a position in the pipeline
	// graph, not a suite name: the same suite can run at different scopes as
	// different phases
	Phase pipeline.PhaseType

	// ActionRecord fields: the planner states the transition and the phase
	// status it asserts at emission
	TransitionType pipeline.NodeTransitionType
	PhaseStatus    pipeline.PhaseStatusType
	ReasonCode     pipeline.ReasonCodeType

	// NextPhase is the projection's next_step for a pass record: what the
	// pipeline chose next for the node (PhaseNone at a terminal), snapshotted
	// at write time because the durable row must say what was true when
	// recorded, not what a later spec says. Presentation state only — nothing
	// decides off it. It rides the action because, unlike the rest of the
	// projection, it cannot be derived from TransitionType
	NextPhase pipeline.PhaseType

	// restatedByStatus marks a record that asserts a node's current status: it
	// counts as restated when the node's recorded story already has the same
	// phase, transition and status, whatever its reason or reason code
	restatedByStatus bool

	// Reason is the human-readable explanation attached to a record or a notification
	Reason string
	// Group is the grouping-unit label the action is scoped to (domain, rack, node)
	Group string
	// Unit is the grouping unit a reset spans
	Unit groupingUnit
	// ResetTests are the tests a reset clears, together
	ResetTests []suite
	// DomainName and RackName are the labels a reset's nodes share, blank when
	// they differ, so a reader can tell a rack's reset from a domain's
	DomainName string
	RackName   string
	// Dispatch suites sharing one validator must retain their spec identity
	// through planning, even though resolution still uses script/workflow.
	TestScriptName   string
	TestWorkflowName string
	SuiteName        string
	// Invocations stay structured until execution because runtime identity,
	// time, and targets complete the dispatch contract only at launch.
	Invocations []specInvocation
	// RunTags ride the launch as plan content: what a run is attributable to
	// — its phase, its locations — is decided when the launch is planned
	RunTags []string
	// MinLaunchable is the launch floor: the dispatch proceeds only when the
	// can_launch gate accepts at least this many of the action's nodes. The
	// planner resolves it from the spec's launch.mode: 1 for available, the
	// cohort size for all_or_nothing
	MinLaunchable int
	// LaunchReasons annotates hostnames whose launch needs a word explaining
	// it — a retry's budget position, or the rerun a settled pass accompanies —
	// so the PHASE_STARTED receipt can say why each member launched. An
	// absent hostname receipts plain: a first launch is the ordinary story
	// and needs no explaining
	LaunchReasons map[string]string
	// StaggerSeconds paces launches within a tick
	StaggerSeconds int
}

// testName must match the evidence identity or paired-group planning can
// dispatch a different suite from the one whose evidence is due.
func (a PlannedAction) testName() string {
	return suite{
		ScriptName: a.TestScriptName, WorkflowName: a.TestWorkflowName,
		SuiteName: a.SuiteName, Invocations: a.Invocations,
	}.name()
}

// The newXxxAction constructors are the only ways planners emit their
// kinds: the required fields stay explicit at every call site, and routing
// validates roles before emitting

func newRecordAction(phase pipeline.PhaseType, nodes []NodeRef, transition pipeline.NodeTransitionType, status pipeline.PhaseStatusType, reasonCode pipeline.ReasonCodeType, reason string) PlannedAction {
	return PlannedAction{
		Kind: ActionRecord, Nodes: nodes, Phase: phase,
		TransitionType: transition, PhaseStatus: status, ReasonCode: reasonCode, Reason: reason,
	}
}

// newResetPhaseTestAction plans the reset of a phase's tests for a whole grouping
// unit: the rerun is the unit's, not the returnee's alone
func newResetPhaseTestAction(phase pipeline.PhaseType, unit groupingUnit, nodes []NodeRef, tests []suite) PlannedAction {
	return PlannedAction{
		Kind: ActionResetPhaseTest, Nodes: nodes, Phase: phase, Unit: unit, ResetTests: tests,
		DomainName: onlyLabel(distinctNodeLabels(nodes, func(node NodeRef) string { return node.Domain })),
		RackName:   onlyLabel(rackLabels(unit, nodes)),
	}
}

// newMoveAction emits a move to the role's placement; what state the node
// arrives in is the destination's per-cluster contract, never the planner's
func newMoveAction(phase pipeline.PhaseType, nodes []NodeRef, toRole string, reason string) PlannedAction {
	return PlannedAction{
		Kind: ActionMove, Nodes: nodes, Phase: phase,
		ToRole: toRole, Reason: reason,
	}
}

// newResumeAction lifts a quiesce; the reason states whose quiesce it was,
// because resuming another owner's protection is never the planner's call
func newResumeAction(phase pipeline.PhaseType, nodes []NodeRef, reason string) PlannedAction {
	return PlannedAction{
		Kind: ActionResume, Nodes: nodes, Phase: phase, Reason: reason,
	}
}

// newLaunchAction tags each run with its phase and locations as plain values
// operators filter by (a blank one states nothing); the per-test tags name
// the test, not the cohort
func newLaunchAction(phase pipeline.PhaseType, unit groupingUnit, nodes []NodeRef, scriptName, workflowName, suiteName, group string, minLaunchable, staggerSeconds int, launchReasons map[string]string, testTags []string, invocations []specInvocation) PlannedAction {
	// run filters match tags exactly and expect the phase name in lowercase
	tags := []string{strings.ToLower(string(phase))}
	tags = append(tags, distinctNodeLabels(nodes, func(node NodeRef) string { return node.Domain })...)
	tags = append(tags, rackLabels(unit, nodes)...)
	tags = append(tags, testTags...)
	return PlannedAction{
		Kind: ActionLaunch, Nodes: nodes, Phase: phase,
		TestScriptName: scriptName, TestWorkflowName: workflowName, SuiteName: suiteName,
		Group: group, StaggerSeconds: staggerSeconds, RunTags: tags,
		MinLaunchable: minLaunchable, LaunchReasons: launchReasons,
		Invocations: slices.Clone(invocations),
	}
}

// onlyLabel is the label every node shares, blank when they differ
func onlyLabel(labels []string) string {
	if len(labels) != 1 {
		return ""
	}
	return labels[0]
}

// rackLabels is the racks a unit's nodes name, none for a unit that spans racks
func rackLabels(unit groupingUnit, nodes []NodeRef) []string {
	if !unit.finerThan(groupingUnitDomain) {
		return nil
	}
	return distinctNodeLabels(nodes, func(node NodeRef) string { return node.Rack })
}

// waitRecords writes a withheld group's wait into the touchless log, on the
// waiting members only: their rows can say why they sit, while the blockers
// keep the stories that explain them. next_step stays this phase because a
// hold re-evaluates, never advances
func waitRecords(phase phaseSpec, waiting []NodeRef, reasonCode pipeline.ReasonCodeType, reason string) []PlannedAction {
	if len(waiting) == 0 {
		return nil
	}
	record := newRecordAction(phase.Name, waiting, pipeline.NodeTransitionPhaseSkipped, pipeline.PhaseStatusSkipped, reasonCode, reason)
	record.NextPhase = phase.Name
	return []PlannedAction{record}
}

// distinctNodeLabels dedups because a group spans nodes sharing labels: one
// value per distinct label, not one per node
func distinctNodeLabels(nodes []NodeRef, label func(NodeRef) string) []string {
	seen := make(map[string]bool, len(nodes))
	labels := make([]string, 0)
	for _, node := range nodes {
		name := label(node)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		labels = append(labels, name)
	}
	return labels
}

// NodeClassification is one node's discovered placement and launchability
type NodeClassification struct {
	// NodeRef carries identity and location; the classifier fills what the
	// platform can say, and the registry fills identity at discovery
	NodeRef
	// Group is the node's label at the phase's grouping unit; blank is the
	// classifier marking a node it could not account for, legal only on a
	// non-launchable classification
	Group string
	// Role is the role whose bound placement currently holds the node; the
	// cluster config decides what a binding is (reservation, labels, tenant)
	Role          string
	Launchability Launchability
	// LockCustody marks a Resolving verdict caused solely by the Locks
	// capability's custody — an otherwise launchable node a lock fenced; the
	// gate's scarcity verdict reads it structurally
	LockCustody bool

	// PlatformState is the platform state the classification was derived from
	// (Slurm: the scontrol state token; K8s: node conditions + pod occupancy).
	// Classification reads structured state only; free-text fields like drain
	// reasons are never consulted, because a free-text reason is not a contract
	PlatformState string

	// Reason says why a non-launchable node may not launch, or what a
	// resolving node is waiting on when the classifier can say (a lock's
	// holder, a foreign run); empty on launchable classifications
	Reason string
	// ReasonCode types the exclusion this classification records with; empty
	// falls back to the platform-health code
	ReasonCode pipeline.ReasonCodeType
}

// DiscoverResult is what discover_and_classify returns: the phase's candidate
// population, already classified. Nodes is the single source; the per-class
// hostname lists are derived from it on demand so the two views cannot desync.
// DRIFT GUARD: a new Launchability class must add an accessor here (and in Attrs), or
// its nodes silently vanish from the engine's view
type DiscoverResult struct {
	// Phase stamps which phase's discovery produced this handle, so a script
	// cannot feed one phase's cohort into another phase's tick
	Phase pipeline.PhaseType
	Nodes []NodeClassification
	// unregistered are the role's nodes the registry cannot identify, which
	// no classification covers
	unregistered []string
}

func (r *DiscoverResult) hostnamesWith(class Launchability) []string {
	if r == nil {
		return nil
	}
	out := make([]string, 0, len(r.Nodes))
	for _, node := range r.Nodes {
		if node.Launchability == class {
			out = append(out, node.Hostname)
		}
	}
	return out
}

func (r *DiscoverResult) byHostname() map[string]NodeClassification {
	if r == nil {
		return nil
	}
	out := make(map[string]NodeClassification, len(r.Nodes))
	for _, node := range r.Nodes {
		out[node.Hostname] = node
	}
	return out
}

// Launchable lists the hostnames the pipeline may start a test on.
func (r *DiscoverResult) Launchable() []string { return r.hostnamesWith(Launchable) }

// Resolving lists the hostnames temporarily occupied; they hold their group
// rather than being excluded.
func (r *DiscoverResult) Resolving() []string { return r.hostnamesWith(Resolving) }

// NonLaunchable lists the hostnames excluded from their cohorts.
func (r *DiscoverResult) NonLaunchable() []string { return r.hostnamesWith(NonLaunchable) }

func (r *DiscoverResult) Attrs() scriptrt.StarDict {
	count := 0
	if r != nil {
		count = len(r.Nodes)
	}
	return scriptrt.StarDict{
		"launchable":     scriptrt.MakeStarValue("hostnames the pipeline may start a test on", r.Launchable()),
		"resolving":      scriptrt.MakeStarValue("hostnames temporarily occupied; they hold their group rather than being excluded", r.Resolving()),
		"non_launchable": scriptrt.MakeStarValue("hostnames excluded from their cohorts", r.NonLaunchable()),
		"count":          scriptrt.MakeStarValue("number of nodes discovered for the phase", count),
	}
}

// ReconcileResult is what reconcile_placement returns. It is the only gate-
// adjacent primitive that acts, which is why it is named separately rather than
// hidden inside the readiness gate.
type ReconcileResult struct {
	// Moved lists hostnames relocated back toward the placement their recorded
	// history implies
	Moved []string
	// Held lists hostnames whose placement is wrong but that are not movable
	// right now, because their occupant owns them (e.g. a node still running a
	// job scheduled by something outside the pipeline)
	Held []string
	// Actions is the planned action list the executor ran
	Actions []PlannedAction
	// Errors records effects that could not be performed; failing the tick
	// over one would drop the conditions and results the rest still produced
	Errors []string
}

func (r *ReconcileResult) Attrs() scriptrt.StarDict {
	var out ReconcileResult
	if r != nil {
		out = *r
	}
	return scriptrt.StarDict{
		"moved":  scriptrt.MakeStarValue("hostnames moved back toward the placement their recorded history implies", out.Moved),
		"held":   scriptrt.MakeStarValue("hostnames misplaced but not movable this tick", out.Held),
		"errors": scriptrt.MakeStarValue("effects that could not be performed; the next tick replans them", out.Errors),
	}
}

// GroupReadiness explains one group's readiness verdict. A withheld group always
// names its blockers, because an unexplained hold is the failure mode operators
// cannot debug.
type GroupReadiness struct {
	Group string
	Ready bool
	// Blockers names the hostnames or conditions preventing readiness.
	Blockers []string
	// HoldReasons maps each blocking hostname to why it holds the group. The
	// complete record lives here; the summary is display and may truncate
	HoldReasons map[string]string
	// Summary is the verdict in one operator-facing line
	Summary string
	// EffectiveQuorum is the quorum this group was judged against, after any
	// active threshold override.
	EffectiveQuorum int
	// Members is the group's launchable membership
	Members []string
	// Waiting counts the members the group waits on to come back or finish,
	// beyond a returnee whose own rerun is the unit's pending reset
	Waiting int
}

// SelectResult is what select_ready_nodes returns.
type SelectResult struct {
	// Phase lets a tick refuse a handle from another phase's gate
	Phase    pipeline.PhaseType
	Ready    []GroupReadiness
	Withheld []GroupReadiness
	// Candidates is the flattened hostname set from every ready group
	Candidates []string
	// HoldRecords is the planned record list the gate asks for: each
	// withheld group's wait, written on its waiting members
	HoldRecords []PlannedAction
	// thresholdOverridesByGroup is the threshold-override snapshot the gate's
	// quorums used, carried whole so consumption settles the same read the
	// gate saw
	thresholdOverridesByGroup map[string]thresholdOverride
}

func (r *SelectResult) Attrs() scriptrt.StarDict {
	var out SelectResult
	if r != nil {
		out = *r
	}
	readyGroups := make([]string, 0, len(out.Ready))
	for _, g := range out.Ready {
		readyGroups = append(readyGroups, g.Group)
	}
	withheldGroups := make([]string, 0, len(out.Withheld))
	for _, g := range out.Withheld {
		withheldGroups = append(withheldGroups, g.Group)
	}
	return scriptrt.StarDict{
		"candidates":      scriptrt.MakeStarValue("hostnames in groups that cleared the readiness gate", out.Candidates),
		"ready_groups":    scriptrt.MakeStarValue("group labels that cleared the readiness gate", readyGroups),
		"withheld_groups": scriptrt.MakeStarValue("group labels held back this tick", withheldGroups),
	}
}

// PhaseOutcome is what execute_test_rounds returns for one phase in one tick.
// A tick reads recorded state, routes what finished, launches what is due, and
// exits; nothing is carried in workflow memory across ticks.
//
// NOTE: not pipeline.PhaseStatusType — that is one node's durable state that
// survives ticks; this is the invocation's receipt (events and effects no
// status value can express: a just-launched and a mid-run node are both
// IN_PROGRESS). Status is re-derived from; outcome is consumed and dropped.
//
// drift guard (held by the engine's disposition switch, which is total and
// fails closed): a class without a bucket here means those nodes silently
// vanish from the tick summary
type PhaseOutcome struct {
	// Passed, Failed, Canceled, and Running are hostnames by disposition
	// this tick (Running is in-flight, not terminal). Canceled is terminal
	// and never relaunches
	Passed   []string
	Failed   []string
	Canceled []string
	Running  []string
	// Launched lists hostnames a test was started for this tick.
	Launched []string
	// Graduated lists hostnames advanced across the phase's passing edge.
	Graduated []string
	// RoutedOut maps hostname to the role it was handed to on failure.
	RoutedOut map[string]string
	// Actions is the tick's plan, not a receipt of what performed — when the
	// executor stops mid-batch the error says what stopped
	Actions []PlannedAction
	// Executions is the per-batch receipt of what actually ran
	Executions []GroupExecution
	// FitnessDecisions are the decisions the result store kept for the
	// domains this tick moved nodes out of, when the phase names a policy
	FitnessDecisions []DomainFitness
	// Errors summarizes the tick's collected failures as script-visible data;
	// a Go error here is reserved for producer bugs, since raising one would
	// drop the outcome and conditions the healthy batches already earned
	Errors []string
}

// GroupExecution is one batch's typed result — the isolation boundary's
// receipt, keyed by the batch label rather than a group name because a pair
// batch spans groups. Failed is nil when the batch ran whole
type GroupExecution struct {
	Batch     string
	Performed []PlannedAction
	Failed    *FailedAction
	Skipped   []PlannedAction
}

// FailedAction names the action that stopped its batch, with every node it
// covered: a failure a summary cannot attribute is a failure nobody triages
type FailedAction struct {
	Action PlannedAction
	Cause  string
	// Rejected names the per-node subset the platform refused, when the
	// failure carried one; blame narrows to it, while Action keeps the whole
	// node set as the failed action's identity
	Rejected map[string]string
	// script is the failure of a move's script or its transport, nil for a
	// rejection, a failure before the script, or any other action
	script *moveScriptError
	// blocked is a move that failed before any node update was sent
	blocked bool
}

// newPhaseOutcome readies the summary's map fields, so no construction site
// can forget one and panic on first write
func newPhaseOutcome() *PhaseOutcome {
	return &PhaseOutcome{RoutedOut: map[string]string{}}
}

func (r *PhaseOutcome) Attrs() scriptrt.StarDict {
	var out PhaseOutcome
	if r != nil {
		out = *r
	}
	return scriptrt.StarDict{
		"passed":           scriptrt.MakeStarValue("hostnames whose test passed this tick", out.Passed),
		"failed":           scriptrt.MakeStarValue("hostnames whose test failed this tick", out.Failed),
		"canceled":         scriptrt.MakeStarValue("hostnames whose test was canceled; canceled tests never relaunch", out.Canceled),
		"running":          scriptrt.MakeStarValue("hostnames with a test still in flight", out.Running),
		"launched":         scriptrt.MakeStarValue("hostnames a test was started for this tick", out.Launched),
		"graduated":        scriptrt.MakeStarValue("hostnames advanced across the phase's passing edge", out.Graduated),
		"routed_out_count": scriptrt.MakeStarValue("number of hostnames handed to a role outside the phase", len(out.RoutedOut)),
		"failed_groups":    scriptrt.MakeStarValue("batch label to failure cause, for batches an action failure stopped", out.failedGroups()),
		"errors":           scriptrt.MakeStarValue("the tick's collected effect failures; the next tick replans them, but never a lost fitness decision", out.Errors),
		"fitness_decisions": scriptrt.MakeStarValue("domain to the record_id and verdict of the fitness decision kept for it, for domains this tick moved nodes out of",
			out.fitnessDecisionsByDomain()),
	}
}

//workflowcheck:ignore builds a map for display; no order is observable
func (r *PhaseOutcome) fitnessDecisionsByDomain() map[string]map[string]string {
	byDomain := make(map[string]map[string]string, len(r.FitnessDecisions))
	for _, decision := range r.FitnessDecisions {
		byDomain[decision.Domain] = map[string]string{"record_id": decision.RecordID, "verdict": decision.Verdict}
	}
	return byDomain
}

//workflowcheck:ignore builds a map for display; no order is observable
func (r *PhaseOutcome) failedGroups() map[string]string {
	failed := map[string]string{}
	for _, execution := range r.Executions {
		if execution.Failed != nil {
			failed[execution.Batch] = execution.Failed.Cause
		}
	}
	return failed
}

// notificationConditionKind keys a notification condition; raise and clear
// pair on it, so the kinds are a closed vocabulary declared here in one
// block, like the action kinds
type notificationConditionKind string

const (
	// conditionUnregisteredNodes: discovery found nodes the registry cannot
	// identify
	conditionUnregisteredNodes notificationConditionKind = "unregistered_nodes"
	// conditionUnclassifiableNodes: the classifier could not fully account
	// for nodes this tick (no row, or no group label)
	conditionUnclassifiableNodes notificationConditionKind = "unclassifiable_nodes"
	// conditionGroupNeedsReview: a group is withheld for a reason waiting
	// cannot fix (a stuck member, a canceled run, a compose park); quorum
	// shortage is insufficient_nodes' own verdict, and self-resolving holds
	// stay out of the notification channel
	conditionGroupNeedsReview notificationConditionKind = "group_needs_review"
	// conditionNodesIneligible: the cluster manager cannot vouch for nodes
	// the platform otherwise shows as usable — accounted, but ineligible
	// until the manager reports them up
	conditionNodesIneligible notificationConditionKind = "nodes_ineligible"
	// conditionLaunchRefused: the platform's launch gate refused a group's
	// dispatch — receipts alone would leave a permanent refusal a silent stall
	conditionLaunchRefused notificationConditionKind = "launch_refused"
	// conditionActionFailed: an effect the tick planned could not be
	// performed. A condition, not a record: the failure is transient (the
	// next tick replans it), unlike a story row that would alternate with
	// the evidence record it interrupts
	conditionActionFailed notificationConditionKind = "action_failed"
	// conditionMoveFailed: a node move stopped at a failing step. Notified
	// where action_failed is not: a failure at a strip or the add leaves nodes
	// in no reservation, invisible to later ticks, so nothing replans them (a
	// drain or final-state failure strands none). Those same nodes stay
	// invisible, so no later tick can tell the failure resolved: only an
	// operator who returned them can, and the engine never clears the notice
	conditionMoveFailed notificationConditionKind = "move_failed"
	// conditionMovesBlocked: a move failed before any node update was sent, so no
	// node was touched. One notice per pipeline: the cause sits before any group
	// or phase. Unlike move_failed it strands nothing, so a later tick's move
	// that gets as far as a node update clears it
	conditionMovesBlocked notificationConditionKind = "moves_blocked"
	// conditionAdvisoryUnrun: nodes graduated with an advisory test that never
	// ran — visibility without holding nodes hostage to a test added
	// mid-campaign. Data-only: raises once per occurrence, never clears
	conditionAdvisoryUnrun notificationConditionKind = "advisory_unrun"
	// conditionParticipantOverdue: a node's repair (a participant's, or a
	// discovered node's open entry) outlived its wait, and its group stopped
	// waiting for it — visibility for a node the pipeline no longer holds a
	// group hostage to
	conditionParticipantOverdue notificationConditionKind = "participant_overdue"
	// conditionGraduationHeld: a node's evidence says pass but its live state
	// says not launchable — the move is held for a human, because acting on
	// either signal alone could act against the other
	conditionGraduationHeld notificationConditionKind = "graduation_held"
	// conditionUnhealthyNodes: the classifier hard-excluded nodes at discovery
	// on platform state. Distinct from nodes_ineligible because the declaring
	// authority differs — here the platform says broken, there the manager
	// withholds its vouch — and the two are repaired through different channels
	conditionUnhealthyNodes notificationConditionKind = "unhealthy_nodes"
	// conditionInsufficientNodes: a group is below its effective quorum, on
	// exclusions or on a hold — the threshold-override raise, since an
	// operator's approval is what admits a thinned remainder
	conditionInsufficientNodes notificationConditionKind = "insufficient_nodes"
	// conditionCohortThinned: exclusions thinned a group that still clears its
	// quorum — the group proceeds, but each round certifies less than the
	// full cohort until the excluded members return
	conditionCohortThinned notificationConditionKind = "cohort_thinned"
	// conditionFailureCapExceeded: the failure cap routed exhausted nodes
	// away. Only routed exhaustion raises it — unrouted exhaustion holds its
	// group and already raises group_needs_review
	conditionFailureCapExceeded notificationConditionKind = "failure_cap_exceeded"
)

// allConditionKinds is the vocabulary's canonical list: a new kind must
// declare whether operators hear about it
var allConditionKinds = []notificationConditionKind{
	conditionUnregisteredNodes, conditionUnclassifiableNodes, conditionGroupNeedsReview,
	conditionNodesIneligible, conditionLaunchRefused, conditionActionFailed, conditionMoveFailed,
	conditionMovesBlocked,
	conditionAdvisoryUnrun, conditionParticipantOverdue, conditionGraduationHeld,
	conditionUnhealthyNodes, conditionInsufficientNodes, conditionCohortThinned,
	conditionFailureCapExceeded,
}

// conditionDisposition splits the vocabulary into operator notifications and
// tick data: a notified kind carries the one-sentence action its raise asks
// of an operator, a data-only kind stays a condition/record the tick exposes
// but never sends — the operator channel carries only actionable verdicts
type conditionDisposition struct {
	notified bool
	action   string
	// operatorCleared marks a kind the engine never clears: no later tick
	// can observe that it resolved, so only an operator's dismissal closes it
	operatorCleared bool
}

// conditionDispositions is the split's single source, so a kind missing
// here is refused rather than guessed
var conditionDispositions = map[notificationConditionKind]conditionDisposition{
	conditionGroupNeedsReview:    {notified: true, action: "review the blocking evidence and act on it — repair, reset, or route the named nodes; the group holds until the blocker resolves"},
	conditionInsufficientNodes:   {notified: true, action: "repair the held or excluded nodes, or take them out of the pipeline; a threshold override only helps once the launchable members can run without them"},
	conditionParticipantOverdue:  {notified: true, action: "the repair outlived its wait and the group proceeded without the node; chase the repair or route the node out of the pipeline"},
	conditionMoveFailed:          {notified: true, operatorCleared: true, action: "a node move failed at the named step; check these nodes' reservations and drain, and put back by hand any node left in no reservation — the pipeline cannot see it until then"},
	conditionMovesBlocked:        {notified: true, action: "no node move can start; check the platform's placement host and Maestro's node registry and database — the next tick replans the moves automatically"},
	conditionCohortThinned:       {notified: false},
	conditionAdvisoryUnrun:       {notified: false},
	conditionNodesIneligible:     {notified: false},
	conditionUnregisteredNodes:   {notified: false},
	conditionUnclassifiableNodes: {notified: false},
	conditionGraduationHeld:      {notified: false},
	conditionUnhealthyNodes:      {notified: false},
	conditionActionFailed:        {notified: false},
	conditionLaunchRefused:       {notified: false},
	// routed exhaustion is a routine handoff to remediation with per-node
	// visibility of its own; the stuck arm — unrouted exhaustion — already
	// notifies through group_needs_review
	conditionFailureCapExceeded: {notified: false},
}

// NotificationCondition is one raise-or-clear instruction; raising and
// clearing travel the same path so a resolved condition cannot be forgotten
type NotificationCondition struct {
	Kind      notificationConditionKind
	Group     string
	Phase     pipeline.PhaseType
	Hostnames []string
	Reason    string
	// action is set only by the constructors below, so a literal can never
	// pass as a raise and the flush can refuse a raise that names nobody
	action conditionAction
	// groupIsDomain says Group is a real domain label
	groupIsDomain bool
}

// conditionAction is what a condition asks of its standing notice; the zero
// value clears
type conditionAction int

const (
	actionClear conditionAction = iota
	actionRaise
	// actionKeep leaves the standing notice as it stands, neither re-sent
	// nor cleared
	actionKeep
)

// Clearing reports a condition that raises nothing: a clear, or a keep
func (c NotificationCondition) Clearing() bool {
	return c.action != actionRaise
}

// raiseCondition mints a raise naming who is affected
func raiseCondition(kind notificationConditionKind, phase pipeline.PhaseType, group string, hostnames []string, reason string) NotificationCondition {
	return NotificationCondition{Kind: kind, Group: group, Phase: phase, Hostnames: hostnames, Reason: reason, action: actionRaise}
}

// clearCondition mints the resolve of a standing notice its decider dropped
func clearCondition(kind notificationConditionKind, phase pipeline.PhaseType, group string) NotificationCondition {
	return NotificationCondition{Kind: kind, Group: group, Phase: phase}
}

// keepCondition holds a standing notice while a member is coming back,
// since that member may yet resolve it
func keepCondition(kind notificationConditionKind, phase pipeline.PhaseType, group string) NotificationCondition {
	return NotificationCondition{Kind: kind, Group: group, Phase: phase, action: actionKeep}
}

// reviewCondition builds the group's needs-review raise
func reviewCondition(phase phaseSpec, group string, hostnames []string, reason string) NotificationCondition {
	return raiseCondition(conditionGroupNeedsReview, phase.Name, group, hostnames, reason)
}

// advisoryUnrunCondition names the advisory tests a group's graduated members
// carried unrun: an advisory gap is news about an occurrence, not a standing
// state
func advisoryUnrunCondition(phase phaseSpec, group string, hostnames []string) NotificationCondition {
	return raiseCondition(conditionAdvisoryUnrun, phase.Name, group, hostnames,
		"nodes graduated with an advisory test that never ran")
}

// key is the condition's dedup identity: a standing condition re-reported
// dedups instead of re-posting, and a clear finds the raise it resolves
func (c NotificationCondition) key() string {
	return fmt.Sprintf("%s/%s/%s", c.Kind, c.Phase, c.Group)
}

// parseConditionKey inverts key() given the phase a standing row already
// carries, anchoring on that phase since a group label may contain "/".
// Loud on a key that does not restate that phase's kind/phase/group shape:
// another producer's key must never be silently mis-split
func parseConditionKey(raw string, phase pipeline.PhaseType) (notificationConditionKind, string, error) {
	kindText, rest, keyed := strings.Cut(raw, "/")
	group, phased := strings.CutPrefix(rest, string(phase)+"/")
	if !keyed || !phased || kindText == "" {
		return "", "", fmt.Errorf("notification key %q does not restate phase %s's kind/phase/group shape; refusing to guess its meaning", raw, phase)
	}
	return notificationConditionKind(kindText), group, nil
}

// ConditionSet carries one primitive's conditions across the script
// boundary: the script only accumulates and hands them to the flush, so the
// raise/clear pairing stays in Go where it is table-testable
type ConditionSet struct {
	Conditions []NotificationCondition
}

// newConditionSet keys each condition on its group's launch unit, so the
// members one dispatch carries share one notice per kind; moves_blocked keys on
// the pipeline instead, since no group or phase owns a move that could not
// reach the platform's placement host
func newConditionSet(tick *TickContext, conditions []NotificationCondition) (*ConditionSet, error) {
	keyed := slices.Clone(conditions)
	for i := range keyed {
		if keyed[i].Kind == conditionMovesBlocked {
			keyed[i].Phase, keyed[i].Group = tick.spec.Phases[0].Name, movesBlockedLabel
			continue
		}
		members := tick.memo.membersByPhase[membersKey{judged: keyed[i].Phase, at: keyed[i].Phase}]
		if members == nil || keyed[i].Group == "" {
			continue
		}
		cohort := make([]NodeRef, 0)
		for _, hostname := range members.inGroup(keyed[i].Group) {
			cohort = append(cohort, members.refs[hostname])
		}
		// a group with no members has nothing to re-key from: engine-minted
		// labels, or a group whose nodes all left
		if len(cohort) == 0 {
			continue
		}
		label, err := launchLabel(members.phase, keyed[i].Group, cohort)
		if err != nil {
			return nil, err
		}
		keyed[i].Group = label
	}
	return &ConditionSet{Conditions: keyed}, nil
}

func (s *ConditionSet) Attrs() scriptrt.StarDict {
	raised, clearing := make([]string, 0), make([]string, 0)
	if s != nil {
		for _, condition := range s.Conditions {
			if condition.Clearing() {
				clearing = append(clearing, condition.key())
				continue
			}
			raised = append(raised, condition.key())
		}
	}
	return scriptrt.StarDict{
		"raised":   scriptrt.MakeStarValue("condition keys this primitive raised", raised),
		"clearing": scriptrt.MakeStarValue("condition keys this primitive re-derived as clear", clearing),
	}
}

// MemoCounts is the tick memo's size at flush time
type MemoCounts struct {
	Owed       int
	Occupants  int
	Classified int
}

// FlushResult is what flush_notifications returns.
type FlushResult struct {
	Raised  []string
	Cleared []string
	// Errors records sends that failed. A failed notification never fails the
	// tick: losing a message is worse than a noisy log, but stalling the
	// pipeline is worse than both.
	Errors []string
	// Memo is the audit-sized shape of what the tick judged; the memos
	// themselves never ride a result
	Memo MemoCounts
}

func (r *FlushResult) Attrs() scriptrt.StarDict {
	var out FlushResult
	if r != nil {
		out = *r
	}
	return scriptrt.StarDict{
		"raised":          scriptrt.MakeStarValue("condition keys raised this tick", out.Raised),
		"cleared":         scriptrt.MakeStarValue("condition keys cleared this tick", out.Cleared),
		"errors":          scriptrt.MakeStarValue("send failures; a failed send never fails the tick", out.Errors),
		"memo_owed":       scriptrt.MakeStarValue("count of hostnames the tick's evidence walk judged", out.Memo.Owed),
		"memo_occupants":  scriptrt.MakeStarValue("count of occupants the tick's phase censuses scanned", out.Memo.Occupants),
		"memo_classified": scriptrt.MakeStarValue("count of hostnames the tick's classification memo judged", out.Memo.Classified),
	}
}

// coalesceEffects merges a group's same-shaped effect and record actions
// into one batch call, scoped to one group so a merged action never
// entangles groups. A record joins an earlier one only if nothing recorded
// in between names one of its nodes, so per-node write order never inverts
func coalesceEffects(actions []PlannedAction) []PlannedAction {
	type placementSignature struct {
		kind   ActionKind
		phase  pipeline.PhaseType
		toRole string
		reason string
	}
	// recordSignature is a record action's merge key: the fields two records
	// must share, besides Nodes, to write as one call
	type recordSignature struct {
		phase          pipeline.PhaseType
		transitionType pipeline.NodeTransitionType
		phaseStatus    pipeline.PhaseStatusType
		reasonCode     pipeline.ReasonCodeType
		reason         string
		nextPhase      pipeline.PhaseType
	}
	merged := make([]PlannedAction, 0, len(actions))
	atPlacement := make(map[placementSignature]int)
	atRecord := make(map[recordSignature]int)
	// lastNamed spares a record a rescan of the merged tail; owned marks seats
	// whose Nodes this call allocated, the only ones that may grow in place
	lastNamed := make(map[string]int)
	owned := make(map[int]bool)
	name := func(seat int, nodes []NodeRef) {
		for _, node := range nodes {
			lastNamed[node.DatacenterNodeID] = max(lastNamed[node.DatacenterNodeID], seat)
		}
	}
	join := func(seat int, nodes []NodeRef) {
		if !owned[seat] {
			merged[seat].Nodes = slices.Clone(merged[seat].Nodes)
			owned[seat] = true
		}
		merged[seat].Nodes = append(merged[seat].Nodes, nodes...)
		name(seat, nodes)
	}
	add := func(action PlannedAction) int {
		seat := len(merged)
		merged = append(merged, action)
		name(seat, action.Nodes)
		return seat
	}
	for _, action := range actions {
		switch {
		case placementEffects[action.Kind]:
			sig := placementSignature{kind: action.Kind, phase: action.Phase, toRole: action.ToRole, reason: action.Reason}
			if seat, seen := atPlacement[sig]; seen {
				join(seat, action.Nodes)
				continue
			}
			atPlacement[sig] = add(action)
		case action.Kind == ActionRecord:
			sig := recordSignature{
				phase: action.Phase, transitionType: action.TransitionType,
				phaseStatus: action.PhaseStatus, reasonCode: action.ReasonCode,
				reason: action.Reason, nextPhase: action.NextPhase,
			}
			if seat, seen := atRecord[sig]; seen && !namedAfter(lastNamed, seat, action.Nodes) {
				join(seat, action.Nodes)
				continue
			}
			atRecord[sig] = add(action)
		default:
			add(action)
		}
	}
	return merged
}

func namedAfter(lastNamed map[string]int, seat int, nodes []NodeRef) bool {
	for _, node := range nodes {
		if last, named := lastNamed[node.DatacenterNodeID]; named && last > seat {
			return true
		}
	}
	return false
}
