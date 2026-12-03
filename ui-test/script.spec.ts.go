// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"fmt"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
)

func init() {
	RegisterBeforeEnvStartedSetup("script.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithTestUserRole("admin"),
			integration.WithModuleConfig("history", ``),
			integration.WithScript("script-alpha.star", `
def alpha_v1():
    """Alpha script version 1

    Returns:
        dict: workflow result.
    """
    return {"version": 1}

register_workflow(alpha_v1)
`),
			integration.WithScript("script-beta.star", `
def beta_v1():
    """Beta script version 1

    Returns:
        dict: workflow result.
    """
    return {"version": 1}

register_workflow(beta_v1)
`),
			integration.WithScript("script-gamma.star", `
def gamma_v1():
    """Gamma script version 1

    Returns:
        dict: workflow result.
    """
    return {"version": 1}

register_workflow(gamma_v1)
`),
		}
	})

	RegisterAfterEnvStartedSetup("script.spec.ts", func(env *integration.TestEnvironment) {
		type scriptDef struct {
			name   string
			prefix string
		}
		scripts := []scriptDef{
			{"script-alpha.star", "alpha"},
			{"script-beta.star", "beta"},
			{"script-gamma.star", "gamma"},
		}

		scriptNames := make([]string, len(scripts))
		for i, s := range scripts {
			scriptNames[i] = s.name
		}
		for _, s := range scripts {
			for v := 2; v <= 3; v++ {
				content := fmt.Sprintf(`
def %s_v%d():
    """%s script version %d

    Returns:
        dict: workflow result.
    """
    return {"version": %d}

register_workflow(%s_v%d)
`, s.prefix, v, s.prefix, v, v, s.prefix, v)
				if err := env.AddScript(s.name, content); err != nil {
					env.T.Fatalf("Failed to add version %d of %s: %v", v, s.name, err)
				}
			}
		}
		env.T.Logf("Seeded 3 scripts with 3 versions each for script explorer tests")

		// Run a real script workflow so the timeline and debug view screenshot tests have a valid workflow ID.
		workflowRun := env.RunDefaultTenantNativeWorkflow(core.ScriptWorkflowName, &core.ScriptWorkflowArgs{
			ScriptName:   "script-alpha.star",
			FunctionName: "alpha_v1",
		})
		if err := workflowRun.Get(context.Background(), nil); err != nil {
			env.T.Fatalf("Failed to seed SCRIPT_WORKFLOW_ID: %v", err)
		}

		if err := env.AddScript("analysis-helper.star", `
def analysis_helper(value):
    normalized = str(value)
    return "helper:" + normalized
`); err != nil {
			env.T.Fatalf("Failed to add workflow analysis dependency script: %v", err)
		}
		if err := env.AddScript("analysis-root.star", `
load("analysis-helper.star", "analysis_helper")

def analysis_main():
    result = analysis_helper("value")
    print(result)
    history.record_v2("analysis-cluster", "analysis-node", "DIAGNOSED")

register_workflow(analysis_main)
`); err != nil {
			env.T.Fatalf("Failed to add workflow analysis root script: %v", err)
		}

		analysisWorkflowRun := env.RunWorkflow("analysis-root.star", "analysis_main", nil)
		if err := analysisWorkflowRun.Get(context.Background(), nil); err != nil {
			env.T.Fatalf("Failed to seed SCRIPT_ANALYSIS_WORKFLOW_ID: %v", err)
		}
		PassDataToPlaywrightTest(env.T, "script.spec.ts", map[string]string{
			"SCRIPT_ANALYSIS_WORKFLOW_ID": analysisWorkflowRun.GetID(),
			"SCRIPT_ANALYSIS_RUN_ID":      analysisWorkflowRun.GetRunID(),
			"SCRIPT_WORKFLOW_ID":          workflowRun.GetID(),
			"SCRIPT_NAMES":                strings.Join(scriptNames, ","),
		})
		env.T.Logf("Seeded SCRIPT_WORKFLOW_ID: %s", workflowRun.GetID())
	})
}
