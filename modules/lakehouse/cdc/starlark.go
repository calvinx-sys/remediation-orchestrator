// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// starlark.go — the lakehouse module's Starlark surface for CDC operations.
//
// A script workflow running inside the same process can call the CDC control
// plane directly instead of going through the HTTP routes (which answer per
// the API's RBAC and need a caller that can reach and authenticate to the API).
// Every function here wraps code the handlers and the manager already use;
// nothing in the manager, stager, applier, seed, views, prepare-source or
// repair workflows changes:
//
//	reads     cdc_status, cdc_slot, cdc_publication_diff, cdc_freshness, cdc_parity, cdc_credential_status, cdc_compaction_status
//	mutating  cdc_prepare_source, cdc_start, cdc_resume, cdc_stop, cdc_repair,
//	          cdc_drop_slot_remnant, cdc_ensure_raw_table
//
// The surface exists only when cdc_agentic_workflows_enabled is set beside cdc_enabled;
// otherwise the module exposes nothing to scripts, as before. Each function is
// one activity: the module keeps every credential (replication role, Databricks
// token or service principal, object store), scripts receive results only.
// Mutating functions keep the module-side guards the routes have (a stopped
// pipeline before footprint changes, the stopped-run record before a repair, a
// lost or unattended slot before a drop, a run the manager will continue
// before a resume) regardless of what a policy allowed,
// and return handles (workflow and run ids) so a decision record can point at
// them. On a multi-tenant deployment the functions run inside a tenant workflow, so
// the tenant identity the executor needs travels with the activity context.
package cdc

import (
	"bytes"
	"encoding/json"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// AgenticWorkflowsEnabled reports whether the Starlark surface is on: cdc_enabled and
// cdc_agentic_workflows_enabled together. Off by default on every environment.
func (mod *Service) AgenticWorkflowsEnabled() bool {
	return mod.cfg != nil && mod.cfg.CDCEnabled && mod.cfg.CDCAgenticWorkflowsEnabled
}

// cdcScriptNoArgs and cdcScriptTableArgs are the activity inputs: one struct
// in, one struct out, the shapes the dynamic loader supports.
type cdcScriptNoArgs struct{}

type cdcScriptTableArgs struct {
	Table string `json:"table"`
}

// cdcScriptSchemaArgs names a Delta schema other than the module's own: the
// compaction read can look at a schema the compaction job covers when the
// module's own is not among them (a test deployment, for example).
type cdcScriptSchemaArgs struct {
	Schema string `json:"schema"`
}

// cdcScriptTablesArgs names the tables a verification reads.
type cdcScriptTablesArgs struct {
	Tables []string `json:"tables"`
}

// cdcScriptFns are the activity handles of the surface, set by registerScriptActivities.
type cdcScriptFns struct {
	status          temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcStatusSnapshot]
	slot            temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcSlotResult]
	publicationDiff temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcPublicationDiffResult]
	freshness       temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcFreshnessResult]
	parity          temporalutil.ExecuteActivityFunc[cdcScriptTablesArgs, cdcParityResult]
	credentials     temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcCredentialStatus]
	compaction      temporalutil.ExecuteActivityFunc[cdcScriptSchemaArgs, cdcCompactionStatus]
	prepareSource   temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcWorkflowHandle]
	start           temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcWorkflowHandle]
	resume          temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcWorkflowHandle]
	stop            temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcStopResult]
	repair          temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcWorkflowHandle]
	dropSlotRemnant temporalutil.ExecuteActivityFunc[cdcScriptNoArgs, cdcDropSlotResult]
	ensureRawTable  temporalutil.ExecuteActivityFunc[cdcScriptTableArgs, cdcEnsureRawTableResult]
}

// cdcScriptOnce is the retry policy of the mutating functions: one attempt, so
// a start or a drop is never repeated by the activity machinery; the agent
// engine's approval binds the single call.
var cdcScriptOnce = &temporal.RetryPolicy{MaximumAttempts: 1}

