// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// starlark_warehouse.go — the warehouse diagnostics of the CDC script surface: freshness of the raw
// tables against the WAL head, row-count parity against the deduplicated views, and the statement helpers
// both use.
package cdc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// cdcFreshnessResult is the Delta side of liveness: the highest committed
// source LSN each raw table holds, against the primary's current WAL position,
// read with the module's own Databricks credentials (one probe statement, then
// one aggregate statement over the configured tables, per table on failure).
type cdcFreshnessResult struct {
	ProbeOK         bool                `json:"probe_ok"`
	AuthError       bool                `json:"auth_error"`
	Error           string              `json:"error,omitempty"`
	DeltaSchema     string              `json:"delta_schema"`
	CurrentWalLSN   string              `json:"current_wal_lsn"`
	CurrentWalBytes int64               `json:"current_wal_bytes"`
	Tables          []cdcTableFreshness `json:"tables"`
	TablesChecked   int                 `json:"tables_checked"`
	TablesEmpty     int                 `json:"tables_empty"`
	MaxBytesBehind  int64               `json:"max_bytes_behind"`
	// ChangeLogBytes is what the run's change log holds now: changes the stager
	// staged and the applier has not applied and pruned yet. The stager confirms
	// to the source as soon as a change is staged, so the slot drains while the
	// applier is behind or failing; this number is where that backlog shows.
	// -1 when it could not be read (ChangeLogError says why).
	ChangeLogBytes int64  `json:"change_log_bytes"`
	ChangeLogRunID string `json:"change_log_run_id,omitempty"`
	ChangeLogError string `json:"change_log_error,omitempty"`
	Note           string `json:"note,omitempty"` // how the read was answered when not by the one-statement form
}

// cdcChangeLogSizeBudget bounds the backlog reading: the size is a full listing
// of the run's namespace, which grows with the backlog it measures.
const cdcChangeLogSizeBudget = 45 * time.Second

// changeLogBacklog returns the bytes the current run's change log holds and
// the run it belongs to. No manifest means no run and nothing to measure.
func changeLogBacklog(ctx context.Context, cs cdcStore) (int64, string, error) {
	m, err := readManifest(ctx, cs)
	if err != nil {
		return -1, "", fmt.Errorf("read manifest: %w", err)
	}
	if m == nil {
		return -1, "", errors.New("no run manifest: no change log to measure")
	}
	cl, err := cs.changeLogFor(m.RunID)
	if err != nil {
		return -1, m.RunID, fmt.Errorf("open change log: %w", err)
	}
	n, err := cl.SizeBytes(ctx)
	if err != nil {
		return -1, m.RunID, err
	}
	return n, m.RunID, nil
}

// readChangeLogBacklog fills the freshness result's backlog fields; a failure is
// reported in the result and never fails the reading.
func (mod *Service) readChangeLogBacklog(ctx context.Context, res *cdcFreshnessResult) {
	res.ChangeLogBytes = -1
	cs, err := openStateStore(ctx, mod.cfg)
	if err != nil {
		res.ChangeLogError = "open state store: " + err.Error()
		return
	}
	defer func() { _ = cs.close() }()
	bctx, cancel := context.WithTimeout(ctx, cdcChangeLogSizeBudget)
	defer cancel()
	n, runID, err := changeLogBacklog(bctx, cs)
	res.ChangeLogRunID = runID
	if err != nil {
		res.ChangeLogError = err.Error()
		return
	}
	res.ChangeLogBytes = n
}

type cdcTableFreshness struct {
	Table        string `json:"table"`
	MaxCommitLSN int64  `json:"max_commit_lsn"` // 0 when the raw table has no rows
	BytesBehind  int64  `json:"bytes_behind"`   // the sampled WAL position minus the highest committed LSN seen; never negative
	Empty        bool   `json:"empty"`
	// AheadOfWALSample is set when the raw table already holds a commit past
	// the WAL position the read sampled before it asked the warehouse: the
	// pipeline applied it in between. The two readings are then not
	// comparable: the gap is not measured, BytesBehind stays 0, and the table
	// is at least as fresh as the sample.
	AheadOfWALSample bool   `json:"ahead_of_wal_sample,omitempty"`
	Error            string `json:"error,omitempty"`
}

