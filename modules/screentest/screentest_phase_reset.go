// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/touchless"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
)

type phaseResetLookup struct {
	PipelineName string
	Phase        pipeline.PhaseType
}

func (sta *screentestActivities) resolvePhaseReset(ctx context.Context, args phaseResetLookup) (*pipeline.PipelinePhases, error) {
	specs, err := pipeline.ActivePipelineSpecs(ctx, sta.module.pool, args.PipelineName)
	if err != nil {
		return nil, err
	}
	if len(specs) == 0 {
		return nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("no active registered spec for pipeline %q", args.PipelineName), "InvalidArgument", nil)
	}
	resetTargets := pipeline.PipelinePhases{Scope: pipeline.PipelineScope{ScriptName: specs[0].ScriptName, EntrypointName: specs[0].EntrypointName}}
	for _, spec := range specs {
		phases, err := resetPhasesFromSpec(spec.Spec, args.Phase)
		if err != nil {
			return nil, temporal.NewNonRetryableApplicationError(err.Error(), "InvalidArgument", err)
		}
		if resetTargets.Phases != nil && !reflect.DeepEqual(resetTargets.Phases, phases) {
			return nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("active definitions of %q disagree on reset from phase %q", args.PipelineName, args.Phase), "InvalidArgument", nil)
		}
		resetTargets.Phases = phases
	}
	return &resetTargets, nil
}

func resetPhasesFromSpec(raw map[string]any, target pipeline.PhaseType) ([]pipeline.PhaseValidators, error) {
	chain, err := touchless.PipelinePhaseChain(raw)
	if err != nil {
		return nil, err
	}
	// Legacy suites read all evidence for a validator. Check the whole chain:
	// an alias before the reset target can share evidence with a later suite.
	type workflowKey struct{ script, workflow string }
	uses := make(map[workflowKey]touchless.SuiteWorkflow)
	phases := make([]pipeline.PhaseValidators, len(chain))
	start := -1
	for i, phase := range chain {
		if phase.Phase == target {
			start = i
		}
		part := &phases[i]
		part.Phase = phase.Phase
		for _, suite := range phase.Suites {
			workflow := createEntrypointName(suite.WorkflowName)
			key := workflowKey{suite.ScriptName, workflow}
			if prior, ok := uses[key]; ok && (prior.EvidencePhaseName == "" || suite.EvidencePhaseName == "") {
				return nil, fmt.Errorf("suites %q and %q share validator %s/%s with unscoped evidence", prior.Name, suite.Name, suite.ScriptName, workflow)
			}
			uses[key] = suite
			part.Validators = append(part.Validators, pipeline.Validator{ScriptName: suite.ScriptName, WorkflowName: workflow, SuiteName: suite.EvidencePhaseName})
		}
	}
	if start < 0 {
		return nil, fmt.Errorf("pipeline declares no phase %q", target)
	}
	// Active definitions can list the same validators in different orders.
	for _, phase := range phases[start:] {
		slices.SortFunc(phase.Validators, func(a, b pipeline.Validator) int {
			return cmp.Or(strings.Compare(a.ScriptName, b.ScriptName), strings.Compare(a.WorkflowName, b.WorkflowName), strings.Compare(a.SuiteName, b.SuiteName))
		})
	}
	return phases[start:], nil
}

// The general-purpose Slurm enumerator skips empty elements. An operator's
// explicit selection must either resolve in full or fail before any writes.
var emptyHostlistElement = regexp.MustCompile(`(^|,|\[)\s*(,|\]|$)`)

func (m *Module) resetDomainFromPhase(ctx workflow.Context, name, nodes, phase string) (map[string]any, error) {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(phase) == "" {
		return nil, fmt.Errorf("pipeline_name and phase are required")
	}
	if m.nodeRegistryProvider == nil || m.getHostnamesInDomainFn == nil {
		return nil, fmt.Errorf("node registry and topology providers are required")
	}
	if emptyHostlistElement.MatchString(nodes) {
		return nil, fmt.Errorf("nodes must be a nonempty Slurm hostlist without empty elements")
	}
	seq, err := slurmutil.EnumerateNodeList(nodes)
	if err != nil {
		return nil, fmt.Errorf("invalid nodes: %w", err)
	}
	// The first host bounds expansion by real domain membership, even for a
	// mistyped range with millions of hosts. Only explicit members become targets.
	var domain string
	var members map[string]bool
	selected := map[string]bool{}
	for host := range seq {
		if members == nil {
			res, domainErr := m.getHostnamesInDomainFn(ctx, getHostnamesInDomainArgs{Hostname: host, RequireDomainName: true}).Get(ctx)
			if domainErr != nil {
				return nil, fmt.Errorf("resolve domain for %q: %w", host, domainErr)
			}
			if res == nil || strings.TrimSpace(res.DomainName) == "" {
				return nil, fmt.Errorf("no topology domain for %q", host)
			}
			domain = res.DomainName
			members = make(map[string]bool, len(res.Hostnames))
			for _, member := range res.Hostnames {
				members[member] = true
			}
		}
		if !members[host] {
			return nil, fmt.Errorf("a phase reset allows only one domain, and host %q is outside domain %q", host, domain)
		}
		selected[host] = true
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("nodes selected no hosts")
	}
	hosts := slices.Sorted(maps.Keys(selected))
	// Some topology providers list a host in multiple domains. Verify the
	// canonical location of each selected host before writing.
	locations, err := m.NodeLocations(ctx, hosts)
	if err != nil {
		return nil, err
	}
	for _, host := range hosts {
		location, ok := locations[host]
		if !ok || location.DomainName == "" {
			return nil, fmt.Errorf("no topology domain for %q", host)
		}
		if location.DomainName != domain {
			return nil, fmt.Errorf("selection spans domains %q and %q (host %q), but a phase reset allows only one domain", domain, location.DomainName, host)
		}
	}
	ids, byID, missing, err := m.resolveResetTargets(ctx, hosts)
	if err != nil {
		return nil, err
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("hostnames missing from node registry: %v", missing)
	}
	if len(ids) != len(byID) {
		return nil, fmt.Errorf("selected hostnames resolve to duplicate node IDs")
	}
	slices.Sort(ids)
	resetTargets, err := m.resolvePhaseResetFn(ctx, phaseResetLookup{PipelineName: name, Phase: pipeline.PhaseType(phase)}).Get(ctx)
	if err != nil {
		return nil, err
	}
	at := workflow.Now(ctx).UTC().Truncate(time.Microsecond)
	_, err = m.resetDomainFromPhaseFn(ctx, pipeline.ResetDomainFromPhaseArgs{
		ResetTargets:            *resetTargets,
		DomainName:              domain,
		DatacenterNodeIDs:       ids,
		DatacenterNodeHostnames: byID,
		CreatedBy:               resolveResetCreatedBy(ctx),
		ResetAt:                 at,
	}).Get(ctx)
	if err != nil {
		return nil, err
	}
	phases := make([]string, len(resetTargets.Phases))
	for i, part := range resetTargets.Phases {
		phases[i] = string(part.Phase)
	}
	return map[string]any{
		"pipeline_name":   name,
		"domain_name":     domain,
		"reset_hostnames": hosts,
		"phases":          phases,
		"reset_at":        at.Format(time.RFC3339Nano),
	}, nil
}
