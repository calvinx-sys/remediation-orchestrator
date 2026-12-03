// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sync/atomic"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundle"
)

// addScriptToBundle adds the script through the bundle API, because legacy
// script writes are rejected once a tenant has a bundle release.
func addScriptToBundle(ctx context.Context, env *integration.TestEnvironment, tenantID, scriptName, content string) error {
	bundleURL, err := url.JoinPath(env.ServerURL, "api/v1/tenant", tenantID, "edit/bundle")
	if err != nil {
		return fmt.Errorf("build bundle URL: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, bundleURL, nil)
	if err != nil {
		return fmt.Errorf("create bundle read request: %w", err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return fmt.Errorf("read script bundle: %w", err)
	}
	payloadBytes, readErr := io.ReadAll(response.Body)
	if closeErr := response.Body.Close(); closeErr != nil {
		return fmt.Errorf("close bundle read response: %w", closeErr)
	}
	if readErr != nil {
		return fmt.Errorf("read script bundle response: %w", readErr)
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("read script bundle: status %d: %s", response.StatusCode, payloadBytes)
	}
	etag := response.Header.Get("ETag")
	if etag == "" {
		return errors.New("read script bundle: missing ETag")
	}

	var payload scriptbundle.ScriptBundlePayload
	if decodeErr := json.Unmarshal(payloadBytes, &payload); decodeErr != nil {
		return fmt.Errorf("decode script bundle: %w", decodeErr)
	}
	payload.Files = append(payload.Files, scriptbundle.ScriptBundleFile{
		Path:    path.Join(payload.Manifest.Scripts.Root, scriptName),
		Content: content,
	})
	updatedPayload, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode script bundle: %w", err)
	}
	request, err = http.NewRequestWithContext(ctx, http.MethodPut, bundleURL, bytes.NewReader(updatedPayload))
	if err != nil {
		return fmt.Errorf("create bundle update request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("If-Match", etag)
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		return fmt.Errorf("update script bundle: %w", err)
	}
	responseBytes, readErr := io.ReadAll(response.Body)
	if closeErr := response.Body.Close(); closeErr != nil {
		return fmt.Errorf("close bundle update response: %w", closeErr)
	}
	if readErr != nil {
		return fmt.Errorf("read bundle update response: %w", readErr)
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("update script bundle: status %d: %s", response.StatusCode, responseBytes)
	}
	return nil
}

func init() {
	RegisterBeforeEnvStartedSetup("script-delete.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithTestUserRole("maintainer"),
			// Bundle routes resolve the role from the path tenant's configuration.
			integration.WithRawTOMLOverrides(`
[rbac]
default_role = "maintainer"
`),
			integration.WithDynamicModuleLoading(),
			integration.WithScript("script-delete-retained.star", `
RETAINED_VALUE = "keeps the edited bundle valid"
`),
		}
	})

	RegisterAfterEnvStartedSetup("script-delete.spec.ts", func(env *integration.TestEnvironment) {
		const onlyScriptTenantID = "script-delete-only-script-tenant"
		const onlyScriptName = "script-delete-only.star"
		onlyScriptTenantUUID := env.CreateTestTenant(onlyScriptTenantID)
		if err := env.AddScriptWithTenant(onlyScriptName, `ONLY_VALUE = "required"`, onlyScriptTenantUUID.String()); err != nil {
			env.T.Fatalf("add only script: %v", err)
		}
		PassDataToPlaywrightTest(env.T, "script-delete.spec.ts", map[string]string{
			"ONLY_SCRIPT_NAME":      onlyScriptName,
			"ONLY_SCRIPT_TENANT_ID": onlyScriptTenantID,
		})

		// The Go server outlives Playwright retries, and an attempt that times out
		// after deleting its script leaves nothing to delete, so each attempt gets its own script.
		var scriptSequence atomic.Int64
		env.MaestroMux.HandleFunc("POST /test/script-delete/fixture", func(w http.ResponseWriter, r *http.Request) {
			scriptName := fmt.Sprintf("nested/script-delete-%d.star", scriptSequence.Add(1))
			if err := addScriptToBundle(r.Context(), env, "default", scriptName, `
def delete_workflow():
    """Run the workflow.

    Returns:
        dict: workflow result.
    """
    return {"status": "ready"}

register_workflow(delete_workflow)
`); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if err := env.Store.DisableWorkflow(r.Context(), scriptName, "delete_workflow"); err != nil {
				http.Error(w, fmt.Sprintf("disable workflow: %v", err), http.StatusInternalServerError)
				return
			}

			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(map[string]string{"DELETE_SCRIPT_NAME": scriptName}); err != nil {
				env.Logger().Error("write script delete fixture", "error", err)
			}
		})
	})
}