// setMaxCommitLSN records the max(commit LSN) cell of a raw table against the
// WAL position the read sampled. NULL is the aggregate of a table without
// rows: the one reading of an empty table. Any other value that is not a
// number is the row's error. An LSN past the sampled position is marked
// (AheadOfWALSample) and never reported as a negative gap.
func (row *cdcTableFreshness) setMaxCommitLSN(cell interface{}, walBytes int64) {
	if cell == nil {
		row.Empty = true
		return
	}
	n, ok := cellInt64(cell)
	if !ok {
		row.Error = fmt.Sprintf("the highest commit LSN is not a number (%v)", cell)
		return
	}
	row.MaxCommitLSN = n
	if n > walBytes {
		row.AheadOfWALSample = true
		return
	}
	row.BytesBehind = walBytes - n
}

// isAuthError reports a Databricks call refused for its credential: answered
// with HTTP 401 or 403, or with the API's UNAUTHENTICATED or PERMISSION_DENIED
// error code. The response's status and code decide, never the message text,
// where the same digits occur in a port, a request id or a statement id.
func isAuthError(err error) bool {
	var apiErr *databricksAPIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.Status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return true
	}
	return apiErr.Code == "UNAUTHENTICATED" || apiErr.Code == "PERMISSION_DENIED"
}

// isPermissionDenied reports a call the API refused to a caller it
// authenticated: its PERMISSION_DENIED error code. A credential the API does
// not accept is answered with 401, or with 403 and no such code.
func isPermissionDenied(err error) bool {
	var apiErr *databricksAPIError
	return errors.As(err, &apiErr) && apiErr.Code == "PERMISSION_DENIED"
}

// runScalarStatement executes one statement and returns its rows.
func runStatementRows(ctx context.Context, sm *schemaManager, statement string) ([][]interface{}, error) {
	resp, err := sm.executeSQL(ctx, statement)
	if err != nil {
		return nil, err
	}
	resp, err = sm.awaitSQLResult(ctx, resp)
	if err != nil {
		return nil, err
	}
	if resp.Status.State != "SUCCEEDED" {
		msg := resp.Status.State
		if resp.Status.Error != nil {
			msg += ": " + resp.Status.Error.Message
		}
		return nil, errors.New(msg)
	}
	if resp.Result == nil {
		return nil, nil
	}
	return resp.Result.DataArray, nil
}

// statementCount runs a statement that returns one count.
func statementCount(ctx context.Context, sm *schemaManager, statement string) (int64, error) {
	rows, err := runStatementRows(ctx, sm, statement)
	if err != nil {
		return 0, err
	}
	return scalarCount(rows)
}

// scalarCount reads the one count a statement returned. A result without a
// usable count cell is an error: it is never read as zero, which would pass
// for an empty table or an empty schema.
func scalarCount(rows [][]interface{}) (int64, error) {
	if len(rows) == 0 || len(rows[0]) == 0 {
		return 0, errors.New("the statement returned no count")
	}
	n, ok := cellInt64(rows[0][0])
	if !ok {
		return 0, fmt.Errorf("the statement returned no usable count (%v)", rows[0][0])
	}
	return n, nil
}

// cellInt64 reads a numeric cell the Statement API returns as a string.
func cellInt64(v interface{}) (int64, bool) {
	switch t := v.(type) {
	case nil:
		return 0, false
	case string:
		if t == "" {
			return 0, false
		}
		n, err := strconv.ParseInt(t, 10, 64)
		return n, err == nil
	case float64:
		return int64(t), true
	case json.Number:
		n, err := t.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}

// cdcFreshnessUnionBudget bounds the one-statement form of the freshness read;
// past it the per-table statements answer (see cdcScriptFreshnessActivity).
const cdcFreshnessUnionBudget = 90 * time.Second

// cellString reads a text cell of the Statement API.
func cellString(v interface{}) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	default:
		return fmt.Sprint(t)
	}
}

