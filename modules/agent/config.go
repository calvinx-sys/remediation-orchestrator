// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"
)

type ModuleConfig struct {
	DefaultCapability string `toml:"default_capability"`
	DefaultModel      string `toml:"default_model"`

	MaxIterations int `toml:"max_iterations"`

	RequireApproval bool `toml:"require_approval"`

	WorkflowTimeout time.Duration `toml:"workflow_timeout"`

	// ApprovalTimeout bounds how long a tool call waits for a person. Zero
	// keeps the wait open until the workflow itself times out.
	ApprovalTimeout time.Duration `toml:"approval_timeout"`

	// PolicyDataFile is the path of the policy engine's data document: a JSON
	// object loaded as OPA's data root (for example
	// /etc/config/agent-policy/data.json, with the tenants, environments and
	// allowlists under "cdc"). The policy itself is compiled into the binary
	// (package agentpolicy). When set, every tool call that required approval is
	// evaluated after the approval and before execution, and runs only on an
	// explicit allow; the file is re-read whenever it changes. Empty disables
	// the gate.
	PolicyDataFile string `toml:"policy_data_file"`

	// PolicyRulesDir, when set, is a directory of .rego files the policy engine
	// loads instead of the rules compiled into the binary (for example a
	// ConfigMap mounted at /etc/config/agent-policy/rules). The directory
	// replaces the embedded rules as a whole and is re-read whenever a file in
	// it changes; a directory without rules, or rules that do not compile,
	// refuses every reviewed call until fixed. Empty keeps the embedded rules.
	PolicyRulesDir string `toml:"policy_rules_dir"`

	// PolicyTimeout bounds one policy call; the default is five seconds.
	PolicyTimeout time.Duration `toml:"policy_timeout"`

	// PolicyQuery names the decision document the engine evaluates, for example
	// "data.maestro.ops.decision" for the host operations rules. Empty means the
	// rules for the lakehouse pipeline tools, "data.maestro.cdc.decision".
	PolicyQuery string `toml:"policy_query"`

	// PolicyFirst asks the policy about a marked tool call before any person is
	// asked. A policy that answers allow lets the call run without a question, a
	// refusal ends it without one, and every other answer goes on to the approval
	// wait as before. It needs a policy whose decision carries an answer; with
	// the switch off, or with rules that give no answer, the order is unchanged.
	PolicyFirst bool `toml:"policy_first"`

	// ApprovalNotify is a Slack channel or user id that receives a message when
	// a tool call starts waiting for approval, when that wait ends, when the
	// policy engine refuses the call, and when the run ends. It needs the slack
	// module; empty disables notifications. A failed post never fails the run.
	ApprovalNotify string `toml:"approval_notify"`
}

const (
	defaultMaxIterations = 20
	maxIterationsLimit   = 50
)

func (c ModuleConfig) Validate() error {
	return nil
}

func (c ModuleConfig) WithDefaults() ModuleConfig {
	if c.DefaultCapability == "" {
		c.DefaultCapability = "standard"
	}

	if c.MaxIterations <= 0 {
		c.MaxIterations = defaultMaxIterations
	}

	if c.MaxIterations > maxIterationsLimit {
		c.MaxIterations = maxIterationsLimit
	}

	if c.WorkflowTimeout <= 0 {
		c.WorkflowTimeout = 4 * time.Hour
	}

	if c.PolicyTimeout <= 0 {
		c.PolicyTimeout = 5 * time.Second
	}

	return c
}

func (c *ModuleConfig) GetMaxIterations(ctx workflow.Context) (int, error) {
	var maxIterations int
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) interface{} {
		return c.MaxIterations
	})
	err := encoded.Get(&maxIterations)
	if err != nil {
		return 0, fmt.Errorf("failed to get maxIterations from SideEffect: %w", err)
	}

	return maxIterations, nil
}

func (c *ModuleConfig) GetRequireApproval(ctx workflow.Context) (bool, error) {
	var requireApproval bool
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) interface{} {
		return c.RequireApproval
	})
	err := encoded.Get(&requireApproval)
	if err != nil {
		return false, fmt.Errorf("failed to get requireApproval from SideEffect: %w", err)
	}

	return requireApproval, nil
}

func (c *ModuleConfig) GetWorkflowTimeout(ctx workflow.Context) time.Duration {
	var workflowTimeout time.Duration
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) any {
		return c.WorkflowTimeout
	})
	_ = encoded.Get(&workflowTimeout)
	return workflowTimeout
}

// approvalPolicySettings is the subset of the configuration the workflow reads
// through one side effect, so a configuration change cannot split a replay.
type approvalPolicySettings struct {
	ApprovalTimeout time.Duration `json:"approval_timeout"`
	PolicyDataFile  string        `json:"policy_data_file"`
	PolicyRulesDir  string        `json:"policy_rules_dir,omitempty"`
	PolicyTimeout   time.Duration `json:"policy_timeout"`
	ApprovalNotify  string        `json:"approval_notify"`
	PolicyQuery     string        `json:"policy_query,omitempty"`
	PolicyFirst     bool          `json:"policy_first,omitempty"`
}

func (c *ModuleConfig) GetApprovalPolicySettings(ctx workflow.Context) (approvalPolicySettings, error) {
	var settings approvalPolicySettings
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) any {
		return approvalPolicySettings{ApprovalTimeout: c.ApprovalTimeout, PolicyDataFile: c.PolicyDataFile, PolicyRulesDir: c.PolicyRulesDir, PolicyTimeout: c.PolicyTimeout, ApprovalNotify: c.ApprovalNotify, PolicyQuery: c.PolicyQuery, PolicyFirst: c.PolicyFirst}
	})
	if err := encoded.Get(&settings); err != nil {
		return settings, fmt.Errorf("failed to get approval and policy settings from SideEffect: %w", err)
	}
	return settings, nil
}