// cdcScriptReadRetry retries a read once after a short wait.
var cdcScriptReadRetry = &temporal.RetryPolicy{InitialInterval: 5 * time.Second, MaximumAttempts: 2}

func (mod *Service) registerScriptActivities(w worker.Worker) {
	read := temporalutil.Timeout{StartToClose: 3 * time.Minute}
	fns := &cdcScriptFns{}
	fns.status = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_status", mod.cdcScriptStatusActivity, read, temporalutil.WithActivityRetryPolicy(cdcScriptReadRetry))
	fns.slot = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_slot", mod.cdcScriptSlotActivity, read, temporalutil.WithActivityRetryPolicy(cdcScriptReadRetry))
	fns.publicationDiff = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_publication_diff", mod.cdcScriptPublicationDiffActivity, temporalutil.Timeout{StartToClose: 15 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptReadRetry))
	fns.freshness = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_freshness", mod.cdcScriptFreshnessActivity, temporalutil.Timeout{StartToClose: 10 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptReadRetry))
	fns.compaction = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_compaction_status", mod.cdcScriptCompactionActivity, temporalutil.Timeout{StartToClose: 5 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptReadRetry))
	fns.parity = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_parity", mod.cdcScriptParityActivity, temporalutil.Timeout{StartToClose: 15 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptReadRetry))
	fns.credentials = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_credential_status", mod.cdcScriptCredentialStatusActivity, temporalutil.Timeout{StartToClose: 2 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptReadRetry))
	fns.prepareSource = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_prepare_source", mod.cdcScriptPrepareSourceActivity, temporalutil.Timeout{StartToClose: 2 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptOnce))
	fns.start = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_start", mod.cdcScriptStartActivity, temporalutil.Timeout{StartToClose: 2 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptOnce))
	fns.resume = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_resume", mod.cdcScriptResumeActivity, temporalutil.Timeout{StartToClose: 2 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptOnce))
	fns.stop = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_stop", mod.cdcScriptStopActivity, temporalutil.Timeout{StartToClose: cdcStopWaitMax + 3*time.Minute, HeartbeatTimeout: 2 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptOnce))
	fns.repair = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_repair", mod.cdcScriptRepairActivity, temporalutil.Timeout{StartToClose: 2 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptOnce))
	fns.dropSlotRemnant = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_drop_slot_remnant", mod.cdcScriptDropSlotRemnantActivity, temporalutil.Timeout{StartToClose: 2 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptOnce))
	fns.ensureRawTable = temporalutil.RegisterActivity(w, "lakehouse", "cdc_script_ensure_raw_table", mod.cdcScriptEnsureRawTableActivity, temporalutil.Timeout{StartToClose: 15 * time.Minute}, temporalutil.WithActivityRetryPolicy(cdcScriptOnce))
	mod.script = fns
}

// toDict renders an activity result as a Starlark-friendly dictionary keyed by
// the json names; integral numbers stay integers. It runs in workflow code: the
// encoding of a struct is ordered, and the map walk below mutates values in
// place by key, so the result does not depend on iteration order.
//
//workflowcheck:ignore deterministic: json encoding of a typed result, in-place normalization keyed by name
func toDict(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return normalizeNumbers(out).(map[string]any), nil
}

//workflowcheck:ignore deterministic: values are replaced in place by key, the order of the walk does not matter
func normalizeNumbers(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = normalizeNumbers(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = normalizeNumbers(val)
		}
		return t
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return f
		}
		return t.String()
	default:
		return v
	}
}

func dictResult[R any](ctx workflow.Context, f temporalutil.Future[R]) (map[string]any, error) {
	r, err := f.Get(ctx)
	if err != nil {
		return nil, err
	}
	return toDict(r)
}

