// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
)

func init() {
	RegisterAfterEnvStartedSetup("script-blue-green-execution.spec.ts", func(env *integration.TestEnvironment) {
		const scriptInterval = 250 * time.Millisecond
		client := &http.Client{Timeout: 5 * time.Second}

		// The Go server outlives Playwright retries, and an attempt that fails midway
		// leaves its blue deployment set, so each attempt gets its own script.
		var scriptSequence atomic.Int64
		env.MaestroMux.HandleFunc("POST /test/script-blue-green-execution/fixture", func(w http.ResponseWriter, r *http.Request) {
			scriptName := fmt.Sprintf("bg-exec-test-%d.star", scriptSequence.Add(1))
			versions, err := addThreeVersionScript(r.Context(), env, scriptName)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}

			go func() {
				ctx := env.Context()
				ticker := time.NewTicker(scriptInterval)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						url := fmt.Sprintf("%s/api/v1/script/%s/%s", env.ServerURL, scriptName, "workflow_main")
						resp, err := client.Post(url, "application/json", strings.NewReader("{}"))
						if err != nil {
							continue
						}
						resp.Body.Close()
					}
				}
			}()

			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(map[string]string{
				"BG_SCRIPT_NAME": scriptName,
				"BG_V1_ID":       versions[0].ID.String(),
			}); err != nil {
				env.Logger().Error("write blue/green execution fixture", "error", err)
			}
		})
	})
}
