// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The Kubernetes placement wrapper: role-addressed placement over node role
// labels
package touchless

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kubernetes"
)

type kubePlacement struct {
	population    *kubePopulation
	eligibleNodes EligibleNodesCapability
	bindings      pipelineBindings
	roleByValue   map[string]string
	fenceKey      string
	clock         ClockCapability
}

var _ PlacementCapability = (*kubePlacement)(nil)

func newKubePlacement(population *kubePopulation, eligibleNodes EligibleNodesCapability, bindings pipelineBindings, kubeBound kubernetesBindings,
	clock ClockCapability,
) *kubePlacement {
	return &kubePlacement{population: population, eligibleNodes: eligibleNodes, bindings: bindings, roleByValue: kubeBound.roleByValue, fenceKey: kubeBound.fenceTaintKey, clock: clock}
}

// NodesInRoles leaves a node whose value binds none of our roles out of both
// roles and unplaced, so it is never pulled. Freshness is moot: a move drops
// the tick's read
func (p *kubePlacement) NodesInRoles(ctx workflow.Context, roles []string, routed []string, _ placementFreshness) (placementRead, error) {
	if len(roles) == 0 {
		return placementRead{}, fmt.Errorf("no roles requested; refusing an empty scope")
	}
	requested := make(map[string]bool, len(roles))
	for _, role := range roles {
		if _, _, err := p.bindings.delivery(role); err != nil {
			return placementRead{}, err
		}
		requested[role] = true
	}
	read := placementRead{byRole: make(map[string][]string, len(roles)), unplaced: unplacedNodes{nodes: map[string]bool{}}}
	scope, err := p.eligibleNodes.EligibleNodes(ctx)
	if err != nil {
		return placementRead{}, err
	}
	if scope.kind == eligibleNone {
		// a pipeline nobody scoped must not read the cluster
		return read, nil
	}
	if err = p.population.load(ctx); err != nil {
		return placementRead{}, err
	}
	named, err := scope.matcher()
	if err != nil {
		return placementRead{}, err
	}
	isRouted := make(map[string]bool, len(routed))
	for _, hostname := range routed {
		isRouted[hostname] = true
	}
	for _, name := range p.population.names() {
		if !named(name) {
			continue
		}
		value, labeled := p.population.byName[name].Labels[kubernetesRoleKey]
		if !labeled {
			if isRouted[name] {
				read.unplaced.nodes[name] = true
			}
			continue
		}
		if role := p.roleByValue[value]; requested[role] {
			read.byRole[role] = append(read.byRole[role], name)
		}
	}
	return read, nil
}

// QuiesceNodes is a no-op: the fence a move writes already keeps other pods
// off
func (p *kubePlacement) QuiesceNodes(_ workflow.Context, hostnames []string, _ string) (placementOutcome, error) {
	return placementOutcome{Succeeded: slices.Clone(hostnames)}, nil
}

// ResumeNodes is a no-op for the same reason
func (p *kubePlacement) ResumeNodes(_ workflow.Context, hostnames []string) (placementOutcome, error) {
	return placementOutcome{Succeeded: slices.Clone(hostnames)}, nil
}

// EngineQuiescedNodes reports nothing: the pipeline never quiesces here
func (p *kubePlacement) EngineQuiescedNodes(_ workflow.Context, _ []string) (map[string]string, error) {
	return nil, nil
}

type kubeGroupMove struct {
	index int
	nodes []string
	// value is empty for a release
	value   string
	release bool
	// handOff comes from a maintenance_request intake: a release alone tells
	// breakfix nothing, so the request is what hands the node over
	handOff bool
}

