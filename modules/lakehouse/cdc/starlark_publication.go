// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// starlark_publication.go — publication drift on the CDC script surface: the read that compares the
// configured source tables with the publication and the raw Delta tables, and the one DDL that closes a gap.
package cdc

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// cdcSourceSchema is the schema of every CDC source table: the table list, the
// publication and the seed address them as public.<table>.
const cdcSourceSchema = "public"

// cdcPublicationDiffResult compares the configured table list with the
// publication on the source and with the raw Delta tables: what is not
// published, what has no raw table, which raw tables miss source columns, and
// which raw columns have another type than the source column maps to. The
// first three are healed by DDL the module allows (prepare-source, CREATE
// TABLE, ADD COLUMN); a type mismatch is not: the applier's records for that
// column are refused until a person changes the raw table. Columns the raw
// table has and the source dropped are listed for information only: new rows
// carry NULL there and nothing fails.
type cdcPublicationDiffResult struct {
	Publication       string                             `json:"publication"`
	PublicationExists bool                               `json:"publication_exists"`
	DeltaSchema       string                             `json:"delta_schema"`
	Tables            []string                           `json:"tables"`
	Published         []string                           `json:"published"`
	Unpublished       []string                           `json:"unpublished"`
	MissingRawTables  []string                           `json:"missing_raw_tables"`
	MissingColumns    map[string][]string                `json:"missing_columns"`
	TypeMismatches    map[string][]cdcColumnTypeMismatch `json:"type_mismatches"`
	ExtraColumns      map[string][]string                `json:"extra_columns"`
	Drifted           bool                               `json:"drifted"`
}

// cdcColumnTypeMismatch is one raw column whose Delta type is not the type the
// source column maps to (pgTypeToDeltaType).
type cdcColumnTypeMismatch struct {
	Column     string `json:"column"`
	SourceType string `json:"source_type"` // the source's data_type
	WantType   string `json:"want_type"`   // the Delta type the mapping gives it
	RawType    string `json:"raw_type"`    // the Delta type the raw table has
}

// sameDeltaType compares two Delta type spellings: the mapping writes
// "DECIMAL(38,10)", DESCRIBE prints "decimal(38,10)".
func sameDeltaType(a, b string) bool {
	norm := func(s string) string { return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), " ", "")) }
	return norm(a) == norm(b)
}

// columnTypeMismatches lists the source columns whose raw column has another
// Delta type than the mapping gives, sorted by column. A column the raw table
// does not have, or whose type DESCRIBE did not give, is not compared here
// (missingColumns reports the first).
func columnTypeMismatches(srcCols []string, colTypes, rawTypes map[string]string) []cdcColumnTypeMismatch {
	var out []cdcColumnTypeMismatch
	for _, col := range srcCols {
		raw, ok := rawTypes[col]
		if !ok || raw == "" {
			continue
		}
		want := pgTypeToDeltaType(colTypes[col])
		if !sameDeltaType(want, raw) {
			out = append(out, cdcColumnTypeMismatch{Column: col, SourceType: colTypes[col], WantType: want, RawType: raw})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Column < out[j].Column })
	return out
}

// extraColumns lists the raw table's columns the plan no longer has (the
// source dropped them), sorted. planCols holds the source and the metadata
// columns, so neither kind is reported.
func extraColumns(planCols map[string]string, known map[string]bool) []string {
	var extra []string
	for col := range known {
		if _, ok := planCols[col]; !ok {
			extra = append(extra, col)
		}
	}
	sort.Strings(extra)
	return extra
}

// missingColumns lists the plan's columns the raw table does not have, sorted.
func missingColumns(planCols map[string]string, known map[string]bool) []string {
	var missing []string
	for col := range planCols {
		if !known[col] {
			missing = append(missing, col)
		}
	}
	sort.Strings(missing)
	return missing
}

type cdcEnsureRawTableResult struct {
	Table        string   `json:"table"`
	DeltaTable   string   `json:"delta_table"`
	Created      bool     `json:"created"`
	ColumnsAdded []string `json:"columns_added"`
	Refused      string   `json:"refused,omitempty"`
}