// sqlStringLiteral writes s as a string literal of the warehouse's SQL
// dialect, in which a backslash escapes the character after it. A quote or a
// backslash in a name stays part of the value and cannot end the literal.
func sqlStringLiteral(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// cellBool reads a boolean cell of the Statement API.
func cellBool(v interface{}) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(t, "true")
	default:
		return false
	}
}

func (mod *Service) cdcScriptFreshnessActivity(ctx context.Context, _ cdcScriptNoArgs) (*cdcFreshnessResult, error) {
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	srcPool, err := ctrl.srcQueryPool(ctx)
	if err != nil {
		return nil, fmt.Errorf("source pool: %w", err)
	}
	defer srcPool.Close()
	ctrl.pool = srcPool
	res := &cdcFreshnessResult{DeltaSchema: ctrl.deltaSchema(), Tables: []cdcTableFreshness{}}
	if err = srcPool.QueryRow(ctx, "SELECT pg_current_wal_lsn()::text, (pg_current_wal_lsn() - '0/0'::pg_lsn)::bigint").Scan(&res.CurrentWalLSN, &res.CurrentWalBytes); err != nil {
		return nil, fmt.Errorf("query current wal lsn: %w", err)
	}
	tables, err := ctrl.resolveTableList(ctx)
	if err != nil {
		return nil, err
	}
	// The backlog is read before the credential probe: it is the reading that
	// still answers when the warehouse does not, and a dead credential is one
	// of the states in which it grows.
	mod.readChangeLogBacklog(ctx, res)
	sm, err := newSchemaManager(ctrl.databricksConfig(), ctrl.mc.DatabricksPAT, ctrl.logger)
	if err != nil {
		return nil, fmt.Errorf("schema manager: %w", err)
	}
	if _, perr := runStatementRows(ctx, sm, "SELECT 1"); perr != nil {
		res.AuthError = isAuthError(perr)
		res.Error = "probe failed: " + perr.Error()
		return res, nil
	}
	res.ProbeOK = true
	perTable := func(t string) cdcTableFreshness {
		row := cdcTableFreshness{Table: t}
		rows, qerr := runStatementRows(ctx, sm, fmt.Sprintf("SELECT max(`%s`) FROM %s", cdcColCommitLSN, sm.fullTableName(t)))
		if qerr != nil {
			row.Error = qerr.Error()
			return row
		}
		if len(rows) == 0 || len(rows[0]) == 0 {
			// max() answers with one row, NULL for a table without rows: no
			// row is a result that was not read, not an empty table.
			row.Error = "the statement returned no highest commit LSN"
			return row
		}
		row.setMaxCommitLSN(rows[0][0], res.CurrentWalBytes)
		return row
	}
	// One aggregate statement first; any failure (a raw table missing, for
	// instance) falls back to one statement per table so the record names it.
	var parts []string
	for _, t := range tables {
		parts = append(parts, fmt.Sprintf("SELECT %s AS t, max(`%s`) AS lsn FROM %s", sqlStringLiteral(t), cdcColCommitLSN, sm.fullTableName(t)))
	}
	byTable := map[string]cdcTableFreshness{}
	if len(parts) > 0 {
		// The union is one statement whose compile step resolves every table's
		// metadata; while heavy statements hold a shared warehouse that step
		// alone can take minutes, with single-table statements still answering
		// in under a second. So the union gets a budget; past it the statement
		// is cancelled (awaitSQLResult cancels it when the context ends, while
		// it waits and while it polls) and the per-table path answers, one
		// short statement each, and the result says so.
		uctx, ucancel := context.WithTimeout(ctx, cdcFreshnessUnionBudget)
		rows, qerr := runStatementRows(uctx, sm, strings.Join(parts, " UNION ALL "))
		ucancel()
		if qerr != nil && errors.Is(qerr, context.DeadlineExceeded) && ctx.Err() == nil {
			res.Note = fmt.Sprintf("the aggregate freshness statement did not finish within %s (the warehouse was busy: its compile step waits behind heavy statements); the per-table statements answered instead", cdcFreshnessUnionBudget)
			mod.logger.Warn("cdc_freshness: the aggregate statement exceeded its budget; per-table statements instead", slog.Duration("budget", cdcFreshnessUnionBudget), slog.Int("tables", len(parts)))
		}
		if qerr == nil {
			for _, r := range rows {
				if len(r) < 2 {
					continue
				}
				name, _ := r[0].(string)
				row := cdcTableFreshness{Table: name}
				row.setMaxCommitLSN(r[1], res.CurrentWalBytes)
				byTable[name] = row
			}
		}
	}
	// When the aggregate failed, one catalog query tells whether the schema has
	// any table at all; before the first seed it has none, and walking every
	// table with a failing statement would only repeat the same answer.
	schemaEmpty := false
	if len(byTable) == 0 && len(tables) > 0 {
		if n, cerr := deltaTableCount(ctx, sm); cerr == nil && n == 0 {
			schemaEmpty = true
		}
	}
	for _, t := range tables {
		row, ok := byTable[t]
		if !ok && schemaEmpty {
			row = cdcTableFreshness{Table: t, Error: "raw table missing: the Delta schema has no tables yet"}
		} else if !ok {
			row = perTable(t)
		}
		res.Tables = append(res.Tables, row)
		res.TablesChecked++
		if row.Empty {
			res.TablesEmpty++
		}
		if row.Error == "" && !row.Empty && row.BytesBehind > res.MaxBytesBehind {
			res.MaxBytesBehind = row.BytesBehind
		}
	}
	return res, nil
}

