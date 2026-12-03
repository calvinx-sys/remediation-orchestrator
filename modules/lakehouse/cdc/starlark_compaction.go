// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// starlark_compaction.go — the history compaction's state on the CDC script surface, read from the
// compaction job's own state table.
package cdc

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// cdcCompactionStatus is the history compaction's state for one Delta schema,
// read from the compaction job's own state table (its per-schema row, its
// per-table rows and its lock), never from the raw tables: compacted rows keep
// their original commit LSN, so the raw tables cannot say when they were last
// compacted. The thresholds are the job owner's and day-sized, the job is
// daily. Every pass stamps the per-schema row and every table row it writes
// with the same time, and a table whose statements failed is not written, so
// "a hot table older than the schema row" is the one exact sign that the window
// was not kept; compacted_at ages legitimately (an idle schema, a young one, a
// stopped pipeline) and is shown as information only. One kind of old row says
// nothing: a table the job skips before its statements run is not re-stamped,
// so an old row with such a reason is unknown, not a missed pass (addHotTable).
type cdcCompactionStatus struct {
	StateTable            string             `json:"state_table"`
	Catalog               string             `json:"catalog"`
	Schema                string             `json:"schema"`
	State                 string             `json:"state"` // OK, STALE, RUNNING, WAITING, WINDOW_NOT_KEPT, NOT_COVERED, NOT_CONFIGURED, UNKNOWN
	Reason                string             `json:"reason"`
	SchemaRow             bool               `json:"schema_row"`
	UpdatedAt             string             `json:"updated_at,omitempty"`
	UpdatedAgoHours       int64              `json:"updated_ago_hours"` // -1 when unknown; computed by the warehouse, not from a rendered string
	CutoffLSN             int64              `json:"cutoff_lsn"`
	MaxLSNNow             int64              `json:"max_lsn_now"`
	Observations          int64              `json:"observations"`
	RowsObserved          int64              `json:"rows_observed"`
	LastReason            string             `json:"last_reason,omitempty"`
	TablesVisited         int64              `json:"tables_visited"`
	TablesCompactedLast   int64              `json:"tables_compacted_last_pass"` // rows the last pass stamped (not older than the per-schema row) whose last_action is compacted
	RewritesTotal         int64              `json:"rewrites_total"`             // lifetime rewrites over the schema
	LastCompactedAt       string             `json:"last_compacted_at,omitempty"`
	LastCompactedAgoHours int64              `json:"last_compacted_ago_hours"` // information only: compacted_at moves only when a table had enough removable history
	HotTables             []cdcCompactionHot `json:"hot_tables"`
	HotTablesMissedLast   []string           `json:"hot_tables_missed_last_pass"`  // a hot table whose row the last pass did not stamp: its statements failed
	HotTablesUnknownLast  []string           `json:"hot_tables_last_pass_unknown"` // a hot table the last pass did not stamp whose row carries a pre-statement skip reason from an earlier pass: still skipped, or failed since; the row cannot say
	HotTablesAbsent       []string           `json:"hot_tables_absent"`            // a hot table with no row at all: never seen with data on this deployment (a Kubernetes-only deployment has no SLURM rows); never a missed pass
	Running               bool               `json:"running"`
	LockHolder            string             `json:"lock_holder,omitempty"`
	LockExpiresAt         string             `json:"lock_expires_at,omitempty"`
	Error                 string             `json:"error,omitempty"`
}

// cdcCompactionHot is one hot table's row in the state table: what the last
// pass did with it, and whether the pass stamped it at all.
type cdcCompactionHot struct {
	Table          string `json:"table"`
	LastAction     string `json:"last_action"`
	LastReason     string `json:"last_reason"`
	UpdatedAt      string `json:"updated_at"`
	CompactedAt    string `json:"compacted_at,omitempty"`
	MissedLastPass bool   `json:"missed_last_pass"`
	// LastPassUnknown is set instead of MissedLastPass for a row the last pass
	// did not stamp whose last reason is a skip from an earlier pass.
	LastPassUnknown bool `json:"last_pass_unknown"`
}

