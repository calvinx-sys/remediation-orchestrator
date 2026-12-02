// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// These tests run local shell commands rather than a Temporal test environment:
// the snippet's escaping is only observable once a real shell consumes it.

package runbooks

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

// noExtendedResults stands for a harness that died before writing its report.
const noExtendedResults = "<no file>"

// mnstResultsJSONFor renders a result wrapper for a command exiting with
// exitCode, after the harness wrote extended ("{}" when empty, no file for
// noExtendedResults), and returns the contents of the results.json it writes.
//
// It runs the production ToArgs escaper, then re-parses its output as a
// double-quoted shell word, which is what consumes the backslashes. A change to
// ToArgs' escaping fails this test. The re-parse only stands in for delivery,
// so nothing here pins the ssh path itself.
func mnstResultsJSONFor(t *testing.T, wrapper, exitCode, extended string) string {
	t.Helper()

	dir := t.TempDir()
	resultsPath := filepath.Join(dir, "results.json")
	extendedPath := filepath.Join(dir, "extended_results.json")
	if extended == "" {
		extended = "{}"
	}
	if extended != noExtendedResults {
		if err := os.WriteFile(extendedPath, []byte(extended), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	snippet := strings.ReplaceAll(wrapper, "/logs/extended_results.json", `"`+extendedPath+`"`)
	if wrapper == mnstResultsFromExtended && snippet == wrapper {
		t.Fatal("extended results path substitution did not fire; the constant's path changed")
	}
	withExtended := snippet
	snippet = strings.ReplaceAll(snippet, "/logs/results.json", `"`+resultsPath+`"`)
	if snippet == withExtended {
		t.Fatal("results path substitution did not fire; the constant's path changed")
	}

	opts := WfrunOptions{Command: "(exit " + exitCode + ")" + snippet}
	var commandArg string
	for _, a := range opts.ToArgs() {
		if strings.HasPrefix(a, "-command=") {
			commandArg = strings.TrimPrefix(a, "-command=")
		}
	}
	if commandArg == "" {
		t.Fatal("ToArgs produced no -command= argument")
	}

	delivered, err := exec.Command("bash", "-c", "printf %s "+commandArg).Output()
	if err != nil {
		t.Fatalf("unquoting the -command argument failed: %v", err)
	}

	// Production runs bash at both layers — `bash -s` on the host, `bash -c` in
	// the container — so use bash, not sh, here.
	out, rerr := exec.Command("bash", "-c", string(delivered)).CombinedOutput()
	// The exit status is part of the contract: a caller that only reads
	// results.json cannot tell a failed run from a failed snippet.
	if got := exitStatus(t, rerr); got != exitCode {
		t.Errorf("snippet exited %s, want %s (output: %s)", got, exitCode, out)
	}

	got, err := os.ReadFile(resultsPath)
	if err != nil {
		t.Fatalf("snippet wrote no results file: %v", err)
	}
	return strings.TrimSpace(string(got))
}

// exitStatus reports the status a snippet exited with, as a decimal string so it
// compares directly against the seeded code.
func exitStatus(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		return "0"
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("snippet failed without an exit status: %v", err)
	}
	return strconv.Itoa(exitErr.ExitCode())
}

// TestMNSTResultsFromExtendedReportsExitCode pins the numeric exit code into
// results.json and its propagation out of the snippet.
func TestMNSTResultsFromExtendedReportsExitCode(t *testing.T) {
	t.Parallel()

	// Shaped as the harness writes it: one line of JSON, so srun's newlines are
	// the two characters \n.
	const busy = `{"test_suites": [{"raw_data": {"stdout": "", "stderr": "srun: Required node not available (down, drained or reserved)\nsrun: job 1523797 queued and waiting for resources\nsrun: error: Unable to allocate resources: Requested nodes are busy\n", "return code": 1}}]}`
	const missedLimit = `{"test_suites": [{"raw_data": {"stdout": "oop_busbw 590 below 600", "stderr": "", "return code": 1}}]}`

	tests := []struct {
		name     string
		exitCode string
		extended string
		want     string
	}{
		{
			name:     "failure carries the numeric exit code",
			exitCode: "137",
			want:     `{"result":"FAIL","category":"SCREEN_TEST","message":"MNST exit code 137"}`,
		},
		{
			name:     "an srun that never got the nodes carries Slurm's reason",
			exitCode: "1",
			extended: busy,
			want:     `{"result":"FAIL","category":"SCREEN_TEST","message":"MNST exit code 1: Unable to allocate resources: Requested nodes are busy"}`,
		},
		{
			name:     "a test that ran and missed its limit keeps the bare exit code",
			exitCode: "1",
			extended: missedLimit,
			want:     `{"result":"FAIL","category":"SCREEN_TEST","message":"MNST exit code 1"}`,
		},
		{
			name:     "a report that cannot be read is named, not taken for no error",
			exitCode: "1",
			extended: noExtendedResults,
			want:     `{"result":"FAIL","category":"SCREEN_TEST","message":"MNST exit code 1 (extended results unreadable, grep exit 2)"}`,
		},
		{
			name:     "a pass stays a pass when one suite waited on srun",
			exitCode: "0",
			extended: busy,
			want:     `{"result":"PASS","category":"SCREEN_TEST","message":""}`,
		},
		{
			// A second, different code is what separates "expands the variable"
			// from "hard-codes a plausible number". One failure row alone passes
			// against a constant that always writes 137.
			name:     "a second failure carries its own exit code",
			exitCode: "42",
			want:     `{"result":"FAIL","category":"SCREEN_TEST","message":"MNST exit code 42"}`,
		},
		{
			name:     "exit code 3 remains a generic failure outside iperf",
			exitCode: "3",
			want:     `{"result":"FAIL","category":"SCREEN_TEST","message":"MNST exit code 3"}`,
		},
		{
			name:     "success keeps an empty message",
			exitCode: "0",
			want:     `{"result":"PASS","category":"SCREEN_TEST","message":""}`,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := mnstResultsJSONFor(t, mnstResultsFromExtended, tt.exitCode, tt.extended); got != tt.want {
				t.Errorf("results.json =\n  %s\nwant\n  %s", got, tt.want)
			}

			iperfWant := fmt.Sprintf(`{"result":"FAIL","category":"SCREEN_TEST","message":"MNST exit code %s"}`, tt.exitCode)
			switch tt.exitCode {
			case "0":
				iperfWant = `{"result":"PASS","category":"SCREEN_TEST","message":""}`
			case "3":
				iperfWant = `{"result":"FAIL","category":"SCREEN_TEST","message":"MNST SSH host key not trusted (exit code 3)"}`
			}
			if got := mnstResultsJSONFor(t, mnstIperfResultsFromExtended, tt.exitCode, tt.extended); got != iperfWant {
				t.Errorf("iperf results.json =\n  %s\nwant\n  %s", got, iperfWant)
			}
		})
	}
}

