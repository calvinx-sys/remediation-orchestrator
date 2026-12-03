// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"strings"
	"testing"
	"time"
)

func TestModuleConfig_WithDefaultsLeavesModelUnset(t *testing.T) {
	cfg := (ModuleConfig{}).WithDefaults()

	if cfg.DefaultCapability != "standard" {
		t.Errorf("DefaultCapability = %q, want standard", cfg.DefaultCapability)
	}
	if cfg.DefaultModel != "" {
		t.Errorf("DefaultModel = %q, want no implicit model", cfg.DefaultModel)
	}
}

// A policy timeout longer than one attempt of the policy activity could not
// take effect, and the rules compiled into the binary refuse an approval
// without an expiry, which only approval_timeout provides. Both are rejected at
// start; a deployment with its own rules directory decides the second itself.
func TestModuleConfig_ValidateRejectsPolicySettingsThatCannotWork(t *testing.T) {
	const dataFile = "/etc/config/agent-policy/data.json"
	for _, tc := range []struct {
		name    string
		cfg     ModuleConfig
		wantErr string
	}{
		{name: "no policy settings", cfg: ModuleConfig{}},
		{name: "policy timeout at the limit", cfg: ModuleConfig{PolicyTimeout: policyActivityStartToClose}},
		{name: "policy timeout above the limit", cfg: ModuleConfig{PolicyTimeout: policyActivityStartToClose + time.Second}, wantErr: "policy_timeout"},
		{name: "embedded rules with an approval timeout", cfg: ModuleConfig{PolicyDataFile: dataFile, ApprovalTimeout: 30 * time.Minute}},
		{name: "embedded rules without an approval timeout", cfg: ModuleConfig{PolicyDataFile: dataFile}, wantErr: "approval_timeout"},
		{name: "embedded rules with a negative approval timeout", cfg: ModuleConfig{PolicyDataFile: dataFile, ApprovalTimeout: -time.Minute}, wantErr: "approval_timeout"},
		{name: "own rules directory without an approval timeout", cfg: ModuleConfig{PolicyDataFile: dataFile, PolicyRulesDir: "/etc/config/agent-policy/rules"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.WithDefaults().Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want no error", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate() = %v, want an error that names %s", err, tc.wantErr)
			}
		})
	}
}
