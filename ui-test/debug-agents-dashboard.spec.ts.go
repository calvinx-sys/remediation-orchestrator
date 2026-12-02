// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"sync"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/llmsim"
)

var dashboardLLMSimulator *llmsim.LLMSimulator

// Scripts for dashboard testing - multiple workflows with different outcomes

const dashboardScriptOK = `
def check_health():
	'''Check system health'''
	return {"status": "healthy"}

def run_diagnostics():
	'''Run diagnostic checks'''
	return {"passed": True}

def workflow_ok():
	"""Workflow that completes with OK choice.

	Returns:
	    any: workflow result.
	"""
	tools = [check_health, run_diagnostics]
	choices = {
		"OK": "Everything is fine",
		"ERROR": "Something went wrong",
		"RETRY": "Retry needed"
	}
	return agent.execute(
		"[dashboard-test-ok] Check if the system is healthy",
		choices,
		tools,
		{},
		label="dashboard-test-ok"
	)

register_workflow(workflow_ok)
`

const dashboardScriptError = `
def analyze_error():
	'''Analyze error condition'''
	return {"error_type": "connection_timeout"}

def collect_logs():
	'''Collect error logs'''
	return {"logs": ["error1", "error2"]}

def workflow_error():
	"""Workflow that completes with ERROR choice.

	Returns:
	    any: workflow result.
	"""
	tools = [analyze_error, collect_logs]
	choices = {
		"OK": "Issue resolved",
		"ERROR": "Error condition detected",
		"ESCALATE": "Needs escalation"
	}
	return agent.execute(
		"[dashboard-test-error] Investigate the error condition",
		choices,
		tools,
		{},
		label="dashboard-test-error"
	)

register_workflow(workflow_error)
`

const dashboardScriptRetry = `
def check_status():
	'''Check current status'''
	return {"status": "pending"}

def workflow_retry():
	"""Workflow that completes with RETRY choice.

	Returns:
	    any: workflow result.
	"""
	tools = [check_status]
	choices = {
		"OK": "Completed",
		"RETRY": "Need to retry",
		"ABORT": "Abort operation"
	}
	return agent.execute(
		"[dashboard-test-retry] Check if operation is ready",
		choices,
		tools,
		{},
		label="dashboard-test-retry"
	)

register_workflow(workflow_retry)
`

const dashboardScriptEscalate = `
def get_severity():
	'''Get issue severity'''
	return {"severity": "critical"}

def notify_oncall():
	'''Notify on-call engineer'''
	return {"notified": True}

def workflow_escalate():
	"""Workflow that completes with ESCALATE choice.

	Returns:
	    any: workflow result.
	"""
	tools = [get_severity, notify_oncall]
	choices = {
		"OK": "Resolved",
		"ESCALATE": "Escalation required",
		"DEFER": "Defer to later"
	}
	return agent.execute(
		"[dashboard-test-escalate] Evaluate if escalation is needed",
		choices,
		tools,
		{},
		label="dashboard-test-escalate"
	)

register_workflow(workflow_escalate)
`

const dashboardScriptLongPath = `
def check_network():
	'''Check network connectivity'''
	return {"status": "ok"}

def validate_dns():
	'''Validate DNS resolution'''
	return {"resolved": True}

def test_connectivity():
	'''Test end-to-end connectivity'''
	return {"latency_ms": 12}

def check_firewall():
	'''Check firewall rules'''
	return {"rules": ["allow-http", "allow-https"]}

def verify_ssl_certificates():
	'''Verify SSL certificate chain'''
	return {"valid": True, "expiry": "2027-01-01"}

def check_load_balancer():
	'''Check load balancer health'''
	return {"healthy_backends": 3}

def test_endpoint_response():
	'''Test endpoint response codes'''
	return {"status_code": 200}

def collect_performance_metrics():
	'''Collect performance metrics'''
	return {"p99_ms": 45, "error_rate": 0.01}

def workflow_long_path():
	"""Workflow with many tool calls to test long path overflow.

	Returns:
	    any: workflow result.
	"""
	tools = [check_network, validate_dns, test_connectivity, check_firewall, verify_ssl_certificates, check_load_balancer, test_endpoint_response, collect_performance_metrics]
	choices = {
		"OK": "All checks passed",
		"ERROR": "Check failed"
	}
	return agent.execute(
		"[dashboard-test-long-path] Run full connectivity validation suite",
		choices,
		tools,
		{},
		label="dashboard-test-long-path"
	)

register_workflow(workflow_long_path)
`