func TestMNSTOrchestratorSelection(t *testing.T) {
	first := &noderegistry.DatacenterNode{DatacenterNodeID: "first", Hostname: "first", ClusterID: "cluster", Tags: []string{"management-host"}}
	second := &noderegistry.DatacenterNode{DatacenterNodeID: "second", Hostname: "second", ClusterID: "cluster", Tags: []string{"management-host"}}
	current := &noderegistry.DatacenterNode{Hostname: "fallback", ClusterID: "cluster"}
	first.Sync.Status, second.Sync.Status, current.Sync.Status = noderegistry.SyncStatusCurrent, noderegistry.SyncStatusCurrent, noderegistry.SyncStatusCurrent
	cause := errors.New("lookup failure")
	for _, mode := range []string{"first listed", "fallback", "list error", "fallback error", "stale fallback"} {
		t.Run(mode, func(t *testing.T) {
			registry := &noderegistry.MockNodeRegistry{Nodes: []*noderegistry.DatacenterNode{current}}
			switch mode {
			case "first listed":
				registry.Nodes = []*noderegistry.DatacenterNode{first, second}
			case "list error":
				registry.ListNodesWithFiltersErr = cause
			case "fallback error":
				registry.GetNodeByHostnameErr = cause
			case "stale fallback":
				registry.Nodes = []*noderegistry.DatacenterNode{{Hostname: "fallback", ClusterID: "cluster"}}
			}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				got, err := getOrchestratorNode(ctx, &Module{nodeRegistry: registry}, "cluster", "fallback")
				if mode == "first listed" {
					if got != first || err != nil {
						t.Errorf("first=%+v err=%v", got, err)
					}
				} else if mode == "fallback" {
					if got != current || err != nil {
						t.Errorf("fallback=%+v err=%v", got, err)
					}
				} else if err == nil || got != nil {
					t.Errorf("selection=%+v err=%v", got, err)
				}
				if strings.HasSuffix(mode, "error") && !errors.Is(err, cause) {
					t.Errorf("lost cause: %v", err)
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestMNSTDeployImageCommandOrder(t *testing.T) {
	hosts := []*noderegistry.DatacenterNode{{DatacenterNodeID: "node-b"}, {DatacenterNodeID: "node-a"}}
	cause := errors.New("command failure")
	for _, failAt := range []int{-1, 0, 1, 2, 3} {
		t.Run(fmt.Sprintf("failure_at_%d", failAt), func(t *testing.T) {
			var calls []command.ExecuteCommandArgs
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			var path string
			var gotErr error
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				m := &Module{registryCredentialsTemplate: "operator-template", command: &mockCommandModule{executeCommandFunc: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
					calls = append(calls, a)
					if len(calls)-1 == failAt {
						return nil, cause
					}
					return &command.ExecuteCommandResult{}, nil
				}}}
				path, gotErr = deployImageSqfs(ctx, m, hosts, "docker://registry.example.test/sample/image:tag")
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			var want []command.ExecuteCommandArgs
			for _, n := range hosts {
				want = append(want,
					command.ExecuteCommandArgs{NodeID: n.DatacenterNodeID, Command: `mkdir -p /tmp/breakfix-image-sqfs &&install --mode=600 <(printf "operator-template") /tmp/breakfix-image-sqfs/.credentials`, Environment: map[string]string{"ARTIFACTORY_TOKEN": "{secret:RUNBOOKS_ARTIFACTORY_TOKEN}", "NVCR_TOKEN": "{secret:RUNBOOKS_NVCR_TOKEN}"}, Timeout: time.Minute},
					command.ExecuteCommandArgs{NodeID: n.DatacenterNodeID, Environment: map[string]string{"ENROOT_CONFIG_PATH": "/tmp/breakfix-image-sqfs"}, Command: "rm -f /tmp/breakfix-image-sqfs/image:tag.sqfs &&enroot import --output /tmp/breakfix-image-sqfs/image:tag.sqfs docker://registry.example.test/sample/image:tag", Timeout: 15 * time.Minute})
			}
			if failAt >= 0 {
				want = want[:failAt+1]
				if !errors.Is(gotErr, cause) || path != "" {
					t.Errorf("path=%q err=%v", path, gotErr)
				}
			} else if gotErr != nil || path != "/tmp/breakfix-image-sqfs/image:tag.sqfs" {
				t.Errorf("path=%q err=%v", path, gotErr)
			}
			if !reflect.DeepEqual(calls, want) {
				t.Errorf("commands=%+v want=%+v", calls, want)
			}
		})
	}
}

func TestMNSTScheduledOrdering(t *testing.T) {
	for _, suiteName := range []string{"NVLink", "Megatron"} {
		for _, mode := range []string{"success", "invalid timeout", "invalid hostname", "config failure", "workload failure", "workload cancellation", "logging failure"} {
			t.Run(suiteName+"/"+mode, func(t *testing.T) {
				env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
				var trace []string
				cause := errors.New("synthetic failure")
				expected := report.NewReport(report.Report{Result: "PASS"})
				var got *report.Report
				var gotErr error
				node := &noderegistry.DatacenterNode{DatacenterNodeID: "control", Hostname: "control", ClusterID: "cluster", Tags: []string{"management-host"}}
				node.Sync.Status = noderegistry.SyncStatusCurrent
				hosts := []*noderegistry.DatacenterNode{{DatacenterNodeID: "b", Hostname: "b"}, {DatacenterNodeID: "a", Hostname: "a"}}
				if mode == "invalid hostname" {
					hosts[1].Hostname = `a"$(id)'`
				}
				env.ExecuteWorkflow(func(ctx workflow.Context) error {
					ctx, cancel := workflow.WithCancel(ctx)
					defer cancel()
					m := &Module{mnstConfig: &MNSTConfig{}, nodeRegistry: &noderegistry.MockNodeRegistry{Nodes: []*noderegistry.DatacenterNode{node}}}
					m.command = &mockCommandModule{executeCommandFunc: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
						if a.Command == "echo $SLURM_CONF" {
							trace = append(trace, "config")
							if a.NodeID != "control" || a.Timeout != time.Minute {
								t.Errorf("config command=%+v", a)
							}
							if mode == "config failure" {
								return nil, cause
							}
							return &command.ExecuteCommandResult{Stdout: " /operator/slurm.conf\n"}, nil
						}
						message := "Start"
						if strings.Contains(a.Command, "Test End") {
							message = "End"
						}
						want := fmt.Sprintf(`echo "Maestro %s \| MNST | %s Test %s" |systemd-cat --priority=info`, workflow.GetInfo(ctx).WorkflowExecution.RunID, suiteName, message)
						if a.Command != want || a.Timeout != 15*time.Second {
							t.Errorf("logging=%+v want=%q", a, want)
						}
						trace = append(trace, message+":"+a.NodeID)
						if mode == "logging failure" {
							return nil, cause
						}
						return &command.ExecuteCommandResult{}, nil
					}}
					m.wfrunExecImpl = func(_ workflow.Context, _ *Module, a *wfrunExecArgs) (*wfrunExecResult, error) {
						trace = append(trace, "run")
						if a.nodeID != "control" || a.options.Timeout != 2*time.Minute || !strings.Contains(a.options.Command, "SLURM_CONF=/operator/slurm.conf") || !strings.Contains(a.options.Command, "--nodes='b,a'") || !strings.HasSuffix(a.options.Command, mnstResultsFromExtended) {
							t.Errorf("run=%+v", a)
						}
						if mode == "workload cancellation" {
							cancel()
							return &wfrunExecResult{resultsReport: expected}, temporal.NewCanceledError("synthetic cancellation")
						}
						if mode == "workload failure" {
							return &wfrunExecResult{resultsReport: expected}, cause
						}
						return &wfrunExecResult{resultsReport: expected}, nil
					}
					timeout := "2m"
					if mode == "invalid timeout" {
						timeout = "invalid"
					}
					if suiteName == "NVLink" {
						got, gotErr = MNSTNVLinkTestImpl(ctx, m, &MNSTNVLinkArgs{ClusterConfig: &ClusterConfig{ClusterID: "cluster"}, Hosts: hosts}, &MNSTNVLinkConfig{WfrunTimeout: timeout})
					} else {
						got, gotErr = MNSTMegatronTestImpl(ctx, m, &MNSTMegatronArgs{ClusterConfig: &ClusterConfig{ClusterID: "cluster"}, Hosts: hosts}, &MNSTMegatronConfig{WfrunTimeout: timeout})
					}
					return nil
				})
				if err := env.GetWorkflowError(); err != nil {
					t.Fatal(err)
				}
				want := []string{"config", "Start:control", "Start:b", "Start:a", "run", "End:control", "End:b", "End:a"}
				switch mode {
				case "invalid timeout", "invalid hostname":
					want = nil
				case "config failure":
					want = want[:1]
				case "logging failure":
					want = []string{"config", "Start:control", "Start:b", "run", "End:control", "End:b"}
				}
				if !reflect.DeepEqual(trace, want) {
					t.Errorf("trace=%v want=%v", trace, want)
				}
				if mode == "success" || mode == "logging failure" {
					if got != expected || gotErr != nil {
						t.Errorf("result=%v err=%v", got, gotErr)
					}
				} else if got != nil || gotErr == nil {
					t.Errorf("result=%v err=%v", got, gotErr)
				}
				if mode == "workload cancellation" && !temporal.IsCanceledError(gotErr) {
					t.Errorf("cancellation=%v", gotErr)
				}
				if (mode == "workload failure" || mode == "config failure") && !errors.Is(gotErr, cause) {
					t.Errorf("lost cause=%v", gotErr)
				}
				if mode == "invalid hostname" && (gotErr == nil || !strings.Contains(gotErr.Error(), "failed to build MNST node list: node a has invalid hostname")) {
					t.Errorf("hostname err=%v", gotErr)
				}
			})
		}
	}
}

func TestMNSTIperfOrdering(t *testing.T) {
	for _, mode := range []string{"default timeout", "configured timeout", "mount absent", "invalid timeout", "invalid hostname", "deploy failure", "mount failure", "workload failure", "workload cancellation"} {
		t.Run(mode, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			var trace []string
			cause := errors.New("synthetic failure")
			expected := report.NewReport(report.Report{Result: "PASS"})
			var got *report.Report
			var gotErr error
			node := &noderegistry.DatacenterNode{DatacenterNodeID: "control", Hostname: "control", ClusterID: "cluster", Tags: []string{"management-host"}}
			node.Sync.Status = noderegistry.SyncStatusCurrent
			hosts := []*noderegistry.DatacenterNode{{DatacenterNodeID: "b", Hostname: "b"}, {DatacenterNodeID: "a", Hostname: "a"}}
			if mode == "invalid hostname" {
				hosts[1].Hostname = `a"$(id)'`
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				ctx, cancel := workflow.WithCancel(ctx)
				defer cancel()
				m := &Module{mnstConfig: &MNSTConfig{}, registryCredentialsTemplate: "synthetic", nodeRegistry: &noderegistry.MockNodeRegistry{Nodes: []*noderegistry.DatacenterNode{node}}}
				m.command = &mockCommandModule{executeCommandFunc: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
					if strings.HasPrefix(a.Command, "mkdir") || strings.HasPrefix(a.Command, "rm -f") {
						stage := "credentials:"
						if strings.HasPrefix(a.Command, "rm -f") {
							stage = "import:"
						}
						trace = append(trace, stage+a.NodeID)
						if mode == "deploy failure" {
							return nil, cause
						}
						return &command.ExecuteCommandResult{}, nil
					}
					if a.Command == "ls /automation" {
						trace = append(trace, "mount")
						if a.NodeID != "control" || a.Timeout != 15*time.Second {
							t.Errorf("mount=%+v", a)
						}
						if mode == "mount failure" {
							return nil, cause
						}
						code := 0
						if mode == "mount absent" {
							code = 1
						}
						return &command.ExecuteCommandResult{ExitCode: code}, nil
					}
					message := "Start"
					if strings.Contains(a.Command, "Iperf End") {
						message = "End"
					}
					trace = append(trace, message+":"+a.NodeID)
					return &command.ExecuteCommandResult{}, nil
				}}
				m.wfrunExecImpl = func(_ workflow.Context, _ *Module, a *wfrunExecArgs) (*wfrunExecResult, error) {
					trace = append(trace, "run")
					duration := 30 * time.Minute
					if mode == "configured timeout" {
						duration = 7 * time.Minute
					}
					mounts := []string{"/automation"}
					if mode == "mount absent" {
						mounts = []string{}
					}
					if a.options.Timeout != duration || !reflect.DeepEqual(a.options.Mounts, mounts) || !strings.Contains(a.options.Command, "/tmp/breakfix-image-sqfs/image:tag.sqfs") || !strings.Contains(a.options.Command, "--targets='b,a'") || !strings.HasSuffix(a.options.Command, mnstIperfResultsFromExtended) || !a.options.IgnoreOutput {
						t.Errorf("run=%+v", a.options)
					}
					if mode == "workload cancellation" {
						cancel()
						return &wfrunExecResult{resultsReport: expected}, temporal.NewCanceledError("synthetic cancellation")
					}
					if mode == "workload failure" {
						return &wfrunExecResult{resultsReport: expected}, cause
					}
					return &wfrunExecResult{resultsReport: expected}, nil
				}
				timeout := ""
				if mode == "configured timeout" {
					timeout = "7m"
				}
				if mode == "invalid timeout" {
					timeout = "invalid"
				}
				got, gotErr = MNSTIperfTestImpl(ctx, m, &MNSTIperfArgs{ClusterConfig: &ClusterConfig{ClusterID: "cluster"}, Hosts: hosts}, &MNSTIperfConfig{WfrunTimeout: timeout, IperfImage: "docker://registry.example.test/image:tag"})
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			want := []string{"Start:b", "Start:a", "credentials:b", "import:b", "credentials:a", "import:a", "Start:control", "mount", "run", "End:control", "End:b", "End:a"}
			switch mode {
			case "invalid timeout", "invalid hostname":
				want = nil
			case "deploy failure":
				want = []string{"Start:b", "Start:a", "credentials:b", "End:b", "End:a"}
			case "mount failure":
				want = []string{"Start:b", "Start:a", "credentials:b", "import:b", "credentials:a", "import:a", "Start:control", "mount", "End:b", "End:a", "End:control"}
			}
			if !reflect.DeepEqual(trace, want) {
				t.Errorf("trace=%v want=%v", trace, want)
			}
			if mode == "workload cancellation" {
				if got != nil || !temporal.IsCanceledError(gotErr) {
					t.Errorf("cancellation=%v %v", got, gotErr)
				}
			} else if strings.HasSuffix(mode, "failure") {
				if got != nil || !errors.Is(gotErr, cause) {
					t.Errorf("failure=%v %v", got, gotErr)
				}
			} else if mode == "invalid timeout" {
				if got != nil || gotErr == nil {
					t.Errorf("timeout=%v %v", got, gotErr)
				}
			} else if mode == "invalid hostname" {
				if got != nil || gotErr == nil || !strings.Contains(gotErr.Error(), "failed to build MNST node list: node a has invalid hostname") {
					t.Errorf("hostname=%v %v", got, gotErr)
				}
			} else if got != expected || gotErr != nil {
				t.Errorf("result=%v %v", got, gotErr)
			}
		})
	}
}

func TestMNSTOperatorInputs(t *testing.T) {
	for _, value := range []string{"", defaultPlaceholder, "explicit"} {
		t.Run("inherit="+value, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				m := &Module{mnstConfig: &MNSTConfig{Iperf: MNSTIperfConfig{Tests: "configured"}, Nvlink: MNSTNVLinkConfig{NCCLTests: "configured"}, Megatron: MNSTMegatronConfig{EnvVars: "configured"}}}
				iperf, _ := MNSTIperfConfigDefault(ctx, m, &MNSTIperfConfig{Tests: value})
				nvlink, _ := MNSTNVLinkConfigDefault(ctx, m, &MNSTNVLinkConfig{NCCLTests: value})
				megatron, _ := MNSTMegatronConfigDefault(ctx, m, &MNSTMegatronConfig{EnvVars: value})
				want := "configured"
				if value == "explicit" {
					want = value
				}
				if iperf.Tests != want || nvlink.NCCLTests != want || megatron.EnvVars != want {
					t.Errorf("defaults=%+v %+v %+v", iperf, nvlink, megatron)
				}
				got, err := deployImageSqfs(ctx, &Module{registryCredentialsTemplate: "synthetic", command: &mockCommandModule{executeCommandFunc: func(workflow.Context, command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
					t.Error("empty hosts executed a command")
					return nil, nil
				}}}, nil, "docker://registry.example.test/image:tag")
				if err != nil || got != "/tmp/breakfix-image-sqfs/image:tag.sqfs" {
					t.Errorf("empty deployment=%q %v", got, err)
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
		})
	}
	if got, err := datacenterNodesToCommaSeparated(nil); got != "" || err != nil {
		t.Errorf("empty hosts=%q %v", got, err)
	}
	if got, err := datacenterNodesToCommaSeparated([]*noderegistry.DatacenterNode{{Hostname: "b"}, {Hostname: "a.example-1_x"}, {Hostname: ""}, {Hostname: "b"}}); got != "b,a.example-1_x,,b" || err != nil {
		t.Errorf("hostnames=%q %v", got, err)
	}
	for _, hostname := range []string{"a b", "a,b", "a'b", `a"b`, "a$(id)", "a`id`", "a;id", "a\nb", `a\b`, "a/b"} {
		if got, err := datacenterNodesToCommaSeparated([]*noderegistry.DatacenterNode{{Hostname: "b"}, {Hostname: hostname}}); got != "" || err == nil || !strings.Contains(err.Error(), "invalid hostname") {
			t.Errorf("hostname %q=%q %v", hostname, got, err)
		}
	}
	got, err := renderTemplate("run {{.Value}}", struct{ Value string }{"two words"})
	if got != "run two words" || err != nil {
		t.Errorf("template=%q %v", got, err)
	}
	if _, err := renderTemplate("{{", nil); err == nil || !strings.Contains(err.Error(), "failed to parse template") {
		t.Errorf("parse=%v", err)
	}
	if _, err := renderTemplate("{{.Missing}}", struct{}{}); err == nil || !strings.Contains(err.Error(), "failed to execute template") {
		t.Errorf("execute=%v", err)
	}
}

func TestValidateSSHKnownHostsPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		path    string
		wantErr bool
	}{
		{path: "/etc/ssh/known_hosts_mnst"},
		{path: "relative/known_hosts", wantErr: true},
		{path: "/etc/it's", wantErr: true},
		{path: "/etc/a:b", wantErr: true},
		{path: `/etc/a\b`, wantErr: true},
		{path: "/etc/a b", wantErr: true},
		{path: "/etc/a\nb", wantErr: true},
	}

	for _, tt := range tests {
		err := validateSSHKnownHostsPath(tt.path)
		if (err != nil) != tt.wantErr {
			t.Errorf("validateSSHKnownHostsPath(%q) error = %v, wantErr %v", tt.path, err, tt.wantErr)
		}
	}
}
