// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slack"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflownames"
)

// Single-tenant histories recorded the bare agent workflow name, and a tenant
// dispatches through the module prefix. Both are strings, so a flipped loader
// check compiles and would break replay or dispatch.
func TestConstructPicksTheAgentWorkflowNameByLoader(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		core *core.Maestro
		want string
	}{
		{name: "single-tenant loader", core: &core.Maestro{}, want: AgentWorkflowName},
		{name: "tenant build", want: workflownames.DynamicAgentWorkflow},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l := modules.NewLoader(
				leafSpec(llm.ModuleName, &llm.Module{}),
				// A nil metrics module skips metric definitions, which this
				// test does not read.
				leafSpec("metrics", (*metrics.Module)(nil)),
				// A deployment without [modules.slack]: the approval
				// notifier stays unset.
				notConfiguredSpec("slack"),
			)
			infra := modules.Infra{Core: tc.core, TenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle)}
			mod, err := construct(&ModuleConfig{}, l, infra, worker.NewMockWorker())
			if err != nil {
				t.Fatalf("construct: %v", err)
			}
			if got := mod.(*Module).agentWorkflowName; got != tc.want {
				t.Fatalf("agent workflow name = %q, want %q", got, tc.want)
			}
		})
	}
}

// approval_notify needs a sender: the slack module when it is configured, or a
// notifier passed as an option. Without one the module does not start, so the
// setting never drops its messages unseen.
func TestConstructRequiresANotifierForApprovalNotify(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		cfg       ModuleConfig
		slackSpec modules.ModuleSpec
		opts      []ModuleOption
		wantErr   bool
	}{
		{name: "no destination, no slack module", slackSpec: notConfiguredSpec("slack")},
		{name: "a destination, no slack module", cfg: ModuleConfig{ApprovalNotify: "#ops"}, slackSpec: notConfiguredSpec("slack"), wantErr: true},
		{name: "a destination and the slack module", cfg: ModuleConfig{ApprovalNotify: "#ops"}, slackSpec: leafSpec("slack", &slack.Module{})},
		{
			name: "a destination and a notifier from an option", cfg: ModuleConfig{ApprovalNotify: "#ops"}, slackSpec: notConfiguredSpec("slack"),
			opts: []ModuleOption{WithApprovalNotifier(&fakeNotifier{}, "localhost:6787")},
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l := modules.NewLoader(
				leafSpec(llm.ModuleName, &llm.Module{}),
				leafSpec("metrics", (*metrics.Module)(nil)),
				tc.slackSpec,
			)
			infra := modules.Infra{TenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle)}
			mod, err := construct(&tc.cfg, l, infra, worker.NewMockWorker(), tc.opts...)
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "approval_notify") {
					t.Fatalf("construct error = %v, want one that names approval_notify", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("construct: %v", err)
			}
			if tc.cfg.ApprovalNotify != "" && mod.(*Module).notifier == nil {
				t.Fatal("a module that starts with approval_notify set has a notifier")
			}
		})
	}
}

func notConfiguredSpec(name string) modules.ModuleSpec {
	return modules.ModuleSpec{Name: name, Load: func(*modules.Loader) (modules.ModuleFeatures, error) {
		return modules.ModuleFeatures{}, modules.ErrDependencyNotConfigured
	}}
}

func leafSpec(name string, mod scriptrt.Module) modules.ModuleSpec {
	return modules.ModuleSpec{Name: name, Load: func(*modules.Loader) (modules.ModuleFeatures, error) {
		return modules.ModuleFeatures{Name: name, Module: mod}, nil
	}}
}
