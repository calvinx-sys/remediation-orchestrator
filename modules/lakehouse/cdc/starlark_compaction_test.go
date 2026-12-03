// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

import (
	"errors"
	"reflect"
	"testing"
)

// The compaction read applies the job owner's day-sized thresholds in a fixed
// order: a held lock is RUNNING, no per-schema row is NOT_COVERED, an
// observation older than 36 h is STALE, no cutoff is WAITING, a hot table the
// last pass did not stamp is WINDOW_NOT_KEPT, one whose old row cannot tell a
// skip from a failure is UNKNOWN, otherwise OK; the age of the last rewrite
// alone never fails a schema.
func TestClassifyCompaction(t *testing.T) {
	cases := []struct {
		name string
		in   cdcCompactionStatus
		want string
	}{
		{"running", cdcCompactionStatus{Running: true, SchemaRow: true, UpdatedAgoHours: 1}, "RUNNING"},
		{"not covered", cdcCompactionStatus{SchemaRow: false}, "NOT_COVERED"},
		{"unreadable time", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: -1}, "UNKNOWN"},
		{"stale", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 40, CutoffLSN: 5}, "STALE"},
		{"waiting, no cutoff", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 0}, "WAITING"},
		{"waiting, reason", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 7, LastReason: "no table could answer for the window start"}, "WAITING"},
		{"window not kept", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 7, HotTablesMissedLast: []string{"datacenter_nodes"}}, "WINDOW_NOT_KEPT"},
		{"last pass unknown", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 7, HotTablesUnknownLast: []string{"kubernetes_nodes"}}, "UNKNOWN"},
		{"a missed pass outranks an unknown one", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 7, HotTablesMissedLast: []string{"datacenter_nodes"}, HotTablesUnknownLast: []string{"kubernetes_nodes"}}, "WINDOW_NOT_KEPT"},
		{"a hot table with no row at all is absent, not missed", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 7, HotTablesAbsent: []string{"slurm_nodes", "slurm_nodes_partitions", "datacenter_nodes"}}, "OK"},
		{"old compacted_at alone is fine", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 7, LastCompactedAgoHours: 240}, "OK"},
		{"ok", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 7, TablesVisited: 90, TablesCompactedLast: 12, RewritesTotal: 40, LastCompactedAgoHours: 5}, "OK"},
	}
	for _, c := range cases {
		if got, _ := classifyCompaction(&c.in); got != c.want {
			t.Errorf("%s: classifyCompaction = %q, want %q", c.name, got, c.want)
		}
	}
}

// The rows of the hot tables, as the activity records them, decide the state.
// A row the last pass did not stamp is a missed pass, unless its last reason
// is a skip the job decides before its statements run: that reason is from an
// earlier pass and cannot tell a table still skipped from one that has rows
// now and failed, so the state is UNKNOWN, neither OK nor WINDOW_NOT_KEPT.
func TestCompactionHotTableRowsDecideTheState(t *testing.T) {
	const failing = "below threshold: ~0 of 783 rows below cutoff removable"
	for _, tc := range []struct {
		name        string
		rows        []cdcCompactionHot
		wantState   string
		wantMissed  []string
		wantUnknown []string
	}{
		{"every row stamped by the last pass", []cdcCompactionHot{{Table: "datacenter_nodes", LastReason: failing}, {Table: "kubernetes_nodes", LastReason: "empty table"}}, "OK", []string{}, []string{}},
		{"an old row with a skip reason", []cdcCompactionHot{{Table: "kubernetes_nodes", LastReason: "empty table", MissedLastPass: true}}, "UNKNOWN", []string{}, []string{"kubernetes_nodes"}},
		{"an old row of a table the pass visits", []cdcCompactionHot{{Table: "slurm_nodes", LastReason: failing, MissedLastPass: true}}, "WINDOW_NOT_KEPT", []string{"slurm_nodes"}, []string{}},
		{"both kinds of old row", []cdcCompactionHot{{Table: "slurm_nodes", LastReason: failing, MissedLastPass: true}, {Table: "kubernetes_nodes", LastReason: "singleton table (no key)", MissedLastPass: true}}, "WINDOW_NOT_KEPT", []string{"slurm_nodes"}, []string{"kubernetes_nodes"}},
	} {
		res := &cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 7, HotTablesMissedLast: []string{}, HotTablesUnknownLast: []string{}}
		for _, h := range tc.rows {
			res.addHotTable(h)
		}
		if got, _ := classifyCompaction(res); got != tc.wantState {
			t.Errorf("%s: state = %q, want %q", tc.name, got, tc.wantState)
		}
		if !reflect.DeepEqual(res.HotTablesMissedLast, tc.wantMissed) || !reflect.DeepEqual(res.HotTablesUnknownLast, tc.wantUnknown) {
			t.Errorf("%s: missed = %v, unknown = %v, want %v and %v", tc.name, res.HotTablesMissedLast, res.HotTablesUnknownLast, tc.wantMissed, tc.wantUnknown)
		}
		for _, h := range res.HotTables {
			if h.MissedLastPass && h.LastPassUnknown {
				t.Errorf("%s: %s is both a missed pass and unknown", tc.name, h.Table)
			}
		}
	}
}

// A statement of the read that failed leaves the state UNKNOWN with the
// error, whatever the fields read before it say.
func TestCompactionUnreadableIsUnknown(t *testing.T) {
	res := &cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 7}
	if got, _ := classifyCompaction(res); got != "OK" {
		t.Fatalf("the fixture must classify OK before the failure, got %q", got)
	}
	got := compactionUnreadable(res, "the hot tables' rows", errors.New("warehouse unreachable"))
	if got.State != "UNKNOWN" || got.Error != "warehouse unreachable" || got.Reason != "the hot tables' rows could not be read" {
		t.Errorf("unreadable: state=%q error=%q reason=%q", got.State, got.Error, got.Reason)
	}
}

func TestHotTableSkippedByDesign(t *testing.T) {
	for _, r := range []string{"empty table", "no v_bg view (not a keyed pipeline table)", "singleton table (no key)"} {
		if !hotTableSkippedByDesign(cdcCompactionHot{Table: "x", LastReason: r, MissedLastPass: true}) {
			t.Fatalf("%q is a pre-statement outcome the job never re-stamps", r)
		}
	}
	if hotTableSkippedByDesign(cdcCompactionHot{Table: "slurm_nodes", LastReason: "below threshold: ~0 of 783 rows below cutoff removable", MissedLastPass: true}) {
		t.Fatal("a table the pass visited and skipped on its threshold is stamped each pass; an old row there is a missed pass")
	}
}
