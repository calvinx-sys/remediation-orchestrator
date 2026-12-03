// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func init() {
	RegisterBeforeEnvStartedSetup("script-blue-green.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithTestUserRole("maintainer"),
		}
	})

	RegisterAfterEnvStartedSetup("script-blue-green.spec.ts", func(env *integration.TestEnvironment) {
		// The Go server outlives Playwright retries, and an attempt that fails midway
		// leaves its blue deployment set, so each attempt gets its own script.
		var scriptSequence atomic.Int64
		env.MaestroMux.HandleFunc("POST /test/script-blue-green/fixture", func(w http.ResponseWriter, r *http.Request) {
			scriptName := fmt.Sprintf("bg-test-%d.star", scriptSequence.Add(1))
			versions, err := addThreeVersionScript(r.Context(), env, scriptName)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}

			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(map[string]string{
				"BG_SCRIPT_NAME": scriptName,
				"BG_V1_ID":       versions[0].ID.String(),
				"BG_V2_ID":       versions[1].ID.String(),
				"BG_V3_ID":       versions[2].ID.String(),
			}); err != nil {
				env.Logger().Error("write blue/green fixture", "error", err)
			}
		})
	})
}

// addThreeVersionScript adds versions 1 to 3 of scriptName and returns them oldest first.
func addThreeVersionScript(ctx context.Context, env *integration.TestEnvironment, scriptName string) ([]*scriptrt.Script, error) {
	for v := 1; v <= 3; v++ {
		content := fmt.Sprintf(`
def workflow_main():
    """Run the workflow.

    Returns:
        dict: workflow result.
    """
    return {"version": %d}

register_workflow(workflow_main)
`, v)
		if err := env.AddScript(scriptName, content); err != nil {
			return nil, fmt.Errorf("add version %d: %w", v, err)
		}
	}
	return env.Store.GetAllScripts(ctx, scriptName)
}