// cdcParityResult compares row counts between each source table and its
// deduplicated Delta view (v_bg_<table>) with the module's own credentials.
// Counts agree when the pipeline is quiescent; a frozen-LSN comparison is the
// next step, not this one.
type cdcParityResult struct {
	Tables  []cdcTableParity `json:"tables"`
	Checked int              `json:"checked"`
	Matched int              `json:"matched"`
	// Unchecked counts the requested tables that could not be compared (a
	// count failed on either side, the deduplicated view does not exist yet,
	// or the table is not one of this deployment's); each is listed in Tables
	// with its error.
	Unchecked int    `json:"unchecked"`
	AllMatch  bool   `json:"all_match"`
	Error     string `json:"error,omitempty"`
}

// parityAllMatch is the summary a caller may act on: every requested table was
// compared and every comparison matched. A table that could not be compared
// makes it false, because a partial comparison is not parity.
func parityAllMatch(checked, matched, unchecked int) bool {
	return checked > 0 && unchecked == 0 && matched == checked
}

// cdcTableParity is one table's comparison. A row with an error was not
// compared: its counts are not readings.
type cdcTableParity struct {
	Table     string `json:"table"`
	PGRows    int64  `json:"pg_rows"`
	DeltaRows int64  `json:"delta_rows"`
	Match     bool   `json:"match"`
	// ViewMissing is set when the deduplicated view does not exist yet: the
	// views pass creates v_bg_<table> on its next tick after a table is seeded
	// for the first time. Such a table is not compared; RawRows carries the raw
	// table's row count for information.
	ViewMissing bool   `json:"view_missing,omitempty"`
	RawRows     *int64 `json:"raw_rows,omitempty"`
	Error       string `json:"error,omitempty"`
}

// markViewMissing records a table whose deduplicated view does not exist yet.
// It is not compared and carries an error, so it counts as unchecked: the raw
// table holds every version of a key, and its row count can equal the source's
// while the deduplicated data differs. The raw count is kept for information
// when it could be read.
func (row *cdcTableParity) markViewMissing(rawRows int64, rawErr error) {
	row.ViewMissing = true
	row.Error = "the deduplicated view does not exist yet: not compared"
	if rawErr != nil {
		row.Error += "; raw count: " + rawErr.Error()
		return
	}
	row.RawRows = &rawRows
}

// isMissingObjectError reports a Databricks "table or view not found" failure.
func isMissingObjectError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "TABLE_OR_VIEW_NOT_FOUND") || strings.Contains(msg, "SQLSTATE: 42P01")
}

