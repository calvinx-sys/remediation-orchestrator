// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slack"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflownames"
)

func init() {
	// An empty registration offers agent in onboarding.
	modules.RegisterModuleDescriptor(ModuleName, modules.ModuleRegistration{})
	modules.RegisterConstruct(ModuleName, func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		return construct(cfg, l, infra, w)
	})
}

// construct builds the module for the loader. opts carry what the config
// cannot, such as function hooks, and only tests pass them.
func construct(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker, opts ...ModuleOption) (scriptrt.Module, error) {
	llmMod, err := modules.LoadDependency[*llm.Module](l, llm.ModuleName)
	if err != nil {
		return nil, err
	}
	metricsMod, err := modules.LoadDependency[*metrics.Module](l, "metrics")
	if err != nil {
		return nil, err
	}
	// Approval notifications go through the slack module when it is configured;
	// a nil *slack.Module must not be stored in the interface (see screentest).
	// The option goes first so that an explicit one from opts wins.
	slackMod, slackConfigured, err := modules.LoadOptionalDependency[*slack.Module](l, "slack")
	if err != nil {
		return nil, err
	}
	if slackConfigured {
		opts = append([]ModuleOption{WithApprovalNotifier(slackMod, infra.Config.MaestroHostname)}, opts...)
	}
	workflowName := workflownames.DynamicAgentWorkflow
	if infra.Core != nil {
		// Single-tenant histories recorded the bare name; keep them replayable.
		workflowName = AgentWorkflowName
	}
	return NewModule(*cfg, llmMod, infra.Runtime, infra.Logger, w, metricsMod, infra.Pool, infra.Store, infra.Config.TemporalUIBaseURL, infra.TenantWorkflowExecutor, workflowName, opts...)
}

// ConstructForTest returns the registered constructor with opts applied, for
// moduleloader.WithConstructorForTest.
func ConstructForTest(opts ...ModuleOption) func(*ModuleConfig, *modules.Loader, modules.Infra, worker.Worker) (scriptrt.Module, error) {
	return func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		return construct(cfg, l, infra, w, opts...)
	}
}
