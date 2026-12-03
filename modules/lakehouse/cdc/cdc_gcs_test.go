// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

import (
	"context"
	"strings"
	"testing"
)

// The GCS backend's pure key/namespace logic (client-free). The network paths
// mirror cdc_s3.go one-for-one and the shared pipeline behavior is covered by
// the memStore suites; live GCS behavior is exercised in the env.

func TestGCSStoreKeyAndWhere(t *testing.T) {
	cases := []struct {
		prefix, rel, wantKey, wantWhere string
	}{
		{"", "manifest.json", "manifest.json", "gs://b/"},
		{"cdc-changelog", "manifest.json", "cdc-changelog/manifest.json", "gs://b/cdc-changelog"},
	}
	for _, c := range cases {
		s := &gcsStore{bucket: "b", prefix: c.prefix}
		if got := s.key(c.rel); got != c.wantKey {
			t.Errorf("prefix %q: key(%q) = %q, want %q", c.prefix, c.rel, got, c.wantKey)
		}
		if got := s.where(); got != c.wantWhere {
			t.Errorf("prefix %q: where() = %q, want %q", c.prefix, got, c.wantWhere)
		}
	}
}

func TestGCSStoreRejectsInvalidRunIDs(t *testing.T) {
	s := &gcsStore{bucket: "b"}
	for _, bad := range []string{"", "a/b"} {
		if _, err := s.changeLogFor(bad); err == nil {
			t.Errorf("changeLogFor(%q): want error, got nil", bad)
		}
		if err := s.deleteRun(context.Background(), bad); err == nil {
			t.Errorf("deleteRun(%q): want error, got nil", bad)
		}
	}
}

func TestGCSLogFullKey(t *testing.T) {
	l := &gcsLog{bucket: "b", prefix: "cdc/run1"}
	if got := l.full("txn/000001.json"); got != "cdc/run1/txn/000001.json" {
		t.Errorf("full() = %q", got)
	}
}

func TestValidateChangeLogBackend(t *testing.T) {
	base := func() ModuleConfig {
		mc := ModuleConfig{}
		mc.CDCEnabled = true
		mc.CDCReplicationConnString = "host=localhost user=m replication=database"
		mc.CDCReadOnlyConnString = "host=localhost user=m"
		mc.DatabricksPAT = "x"
		mc.DatabricksClientID = "x"
		mc.DatabricksClientSecret = "x"
		mc.ZerobusEndpoint = "x"
		mc.DatabricksWorkspace = "https://example.cloud.databricks.com"
		mc.DatabricksHTTPPath = "/sql/1.0/warehouses/x"
		mc.DatabricksCatalog = "cat"
		mc.CDCDatabricksSchema = "sch"
		mc.CDCAllTables = true
		return mc
	}

	mc := base()
	mc.CDCChangeLogBackend = "gcs"
	if err := mc.Validate(); err == nil || !strings.Contains(err.Error(), "cdc_changelog_gcs_bucket") {
		t.Errorf("gcs backend without bucket: want gcs-bucket error, got %v", err)
	}
	mc.CDCChangeLogGCSBucket = "maestro-wfrun"
	if err := mc.Validate(); err != nil {
		t.Errorf("gcs backend with bucket: want nil, got %v", err)
	}

	mc = base()
	mc.CDCChangeLogBackend = "s3"
	if err := mc.Validate(); err == nil || !strings.Contains(err.Error(), "cdc_changelog_s3_bucket") {
		t.Errorf("s3 backend without bucket: want s3-bucket error, got %v", err)
	}

	mc = base()
	mc.CDCChangeLogBackend = "rook"
	if err := mc.Validate(); err == nil || !strings.Contains(err.Error(), "cdc_changelog_backend") {
		t.Errorf("unknown backend: want backend error, got %v", err)
	}
}

// Review thread 522da12e: an enabled CDC must fail startup validation for
// every field the pipeline needs at runtime — each omission below previously
// surfaced as the manager retrying a deterministic bootstrap failure forever.
func TestValidateRequiredCDCFields(t *testing.T) {
	base := func() ModuleConfig {
		mc := ModuleConfig{}
		mc.CDCEnabled = true
		mc.CDCReplicationConnString = "host=localhost user=m replication=database"
		mc.CDCReadOnlyConnString = "host=localhost user=m"
		mc.DatabricksPAT = "x"
		mc.DatabricksClientID = "x"
		mc.DatabricksClientSecret = "x"
		mc.ZerobusEndpoint = "x"
		mc.DatabricksWorkspace = "https://example.cloud.databricks.com"
		mc.DatabricksHTTPPath = "/sql/1.0/warehouses/x"
		mc.DatabricksCatalog = "cat"
		mc.CDCDatabricksSchema = "sch"
		mc.CDCAllTables = true
		mc.CDCChangeLogS3Bucket = "b"
		return mc
	}
	if err := base().Validate(); err != nil {
		t.Fatalf("complete config must validate, got %v", err)
	}
	cases := []struct {
		name   string
		break_ func(*ModuleConfig)
		want   string
	}{
		{"workspace", func(mc *ModuleConfig) { mc.DatabricksWorkspace = "" }, "databricks_workspace_url"},
		{"http path", func(mc *ModuleConfig) { mc.DatabricksHTTPPath = "" }, "databricks_http_path"},
		{"catalog", func(mc *ModuleConfig) { mc.DatabricksCatalog = "" }, "databricks_catalog"},
		{"schema", func(mc *ModuleConfig) { mc.CDCDatabricksSchema = "" }, "cdc_databricks_schema"},
		{"no selector", func(mc *ModuleConfig) { mc.CDCAllTables = false }, "table selection"},
		{"both selectors", func(mc *ModuleConfig) { mc.CDCSourceTables = []string{"t"} }, "mutually exclusive"},
		{"negative cap", func(mc *ModuleConfig) { mc.CDCChangeLogMaxBytes = -1 }, "cdc_changelog_max_bytes"},
		{"negative slot budget", func(mc *ModuleConfig) { mc.CDCSlotBudgetBytes = -1 }, "cdc_slot_budget_bytes"},
		{"malformed SP secret expiry", func(mc *ModuleConfig) { mc.DatabricksClientSecretExpiresAt = "26 Oct 2027" }, "databricks_client_secret_expires_at"},
		{"malformed PAT expiry", func(mc *ModuleConfig) { mc.DatabricksPATExpiresAt = "next year" }, "databricks_pat_expires_at"},
	}
	for _, c := range cases {
		mc := base()
		c.break_(&mc)
		if err := mc.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want error containing %q, got %v", c.name, c.want, err)
		}
	}
	// Shared databricks_schema is an accepted fallback for cdc_databricks_schema.
	mc := base()
	mc.CDCDatabricksSchema = ""
	mc.DatabricksSchema = "shared"
	if err := mc.Validate(); err != nil {
		t.Errorf("shared-schema fallback must validate, got %v", err)
	}
	// Both layouts of a credential expiry validate; not set does too (base).
	mc = base()
	mc.DatabricksClientSecretExpiresAt = "2027-10-26"
	mc.DatabricksPATExpiresAt = "2027-10-26T00:00:00Z"
	if err := mc.Validate(); err != nil {
		t.Errorf("well-formed credential expiries must validate, got %v", err)
	}
}