// LLM responses for each workflow
var dashboardLLMResponsesOK = []string{
	`Let me check the system health.

` + "```starlark" + `
check_health()
` + "```",
	`Health check passed. Running diagnostics.

` + "```starlark" + `
run_diagnostics()
` + "```",
	`All checks passed.

` + "```starlark" + `
choose("OK", "System is healthy and all diagnostics passed.")
` + "```",
}

var dashboardLLMResponsesError = []string{
	`Analyzing the error condition.

` + "```starlark" + `
analyze_error()
` + "```",
	`Found connection timeout. Collecting logs.

` + "```starlark" + `
collect_logs()
` + "```",
	`Error condition confirmed.

` + "```starlark" + `
choose("ERROR", "Connection timeout error detected in logs.")
` + "```",
}

var dashboardLLMResponsesRetry = []string{
	`Checking current status.

` + "```starlark" + `
check_status()
` + "```",
	`Operation is still pending.

` + "```starlark" + `
choose("RETRY", "Operation not ready yet, retry needed.")
` + "```",
}

var dashboardLLMResponsesEscalate = []string{
	`Getting issue severity.

` + "```starlark" + `
get_severity()
` + "```",
	`Critical severity detected. Notifying on-call.

` + "```starlark" + `
notify_oncall()
` + "```",
	`On-call notified. Escalating.

` + "```starlark" + `
choose("ESCALATE", "Critical issue requires immediate escalation.")
` + "```",
}

var dashboardLLMResponsesLongPath = []string{
	`Checking network connectivity.

` + "```starlark" + `
check_network()
` + "```",
	`Network OK. Validating DNS.

` + "```starlark" + `
validate_dns()
` + "```",
	`DNS resolved. Testing connectivity.

` + "```starlark" + `
test_connectivity()
` + "```",
	`Connectivity OK. Checking firewall.

` + "```starlark" + `
check_firewall()
` + "```",
	`Firewall rules OK. Verifying SSL.

` + "```starlark" + `
verify_ssl_certificates()
` + "```",
	`SSL valid. Checking load balancer.

` + "```starlark" + `
check_load_balancer()
` + "```",
	`Load balancer healthy. Testing endpoint.

` + "```starlark" + `
test_endpoint_response()
` + "```",
	`Endpoint OK. Collecting metrics.

` + "```starlark" + `
collect_performance_metrics()
` + "```",
	`All checks passed.

` + "```starlark" + `
choose("OK", "Full connectivity validation suite passed all checks.")
` + "```",
}

const workflowRunCount = 10

// workflowConfig defines a deterministic workflow for parallel test execution.
// Each workflow has its own label and LLM response sequence, enabling parallel
// execution without response ordering issues.
type workflowConfig struct {
	script       string
	workflow     string
	label        string   // Matches the label= in the Starlark script
	expectedPath string   // Expected tool path for documentation
	responses    []string // LLM responses for this workflow type
}

var workflowConfigs = []workflowConfig{
	{
		script:       "dashboard_ok.star",
		workflow:     "workflow_ok",
		label:        "dashboard-test-ok",
		expectedPath: "check_health -> run_diagnostics",
		responses:    dashboardLLMResponsesOK,
	},
	{
		script:       "dashboard_error.star",
		workflow:     "workflow_error",
		label:        "dashboard-test-error",
		expectedPath: "analyze_error -> collect_logs",
		responses:    dashboardLLMResponsesError,
	},
	{
		script:       "dashboard_retry.star",
		workflow:     "workflow_retry",
		label:        "dashboard-test-retry",
		expectedPath: "check_status",
		responses:    dashboardLLMResponsesRetry,
	},
	{
		script:       "dashboard_escalate.star",
		workflow:     "workflow_escalate",
		label:        "dashboard-test-escalate",
		expectedPath: "get_severity -> notify_oncall",
		responses:    dashboardLLMResponsesEscalate,
	},
	{
		script:       "dashboard_long_path.star",
		workflow:     "workflow_long_path",
		label:        "dashboard-test-long-path",
		expectedPath: "check_network -> validate_dns -> test_connectivity -> check_firewall -> verify_ssl_certificates -> check_load_balancer -> test_endpoint_response -> collect_performance_metrics",
		responses:    dashboardLLMResponsesLongPath,
	},
}

