// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"io"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/google/uuid"
)

func init() {
	const spec = "tenant-edit-rbac.spec.ts"
	RegisterBeforeEnvStartedSetup(spec, func() []integration.TestOption {
		return []integration.TestOption{func(env *integration.TestEnvironment) {
			env.Config.Authorizer = authz.NewRBACAuthorizer()
			// The shared demo script upload would need an unrelated grant on the default tenant.
			env.Config.Scripts = nil
		}}
	})
	RegisterAfterEnvStartedSetup(spec, func(env *integration.TestEnvironment) {
		const admin = `[[rbac.group_mappings]]
group = "owners"
role = "admin"
`
		configs := map[string]string{
			"implicit": `[[rbac.group_mappings]]
group = " guests "
role = "viewer"
`,
			"legacy": `[rbac]
default_role = "viewer"
[[rbac.group_mappings]]
group = "auditors"
role = "retired"
[[rbac.role_mappings]]
claim_role = "audit"
role = "retired"
[[rbac.client_mappings]]
client_id = "reports"
role = " viewer "
`,
		}
		for name, config := range configs {
			env.MaestroMux.HandleFunc("POST /test/rbac/"+name, func(w http.ResponseWriter, r *http.Request) {
				id := uuid.New()
				if err := env.TenantStore.UpsertDefaultTenant(r.Context(), id, id.String(), "datacenter = \"example\"\n"+config+admin); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				_, _ = io.WriteString(w, id.String())
			})
		}
	})
}