// MoveGroups puts labels on after the fence and takes them off before it, so
// a crash leaves a node fenced and unlabelled, never labelled and open; an
// operator lifts that stale fence
func (p *kubePlacement) MoveGroups(ctx workflow.Context, requests []moveRequest) []moveResult {
	results := make([]moveResult, len(requests))
	var resolved []kubeGroupMove
	for i, request := range requests {
		value, release, err := p.bindings.delivery(request.ToRole)
		if err != nil {
			results[i].Err = err
			continue
		}
		nodes := slices.Compact(slices.Sorted(slices.Values(request.Hostnames)))
		if len(nodes) > 0 {
			handOff := release && p.bindings.roleIntakePolicy[request.ToRole] == IntakeMaintenanceRequest
			resolved = append(resolved, kubeGroupMove{index: i, nodes: nodes, value: value, release: release, handOff: handOff})
		}
	}
	if len(resolved) == 0 {
		return results
	}
	if err := p.population.load(ctx); err != nil {
		for _, move := range resolved {
			results[move.index].Err = err
		}
		return results
	}
	var moves []kubeGroupMove
	var unfenced, released, handedOff []string
	entering := map[string][]string{}
	for _, move := range resolved {
		if outcome := p.missing(move.nodes); len(outcome.Missing) > 0 {
			results[move.index].Outcome = outcome
			continue
		}
		moves = append(moves, move)
		if move.release {
			released = append(released, move.nodes...)
			if move.handOff {
				handedOff = append(handedOff, move.nodes...)
			}
			continue
		}
		entering[move.value] = append(entering[move.value], move.nodes...)
		for _, name := range move.nodes {
			if !kubeHasFenceTaint(p.population.byName[name], p.fenceKey) {
				unfenced = append(unfenced, name)
			}
		}
	}
	if len(moves) == 0 {
		return results
	}
	failed := map[string]string{}
	api := p.population.api
	if unfenced = slices.Compact(slices.Sorted(slices.Values(unfenced))); len(unfenced) > 0 {
		answer, err := api.BulkAddTaint(ctx, unfenced, p.fenceKey, "", kubeTaintNoSchedule)
		recordKubeFailures(failed, unfenced, answer, err, "add fence taint")
	}
	// one entry per value, each node once: the module fails the whole call
	// for a node named twice
	var entries []kubernetes.BulkSetNodeLabelsEntry
	var labelled []string
	for _, value := range slices.Sorted(maps.Keys(entering)) {
		nodes := withoutKubeFailures(slices.Compact(slices.Sorted(slices.Values(entering[value]))), failed)
		if len(nodes) > 0 {
			entries = append(entries, kubernetes.BulkSetNodeLabelsEntry{Nodes: nodes, Labels: map[string]string{kubernetesRoleKey: value}})
			labelled = append(labelled, nodes...)
		}
	}
	if len(entries) > 0 {
		answer, err := api.BulkSetNodeLabels(ctx, entries)
		recordKubeFailures(failed, labelled, answer, err, "set role label")
	}
	if released = slices.Compact(slices.Sorted(slices.Values(released))); len(released) > 0 {
		answer, err := api.BulkRemoveNodeLabels(ctx, released, []string{kubernetesRoleKey})
		recordKubeFailures(failed, released, answer, err, "remove role label")
		if unlabelled := withoutKubeFailures(released, failed); len(unlabelled) > 0 {
			answer, err = api.BulkRemoveTaint(ctx, unlabelled, p.fenceKey)
			recordKubeFailures(failed, unlabelled, answer, err, "remove fence taint")
		}
	}
	if handedOff = withoutKubeFailures(slices.Compact(slices.Sorted(slices.Values(handedOff))), failed); len(handedOff) > 0 {
		p.requestMaintenance(ctx, handedOff, failed)
	}
	// even a failed call may have written some nodes
	p.population.forget()
	for _, move := range moves {
		outcome := placementOutcome{Reasons: map[string]string{}}
		for _, name := range move.nodes {
			if cause, nodeFailed := failed[name]; nodeFailed {
				outcome.Rejected = append(outcome.Rejected, name)
				outcome.Reasons[name] = cause
			} else {
				outcome.Succeeded = append(outcome.Succeeded, name)
			}
		}
		results[move.index].Outcome = outcome
	}
	return results
}

// requestMaintenance goes after the release so the pipeline's writes never
// race NVSentinel's isolation of the node. A failed request leaves its node
// released and fails its move; nothing retries it
func (p *kubePlacement) requestMaintenance(ctx workflow.Context, nodes []string, failed map[string]string) {
	// node names differ within a call and ticks are at least a minute apart,
	// so the second makes each name unique
	requestedAt := p.clock.Now(ctx).Unix()
	startTime := time.Unix(requestedAt, 0).UTC().Format(time.RFC3339)
	requests := make([]kubernetes.MaintenanceRequest, len(nodes))
	for i, name := range nodes {
		requests[i] = kubernetes.MaintenanceRequest{
			Name: fmt.Sprintf("screentest-%s-%d", name, requestedAt),
			// TODO: take the event's shape from the NVSentinel owners
			HealthEvent: map[string]any{"nodeName": name},
			StartTime:   startTime,
		}
	}
	failures, err := kubeFailures(p.population.api.CreateMaintenanceRequests(ctx, requests))
	for i, name := range nodes {
		var cause string
		switch requestCause, requestFailed := failures[requests[i].Name]; {
		case err != nil:
			cause = err.Error()
		case requestFailed:
			cause = requestCause
		default:
			continue
		}
		failed[name] = fmt.Sprintf("MaintenanceRequest failed after release of %s: %s", name, cause)
	}
}

// recordKubeFailures fails every node of a call that errored, since it can
// vouch for none
func recordKubeFailures(failed map[string]string, sent []string, answer *kubernetes.BulkNodeMutationResult, err error, step string) {
	failures, err := kubeFailures(answer, err)
	for _, name := range sent {
		switch cause, nodeFailed := failures[name]; {
		case err != nil:
			failed[name] = fmt.Sprintf("%s: %v", step, err)
		case nodeFailed:
			failed[name] = fmt.Sprintf("%s: %s", step, cause)
		}
	}
}

func withoutKubeFailures(nodes []string, failed map[string]string) []string {
	return slices.DeleteFunc(slices.Clone(nodes), func(name string) bool {
		_, nodeFailed := failed[name]
		return nodeFailed
	})
}

func (p *kubePlacement) missing(nodes []string) placementOutcome {
	outcome := placementOutcome{Reasons: map[string]string{}}
	for _, name := range nodes {
		if _, found := p.population.byName[name]; !found {
			outcome.Missing = append(outcome.Missing, name)
			outcome.Reasons[name] = "not in the last node read"
		}
	}
	return outcome
}

// VerifyRoleContract checks the live fact spec load cannot see: the nodes
// are listable
func (p *kubePlacement) VerifyRoleContract(ctx workflow.Context, roles []string) error {
	for _, role := range roles {
		if _, _, err := p.bindings.delivery(role); err != nil {
			return err
		}
	}
	return p.population.load(ctx)
}