func (mod *Service) cdcScriptParityActivity(ctx context.Context, args cdcScriptTablesArgs) (*cdcParityResult, error) {
	res := &cdcParityResult{Tables: []cdcTableParity{}}
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	srcPool, err := ctrl.srcQueryPool(ctx)
	if err != nil {
		return nil, fmt.Errorf("source pool: %w", err)
	}
	defer srcPool.Close()
	ctrl.pool = srcPool
	configured, err := ctrl.resolveTableList(ctx)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for _, t := range configured {
		allowed[t] = true
	}
	tables := args.Tables
	if len(tables) == 0 {
		tables = configured
	}
	sm, err := newSchemaManager(ctrl.databricksConfig(), ctrl.mc.DatabricksPAT, ctrl.logger)
	if err != nil {
		return nil, fmt.Errorf("schema manager: %w", err)
	}
	// One aggregate statement over the views answers the common case in one
	// round trip; a table it did not answer (a view missing, a table outside
	// the configured list) falls back to its own statement below.
	deltaCounts := map[string]int64{}
	if len(tables) > 0 {
		var parts []string
		for _, t := range tables {
			if allowed[t] {
				parts = append(parts, fmt.Sprintf("SELECT %s AS t, count(*) AS n FROM %s", sqlStringLiteral(t), sm.fullTableName("v_bg_"+t)))
			}
		}
		if len(parts) > 0 {
			if rows, qerr := runStatementRows(ctx, sm, strings.Join(parts, " UNION ALL ")); qerr == nil {
				for _, r := range rows {
					if len(r) < 2 {
						continue
					}
					name, _ := r[0].(string)
					if n, ok := cellInt64(r[1]); ok {
						deltaCounts[name] = n
					}
				}
			}
		}
	}
	for _, t := range tables {
		row := cdcTableParity{Table: t}
		if !allowed[t] {
			row.Error = "not a CDC source table of this deployment"
			res.Tables = append(res.Tables, row)
			continue
		}
		if qerr := srcPool.QueryRow(ctx, "SELECT count(*) FROM "+pgx.Identifier{cdcSourceSchema, t}.Sanitize()).Scan(&row.PGRows); qerr != nil {
			row.Error = "source count: " + qerr.Error()
			res.Tables = append(res.Tables, row)
			continue
		}
		if n, ok := deltaCounts[t]; ok {
			row.DeltaRows = n
			row.Match = row.PGRows == row.DeltaRows
			res.Checked++
			if row.Match {
				res.Matched++
			}
			res.Tables = append(res.Tables, row)
			continue
		}
		n, qerr := statementCount(ctx, sm, "SELECT count(*) FROM "+sm.fullTableName("v_bg_"+t))
		if qerr != nil && isMissingObjectError(qerr) {
			// The dedup view is created by the views pass after the first seed
			// of a table. Until then the table is not compared; the raw table
			// is counted for information only.
			raw, rerr := statementCount(ctx, sm, "SELECT count(*) FROM "+sm.fullTableName(t))
			row.markViewMissing(raw, rerr)
			res.Tables = append(res.Tables, row)
			continue
		}
		if qerr != nil {
			row.Error = "delta count: " + qerr.Error()
			res.Tables = append(res.Tables, row)
			continue
		}
		row.DeltaRows = n
		row.Match = row.PGRows == row.DeltaRows
		res.Checked++
		if row.Match {
			res.Matched++
		}
		res.Tables = append(res.Tables, row)
	}
	res.Unchecked = len(res.Tables) - res.Checked
	res.AllMatch = parityAllMatch(res.Checked, res.Matched, res.Unchecked)
	return res, nil
}

// deltaTableCount counts the objects of the module's Delta schema through the
// catalog's information schema (one statement, whatever the table count).
func deltaTableCount(ctx context.Context, sm *schemaManager) (int64, error) {
	return statementCount(ctx, sm, fmt.Sprintf("SELECT count(*) FROM `%s`.information_schema.tables WHERE table_schema = %s", sm.cfg.DatabricksCatalog, sqlStringLiteral(sm.cfg.DatabricksSchema)))
}