// cdcCompactionHotTables grow every day on every environment kind; they are the
// scope of the "missed the last pass" check, so a dropped or emptied table's
// lingering old row cannot trip it (empty tables write no row).
var cdcCompactionHotTables = []string{"datacenter_nodes", "slurm_nodes", "slurm_nodes_partitions", "kubernetes_nodes"}

var plainIdent = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// cdcScriptCompactionActivity reads the compaction job's state for the schema:
// three sub-second statements over its state table (about 600 rows in all) and
// one over its lock. It never touches the raw tables and never writes.
func (mod *Service) cdcScriptCompactionActivity(ctx context.Context, args cdcScriptSchemaArgs) (*cdcCompactionStatus, error) {
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	res := &cdcCompactionStatus{StateTable: mod.cfg.CDCCompactionStateTable, Catalog: mod.cfg.DatabricksCatalog, Schema: ctrl.deltaSchema(), HotTables: []cdcCompactionHot{}, HotTablesMissedLast: []string{}, HotTablesUnknownLast: []string{}, HotTablesAbsent: []string{}}
	if args.Schema != "" {
		res.Schema = args.Schema
	}
	if res.StateTable == "" {
		res.State, res.Reason = "NOT_CONFIGURED", "cdc_compaction_state_table is not set: the compaction job's state table is where this read looks"
		return res, nil
	}
	if !plainIdent.MatchString(res.Catalog) || !plainIdent.MatchString(res.Schema) {
		return nil, fmt.Errorf("catalog %q or schema %q is not a plain identifier", res.Catalog, res.Schema)
	}
	sm, err := newSchemaManager(ctrl.databricksConfig(), ctrl.mc.DatabricksPAT, ctrl.logger)
	if err != nil {
		// A warehouse client that cannot be built leaves the state unread, as
		// a failed statement does: a script reads this from workflow code,
		// which cannot catch an error.
		return compactionUnreadable(res, "the warehouse client could not be built, so the state table", err), nil
	}
	where := fmt.Sprintf("catalog = '%s' AND schema = '%s'", res.Catalog, res.Schema)
	res.UpdatedAgoHours, res.LastCompactedAgoHours = -1, -1
	// Ages are computed by the warehouse (timestampdiff against its clock), never parsed
	// from a rendered string whose time zone is the session's.
	rows, err := runStatementRows(ctx, sm, fmt.Sprintf(
		"SELECT cutoff_lsn, CAST(updated_at AS STRING), timestampdiff(HOUR, updated_at, current_timestamp()), last_reason, try_element_at(observations, -1).max_lsn, size(observations), rows_observed FROM %s WHERE `table` = '__schema__' AND %s",
		res.StateTable, where))
	if err != nil {
		return compactionUnreadable(res, "the state table", err), nil
	}
	if len(rows) > 0 && len(rows[0]) >= 7 {
		r := rows[0]
		res.SchemaRow = true
		res.CutoffLSN, _ = cellInt64(r[0])
		res.UpdatedAt = cellString(r[1])
		if h, ok := cellInt64(r[2]); ok {
			res.UpdatedAgoHours = h
		}
		res.LastReason = cellString(r[3])
		res.MaxLSNNow, _ = cellInt64(r[4])
		res.Observations, _ = cellInt64(r[5])
		res.RowsObserved, _ = cellInt64(r[6])
	}
	// A row the last pass did not stamp keeps the action of an earlier pass, so
	// the compacted count takes only the rows not older than the per-schema
	// row; the visited count, the lifetime rewrites and the last rewrite's time
	// take every row.
	if rows, err = runStatementRows(ctx, sm, fmt.Sprintf(
		"SELECT count(*), sum(CASE WHEN last_action = 'compacted' AND stamped THEN 1 ELSE 0 END), sum(coalesce(rewrites, 0)), CAST(max(compacted_at) AS STRING), timestampdiff(HOUR, max(compacted_at), current_timestamp()) FROM (SELECT last_action, rewrites, compacted_at, (updated_at >= (SELECT max(updated_at) FROM %s WHERE `table` = '__schema__' AND %s)) AS stamped FROM %s WHERE `table` <> '__schema__' AND %s) AS visited",
		res.StateTable, where, res.StateTable, where)); err != nil {
		return compactionUnreadable(res, "the state table's per-table rows", err), nil
	}
	if len(rows) > 0 && len(rows[0]) >= 5 {
		res.TablesVisited, _ = cellInt64(rows[0][0])
		res.TablesCompactedLast, _ = cellInt64(rows[0][1])
		res.RewritesTotal, _ = cellInt64(rows[0][2])
		res.LastCompactedAt = cellString(rows[0][3])
		if h, ok := cellInt64(rows[0][4]); ok {
			res.LastCompactedAgoHours = h
		}
	}
	quoted := make([]string, len(cdcCompactionHotTables))
	for i, t := range cdcCompactionHotTables {
		quoted[i] = "'" + t + "'"
	}
	// A hot table's row older than the schema row was not written by the last pass.
	if rows, err = runStatementRows(ctx, sm, fmt.Sprintf(
		"SELECT `table`, last_action, last_reason, CAST(updated_at AS STRING), CAST(compacted_at AS STRING), (updated_at < (SELECT max(updated_at) FROM %s WHERE `table` = '__schema__' AND %s)) FROM %s WHERE %s AND `table` IN (%s)",
		res.StateTable, where, res.StateTable, where, strings.Join(quoted, ", "))); err != nil {
		return compactionUnreadable(res, "the hot tables' rows", err), nil
	}
	for _, r := range rows {
		if len(r) < 6 {
			continue
		}
		res.addHotTable(cdcCompactionHot{Table: cellString(r[0]), LastAction: cellString(r[1]), LastReason: cellString(r[2]), UpdatedAt: cellString(r[3]), CompactedAt: cellString(r[4]), MissedLastPass: cellBool(r[5])})
	}
	seen := map[string]bool{}
	for _, h := range res.HotTables {
		seen[h.Table] = true
	}
	for _, t := range cdcCompactionHotTables {
		if !seen[t] {
			res.HotTablesAbsent = append(res.HotTablesAbsent, t)
		}
	}
	if lockTable, ok := compactionLockTable(res.StateTable); ok {
		rows, err = runStatementRows(ctx, sm, fmt.Sprintf("SELECT holder, CAST(expires_at AS STRING), (expires_at > current_timestamp()) FROM %s WHERE name = 'compaction'", lockTable))
		switch {
		case err == nil:
			if len(rows) > 0 && len(rows[0]) >= 3 {
				res.LockHolder = cellString(rows[0][0])
				res.LockExpiresAt = cellString(rows[0][1])
				res.Running = res.LockHolder != "" && cellBool(rows[0][2])
			}
		case isMissingObjectError(err):
			// No lock table: nothing holds the lock.
		default:
			return compactionUnreadable(res, "the compaction lock", err), nil
		}
	}
	res.State, res.Reason = classifyCompaction(res)
	return res, nil
}