func init() {
	RegisterBeforeEnvStartedSetup("debug-agents-dashboard.spec.ts", func() []integration.TestOption {
		// Build label-based responses for parallel execution.
		// Each workflow label gets its own response queue, repeated for workflowRunCount runs.
		labeledResponses := make([]llmsim.LabeledResponses, len(workflowConfigs))
		for i, cfg := range workflowConfigs {
			// Repeat responses for multiple runs of this workflow type
			allResponses := make([]string, 0, len(cfg.responses)*workflowRunCount)
			for j := 0; j < workflowRunCount; j++ {
				allResponses = append(allResponses, cfg.responses...)
			}
			labeledResponses[i] = llmsim.LabeledResponses{
				Label:     cfg.label,
				Responses: allResponses,
			}
		}

		var err error
		dashboardLLMSimulator, err = llmsim.NewLLMSimulatorWithLabels(labeledResponses)
		if err != nil {
			panic("Failed to create LLM simulator: " + err.Error())
		}

		_, err = dashboardLLMSimulator.Start(&testing.T{})
		if err != nil {
			panic("Failed to start LLM simulator: " + err.Error())
		}

		return []integration.TestOption{
			integration.WithModuleConfig("llm", dashboardLLMSimulator.GetModuleConfig()),
			integration.WithModuleConfig("agent", `
max_iterations = 10
require_approval = false`),
			integration.WithModuleConfig("signalstore", ``),
			integration.WithScript("dashboard_ok.star", dashboardScriptOK),
			integration.WithScript("dashboard_error.star", dashboardScriptError),
			integration.WithScript("dashboard_retry.star", dashboardScriptRetry),
			integration.WithScript("dashboard_escalate.star", dashboardScriptEscalate),
			integration.WithScript("dashboard_long_path.star", dashboardScriptLongPath),
		}
	})

	RegisterAfterEnvStartedSetup("debug-agents-dashboard.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		const emptyTenantID = "agent-dashboard-empty-tenant"
		env.CreateTestTenant(emptyTenantID)

		// Run workflows with different labels in parallel, but workflows with
		// the same label run sequentially. This ensures each workflow gets its
		// full response sequence from the LLM simulator without interleaving.
		var wg sync.WaitGroup
		errChan := make(chan error, workflowRunCount*len(workflowConfigs))

		for _, cfg := range workflowConfigs {
			wg.Add(1)
			go func(cfg workflowConfig) {
				defer wg.Done()
				// Run workflowRunCount instances sequentially for this label
				for i := 0; i < workflowRunCount; i++ {
					wf := env.RunWorkflow(cfg.script, cfg.workflow, nil)
					if err := wf.Get(ctx, nil); err != nil {
						errChan <- err
						return
					}
					env.T.Logf("%s workflow %d completed: %s", cfg.label, i+1, wf.GetID())
				}
			}(cfg)
		}

		wg.Wait()
		close(errChan)

		for err := range errChan {
			env.T.Fatalf("Workflow failed: %v", err)
		}

		// Refresh materialized views in parallel
		if env.Maestro != nil && env.Maestro.MaterializedViewManager != nil {
			if err := env.Maestro.MaterializedViewManager.RefreshAll(ctx,
				"agent_tool_path_stats",
				"agent_run_duration_stats_hourly",
				"agent_run_duration_stats_overall",
				"agent_choice_stats_hourly",
			); err != nil {
				env.T.Fatalf("failed to refresh materialized views: %v", err)
			}
		}

		PassDataToPlaywrightTest(env.T, "debug-agents-dashboard.spec.ts", map[string]string{
			"AGENT_DASHBOARD_EMPTY_TENANT_ID": emptyTenantID,
		})
	})
}
