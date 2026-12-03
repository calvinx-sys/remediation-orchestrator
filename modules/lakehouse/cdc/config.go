// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// config.go — lakehouse (CDC) module configuration.
//
// This is the CDC-relevant subset of the datainsight ModuleConfig, carried here
// so the lakehouse module is self-contained. The SNST/snapshot fields
// (spyglass_*, snapshot_tables, fetch_limit, num_workers) are intentionally
// left behind in datainsight.

import (
	"fmt"
)

// ModuleConfig contains configuration for the lakehouse module.
type ModuleConfig struct {
	// Databricks/Zerobus connection — DDL via PAT (SQL Statement API) and ingest
	// via the Zerobus SDK (client id/secret).
	ZerobusEndpoint        string `toml:"zerobus_endpoint"`
	DatabricksWorkspace    string `toml:"databricks_workspace_url"`
	DatabricksWorkspaceID  string `toml:"databricks_workspace_id"`
	DatabricksCatalog      string `toml:"databricks_catalog"`
	DatabricksSchema       string `toml:"databricks_schema"`
	DatabricksClientID     string `toml:"databricks_client_id"`
	DatabricksClientSecret string `toml:"databricks_client_secret"`
	DatabricksHTTPPath     string `toml:"databricks_http_path"`
	DatabricksPAT          string `toml:"databricks_pat"`
	// Expiry dates of the credentials, for the reminder half of the
	// credential-lifecycle program: the SP secret's expiry is not readable
	// through any API a workspace principal may call, so the deployment states
	// it (RFC 3339 or YYYY-MM-DD); the PAT's expiry is read from the token API
	// and this field is the fallback where that call is not permitted.
	DatabricksClientSecretExpiresAt string `toml:"databricks_client_secret_expires_at"`
	DatabricksPATExpiresAt          string `toml:"databricks_pat_expires_at"`

	// CDC — near-real-time logical replication of the configured tables into
	// Delta via an S3-backed change-log + coordination store (cdc_store.go).
	// Gated by cdc_enabled; reuses the Databricks fields above for DDL (PAT)
	// and ingest (client id/secret).
	CDCEnabled               bool   `toml:"cdc_enabled"`
	CDCReplicationConnString string `toml:"cdc_replication_connection_string"` // must include "replication=database"
	CDCSlotName              string `toml:"cdc_slot_name"`
	CDCPublicationName       string `toml:"cdc_publication_name"`
	CDCChangeLogMaxBytes     int64  `toml:"cdc_changelog_max_bytes"` // fail closed if the change-log backlog exceeds this
	CDCPollSeconds           int    `toml:"cdc_poll_seconds"`
	// CDCChangeLogCoalesce lets the stager coalesce consecutive transactions
	// into one change-log segment (txn/<seq>.jsonl). Default ON: InitDefaults
	// sets it when the key is absent (nil), which is why this is a pointer —
	// an explicit `cdc_changelog_coalesce = false` must remain distinguishable
	// from "unset". False writes the legacy one-transaction-per-object
	// txn/<seq>.json that every deployed applier understands; an environment
	// opts out to avoid the mixed-version window while replicas that predate
	// coalescing may still run the stager or applier (an old applier cannot
	// read .jsonl, and an old stager could number a legacy object over a
	// segment it cannot see). The applier reads both formats regardless.
	CDCChangeLogCoalesce *bool `toml:"cdc_changelog_coalesce"`

	// Seed intra-read flush: if > 0, the Zerobus stream is flushed after every
	// CDCSeedMaxFlushBytes of ingested JSON within a single read (chunk or
	// snapshot), bounding SDK buffer memory for wide/long reads. 0 (default)
	// disables intra-read flushing; the stream is still flushed after each
	// keyset chunk and at the end of every table.
	CDCSeedMaxFlushBytes int64 `toml:"cdc_seed_max_flush_bytes"`

	// Serialized-record cap for every Zerobus ingest (stream, seed, repair
	// seed). The transport rejects a record above its 10 MiB message limit,
	// and the rejection is permanent: the applier would retry the same
	// segment for ever and replication for the whole environment would stop
	// behind one oversized row. A record above the cap is shrunk instead
	// (cdc_record_size.go): its largest non-key column values become NULL and
	// the drop is logged with the row's key. 0 = default (9 MiB); keep it
	// below the transport limit.
	CDCMaxRecordBytes int64 `toml:"cdc_max_record_bytes"`

	// Delta target schema for ALL CDC writes (raw tables, views, seed, the
	// bootstrap TRUNCATE). Empty = share databricks_schema (local dev). Real
	// environments MUST set a separate schema (values derive lakehouse_cdc_<env>).
	CDCDatabricksSchema string `toml:"cdc_databricks_schema"`

	// Change-log + coordination-state store (cdc_store.go): one bucket shared
	// by all Remediation Orchestrator replicas. Backend "s3" (default — rook RGW in-cluster,
	// MinIO on the local rig, AWS; static credentials from the process env
	// CDC_CHANGELOG_ACCESS_KEY_ID / _SECRET_ACCESS_KEY) or "gcs" (native
	// Google Cloud Storage over Application Default Credentials — GKE
	// Workload Identity in-cluster, no static secret; for the site-decoupled
	// GKE clusters, which have no rook). cdc_changelog_s3_prefix is the key
	// prefix inside the bucket for BOTH backends.
	CDCChangeLogBackend       string `toml:"cdc_changelog_backend"` // "s3" (default) | "gcs"
	CDCChangeLogS3Bucket      string `toml:"cdc_changelog_s3_bucket"`
	CDCChangeLogGCSBucket     string `toml:"cdc_changelog_gcs_bucket"`      // GCS bucket (backend=gcs)
	CDCChangeLogS3Prefix      string `toml:"cdc_changelog_s3_prefix"`       // optional key prefix inside the bucket (both backends)
	CDCChangeLogS3EndpointURL string `toml:"cdc_changelog_s3_endpoint_url"` // S3-compatible endpoint (path-style); empty = real AWS

	// Table selection: cdc_all_tables replicates every public base table; else
	// cdc_source_tables (explicit list) is used.
	CDCAllTables    bool     `toml:"cdc_all_tables"`
	CDCSourceTables []string `toml:"cdc_source_tables"`

	// Read-only replica DSN the seed reads from (chunked, at the slot's
	// consistent point). Validated by the same host allowlist as the source
	// (validateReplicationDSN). Keep the slot itself on the primary
	// (cdc_replication_connection_string); this is only for the seed reads.
	CDCReadOnlyConnString string `toml:"cdc_read_only_connection_string"`

	// Per-environment DSN allowlist for the CDC source (and the RO seed replica).
	// Empty (default) admits only the built-in LOCAL dev hosts and hard-refuses
	// production-looking hosts. When set, this list REPLACES the built-in local
	// list (exact host match, no wildcards).
	CDCAllowedSourceHosts []string `toml:"cdc_allowed_source_hosts"`

	// Extra tables to hold at REPLICA IDENTITY FULL beyond the mandatory no-PK
	// set. Applied by cdc-prepare-source.
	CDCRIFFullTables []string `toml:"cdc_rif_full_tables"`

	// Slot watchdog (layer-2 source safeguard). Warn at 50% / error at 80% of
	// cdc_slot_budget_bytes; drop the slot when over budget AND not draining for
	// 3 consecutive ticks, or when wal_status='lost'. cdc_slot_budget_bytes:
	// 0 = default (2 GiB); negative disables the size ladder.
	CDCSlotBudgetBytes    int64 `toml:"cdc_slot_budget_bytes"`
	CDCSlotMaxIdleSeconds int   `toml:"cdc_slot_max_idle_seconds"`

	// Manual slot-loss repair (cdc_repair.go): enables POST /lakehouse/cdc/repair and its hooks; off = the pipeline behaves exactly as before.
	CDCRepairEnabled bool `toml:"cdc_repair_enabled"`

	// The agentic-workflows gate (starlark.go): with cdc_enabled, exposes the lakehouse.cdc_* Starlark surface that
	// the cdc-ops programs call (reads and the mutating controls the routes offer). This is the one switch for the
	// feature on an environment: off = the module exposes nothing to scripts, and a program that calls lakehouse.cdc_*
	// fails at that call ("struct has no .cdc_status attribute"), as before.
	CDCAgenticWorkflowsEnabled bool `toml:"cdc_agentic_workflows_enabled"`
	// CDCCompactionStateTable is the fully qualified Delta table the history
	// compaction job keeps its state in (a per-schema row, a row per visited
	// table; its lock table sits beside it as compaction_lock). The script
	// read cdc_compaction_status looks only there; empty = the read reports
	// NOT_CONFIGURED.
	CDCCompactionStateTable string `toml:"cdc_compaction_state_table"`
}

