// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The Kubernetes protocol boundary: the node contract the wrappers speak and
// the module surface they perform against
//
// kubernetes_-prefixed files are this package's Kubernetes-specific code
package touchless

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kubernetes"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// kubernetesRoleKey is fixed, never per spec: operators write it by hand to
// hand a node in
const kubernetesRoleKey = "nro.dgxc.nvidia.com/role"

// Taint effects that keep pods off a node
const (
	kubeTaintNoSchedule = "NoSchedule"
	kubeTaintNoExecute  = "NoExecute"
)

// kubeConditionTrue is the Ready condition status of a Ready node; any other
// status, or none, is not Ready
const kubeConditionTrue = "True"

// kubeNodeListPageSize mirrors the module's default page, since the read
// pages through every node whatever the size
const kubeNodeListPageSize int64 = 500

// KubernetesAPI is the slice of the Kubernetes module the wrappers perform
// against. Writes are per node with no rollback; an error fails the call for
// every node. Exported so a simulator can implement it
type KubernetesAPI interface {
	// ListNodeDetails filters by labelSelector and by a taint under taintKey,
	// an empty filter matching every node, pages through all of them and
	// answers only labelKeys
	ListNodeDetails(ctx workflow.Context, labelKeys []string, labelSelector, taintKey string, pageSize int64) (*kubernetes.NodeDetailList, error)
	// BulkAddTaint replaces any taint under the same key
	BulkAddTaint(ctx workflow.Context, nodes []string, key, value, effect string) (*kubernetes.BulkNodeMutationResult, error)
	// BulkSetNodeLabels refuses the whole call for a node named more than
	// once, within an entry or across entries
	BulkSetNodeLabels(ctx workflow.Context, entries []kubernetes.BulkSetNodeLabelsEntry) (*kubernetes.BulkNodeMutationResult, error)
	// BulkRemoveNodeLabels removes the keys from each node
	BulkRemoveNodeLabels(ctx workflow.Context, nodes, keys []string) (*kubernetes.BulkNodeMutationResult, error)
	// BulkRemoveTaint removes every taint under key from each node
	BulkRemoveTaint(ctx workflow.Context, nodes []string, key string) (*kubernetes.BulkNodeMutationResult, error)
	// CreateMaintenanceRequests files each request on its own, keying Failures
	// by request name; a request absent from Failures was filed
	CreateMaintenanceRequests(ctx workflow.Context, requests []kubernetes.MaintenanceRequest) (*kubernetes.BulkNodeMutationResult, error)
}

// drift between the module and the interface fails the build, not a tenant
var _ KubernetesAPI = (*kubernetes.Module)(nil)

// kubeFailures reads a write's per-node failures; a nil result with no error
// is a producer bug, refused rather than read as every node written
func kubeFailures(answer *kubernetes.BulkNodeMutationResult, err error) (map[string]string, error) {
	if err != nil {
		return nil, err
	}
	if answer == nil {
		return nil, errors.New("the kubernetes module answered a write with no result; refusing a producer bug")
	}
	return answer.Failures, nil
}

// assembleKubernetes is the Kubernetes registry entry's assembly
func assembleKubernetes(cfg ModuleConfig, platformMod scriptrt.Module, deps PlatformDeps) (*Module, error) {
	kubeMod, ok := platformMod.(*kubernetes.Module)
	if !ok {
		return nil, fmt.Errorf("platform %s needs a *kubernetes.Module, got %T", PlatformKubernetes, platformMod)
	}
	return assembleKubernetesWrappedPipeline(cfg, kubeMod, deps.ScreenTest,
		deps.Registry, newCounterMetrics(deps.Metrics), deps.History, deps.ResolveBCM)
}