// compactionLockTable names the lock table that sits beside the state table:
// the state table's name with the compaction_state at the end of its last
// identifier replaced by compaction_lock. The identifier's quoting is kept, so
// `a`.`b`.`compaction_state` gives `a`.`b`.`compaction_lock`. A state table
// whose name does not end that way has no lock table to derive.
func compactionLockTable(stateTable string) (string, bool) {
	name, quote := stateTable, ""
	if strings.HasSuffix(name, "`") {
		name, quote = strings.TrimSuffix(name, "`"), "`"
	}
	if !strings.HasSuffix(name, "compaction_state") {
		return "", false
	}
	return strings.TrimSuffix(name, "compaction_state") + "compaction_lock" + quote, true
}

// compactionUnreadable marks the status unknown after one of the read's
// statements failed. A counter left at zero, a hot-table list left empty or a
// lock left unread would otherwise read as a pass that visited nothing, missed
// nothing and is not running.
func compactionUnreadable(res *cdcCompactionStatus, what string, err error) *cdcCompactionStatus {
	res.State, res.Error = "UNKNOWN", err.Error()
	res.Reason = what + " could not be read"
	return res
}

// addHotTable records one hot table's row. A row the last pass did not stamp
// is a missed pass (its statements failed), unless its last reason is a
// pre-statement skip (hotTableSkippedByDesign). The job does not re-stamp a
// table it skips, so that reason is from an earlier pass: it cannot tell a
// table the job still skips from one that has rows now and failed. Such a row
// is unknown, neither a missed pass nor a kept window.
func (r *cdcCompactionStatus) addHotTable(h cdcCompactionHot) {
	if h.MissedLastPass && hotTableSkippedByDesign(h) {
		h.MissedLastPass, h.LastPassUnknown = false, true
	}
	r.HotTables = append(r.HotTables, h)
	switch {
	case h.MissedLastPass:
		r.HotTablesMissedLast = append(r.HotTablesMissedLast, h.Table)
	case h.LastPassUnknown:
		r.HotTablesUnknownLast = append(r.HotTablesUnknownLast, h.Table)
	}
}