// coalesceEnabled reports the effective cdc_changelog_coalesce value: on
// unless explicitly set to false (nil counts as on, so a caller that skipped
// InitDefaults sees the same default).
func (mc *ModuleConfig) coalesceEnabled() bool {
	return mc.CDCChangeLogCoalesce == nil || *mc.CDCChangeLogCoalesce
}

// InitDefaults initializes default values for the CDC config.
func (mc *ModuleConfig) InitDefaults() {
	// The slot/publication IDENTITY defaults apply regardless of cdc_enabled
	// (review 51fefb20): anything that ever references the slot must see the
	// same identity the enabled deployment used, never an empty name. (The
	// /stop route itself is gated on cdc_enabled — decision 2026-08-25; the
	// runbook order is /stop BEFORE disabling — but stable identity costs
	// nothing and removes the empty-name trap for good.)
	if mc.CDCSlotName == "" {
		mc.CDCSlotName = "lakehouse_cdc_m1"
	}
	if mc.CDCPublicationName == "" {
		mc.CDCPublicationName = "lakehouse_cdc_m1"
	}
	if mc.CDCEnabled {
		if mc.CDCChangeLogMaxBytes == 0 {
			mc.CDCChangeLogMaxBytes = 4 << 30 // 4 GiB safety cap
		}
		if mc.CDCChangeLogCoalesce == nil {
			on := true
			mc.CDCChangeLogCoalesce = &on
		}
		if mc.CDCPollSeconds == 0 {
			mc.CDCPollSeconds = 1
		}
		if mc.CDCSlotBudgetBytes == 0 {
			mc.CDCSlotBudgetBytes = 2 << 30 // 2 GiB retained-WAL budget
		}
		if mc.CDCSlotMaxIdleSeconds == 0 {
			mc.CDCSlotMaxIdleSeconds = 900 // notify when the slot hasn't confirmed for 15 min
		}
		if mc.CDCMaxRecordBytes == 0 {
			mc.CDCMaxRecordBytes = cdcDefaultMaxRecordBytes
		}
		if mc.CDCChangeLogBackend == "" {
			mc.CDCChangeLogBackend = "s3"
		}
	}
}