func (mod *Service) cdcScriptPublicationDiffActivity(ctx context.Context, _ cdcScriptNoArgs) (*cdcPublicationDiffResult, error) {
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	srcPool, err := ctrl.srcQueryPool(ctx)
	if err != nil {
		return nil, fmt.Errorf("source pool: %w", err)
	}
	defer srcPool.Close()
	ctrl.pool = srcPool // source reads go to the source, as prepareEnvironment does
	tables, err := ctrl.resolveTableList(ctx)
	if err != nil {
		return nil, err
	}
	res := &cdcPublicationDiffResult{Publication: mod.cfg.CDCPublicationName, DeltaSchema: ctrl.deltaSchema(), Tables: tables, Published: []string{}, Unpublished: []string{}, MissingRawTables: []string{}, MissingColumns: map[string][]string{}, TypeMismatches: map[string][]cdcColumnTypeMismatch{}, ExtraColumns: map[string][]string{}}
	if err = srcPool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_publication WHERE pubname = $1)", mod.cfg.CDCPublicationName).Scan(&res.PublicationExists); err != nil {
		return nil, fmt.Errorf("check publication: %w", err)
	}
	published := map[string]bool{}
	if res.PublicationExists {
		// Membership is by schema and table: a table of the same name the
		// publication holds in another schema does not publish the source table.
		rows, qerr := srcPool.Query(ctx,
			"SELECT tablename FROM pg_publication_tables WHERE pubname = @publication AND schemaname = @schema",
			pgx.NamedArgs{"publication": mod.cfg.CDCPublicationName, "schema": cdcSourceSchema})
		if qerr != nil {
			return nil, fmt.Errorf("list publication tables: %w", qerr)
		}
		for rows.Next() {
			var t string
			if serr := rows.Scan(&t); serr != nil {
				rows.Close()
				return nil, serr
			}
			published[t] = true
		}
		rows.Close()
		if rerr := rows.Err(); rerr != nil {
			return nil, rerr
		}
	}
	for _, t := range tables {
		if published[t] {
			res.Published = append(res.Published, t)
		} else {
			res.Unpublished = append(res.Unpublished, t)
		}
	}
	plans, err := ctrl.buildPlans(ctx, tables)
	if err != nil {
		return nil, err
	}
	sm, err := newSchemaManager(ctrl.databricksConfig(), ctrl.mc.DatabricksPAT, ctrl.logger)
	if err != nil {
		return nil, fmt.Errorf("schema manager: %w", err)
	}
	missing, err := ctrl.missingDeltaTables(ctx, sm, plans)
	if err != nil {
		return nil, err
	}
	res.MissingRawTables = append(res.MissingRawTables, missing...)
	missingSet := map[string]bool{}
	for _, t := range missing {
		missingSet[t] = true
	}
	for _, p := range plans {
		if missingSet[p.deltaTable] {
			continue
		}
		if cols := missingColumns(p.colTypes, sm.knownColumns[p.deltaTable]); len(cols) > 0 {
			res.MissingColumns[p.deltaTable] = cols
		}
		if mm := columnTypeMismatches(p.srcCols, p.colTypes, sm.knownColumnTypes[p.deltaTable]); len(mm) > 0 {
			res.TypeMismatches[p.deltaTable] = mm
		}
		if cols := extraColumns(p.colTypes, sm.knownColumns[p.deltaTable]); len(cols) > 0 {
			res.ExtraColumns[p.deltaTable] = cols
		}
	}
	res.Drifted = len(res.Unpublished) > 0 || len(res.MissingRawTables) > 0 || len(res.MissingColumns) > 0 || len(res.TypeMismatches) > 0
	return res, nil
}

func (mod *Service) cdcScriptEnsureRawTableActivity(ctx context.Context, args cdcScriptTableArgs) (*cdcEnsureRawTableResult, error) {
	res := &cdcEnsureRawTableResult{Table: args.Table, ColumnsAdded: []string{}}
	if args.Table == "" {
		res.Refused = "table is required"
		return res, nil
	}
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	srcPool, err := ctrl.srcQueryPool(ctx)
	if err != nil {
		return nil, fmt.Errorf("source pool: %w", err)
	}
	defer srcPool.Close()
	ctrl.pool = srcPool
	tables, err := ctrl.resolveTableList(ctx)
	if err != nil {
		return nil, err
	}
	known := false
	for _, t := range tables {
		if t == args.Table {
			known = true
			break
		}
	}
	if !known {
		res.Refused = "not a CDC source table of this deployment (cdc_all_tables / cdc_source_tables decide)"
		return res, nil
	}
	plans, err := ctrl.buildPlans(ctx, []string{args.Table})
	if err != nil {
		return nil, err
	}
	p := plans[0]
	res.DeltaTable = p.deltaTable
	sm, err := newSchemaManager(ctrl.databricksConfig(), ctrl.mc.DatabricksPAT, ctrl.logger)
	if err != nil {
		return nil, fmt.Errorf("schema manager: %w", err)
	}
	created, added, err := ensureRawTable(ctx, sm, p)
	if err != nil {
		return nil, fmt.Errorf("ensure delta table %s: %w", p.deltaTable, err)
	}
	res.Created, res.ColumnsAdded = created, added
	mod.logger.Info("cdc raw table ensured (from a script)", "table", args.Table, "created", created, "columns_added", res.ColumnsAdded)
	return res, nil
}

// ensureRawTable creates the plan's raw table, or adds the plan's columns an
// existing raw table lacks, and reports which it did with the columns added.
// CREATE TABLE IF NOT EXISTS does nothing when another writer created the
// table after the existence check, possibly with fewer columns. So after a
// create the table's actual columns are read once more: a table that lacks a
// planned column was not created by this call, and it is reconciled as the
// existing table it is.
func ensureRawTable(ctx context.Context, sm *schemaManager, p *tablePlan) (bool, []string, error) {
	if _, err := sm.tableExists(ctx, p.deltaTable); err != nil {
		return false, nil, err
	}
	sample := make(map[string]any, len(p.colTypes))
	for k := range p.colTypes {
		sample[k] = nil
	}
	before := knownColumnSet(sm, p.deltaTable)
	created, err := sm.ensureTableAndColumns(ctx, p.deltaTable, sample, p.colTypes)
	if err != nil {
		return false, nil, err
	}
	if created {
		delete(sm.knownColumns, p.deltaTable)
		if err = sm.loadExistingColumns(ctx, p.deltaTable); err != nil {
			return false, nil, err
		}
		if len(missingColumns(p.colTypes, sm.knownColumns[p.deltaTable])) == 0 {
			return true, []string{}, nil
		}
		before = knownColumnSet(sm, p.deltaTable)
		if created, err = sm.ensureTableAndColumns(ctx, p.deltaTable, sample, p.colTypes); err != nil {
			return false, nil, err
		}
	}
	added := []string{}
	if !created {
		for col := range sm.knownColumns[p.deltaTable] {
			if !before[col] {
				added = append(added, col)
			}
		}
		sort.Strings(added)
	}
	return created, added, nil
}

// knownColumnSet copies the columns the schema manager knows the table to
// have: ensureTableAndColumns adds to its own set in place.
func knownColumnSet(sm *schemaManager, table string) map[string]bool {
	set := make(map[string]bool, len(sm.knownColumns[table]))
	for col := range sm.knownColumns[table] {
		set[col] = true
	}
	return set
}
