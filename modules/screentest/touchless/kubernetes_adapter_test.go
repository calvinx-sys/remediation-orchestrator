// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kubernetes"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

// The fake's call names, one per KubernetesAPI write
const (
	kubeCallAddTaint     = "add_taint"
	kubeCallSetLabels    = "set_labels"
	kubeCallRemoveLabels = "remove_labels"
	kubeCallRemoveTaint  = "remove_taint"
	kubeCallRequests     = "create_requests"
)

// kubeCall is one write as the fake received it
type kubeCall struct {
	method string
	// nodes is every node the call names, entries' nodes in entry order
	nodes []string
	// key, value and effect are a taint call's
	key, value, effect string
	// keys are a label removal's
	keys     []string
	entries  []kubernetes.BulkSetNodeLabelsEntry
	requests []kubernetes.MaintenanceRequest
}

// fakeKubernetesAPI models the module: one node list, and per-node writes
// that land unless failures names the node for that call or errs fails the
// whole call. A landed write changes the nodes, so a later read sees it. A
// maintenance request fails when failures names the request
type fakeKubernetesAPI struct {
	nodes    []kubernetes.NodeDetail
	listErr  error
	failures map[string]map[string]string
	errs     map[string]error
	// nilAnswers names the calls that answer no result and no error
	nilAnswers map[string]bool
	lists      int
	calls      []kubeCall
}

var _ KubernetesAPI = (*fakeKubernetesAPI)(nil)

func (f *fakeKubernetesAPI) ListNodeDetails(_ workflow.Context, labelKeys []string, labelSelector, taintKey string, pageSize int64) (*kubernetes.NodeDetailList, error) {
	f.lists++
	if f.listErr != nil {
		return nil, f.listErr
	}
	if !slices.Equal(labelKeys, []string{kubernetesRoleKey}) || labelSelector != "" || taintKey != "" || pageSize <= 0 {
		return nil, fmt.Errorf("fake: unexpected read keys %v, selector %q, taint key %q, page size %d", labelKeys, labelSelector, taintKey, pageSize)
	}
	// the module answers only the asked keys
	out := &kubernetes.NodeDetailList{Nodes: make([]*kubernetes.NodeDetail, len(f.nodes))}
	for i, node := range f.nodes {
		node.Labels = map[string]string{}
		for _, key := range labelKeys {
			if value, ok := f.nodes[i].Labels[key]; ok {
				node.Labels[key] = value
			}
		}
		node.Taints = slices.Clone(node.Taints)
		out.Nodes[i] = &node
	}
	return out, nil
}

// write records the call and applies change to every node it lands on
func (f *fakeKubernetesAPI) write(call kubeCall, change func(*kubernetes.NodeDetail)) (*kubernetes.BulkNodeMutationResult, error) {
	f.calls = append(f.calls, call)
	if err := f.errs[call.method]; err != nil {
		return nil, err
	}
	if f.nilAnswers[call.method] {
		return nil, nil
	}
	answer := &kubernetes.BulkNodeMutationResult{Failures: map[string]string{}}
	for _, name := range call.nodes {
		if cause, failed := f.failures[call.method][name]; failed {
			answer.Failures[name] = cause
			continue
		}
		if i := slices.IndexFunc(f.nodes, func(n kubernetes.NodeDetail) bool { return n.Name == name }); i >= 0 {
			change(&f.nodes[i])
		}
	}
	return answer, nil
}

func (f *fakeKubernetesAPI) BulkAddTaint(_ workflow.Context, nodes []string, key, value, effect string) (*kubernetes.BulkNodeMutationResult, error) {
	return f.write(kubeCall{method: kubeCallAddTaint, nodes: nodes, key: key, value: value, effect: effect}, func(n *kubernetes.NodeDetail) {
		n.Taints = append(withoutTaint(n.Taints, key), &kubernetes.Taint{Key: key, Value: value, Effect: effect})
	})
}

func (f *fakeKubernetesAPI) BulkSetNodeLabels(_ workflow.Context, entries []kubernetes.BulkSetNodeLabelsEntry) (*kubernetes.BulkNodeMutationResult, error) {
	var nodes []string
	labelsOf := map[string]map[string]string{}
	for _, entry := range entries {
		nodes = append(nodes, entry.Nodes...)
		for _, name := range entry.Nodes {
			labelsOf[name] = entry.Labels
		}
	}
	return f.write(kubeCall{method: kubeCallSetLabels, nodes: nodes, entries: entries}, func(n *kubernetes.NodeDetail) {
		labels := maps.Clone(n.Labels)
		if labels == nil {
			labels = map[string]string{}
		}
		maps.Copy(labels, labelsOf[n.Name])
		n.Labels = labels
	})
}