// Validate checks that the configuration is valid. CDC misconfiguration must
// fail at startup, not as an eternally-retrying bootstrap workflow.
func (mc ModuleConfig) Validate() error {
	if mc.CDCEnabled {
		if mc.CDCReplicationConnString == "" {
			return fmt.Errorf("cdc_replication_connection_string is required when cdc_enabled is set")
		}
		// DSN host-allowlist validation deliberately does NOT happen here:
		// Validate runs in the module constructor, and pgconn.ParseConfig may
		// read files (.pgpass, service files) — forbidden by constructorcheck.
		// The trust boundary is enforced at every connection open instead
		// (srcQueryPool / the seed pool call validateReplicationDSN), so a
		// bad host still fails closed on the pipeline's first operation.
		if mc.DatabricksPAT == "" || mc.DatabricksClientID == "" || mc.DatabricksClientSecret == "" || mc.ZerobusEndpoint == "" {
			return fmt.Errorf("cdc_enabled requires databricks_pat, databricks_client_id/secret and zerobus_endpoint")
		}
		if mc.CDCReadOnlyConnString == "" {
			return fmt.Errorf("cdc_enabled requires cdc_read_only_connection_string (the RO replica the seed reads)")
		}
		switch mc.CDCChangeLogBackend {
		case "", "s3":
			if mc.CDCChangeLogS3Bucket == "" {
				return fmt.Errorf("cdc_enabled requires cdc_changelog_s3_bucket (the change-log + state bucket)")
			}
		case "gcs":
			if mc.CDCChangeLogGCSBucket == "" {
				return fmt.Errorf("cdc_changelog_backend=gcs requires cdc_changelog_gcs_bucket")
			}
		default:
			return fmt.Errorf("cdc_changelog_backend must be \"s3\" or \"gcs\", got %q", mc.CDCChangeLogBackend)
		}
		// Fail fast on every field the pipeline needs at runtime (review
		// thread 522da12e): each omission below otherwise surfaces as the
		// manager retrying a deterministic bootstrap failure every minute
		// instead of a clear startup configuration error.
		if mc.DatabricksWorkspace == "" {
			return fmt.Errorf("cdc_enabled requires databricks_workspace_url")
		}
		if mc.DatabricksHTTPPath == "" {
			return fmt.Errorf("cdc_enabled requires databricks_http_path (warehouse for DDL/views)")
		}
		// A path of slashes only, or one that ends at the warehouses
		// collection (/sql/1.0/warehouses/), names no warehouse: no statement
		// client can be built from it (newSchemaManager), so every warehouse
		// read and DDL of the pipeline would fail at its first step.
		if extractWarehouseID(mc.DatabricksHTTPPath) == "" {
			return fmt.Errorf("cdc_enabled requires databricks_http_path to name a warehouse (/sql/1.0/warehouses/<warehouse-id>), got %q", mc.DatabricksHTTPPath)
		}
		if mc.DatabricksCatalog == "" {
			return fmt.Errorf("cdc_enabled requires databricks_catalog")
		}
		if mc.CDCDatabricksSchema == "" && mc.DatabricksSchema == "" {
			return fmt.Errorf("cdc_enabled requires cdc_databricks_schema (or the shared databricks_schema)")
		}
		if !mc.CDCAllTables && len(mc.CDCSourceTables) == 0 {
			return fmt.Errorf("cdc_enabled requires a table selection: cdc_all_tables=true or a non-empty cdc_source_tables")
		}
		if mc.CDCAllTables && len(mc.CDCSourceTables) > 0 {
			return fmt.Errorf("cdc_all_tables and cdc_source_tables are mutually exclusive")
		}
		// A negative cap would silently disable the change-log admission guard
		// (checks are written as `maxBytes > 0`).
		if mc.CDCChangeLogMaxBytes < 0 {
			return fmt.Errorf("cdc_changelog_max_bytes must be >= 0 (0 = default 4 GiB), got %d", mc.CDCChangeLogMaxBytes)
		}
		if mc.CDCSlotBudgetBytes < 0 {
			return fmt.Errorf("cdc_slot_budget_bytes must be >= 0, got %d", mc.CDCSlotBudgetBytes)
		}
		if mc.CDCMaxRecordBytes < 0 {
			return fmt.Errorf("cdc_max_record_bytes must be >= 0 (0 = default %d), got %d", cdcDefaultMaxRecordBytes, mc.CDCMaxRecordBytes)
		}
		// A credential expiry that is set must parse (RFC 3339 or YYYY-MM-DD):
		// a malformed date would read as "expiry not known" in the credential
		// status. Not set is valid.
		for _, expiry := range []struct{ key, value string }{
			{"databricks_client_secret_expires_at", mc.DatabricksClientSecretExpiresAt},
			{"databricks_pat_expires_at", mc.DatabricksPATExpiresAt},
		} {
			if _, err := parseExpiry(expiry.value); err != nil {
				return fmt.Errorf("%s: %w", expiry.key, err)
			}
		}
	}
	return nil
}
