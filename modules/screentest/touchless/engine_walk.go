// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The evidence walk and the role-occupancy scan it pairs with: placement and
// membership judgments compose from these, never from recorded stories
package touchless

import (
	"fmt"
	"maps"
	"slices"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// owedWork is the evidence walk's verdict for one node: the phase whose work
// it still owes, or the terminal phase it graduated from — the disposition of
// its evidence there lives only on Snapshot, so no second field can disagree
type owedWork struct {
	Phase phaseSpec
	// Snapshot is the folded evidence at the owed phase, or at the terminal
	// phase a graduated walk passed, whole: a disposition alone can't say which
	// no-verdict class the evidence settled as, and the record states it by name
	Snapshot  nodePhaseSnapshot
	Graduated bool
	// RunningAnywhere reports a run in flight at any phase, not just the owed
	// one: the walk can owe past a superseded phase whose test still runs, and
	// the quiesce-busy checks must not lift a hold out from under that run
	RunningAnywhere bool
}

// ownedBy says the walk sits at this phase, a graduated one at the terminal
// phase it graduated from
func (o owedWork) ownedBy(phase phaseSpec) bool {
	return o.Phase.Name == phase.Name
}

// owes reports whether the walk currently still owes this phase
func (o owedWork) owes(phase phaseSpec) bool {
	return !o.Graduated && o.ownedBy(phase)
}

// pastPhase reports whether the walk already carried the node strictly past
// the given phase — a downstream pass outranking a due or exhausted reading
// here. Direction matters: a node still owed an earlier phase is behind,
// never superseding
func (o owedWork) pastPhase(spec *pipelineSpec, phase pipeline.PhaseType) bool {
	return o.Graduated || spec.phaseAdvancesTo(phase, o.Phase.Name)
}

// phaseFold is one stop of a node's evidence walk: the phase and the node's
// folded evidence there. Both point into the walk's per-phase reads, so a
// chain costs no copy of either
type phaseFold struct {
	phase    *phaseSpec
	snapshot *nodePhaseSnapshot
}

// walkStop keeps the batch's snapshots in walked-node order, so each node's
// chain points into them and the walk copies nothing per node
type walkStop struct {
	phase     *phaseSpec
	snapshots []nodePhaseSnapshot
}

// walkFolds folds every node's evidence at each phase from start through the
// passing chain to a terminal phase, one read per phase, folded across the
// batch, never per node — walkedByHostname is the walk's one answerer, and
// every caller reads through it so none can disagree
func (m *Module) walkFolds(ctx workflow.Context, tick *TickContext, start phaseSpec, nodes []NodeRef) ([]walkStop, error) {
	stops := make([]walkStop, 0, len(tick.spec.Phases))
	for phase, err := range tick.spec.passChainFrom(start.Name) {
		if err != nil {
			return nil, err
		}
		_, snapshots, err := m.readPhaseSnapshots(ctx, tick, phase, nodes)
		if err != nil {
			return nil, err
		}
		stops = append(stops, walkStop{phase: &phase, snapshots: snapshots})
	}
	return stops, nil
}

// walkedByHostname runs the memoized owed-work walk for every node in one
// batched pass — the walk's one answerer, so every caller judging the same
// nodes at the same tick reads one answer. The map is the tick's memo itself,
// a superset of the nodes asked: callers look nodes up and never write it
func (m *Module) walkedByHostname(ctx workflow.Context, tick *TickContext, nodes []NodeRef) (map[string]owedWork, error) {
	missing := make([]NodeRef, 0, len(nodes))
	for _, node := range nodes {
		if _, asked := tick.memo.owedByHostname[node.Hostname]; !asked {
			missing = append(missing, node)
		}
	}
	if len(missing) == 0 {
		return tick.memo.owedByHostname, nil
	}
	entry, err := tick.spec.entryPhase()
	if err != nil {
		return nil, err
	}
	stops, err := m.walkFolds(ctx, tick, entry, missing)
	if err != nil {
		return nil, err
	}
	if len(tick.memo.owedByHostname) == 0 {
		// the first batch fills an empty memo; sizing it up front spares the
		// rehash of every doubling
		tick.memo.owedByHostname = make(map[string]owedWork, len(missing))
	}
	chain := make([]phaseFold, 0, len(stops))
	for i, node := range missing {
		chain = chain[:0]
		for _, stop := range stops {
			chain = append(chain, phaseFold{phase: stop.phase, snapshot: &stop.snapshots[i]})
		}
		tick.memo.owedByHostname[node.Hostname] = owedFromChain(chain)
	}
	return tick.memo.owedByHostname, nil
}

// occupantCensus is one phase's occupant scan: every other role's occupant,
// and the identities of the ones no discovery already named — the one shape
// select and reconcile both consume
type occupantCensus struct {
	roleByHostname    map[string]string
	handoffByHostname map[string]bool
	// strays are the occupants no discovery named, sorted
	strays []string
	// unplaced are the routed nodes in no placement
	unplaced map[string]bool
	// ids covers only non-discovered occupants and unplaced nodes; a discovered one's identity rode discovery
	ids map[string]string
	// discoveredSet is the scan's own copy of discovery's hostnames, so a
	// caller need not rebuild it to consume the census
	discoveredSet map[string]bool
}

func (c *occupantCensus) misplaced() []string {
	return slices.Concat(c.strays, slices.Sorted(maps.Keys(c.unplaced)))
}

// phaseOccupants memoizes one phase's occupant census for the tick: reconcile
// and select both need the same scan, and keying it per phase (not tick-wide)
// is deliberate — reconcile and execute move nodes before the next phase's
// select runs, so a phase's census must never answer for the phase after it
func (m *Module) phaseOccupants(ctx workflow.Context, tick *TickContext, phase phaseSpec, discovered *DiscoverResult) (*occupantCensus, error) {
	if census, memoized := tick.memo.occupantsByPhase[phase.Name]; memoized {
		return census, nil
	}
	read, err := m.placementForPhase(ctx, tick, phase)
	if err != nil {
		return nil, err
	}
	roleByHostname, handoffByHostname, err := scanRoleOccupants(tick.spec, phase.Role, read.byRole)
	if err != nil {
		return nil, err
	}
	discoveredSet := make(map[string]bool, len(discovered.Nodes))
	for _, node := range discovered.Nodes {
		discoveredSet[node.Hostname] = true
	}
	notDiscovered := make([]string, 0, len(roleByHostname))
	for _, hostname := range slices.Sorted(maps.Keys(roleByHostname)) {
		if !discoveredSet[hostname] {
			notDiscovered = append(notDiscovered, hostname)
		}
	}
	unplaced := read.unplaced
	ids := map[string]string{}
	if lookup := slices.Concat(notDiscovered, slices.Sorted(maps.Keys(unplaced.nodes))); len(lookup) > 0 {
		if ids, err = lookupNodeIDs(ctx, tick, lookup); err != nil {
			return nil, err
		}
	}
	census := &occupantCensus{
		roleByHostname: roleByHostname, handoffByHostname: handoffByHostname, strays: notDiscovered,
		unplaced: unplaced.nodes, ids: ids, discoveredSet: discoveredSet,
	}
	tick.memo.occupantsByPhase[phase.Name] = census
	return census, nil
}

// scanRoleOccupants locates every node held by a spec role other than the
// given one, first placement found wins: the spec bounds where the pipeline
// may look, and a node cannot be accounted from two places at once
func scanRoleOccupants(spec *pipelineSpec, beyondRole string, byRole map[string][]string) (map[string]string, map[string]bool, error) {
	// testing roles apart from handoffs: failure destinations and graduation
	// targets both have occupants that belong to their owner, not the pipeline
	testing := make([]string, 0, len(spec.roles))
	handoffs := make([]string, 0, len(spec.roles))
	for _, name := range slices.Sorted(maps.Keys(spec.roles)) {
		if name == beyondRole {
			continue
		}
		switch spec.roles[name].class {
		case roleClassTesting:
			testing = append(testing, name)
		case roleClassAwaitedFailure, roleClassUnhealthyFailure, roleClassGraduationTarget:
			handoffs = append(handoffs, name)
		default:
			return nil, nil, fmt.Errorf("role %q resolved as class %q; refusing a producer bug", name, spec.roles[name].class)
		}
	}
	roleByHostname := map[string]string{}
	handoffByHostname := map[string]bool{}
	for _, entry := range []struct {
		roles   []string
		handoff bool
	}{{testing, false}, {handoffs, true}} {
		for _, role := range entry.roles {
			for _, hostname := range byRole[role] {
				if _, claimed := roleByHostname[hostname]; claimed {
					continue
				}
				roleByHostname[hostname] = role
				handoffByHostname[hostname] = entry.handoff
			}
		}
	}
	return roleByHostname, handoffByHostname, nil
}