// assembleKubernetesWrappedPipeline builds the population per tick, so its
// read never outlives the tick
func assembleKubernetesWrappedPipeline(cfg ModuleConfig, api KubernetesAPI, screentestMod screentestModule,
	registryMod noderegistryModule, metrics MetricsCapability, historyMod historyModule,
	resolveBCM func(pipelineBindings) (BCMCapability, error),
) (*Module, error) {
	if cfg.Platform != PlatformKubernetes {
		return nil, fmt.Errorf("config selects platform %q; this assembly wires the %s wrapper set", cfg.Platform, PlatformKubernetes)
	}
	return &Module{platform: PlatformKubernetes, build: func(spec *pipelineSpec, scope pipeline.ResolvedScope) (Deps, error) {
		bindings := spec.bindings
		bcmHealth, err := resolveBCM(bindings)
		if err != nil {
			return Deps{}, err
		}
		kubeBound, ok := bindings.platform.(kubernetesBindings)
		if !ok {
			return Deps{}, fmt.Errorf("kubernetes assembly needs kubernetes bindings, got %T; refusing a producer bug", bindings.platform)
		}
		testingRoles := map[string]bool{}
		for _, name := range slices.Sorted(maps.Keys(spec.roles)) {
			if spec.roles[name].class == roleClassTesting {
				testingRoles[name] = true
			}
		}
		eligibility := newPipelineEligibility(screentestMod, scope)
		population := newKubePopulation(api)
		placement := newKubePlacement(population, eligibility, bindings, kubeBound, workflowClock{})
		classifier := newKubeClassifier(population, screentestMod, kubeBound, testingRoles)
		return Deps{
			Placement:      placement,
			Eligibility:    eligibility,
			Classifier:     classifier,
			Registry:       newRegistryLookup(registryMod),
			ScreenTest:     newScreentestLauncher(screentestMod, bindings),
			Recorder:       newPipelineRecorder(screentestMod, bindings),
			Notifier:       newPipelineNotifier(screentestMod, bindings),
			Metrics:        metrics,
			Evidence:       newPipelineEvidence(screentestMod, historyMod, classifier.locate),
			Locks:          newScreentestLocks(screentestMod),
			BCM:            bcmHealth,
			Fitness:        newSharedStoreFitness(screentestMod),
			OperatorInputs: newPipelineOperatorInputs(screentestMod),
			Printer:        activityPrinter{},
			Clock:          workflowClock{},
		}, nil
	}}, nil
}

// kubePopulation is the tick's shared read, so placement and classification
// cannot disagree about a node
type kubePopulation struct {
	api KubernetesAPI

	// byName is nil until read, and again after a write
	byName map[string]kubernetes.NodeDetail
}

func newKubePopulation(api KubernetesAPI) *kubePopulation {
	return &kubePopulation{api: api}
}

// load lists unfiltered: NodesInRoles must see unlabelled routed nodes, since
// a return comes back unlabelled, and the classifier reads taints
func (p *kubePopulation) load(ctx workflow.Context) error {
	if p.byName != nil {
		return nil
	}
	list, err := p.api.ListNodeDetails(ctx, []string{kubernetesRoleKey}, "", "", kubeNodeListPageSize)
	if err != nil {
		return fmt.Errorf("list nodes: %w", err)
	}
	if list == nil {
		return errors.New("the kubernetes module answered the node list with no result; refusing a producer bug")
	}
	byName := make(map[string]kubernetes.NodeDetail, len(list.Nodes))
	for _, node := range list.Nodes {
		if node == nil {
			return errors.New("the kubernetes module listed a nil node; refusing a producer bug")
		}
		name := strings.TrimSpace(node.Name)
		if name == "" {
			return fmt.Errorf("the kubernetes module listed a node with no name; refusing a producer bug")
		}
		if slices.Contains(node.Taints, nil) {
			return fmt.Errorf("the kubernetes module listed node %s with a nil taint; refusing a producer bug", name)
		}
		read := *node
		read.Name = name
		byName[name] = read
	}
	p.byName = byName
	return nil
}

// forget runs after a write, so no reader judges a node by its old role or
// fence
func (p *kubePopulation) forget() {
	p.byName = nil
}

func (p *kubePopulation) names() []string {
	return slices.Sorted(maps.Keys(p.byName))
}