// softReadError is what a read returns in place of raising when its caller asked
// for the soft form: the error's text under "error" and nothing else, so a
// caller that tests the key cannot mistake it for a reading.
func softReadError(err error) map[string]any {
	return map[string]any{"error": err.Error()}
}

// StarDict is the module's Starlark surface. Only called when AgenticWorkflowsEnabled.
func (mod *Service) StarDict() scriptrt.StarDict {
	if mod.script == nil {
		return scriptrt.StarDict{}
	}
	fns := mod.script
	none := []scriptrt.Param{}
	ret := func(doc string) []scriptrt.Return { return []scriptrt.Return{{Name: "result", Doc: doc}} }
	return scriptrt.StarDict{
		"cdc_status": scriptrt.MakeStarFn("CDC pipeline status for the caller's tenant: the manager, stager, applier, prepare-source and clean-source workflow states, the run manifest and the stopped-run record (read-only).", none,
			ret("dict: {cdc_enabled, all_tables, workflows: {label: status} (a Temporal status, NotFound for no execution, or Unknown(error) when the state could not be read), workflow_ids, pending_activities: {label: [{activity, state, attempt, maximum_attempts, last_failure, last_failure_timeout (the kind when the last failure was a Temporal timeout: Heartbeat is a lost worker), scheduled_ago_seconds, last_started_ago_seconds, last_heartbeat_ago_seconds, last_worker}]} (what a workflow waits on: attempts above 1 with a failure text are a retrying activity, a stall or a churn behind a Running state), manager_running (true only for a manager read as Running; false as well when its state is Unknown(...), which does not say that no manager runs), stream_blocked: {reason, workflow, activity, attempt, detail} when a pending activity failed on a fault no retry passes (reason source_truncate: a TRUNCATE on a published table, which the stager fails closed on at every attempt until a stop and a fresh start), manifest: {run_id, consistent_lsn, seed_complete, epoch, repair_pending, saved_at} or None, stopped_run: {run_id, epoch, slot_name, stopped_at} or None, state_store_error}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.status(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_slot": scriptrt.MakeStarFn("The configured replication slot's row on the source (presence, active, wal_status, LSNs, retained bytes against the watchdog budget) and whether a manager runs (read-only).", none,
			ret("dict: {slot_name, present, active, wal_status, restart_lsn, confirmed_flush_lsn, current_wal_lsn, retained_bytes, budget_bytes, budget_used_pct, max_idle_seconds, manager_running (None when the manager's state could not be read), workflow_state_error (why, in that case)}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.slot(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_publication_diff": scriptrt.MakeStarFn("The configured table list against the source publication and the raw Delta tables: unpublished tables, tables without a raw table, raw tables missing source columns, raw columns whose type is not the one the source column maps to (read-only; one DESCRIBE per table). Columns the raw table has and the source dropped are listed as extra_columns and are not drift. A failed read raises; with soft=True it returns {error} instead, for workflow code that has to go on without the diff (a program cannot catch an error).",
			[]scriptrt.Param{{Name: "soft", Doc: "Return {error: text} instead of raising when the read fails.", Optional: true, Default: false}},
			ret("dict: {publication, publication_exists, delta_schema, tables, published, unpublished, missing_raw_tables, missing_columns: {table: [columns]}, type_mismatches: {table: [{column, source_type, want_type, raw_type}]}, extra_columns: {table: [columns]}, drifted}; with soft=True and a failed read: {error}"),
			func(ctx workflow.Context, soft bool) (map[string]any, error) {
				r, err := dictResult(ctx, fns.publicationDiff(ctx, cdcScriptNoArgs{}))
				if err != nil && soft {
					return softReadError(err), nil
				}
				return r, err
			}),
		"cdc_freshness": scriptrt.MakeStarFn("Delta liveness: the highest committed source LSN in each raw table against the primary's current WAL position, with a credential probe first, and before the probe the bytes the run's change log holds: what is staged and not applied yet, the applier's backlog, which the slot does not show because the stager confirms once a change is staged (read-only; the module's own Databricks credentials).", none,
			ret("dict: {probe_ok, auth_error, error, delta_schema, current_wal_lsn, current_wal_bytes, change_log_bytes (-1 when not read), change_log_run_id, change_log_error, tables: [{table, max_commit_lsn, bytes_behind, empty, ahead_of_wal_sample, error}], tables_checked, tables_empty, max_bytes_behind}; in a table row empty is true only for a raw table without rows (a highest LSN that could not be read is the row's error), and ahead_of_wal_sample is set when the raw table already held a commit past current_wal_lsn, which is sampled before the warehouse is asked: that gap is not measured and bytes_behind is 0, never negative"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.freshness(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_parity": scriptrt.MakeStarFn("Row-count parity between source tables and their deduplicated Delta views (v_bg_<table>), with the module's own credentials; an empty list means every configured table (read-only; meaningful when the pipeline is quiescent).",
			[]scriptrt.Param{{Name: "tables", Doc: "Source table names to compare; empty for all configured tables.", Optional: true, Default: []string{}}},
			ret("dict: {tables: [{table, pg_rows, delta_rows, match, view_missing, raw_rows, error}], checked, matched, unchecked, all_match}; all_match is true only when every requested table was compared and matched (unchecked counts the tables whose row carries an error); view_missing marks a table whose dedup view does not exist yet: it is not compared and counts as unchecked, and raw_rows is its raw table's row count, for information only"),
			func(ctx workflow.Context, tables []string) (map[string]any, error) {
				return dictResult(ctx, fns.parity(ctx, cdcScriptTablesArgs{Tables: tables}))
			}),
		"cdc_compaction_status": scriptrt.MakeStarFn("The history compaction's state for a Delta schema, from the compaction job's own state table (never the raw tables): OK, STALE (the daily job has not observed the schema for 36 h), WAITING (no cutoff yet), WINDOW_NOT_KEPT (a hot table the last pass did not stamp: its statements failed), RUNNING, NOT_COVERED, NOT_CONFIGURED or UNKNOWN (a statement of the read failed, or a hot table's old row carries a skip reason that cannot tell a skip from a failure), with the numbers behind it (read-only).",
			[]scriptrt.Param{{Name: "schema", Doc: "The Delta schema to look at; empty for the module's own.", Optional: true, Default: ""}},
			ret("dict: {state_table, catalog, schema, state, reason, schema_row, updated_at, updated_ago_hours, cutoff_lsn, max_lsn_now, observations, rows_observed, last_reason, tables_visited, tables_compacted_last_pass, rewrites_total, last_compacted_at, last_compacted_ago_hours, hot_tables: [{table, last_action, last_reason, updated_at, compacted_at, missed_last_pass, last_pass_unknown}], hot_tables_missed_last_pass (a hot table the last pass did not stamp), hot_tables_last_pass_unknown (not stamped either, but the row's last reason is a skip the job decides before its statements run, an empty or unkeyed table, recorded by an earlier pass: still skipped or failed since, the row cannot say), hot_tables_absent (no row at all: never seen with data on this deployment, never a missed pass), running, lock_holder, lock_expires_at, error}"),
			func(ctx workflow.Context, schema string) (map[string]any, error) {
				return dictResult(ctx, fns.compaction(ctx, cdcScriptSchemaArgs{Schema: schema}))
			}),
		"cdc_credential_status": scriptrt.MakeStarFn("Days left on the module's own Databricks credentials, for the credential-lifecycle reminder: the PAT's nearest expiry from the token API (the caller's tokens; the API does not say which is in use) and the SP secret's expiry from the deployment's configuration; nothing is rotated and no credential value is returned (read-only).",
			nil,
			ret("dict: {checked_at, pat_tokens, pat_nearest_expiry, pat_days_left, pat_source, pat_error, auth_error, sp_client_id, sp_secret_expires_at, sp_secret_days_left, sp_secret_source, nearest_expiry_days_left, nearest_credential}; a days_left value is None when the expiry is not known and negative when the credential already expired (-1 within the first day after the expiry); auth_error is true when the token API refused the credential (HTTP 401, or 403 without the API's PERMISSION_DENIED code), and a caller that may not list tokens has the denial in pat_error with auth_error false"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.credentials(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_prepare_source": scriptrt.MakeStarFn("Start the prepare-source workflow (publication, replica identity) for the caller's tenant. Mutating: refused while any pipeline workflow runs; a prepare-source that already runs is reported with started false and its ids.", none,
			ret("dict: {started, workflow_id, run_id, refused, message}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.prepareSource(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_start": scriptrt.MakeStarFn("Start the cdc-manager without looking at the state first: with no manifest (or a manifest with neither a complete seed nor a consistent point) it bootstraps, which truncates the raw tables and re-seeds; on an intact manifest and slot it continues that run (cdc_resume starts only in that case); a running manager is reported with started false and its ids, not restarted. Mutating, high tier.", none,
			ret("dict: {started, workflow_id, run_id, refused, message}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.start(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_resume": scriptrt.MakeStarFn("Start the cdc-manager only on a run it will continue: a manifest that is not a pending repair, with its slot present and its WAL not lost, and either a complete seed (the manager restarts the consumers and watches) or a consistent point (it finishes the seed). Any other state is refused with what a start would do there instead, and a manager that already runs is reported with started false, and one whose state could not be read is refused; the manager is started resume-only for that run and epoch, so it fails, before any cleanup or bootstrap, when its first look does not show that run with a usable slot (a full stop, a replaced run or a lost slot in between); nothing is truncated and no slot is created or dropped. Mutating.", none,
			ret("dict: {started, workflow_id, run_id, cdc_run_id, epoch, refused, message}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.resume(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_stop": scriptrt.MakeStarFn("Full teardown: cancel the consumers and the manager, wait until they stopped, drop the slot and remove the manifest. Mutating; idempotent.", none,
			ret("dict: {cancelled, still_running, slot_dropped, manifest_removed, refused, warning}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.stop(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_repair": scriptrt.MakeStarFn("Start the slot-loss repair for the run the manager stopped (needs the stopped-run record and cdc_repair_enabled); refused, with the running execution's ids, while the manager or a repair runs. Mutating.", none,
			ret("dict: {started, workflow_id, run_id, cdc_run_id, epoch, refused, message}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.repair(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_drop_slot_remnant": scriptrt.MakeStarFn("Drop the configured slot only when PostgreSQL reports its WAL lost, or when nothing attends it (no walsender holds it and neither the manager nor the stager runs); an attended slot, or one whose workflows' state could not be read, is refused. A lost slot is dropped whatever holds it, but only while it is still lost, so a slot of the same name created after the check is refused, not dropped; an unattended one only while it is still inactive, so one a walsender attaches to after the check is refused, not dropped. Mutating, high tier.", none,
			ret("dict: {slot_name, present, active, wal_status, manager_running, stager_running, workflow_state_error, allowed, reason, dropped}"),
			func(ctx workflow.Context) (map[string]any, error) {
				return dictResult(ctx, fns.dropSlotRemnant(ctx, cdcScriptNoArgs{}))
			}),
		"cdc_ensure_raw_table": scriptrt.MakeStarFn("Create the raw Delta table for one configured source table, or add the source columns it misses (the applier's own ensure path; DDL on Delta). Mutating.",
			[]scriptrt.Param{{Name: "table", Doc: "The source table name (must be in the deployment's CDC table list)."}},
			ret("dict: {table, delta_table, created, columns_added, refused}"),
			func(ctx workflow.Context, table string) (map[string]any, error) {
				return dictResult(ctx, fns.ensureRawTable(ctx, cdcScriptTableArgs{Table: table}))
			}),
	}
}