func (f *fakeKubernetesAPI) BulkRemoveNodeLabels(_ workflow.Context, nodes, keys []string) (*kubernetes.BulkNodeMutationResult, error) {
	return f.write(kubeCall{method: kubeCallRemoveLabels, nodes: nodes, keys: keys}, func(n *kubernetes.NodeDetail) {
		labels := maps.Clone(n.Labels)
		for _, key := range keys {
			delete(labels, key)
		}
		n.Labels = labels
	})
}

func (f *fakeKubernetesAPI) BulkRemoveTaint(_ workflow.Context, nodes []string, key string) (*kubernetes.BulkNodeMutationResult, error) {
	return f.write(kubeCall{method: kubeCallRemoveTaint, nodes: nodes, key: key}, func(n *kubernetes.NodeDetail) {
		n.Taints = withoutTaint(n.Taints, key)
	})
}

func (f *fakeKubernetesAPI) CreateMaintenanceRequests(_ workflow.Context, requests []kubernetes.MaintenanceRequest) (*kubernetes.BulkNodeMutationResult, error) {
	f.calls = append(f.calls, kubeCall{method: kubeCallRequests, requests: requests})
	if err := f.errs[kubeCallRequests]; err != nil {
		return nil, err
	}
	if f.nilAnswers[kubeCallRequests] {
		return nil, nil
	}
	answer := &kubernetes.BulkNodeMutationResult{Failures: map[string]string{}}
	for _, request := range requests {
		if cause, failed := f.failures[kubeCallRequests][request.Name]; failed {
			answer.Failures[request.Name] = cause
		}
	}
	return answer, nil
}

// listedKubernetesAPI answers its list as given, to hand the engine what the
// fake never builds
type listedKubernetesAPI struct {
	fakeKubernetesAPI
	list *kubernetes.NodeDetailList
}

func (l *listedKubernetesAPI) ListNodeDetails(workflow.Context, []string, string, string, int64) (*kubernetes.NodeDetailList, error) {
	return l.list, nil
}

// methods is the fake's calls by name, in order
func (f *fakeKubernetesAPI) methods() []string {
	out := make([]string, len(f.calls))
	for i, call := range f.calls {
		out[i] = call.method
	}
	return out
}

// node is the fake's current node of that name
func (f *fakeKubernetesAPI) node(name string) kubernetes.NodeDetail {
	i := slices.IndexFunc(f.nodes, func(n kubernetes.NodeDetail) bool { return n.Name == name })
	return f.nodes[i]
}

func withoutTaint(taints []*kubernetes.Taint, key string) []*kubernetes.Taint {
	return slices.DeleteFunc(slices.Clone(taints), func(t *kubernetes.Taint) bool { return t.Key == key })
}

// testKubeFenceKey stands in for a tenant's fence_taint_key
const testKubeFenceKey = "example.com/fence"

// kubeFenceTaint is the fence a move writes
var kubeFenceTaint = &kubernetes.Taint{Key: testKubeFenceKey, Effect: kubeTaintNoSchedule}

// kubeNode is a healthy 8-GPU node as a move leaves it in role value:
// labelled and fenced; in no role and unfenced when value is empty
func kubeNode(name, value string) kubernetes.NodeDetail {
	node := kubernetes.NodeDetail{Name: name, Ready: kubeConditionTrue, GPUCapacity: 8, GPUAllocatable: 8, Labels: map[string]string{}}
	if value != "" {
		node.Labels[kubernetesRoleKey] = value
		node.Taints = []*kubernetes.Taint{kubeFenceTaint}
	}
	return node
}

// labelOnlyNode carries the role label alone: a hand-in missing its fence
func labelOnlyNode(name, value string) kubernetes.NodeDetail {
	node := kubeNode(name, "")
	node.Labels[kubernetesRoleKey] = value
	return node
}

// staleFenceNode carries the fence and no role label, as a move interrupted
// between its fence and its labels leaves it
func staleFenceNode(name string) kubernetes.NodeDetail {
	node := kubeNode(name, "")
	node.Taints = []*kubernetes.Taint{kubeFenceTaint}
	return node
}

// The expected calls spell the keys out, so a changed key fails here
func addFenceCall(nodes ...string) kubeCall {
	return kubeCall{method: kubeCallAddTaint, nodes: nodes, key: "example.com/fence", effect: "NoSchedule"}
}