// hotTableSkippedByDesign reports whether the row's last reason is one of the
// compaction job's three pre-statement outcomes: "empty table", "no v_bg view
// (not a keyed pipeline table)" and "singleton table (no key)". The job
// decides them before its statements run and does not re-stamp the row; every
// other outcome re-stamps it each pass. A row with such a reason stays old
// across passes, so its age alone is not evidence of a failed pass.
func hotTableSkippedByDesign(h cdcCompactionHot) bool {
	r := strings.ToLower(h.LastReason)
	for _, p := range []string{"empty table", "no v_bg view", "singleton table"} {
		if strings.HasPrefix(r, p) {
			return true
		}
	}
	return false
}

// classifyCompaction applies the compaction owner's thresholds.
func classifyCompaction(r *cdcCompactionStatus) (string, string) {
	switch {
	case r.Running:
		return "RUNNING", "the compaction job holds its lock: a pass is in progress"
	case !r.SchemaRow:
		return "NOT_COVERED", "no per-schema row in the state table: the job does not cover this schema, or has never run"
	case r.UpdatedAgoHours < 0:
		return "UNKNOWN", "the per-schema row's updated_at could not be read"
	case r.UpdatedAgoHours > 36:
		return "STALE", fmt.Sprintf("the daily job last observed this schema %d hours ago: it failed, was paused or dropped the schema", r.UpdatedAgoHours)
	case r.CutoffLSN == 0 || strings.HasPrefix(r.LastReason, "no table could answer"):
		return "WAITING", "the pass observed the schema but derived no cutoff yet (expected for an idle or a young schema; two days running on a streaming schema is worth a look): " + r.LastReason
	case len(r.HotTablesMissedLast) > 0:
		return "WINDOW_NOT_KEPT", "not processed by the last pass (its statements failed; see the job run's errors): " + strings.Join(r.HotTablesMissedLast, ", ")
	case len(r.HotTablesUnknownLast) > 0:
		return "UNKNOWN", "not stamped by the last pass, with a skip reason (an empty or unkeyed table) from an earlier pass, which cannot tell a table the job still skips from one whose statements failed: " + strings.Join(r.HotTablesUnknownLast, ", ")
	default:
		return "OK", fmt.Sprintf("observed %d h ago, cutoff %d against %d now, %d of %d visited tables compacted in the last pass, %d rewrites in all, last rewrite %d h ago",
			r.UpdatedAgoHours, r.CutoffLSN, r.MaxLSNNow, r.TablesCompactedLast, r.TablesVisited, r.RewritesTotal, r.LastCompactedAgoHours)
	}
}