func setLabelsCall(entries ...kubernetes.BulkSetNodeLabelsEntry) kubeCall {
	var nodes []string
	for _, entry := range entries {
		nodes = append(nodes, entry.Nodes...)
	}
	return kubeCall{method: kubeCallSetLabels, nodes: nodes, entries: entries}
}

func removeLabelsCall(nodes ...string) kubeCall {
	return kubeCall{method: kubeCallRemoveLabels, nodes: nodes, keys: []string{"nro.dgxc.nvidia.com/role"}}
}

func liftFenceCall(nodes ...string) kubeCall {
	return kubeCall{method: kubeCallRemoveTaint, nodes: nodes, key: "example.com/fence"}
}

// kubeRequestInstant sits off UTC, so a start time that kept the clock's
// zone would show
var kubeRequestInstant = time.Date(2026, 1, 1, 1, 0, 0, 0, time.FixedZone("UTC+1", 3600))

// maintenanceCall is the request call for nodes at kubeRequestInstant
func maintenanceCall(nodes ...string) kubeCall {
	requests := make([]kubernetes.MaintenanceRequest, len(nodes))
	for i, name := range nodes {
		requests[i] = kubernetes.MaintenanceRequest{Name: "screentest-" + name + "-1767225600", HealthEvent: map[string]any{"nodeName": name}, StartTime: "2026-01-01T00:00:00Z"}
	}
	return kubeCall{method: kubeCallRequests, requests: requests}
}

// roleEntry is the label entry a move into the role bound to value writes
func roleEntry(value string, nodes ...string) kubernetes.BulkSetNodeLabelsEntry {
	return kubernetes.BulkSetNodeLabelsEntry{Nodes: nodes, Labels: map[string]string{"nro.dgxc.nvidia.com/role": value}}
}

func assertKubeCalls(t *testing.T, got, want []kubeCall) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %+v, want %+v", got, want)
	}
}

// kubeBoundBindings is a kubernetes spec's bindings: a testing role, a bound
// failure role, breakfix released by maintenance request, graduation released
// plainly, and one tolerated taint key
func kubeBoundBindings() pipelineBindings {
	return pipelineBindings{
		roleBindings:        map[string]string{"screening": "screening", "quarantine": "quarantine"},
		releaseRoles:        map[string]bool{"healthy": true, "breakfix": true},
		roleIntakePolicy:    map[string]IntakeState{"quarantine": IntakeNone, "healthy": IntakeNone, "breakfix": IntakeMaintenanceRequest},
		notificationChannel: "#pipeline-alerts",
		maxParallelTests:    defaultMaxParallelTests,
		platform: kubernetesBindings{
			roleByValue:        map[string]string{"screening": "screening", "quarantine": "quarantine"},
			fenceTaintKey:      testKubeFenceKey,
			toleratedTaintKeys: map[string]bool{"example.com/validator": true},
		},
	}
}

func testKubePlacement(api KubernetesAPI, eligibility EligibleNodesCapability) *kubePlacement {
	return kubePlacementWith(api, eligibility, kubeBoundBindings())
}

func kubePlacementWith(api KubernetesAPI, eligibility EligibleNodesCapability, bindings pipelineBindings) *kubePlacement {
	return newKubePlacement(newKubePopulation(api), eligibility, bindings, bindings.platform.(kubernetesBindings), &testClock{instant: kubeRequestInstant})
}

func assembleKube(t *testing.T, api KubernetesAPI, screentest *fakeScreentest) *Module {
	t.Helper()
	module, err := assembleKubernetesWrappedPipeline(ModuleConfig{Platform: PlatformKubernetes}, api, screentest, nil,
		newCounterMetrics(&fakeMetrics{}), fakeHistoryModule{}, func(pipelineBindings) (BCMCapability, error) { return AllClearBCM(), nil })
	if err != nil {
		t.Fatalf("assembleKubernetesWrappedPipeline: %v", err)
	}
	return module
}

// buildKubeDeps assembles the module and builds a kubernetes spec's tick deps
func buildKubeDeps(t *testing.T, api KubernetesAPI, screentest *fakeScreentest) Deps {
	t.Helper()
	spec, err := parseKubeSpec(kubeSpecDict())
	if err != nil {
		t.Fatalf("parsePipelineSpec: %v", err)
	}
	deps, err := assembleKube(t, api, screentest).build(spec, liveScope(t))
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return deps
}

// the registry's Kubernetes assembly refuses a platform module of any other
// type
func TestNewPipelineRefusesWrongKubernetesModule(t *testing.T) {
	t.Parallel()
	_, err := NewPipeline(ModuleConfig{Platform: PlatformKubernetes}, New(Deps{}), PlatformDeps{})
	if err == nil || !strings.Contains(err.Error(), "*kubernetes.Module") {
		t.Errorf("NewPipeline error = %v, want the wrong module type refused", err)
	}
	if module, err := (ModuleConfig{Platform: PlatformKubernetes}).PlatformModule(); err != nil || module != "kubernetes" {
		t.Errorf("PlatformModule = %q, %v, want the kubernetes module", module, err)
	}
}

func TestAssembleKubernetesWrappedPipelineRefusesWrongPlatform(t *testing.T) {
	t.Parallel()
	_, err := assembleKubernetesWrappedPipeline(ModuleConfig{Platform: PlatformSlurm}, &fakeKubernetesAPI{},
		&fakeScreentest{}, nil, nil, fakeHistoryModule{}, func(pipelineBindings) (BCMCapability, error) { return AllClearBCM(), nil })
	if err == nil || !strings.Contains(err.Error(), "wrapper set") {
		t.Errorf("error = %v, want the platform mismatch refused by name", err)
	}
}

func TestAssembledKubernetesBuildRefusesForeignBindings(t *testing.T) {
	t.Parallel()
	spec, err := parsePipelineSpec(releaseSpec(), PlatformSlurm)
	if err != nil {
		t.Fatalf("parsePipelineSpec: %v", err)
	}
	if _, err = assembleKube(t, &fakeKubernetesAPI{}, &fakeScreentest{}).build(spec, liveScope(t)); err == nil || !strings.Contains(err.Error(), "needs kubernetes bindings") {
		t.Errorf("build error = %v, want the foreign bindings refused by name", err)
	}
}

// the assembled build wires the placement and the classifier over one read
func TestAssembledKubernetesBuildSharesOneRead(t *testing.T) {
	t.Parallel()
	api := &fakeKubernetesAPI{nodes: []kubernetes.NodeDetail{kubeNode("n1", "screening"), kubeNode("n2", "screening")}}
	screentest := &fakeScreentest{eligibleFilter: "n[1-2]", locations: map[string]topology.NodeLocation{"n1": {DomainName: "d1"}, "n2": {DomainName: "d1"}}}
	deps := buildKubeDeps(t, api, screentest)
	read, err := deps.Placement.NodesInRoles(nil, []string{"screening"}, nil, placementFresh)
	if err != nil || !slices.Equal(read.byRole["screening"], []string{"n1", "n2"}) {
		t.Fatalf("NodesInRoles = %+v, %v, want both labeled nodes", read, err)
	}
	got, err := deps.Classifier.ClassifyNodes(nil, []string{"n1"}, groupingUnitDomain)
	if err != nil || got[0].Launchability != Launchable || got[0].Group != "d1" {
		t.Errorf("ClassifyNodes = %+v, %v, want n1 launchable in d1", got, err)
	}
	if api.lists != 1 {
		t.Errorf("lists = %d, want one read shared by placement and classification", api.lists)
	}
}

func TestKubePopulationReadsOncePerTick(t *testing.T) {
	t.Parallel()
	api := &fakeKubernetesAPI{nodes: []kubernetes.NodeDetail{kubeNode("a1", "screening"), kubeNode(" b1 ", "quarantine")}}
	population := newKubePopulation(api)
	if err := population.load(nil); err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := population.names(); !slices.Equal(got, []string{"a1", "b1"}) {
		t.Errorf("names = %v, want every listed node with its name trimmed", got)
	}
	if err := population.load(nil); err != nil || api.lists != 1 {
		t.Errorf("second load = %v with %d lists, want the tick's read reused", err, api.lists)
	}
}

func TestKubePopulationRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		api  KubernetesAPI
		want []string
	}{
		{"nameless node", &fakeKubernetesAPI{nodes: []kubernetes.NodeDetail{{Name: " "}}}, []string{"no name"}},
		{"nil list", &listedKubernetesAPI{}, []string{"no result", "producer bug"}},
		{"nil node", &listedKubernetesAPI{list: &kubernetes.NodeDetailList{Nodes: []*kubernetes.NodeDetail{nil}}}, []string{"nil node", "producer bug"}},
		{"nil taint", &fakeKubernetesAPI{nodes: []kubernetes.NodeDetail{{Name: "n1", Taints: []*kubernetes.Taint{nil}}}}, []string{"n1", "nil taint", "producer bug"}},
		{"list error", &fakeKubernetesAPI{listErr: errors.New("forbidden")}, []string{"list nodes", "forbidden"}},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := newKubePopulation(tc.api).load(nil)
			for _, want := range tc.want {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v, want it containing %s", err, want)
				}
			}
		})
	}
}
