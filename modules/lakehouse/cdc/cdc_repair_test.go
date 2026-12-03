// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// cdc_repair_test.go — the slot repair (cdc_repair*.go): the pure decisions
// and SQL-shaping pieces, the checkpoint / watermark / manifest / record
// round-trips on the in-memory store, the flag-off behaviour of the route,
// and the repair workflow's three outcomes against stub activities.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

// xidInWindow evaluates the SQL predicate's arithmetic in Go, so the test can
// check the wraparound semantics and not only the rendered text.
func xidInWindow(w xidWindow, xid uint32) bool {
	return (uint64(xid)-uint64(w.Lo)+xidModulus)%xidModulus < xidModulus/2
}

// The window is open-ended and compared modulo 2^32: at or after Lo for half
// the id space, across the wrap; everything before Lo (or more than 2^31
// after it) is out.
func TestXidWindowPredicate(t *testing.T) {
	open := xidWindow{Lo: 100}
	if got := open.predicate("xmin"); got != "(((xmin::text::bigint - 100 + 4294967296) % 4294967296) < 2147483648)" || !open.valid() {
		t.Fatalf("open-ended window: %q valid=%v", got, open.valid())
	}
	if (xidWindow{}).valid() {
		t.Fatal("a window needs a lower bound")
	}
	for _, c := range []struct {
		lo, xid uint32
		in      bool
	}{
		{100, 100, true},
		{100, 99, false},
		{100, 1 << 31, true},
		{100, 100 + 1<<31, false},
		{4294967000, 4294967295, true},
		{4294967000, 5, true},
		{4294967000, 4294966999, false},
		{4294967000, 1 << 31, false},
		{4294967000, 2147483352, false},
		{4294967000, 2147483351, true},
	} {
		if got := xidInWindow(xidWindow{Lo: c.lo}, c.xid); got != c.in {
			t.Errorf("lo=%d xid=%d: in=%v, want %v", c.lo, c.xid, got, c.in)
		}
	}
	if got := joinNonEmpty("", `"k" IS NOT NULL`, " ", open.predicate("xmin")); !strings.HasPrefix(got, `"k" IS NOT NULL AND (((xmin`) {
		t.Fatalf("joinNonEmpty: %q", got)
	}
	if got := joinNonEmpty("", " "); got != "" {
		t.Fatalf("joinNonEmpty of blanks: %q", got)
	}
}

// Two stages: a tick stores a candidate, the next publishes it only once the
// slot has confirmed past the candidate's WAL position, and a lagging stager
// keeps the same candidate rather than replacing it.
func TestAdvanceXidWatermark(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// First tick: only a candidate, nothing published yet. xid8 1<<32 + 1000
	// folds to a 32-bit xmin of 1000; the full id is kept.
	w := advanceXidWatermark(nil, 1<<32+1000, 0x100, 0x80, now)
	if w.Xmin != 0 || w.Candidate == nil || w.Candidate.Xmin != 1000 || w.Candidate.Xmin8 != 1<<32+1000 || w.Candidate.WAL != "0/100" {
		t.Fatalf("first tick: %+v", w)
	}
	// Staging still behind the candidate's WAL position: keep waiting, keep
	// the SAME candidate.
	w2 := advanceXidWatermark(&w, 1200, 0x200, 0xF0, now.Add(30*time.Second))
	if w2.Xmin != 0 || w2.Candidate.Xmin != 1000 || w2.Candidate.WAL != "0/100" {
		t.Fatalf("lagging stager must keep the old candidate: %+v", w2)
	}
	// Staging caught up past the candidate: publish it, take a new candidate.
	w3 := advanceXidWatermark(&w2, 1300, 0x300, 0x100, now.Add(time.Minute))
	if w3.Xmin != 1000 || w3.Xmin8 != 1<<32+1000 || w3.ConfirmedLSN != "0/100" || w3.At != "2026-01-01T00:01:00Z" ||
		w3.Candidate == nil || w3.Candidate.Xmin != 1300 || w3.Candidate.WAL != "0/300" {
		t.Fatalf("publish: %+v", w3)
	}
	// Round trip through JSON keeps both halves.
	data, _ := json.Marshal(w3)
	var back xidWatermark
	if err := json.Unmarshal(data, &back); err != nil || back.Xmin != 1000 || back.Xmin8 != 1<<32+1000 || back.Candidate == nil || back.Candidate.Xmin != 1300 {
		t.Fatalf("round trip: %+v %v", back, err)
	}
	// An unparseable candidate is dropped without publishing anything.
	bad := xidWatermark{Candidate: &xidWatermarkCandidate{Xmin: 7, WAL: "junk"}}
	if w4 := advanceXidWatermark(&bad, 1400, 0x400, 0x400, now); w4.Xmin != 0 || w4.Candidate.Xmin != 1400 {
		t.Fatalf("corrupt candidate: %+v", w4)
	}
}

// The repair's window comes from the published watermark only while the
// cluster's xid counter has moved less than half the id space since; a
// watermark without its full id, or one left behind by a long-stopped run,
// means a full re-seed.
func TestRepairWindow(t *testing.T) {
	if w, why := repairWindow(nil, 5000); w.valid() || why == "" {
		t.Fatalf("nil watermark: %+v %q", w, why)
	}
	if w, why := repairWindow(&xidWatermark{Candidate: &xidWatermarkCandidate{Xmin: 9}}, 5000); w.valid() || why == "" {
		t.Fatalf("candidate only, nothing published: %+v %q", w, why)
	}
	if w, why := repairWindow(&xidWatermark{Xmin: 1000}, 5000); w.valid() || why == "" {
		t.Fatalf("watermark without xid8: %+v %q", w, why)
	}
	wm := &xidWatermark{Xmin: 1000, Xmin8: 1<<32 + 1000}
	if w, why := repairWindow(wm, 1<<32+5000); !w.valid() || w.Lo != 1000 || why != "" {
		t.Fatalf("young watermark: %+v %q", w, why)
	}
	if w, why := repairWindow(wm, 1<<32+1000+xidWatermarkMaxAge-1); !w.valid() || why != "" {
		t.Fatalf("just under the age limit: %+v %q", w, why)
	}
	if w, why := repairWindow(wm, 1<<32+1000+xidWatermarkMaxAge); w.valid() || !strings.Contains(why, "old") {
		t.Fatalf("at the age limit: %+v %q", w, why)
	}
	if w, why := repairWindow(wm, 1<<32+500); w.valid() || !strings.Contains(why, "ahead") {
		t.Fatalf("counter behind the watermark: %+v %q", w, why)
	}
}

func TestNextRangeBlocks(t *testing.T) {
	if got := nextRangeBlocks(seedRangeBlocksStart, true); got != seedRangeBlocksStart/2 {
		t.Fatalf("cut halves: %d", got)
	}
	if got := nextRangeBlocks(seedRangeBlocksMin, true); got != seedRangeBlocksMin {
		t.Fatalf("cut never goes below the floor: %d", got)
	}
	if got := nextRangeBlocks(seedRangeBlocksStart/4, false); got != seedRangeBlocksStart/2 {
		t.Fatalf("clean range doubles back: %d", got)
	}
	if got := nextRangeBlocks(seedRangeBlocksStart, false); got != seedRangeBlocksStart {
		t.Fatalf("clean range never exceeds the start size: %d", got)
	}
}

// Keyed tables read incrementally; a table without a key, one the repair's
// prepare step created, and one that is not a plain heap (a partitioned or
// inheritance parent, as planRepairSeed folds queryNonPlainTables into
// forceFull) read in full; without a window everything does.
func TestRepairModes(t *testing.T) {
	plans := []*tablePlan{
		{srcTable: "events", keyCols: []string{"id"}, keyKind: keyPK},
		{srcTable: "props", keyCols: []string{"fact_id", "prop_type"}, keyKind: keyUnique},
		{srcTable: "db_version", keyKind: keySingleton},
		{srcTable: "new_table", keyCols: []string{"id"}, keyKind: keyPK},
		{srcTable: "measurements", keyCols: []string{"id"}, keyKind: keyPK}, // partitioned parent
	}
	modes := repairModes(plans, true, map[string]bool{"new_table": true, "measurements": true})
	want := map[string]seedMode{
		"events": seedModeIncremental, "props": seedModeIncremental,
		"db_version": seedModeFull, "new_table": seedModeFull, "measurements": seedModeFull,
	}
	for tbl, m := range want {
		if modes[tbl] != m {
			t.Errorf("%s: mode %s, want %s", tbl, modes[tbl], m)
		}
	}
	for tbl, m := range repairModes(plans, false, nil) {
		if m != seedModeFull {
			t.Errorf("without a watermark every table seeds in full; %s = %s", tbl, m)
		}
	}
}

func TestRepairModesSummary(t *testing.T) {
	if got := repairModesSummary(nil); got != "none" {
		t.Fatalf("empty: %q", got)
	}
	few := seedModeNames(map[string]seedMode{"a": seedModeIncremental, "c": seedModeFull, "b": seedModeFull})
	if got := repairModesSummary(few); got != "incremental=1 full=2 (full: b, c)" {
		t.Fatalf("few full tables are named: %q", got)
	}
	many := map[string]string{}
	for i := 0; i < 11; i++ {
		many[fmt.Sprintf("t%02d", i)] = string(seedModeFull)
	}
	if got := repairModesSummary(many); got != "incremental=0 full=11" {
		t.Fatalf("many full tables are counted only: %q", got)
	}
	// A table read in full because its incremental pass was abandoned is
	// reported apart from the planned full reads.
	mixed := seedModeNames(map[string]seedMode{"a": seedModeIncremental, "b": seedModeFull, "e": seedModeFullFallback})
	if got := repairModesSummary(mixed); got != "incremental=1 full=1 full-fallback=1 (full: b) (fallback: e)" {
		t.Fatalf("fallback is its own count and list: %q", got)
	}
	if repairSeedMode(seedModeIncremental, true) != seedModeFullFallback || repairSeedMode(seedModeIncremental, false) != seedModeIncremental ||
		repairSeedMode(seedModeFull, true) != seedModeFullFallback || repairSeedMode(seedModeFull, false) != seedModeFull {
		t.Fatal("a fallback marker overrides the planned mode; without one the plan stands")
	}
}

// The fallback marker: written strictly before the full read, invisible to
// the done listing, left alone by markDone, removed by clear with the rest.
func TestSeedFallbackMarkerLifecycle(t *testing.T) {
	ctx := context.Background()
	ck, _ := testCheckpointer(t, "20260101T000000Z")
	markers := func() (done, fallback map[string]bool) {
		t.Helper()
		d, f, err := ck.seedMarkers(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return d, f
	}
	if _, fb := markers(); len(fb) != 0 {
		t.Fatalf("fresh namespace: %v", fb)
	}
	if err := ck.markFallback(ctx, "events", 3, "seed snapshot lost: recovery conflict"); err != nil {
		t.Fatal(err)
	}
	if done, fb := markers(); !fb["events"] || len(fb) != 1 || done["events"] {
		t.Fatalf("fallback marker must be listed as a fallback, not as done: done=%v fallback=%v", done, fb)
	}
	ck.markDone(ctx, "events", 42)
	if done, fb := markers(); !fb["events"] || !done["events"] {
		t.Fatalf("markDone must leave the fallback marker (it is cleared at the next begin step): done=%v fallback=%v", done, fb)
	}
	if err := ck.clear(ctx); err != nil {
		t.Fatal(err)
	}
	if done, fb := markers(); len(fb) != 0 || len(done) != 0 {
		t.Fatalf("clear must remove every marker: done=%v fallback=%v", done, fb)
	}
	var nilCk *seedCheckpointer
	d, f, nerr := nilCk.seedMarkers(ctx)
	if err := nilCk.markFallback(ctx, "events", 1, "x"); err != nil || d != nil || f != nil || nerr != nil {
		t.Fatal("nil checkpointer: markFallback is a no-op, seedMarkers reports nothing and no error")
	}
}

// errListOutage is the store failure a listOutageLog returns from List.
var errListOutage = errors.New("list: simulated store outage")

// listOutageLog is a changeLog whose List always fails (every other operation
// is the embedded log's).
type listOutageLog struct {
	changeLog
	lists int
}

func (l *listOutageLog) List(context.Context, string) ([]string, error) {
	l.lists++
	return nil, errListOutage
}

// The repair dispatcher reads the epoch's markers once and fail-closed: a
// listing failure fails the attempt before any table is read (the markers
// survive for the next attempt), where the bootstrap's fail-open doneTables
// would have re-seeded everything — and a table whose full read had already
// begun would have started another incremental pass at pass 0, tying with
// the abandoned one.
func TestRepairSeedMarkersFailClosed(t *testing.T) {
	ctx := context.Background()
	ck, _ := testCheckpointer(t, "20260101T000000Z")
	ck.markDone(ctx, "a", 1)
	if err := ck.markFallback(ctx, "b", 3, "x"); err != nil {
		t.Fatal(err)
	}
	done, fallback, err := ck.seedMarkers(ctx)
	if err != nil || len(done) != 1 || !done["a"] || len(fallback) != 1 || !fallback["b"] {
		t.Fatalf("markers: done=%v fallback=%v err=%v", done, fallback, err)
	}
	outage := &listOutageLog{changeLog: ck.cl}
	failing := newSeedCheckpointer(outage, slogt.New(t))
	if _, _, lerr := failing.seedMarkers(ctx); lerr == nil || !errors.Is(lerr, errListOutage) {
		t.Fatalf("listing failure must surface: %v", lerr)
	}
	// The dispatcher stops at the listing: no plan, pool, window or table is
	// touched when the markers cannot be listed, and the markers remain.
	outage.lists = 0
	c := &cdcController{logger: slogt.New(t)}
	sd := &seeder{ckpt: failing, logger: slogt.New(t)}
	if _, derr := c.repairSeed(ctx, sd, nil, 0, nil, nil); derr == nil || !errors.Is(derr, errListOutage) || outage.lists != 1 {
		t.Fatalf("repair seed must fail the attempt on a marker-listing failure: err=%v lists=%d", derr, outage.lists)
	}
	if d, f, rerr := ck.seedMarkers(ctx); rerr != nil || !d["a"] || !f["b"] {
		t.Fatalf("markers must survive the failed attempt: done=%v fallback=%v err=%v", d, f, rerr)
	}
}

// The full read that follows an abandoned incremental pass stamps change index
// 0 at the same commit LSN; every repair pass stamps below zero, so the full
// read's rows outrank whatever the partial passes already sent. The typed
// errors that drive the fallback and the restarts survive wrapping.
func TestSeedFallbackOrderingAndErrors(t *testing.T) {
	full := recordFromSeed(map[string]any{"id": int64(1)}, 500)
	for pass := 0; pass < 4; pass++ {
		partial := recordFromSeedPass(map[string]any{"id": int64(1)}, 500, pass)
		if partial[cdcColCommitLSN] != full[cdcColCommitLSN] || full[cdcColChangeIndex].(int) <= partial[cdcColChangeIndex].(int) {
			t.Fatalf("pass %d must rank below the full read at the same LSN: full=%v partial=%v", pass, full[cdcColChangeIndex], partial[cdcColChangeIndex])
		}
	}
	cause := &seedSnapshotLostError{err: pinExhaustedError("10.0.0.7:5432", seedPinAttempts)}
	wrapped := fmt.Errorf("seed events (incremental): %w", &seedRestartsExhaustedError{table: "events", losses: 3, cause: cause})
	var exhausted *seedRestartsExhaustedError
	if !errors.As(wrapped, &exhausted) || exhausted.table != "events" || exhausted.losses != 3 {
		t.Fatalf("exhausted error must survive wrapping: %v", wrapped)
	}
	msg := exhausted.Error()
	if !strings.Contains(msg, "events") || !strings.Contains(msg, "3 times") || !strings.Contains(msg, "no connection reached replica") || strings.Contains(msg, "recovery conflict") {
		t.Fatalf("the message must name the table, the count and the real cause: %q", msg)
	}
	// Pin exhaustion is restartable: it is a *seedSnapshotLostError like a refused import.
	var lost *seedSnapshotLostError
	if !errors.As(fmt.Errorf("begin range tx: %w", cause), &lost) {
		t.Fatal("pin exhaustion must be a seedSnapshotLostError")
	}
}

// beginRangeTx's search: the exporting replica is used; another server or a
// lagging one means close it and try the next connection; anything else
// fails the attempt. exportSeedSnapshot waits a bounded number of times for
// a lagging connection and stops early when the context ends.
func TestPinSearchAndLagRetry(t *testing.T) {
	// No wall-clock wait: the injected waiter returns at once and still
	// honours a finished context, which the last case relies on.
	prevWait := seedLagWait
	seedLagWait = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	t.Cleanup(func() { seedLagWait = prevWait })
	lag := &seedReplicaLaggingError{server: "10.0.0.9:5432", c: 0x40}
	if classifyPinAttempt(nil, "a:5432", "a:5432") != pinUse || classifyPinAttempt(nil, "b:5432", "a:5432") != pinTryAnother ||
		classifyPinAttempt(lag, "b:5432", "a:5432") != pinTryAnother || classifyPinAttempt(fmt.Errorf("wrapped: %w", lag), "", "a:5432") != pinTryAnother ||
		classifyPinAttempt(errors.New("acquire seed connection: pool closed"), "", "a:5432") != pinFail {
		t.Fatal("classifyPinAttempt")
	}
	if !strings.Contains(lag.Error(), "10.0.0.9:5432") || !strings.Contains(lag.Error(), "0/40") {
		t.Fatalf("lagging error must name the server and C: %v", lag)
	}
	calls := 0
	err := retryWhileLagging(context.Background(), 5, time.Millisecond, func() error {
		calls++
		if calls < 3 {
			return lag
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("lagging twice then ready: err=%v calls=%d", err, calls)
	}
	calls = 0
	err = retryWhileLagging(context.Background(), 3, time.Millisecond, func() error { calls++; return lag })
	var lagging *seedReplicaLaggingError
	if !errors.As(err, &lagging) || calls != 3 {
		t.Fatalf("bounded: the last lagging error is returned after the attempts: err=%v calls=%d", err, calls)
	}
	calls = 0
	other := errors.New("assert seed snapshot preconditions: boom")
	if err = retryWhileLagging(context.Background(), 5, time.Millisecond, func() error { calls++; return other }); !errors.Is(err, other) || calls != 1 {
		t.Fatalf("a non-lagging error is not retried: err=%v calls=%d", err, calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls = 0
	err = retryWhileLagging(ctx, 5, time.Hour, func() error { calls++; return lag })
	if !errors.As(err, &lagging) || !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("a finished context ends the wait: err=%v calls=%d", err, calls)
	}
}

func TestSeedCheckpointBlockHWMAndClear(t *testing.T) {
	ctx := context.Background()
	ck, _ := testCheckpointer(t, "20260101T000000Z")
	if _, _, _, ok := ck.loadBlockHWM(ctx, "events"); ok {
		t.Fatal("fresh namespace must have no block checkpoint")
	}
	ck.saveBlockHWM(ctx, "events", 65536, 1200, 2)
	nb, rows, pass, ok := ck.loadBlockHWM(ctx, "events")
	if !ok || nb != 65536 || rows != 1200 || pass != 2 {
		t.Fatalf("block hwm round-trip: ok=%v next=%d rows=%d pass=%d", ok, nb, rows, pass)
	}
	// A keyset cursor must never be mistaken for a block cursor and vice versa.
	p := &tablePlan{srcTable: "events", keyCols: []string{"id"}}
	if _, _, ok := ck.loadHWM(ctx, p); ok {
		t.Fatal("keyset load must reject a block checkpoint")
	}
	ck.saveHWM(ctx, p, []any{int64(42)}, 7)
	if _, _, _, ok := ck.loadBlockHWM(ctx, "events"); ok {
		t.Fatal("block load must reject a keyset checkpoint")
	}
	// A pass is recorded before its first row: a retry derives pass+1 from
	// it, and progress writes keep the pass.
	if err := ck.markPassStarted(ctx, "orders", 0); err != nil {
		t.Fatal(err)
	}
	if nb, rows, pass, ok := ck.loadBlockHWM(ctx, "orders"); !ok || nb != 0 || rows != 0 || pass != 0 {
		t.Fatalf("pass-started record: ok=%v next=%d rows=%d pass=%d", ok, nb, rows, pass)
	}
	if err := ck.markPassStarted(ctx, "orders", 1); err != nil {
		t.Fatal(err)
	}
	ck.saveBlockHWM(ctx, "orders", 2048, 10, 1)
	if _, _, pass, ok := ck.loadBlockHWM(ctx, "orders"); !ok || pass != 1 {
		t.Fatalf("progress after pass-started must keep pass 1: ok=%v pass=%d", ok, pass)
	}
	ck.markDone(ctx, "runs", 3)
	if err := ck.clear(ctx); err != nil {
		t.Fatal(err)
	}
	if done := ck.doneTables(ctx); len(done) != 0 {
		t.Fatalf("clear left done markers: %v", done)
	}
	if _, _, ok := ck.loadHWM(ctx, p); ok {
		t.Fatal("clear left a keyset hwm")
	}
	var nilCk *seedCheckpointer
	if err := nilCk.clear(ctx); err != nil {
		t.Fatalf("nil checkpointer clear: %v", err)
	}
	if _, _, _, ok := nilCk.loadBlockHWM(ctx, "events"); ok {
		t.Fatal("nil checkpointer must report no block checkpoint")
	}
	if err := nilCk.markPassStarted(ctx, "orders", 3); err != nil {
		t.Fatalf("nil checkpointer markPassStarted: %v", err)
	}
}

func TestXidWatermarkRoundTrip(t *testing.T) {
	ctx := context.Background()
	_, cl := testCheckpointer(t, "20260101T000000Z")
	if wm, err := readXidWatermark(ctx, cl); err != nil || wm != nil {
		t.Fatalf("absent watermark: %+v %v", wm, err)
	}
	want := xidWatermark{Xmin: 4294967000, Xmin8: 3<<32 + 4294967000, ConfirmedLSN: "AF/1", At: "2026-01-01T00:00:00Z"}
	if err := writeXidWatermark(ctx, cl, want); err != nil {
		t.Fatal(err)
	}
	got, err := readXidWatermark(ctx, cl)
	if err != nil || got == nil || *got != want {
		t.Fatalf("watermark round-trip: %+v %v", got, err)
	}
	// The watermark lives beside the seed checkpoints without being one.
	if ck := newSeedCheckpointer(cl, nil); len(ck.doneTables(ctx)) != 0 {
		t.Fatal("the watermark must not read as a seed checkpoint")
	}
}

func TestManifestRepairFieldsRoundTrip(t *testing.T) {
	m := &cdcManifest{
		RunID: "r", ConsistentLSN: "0/10", ApplierFloorLSN: "0/8", Epoch: 2, RepairPending: true,
		FullTables: []string{"new_table"}, LastRepairModes: map[string]string{"events": "incremental"},
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var back cdcManifest
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.Epoch != 2 || !back.RepairPending || back.ApplierFloorLSN != "0/8" ||
		len(back.FullTables) != 1 || back.FullTables[0] != "new_table" || back.LastRepairModes["events"] != "incremental" {
		t.Fatalf("manifest round-trip lost repair fields: %+v", back)
	}
	// A manifest written before repairs existed decodes with no repair state
	// and no fields it did not have.
	var legacy cdcManifest
	if err := json.Unmarshal([]byte(`{"run_id":"r","consistent_lsn":"0/10","slot_name":"s","seed_complete":true}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Epoch != 0 || legacy.RepairPending || legacy.ApplierFloorLSN != "" || legacy.FullTables != nil || legacy.LastRepairModes != nil {
		t.Fatalf("legacy manifest must have zero repair state: %+v", legacy)
	}
	fresh, _ := json.Marshal(&cdcManifest{RunID: "r", ConsistentLSN: "0/10"})
	if strings.Contains(string(fresh), "epoch") || strings.Contains(string(fresh), "repair") || strings.Contains(string(fresh), "floor") {
		t.Fatalf("zero repair state must not be written: %s", fresh)
	}
	// The applier floor is the run's first C once recorded, else C; closing a
	// repair clears what the repair owed and keeps the modes; a run that was
	// never repaired is untouched by the close.
	if legacy.applierFloor() != "0/10" || m.applierFloor() != "0/8" {
		t.Fatalf("applier floor: legacy=%s repaired=%s", legacy.applierFloor(), m.applierFloor())
	}
	if !repairPendingManifest(m) || repairPendingManifest(&legacy) || repairPendingManifest(nil) ||
		repairPendingManifest(&cdcManifest{RepairPending: true, SeedComplete: true}) {
		t.Fatal("repairPendingManifest")
	}
	finishRepairSeed(&legacy, map[string]string{"x": "full"})
	if legacy.LastRepairModes != nil || legacy.RepairPending {
		t.Fatalf("finish must not touch a run with no repair pending: %+v", legacy)
	}
	finishRepairSeed(m, map[string]string{"events": "incremental", "new_table": "full"})
	if m.RepairPending || m.FullTables != nil || m.LastRepairModes["new_table"] != "full" || m.Epoch != 2 || m.ApplierFloorLSN != "0/8" {
		t.Fatalf("finish must close the repair and keep epoch + floor: %+v", m)
	}
}

// The stopped-run record carries what a later repair needs from the manifest
// the self-stop removes: run id, epoch, the run's FIRST C as the applier
// floor (falling back to C for runs never repaired), slot, source identity
// and the tables still owed a full seed.
func TestStoppedRunRecordRoundTrip(t *testing.T) {
	ctx := context.Background()
	cs := newMemStore()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if r, err := readStoppedRun(ctx, cs); err != nil || r != nil {
		t.Fatalf("absent record: %+v %v", r, err)
	}
	legacy := &cdcManifest{RunID: "r1", ConsistentLSN: "0/10", SlotName: "s", SystemID: "sys", SeedComplete: true}
	rec := stoppedRunFromManifest(legacy, at)
	if rec.RunID != "r1" || rec.Epoch != 0 || rec.ApplierFloorLSN != "0/10" || rec.SlotName != "s" || rec.SystemID != "sys" ||
		rec.StoppedAt != "2026-01-01T00:00:00Z" || rec.FullTables != nil {
		t.Fatalf("record from a never-repaired manifest: %+v", rec)
	}
	repaired := &cdcManifest{RunID: "r1", ConsistentLSN: "0/40", ApplierFloorLSN: "0/10", Epoch: 2, RepairPending: true, FullTables: []string{"t_new"}}
	rec2 := stoppedRunFromManifest(repaired, at)
	if rec2.Epoch != 2 || rec2.ApplierFloorLSN != "0/10" || len(rec2.FullTables) != 1 || rec2.FullTables[0] != "t_new" {
		t.Fatalf("record from a repaired manifest must keep floor, epoch and owed tables: %+v", rec2)
	}
	if err := writeStoppedRun(ctx, cs, rec2); err != nil {
		t.Fatal(err)
	}
	got, err := readStoppedRun(ctx, cs)
	if err != nil || got == nil || got.RunID != "r1" || got.Epoch != 2 || got.ApplierFloorLSN != "0/10" || got.FullTables[0] != "t_new" {
		t.Fatalf("record round-trip: %+v %v", got, err)
	}
	// The record is a root blob, never a run namespace.
	if runs, _ := cs.listRuns(ctx); len(runs) != 0 {
		t.Fatalf("record must not appear as a run: %v", runs)
	}
	if rerr := removeStoppedRun(ctx, cs); rerr != nil {
		t.Fatal(rerr)
	}
	if got, err = readStoppedRun(ctx, cs); err != nil || got != nil {
		t.Fatalf("removed record: %+v %v", got, err)
	}
	// Corrupt bytes are an error, not a zero record.
	if werr := cs.writeState(ctx, cdcStoppedRunFile, []byte("nope")); werr != nil {
		t.Fatal(werr)
	}
	if got, err = readStoppedRun(ctx, cs); err == nil || got != nil {
		t.Fatalf("corrupt record: %+v %v", got, err)
	}
}

// The self-stop hook writes the record from the manifest and leaves the
// manifest itself to the existing removal; with no manifest it writes nothing.
func TestRecordStoppedRunHook(t *testing.T) {
	ctx := context.Background()
	cs := newMemStore()
	c := &cdcController{mc: &ModuleConfig{CDCRepairEnabled: true}, logger: slogt.New(t), st: cs}
	c.recordStoppedRun(ctx, nil)
	if r, _ := readStoppedRun(ctx, cs); r != nil {
		t.Fatalf("no manifest must write no record: %+v", r)
	}
	if err := writeManifest(ctx, cs, &cdcManifest{RunID: "r", ConsistentLSN: "0/10", SlotName: "s", SeedComplete: true}); err != nil {
		t.Fatal(err)
	}
	c.recordStoppedRun(ctx, nil)
	r, err := readStoppedRun(ctx, cs)
	if err != nil || r == nil || r.RunID != "r" || r.ApplierFloorLSN != "0/10" || r.SlotName != "s" {
		t.Fatalf("record after the hook: %+v %v", r, err)
	}
	if m, _ := readManifest(ctx, cs); m == nil || m.RunID != "r" {
		t.Fatal("the hook must not touch the manifest")
	}
}

// Repair passes stamp their rows below every stream index (pass p → p - 2^30):
// a stream change at the same LSN outranks them, a re-read of a table (a
// restarted pass) outranks the earlier read so the views never tie two seed
// versions of a key, and the historical full seed keeps index 0. Ending a nil
// snapshot (a failed re-export after the previous one was released) must be a
// no-op, not a panic.
func TestSeedPassIndexAndNilSnapshotEnd(t *testing.T) {
	first := recordFromSeedPass(map[string]any{"id": int64(1)}, 500, 0)
	again := recordFromSeedPass(map[string]any{"id": int64(1)}, 500, 2)
	plain := recordFromSeed(map[string]any{"id": int64(1)}, 500)
	if first[cdcColChangeIndex] != -seedPassIndexBase || again[cdcColChangeIndex] != 2-seedPassIndexBase || plain[cdcColChangeIndex] != 0 ||
		again[cdcColChangeIndex].(int) <= first[cdcColChangeIndex].(int) || again[cdcColChangeIndex].(int) >= 0 ||
		first[cdcColIsSeed] != true || again[cdcColCommitLSN] != int64(500) || again[cdcColOp] != string(opInsert) {
		t.Fatalf("seed stamps: first=%v again=%v plain=%v", first, again, plain)
	}
	var snap *seedSnapshot
	snap.end()
	released := 0
	snap = &seedSnapshot{release: func() { released++ }}
	snap.end()
	if released != 1 {
		t.Fatalf("end released %d times, want 1", released)
	}
	if !snapshotIDRe.MatchString("00000003-0000001B-1") || snapshotIDRe.MatchString("x'; DROP") {
		t.Fatal("snapshot identifier validation")
	}
	// A recovery conflict is SQLSTATE 40001, however deeply wrapped; anything
	// else is not.
	conflict := fmt.Errorf("range select: %w", &pgconn.PgError{Code: "40001", Message: "canceling statement due to conflict with recovery"})
	if !isRecoveryConflict(conflict) || isRecoveryConflict(&pgconn.PgError{Code: "57014"}) || isRecoveryConflict(errors.New("x")) {
		t.Fatal("isRecoveryConflict")
	}
}

// With the flag off the route reports the feature absent before touching
// Temporal or the state store; cdc_enabled alone does not enable it.
func TestHandleCDCRepairDisabled(t *testing.T) {
	for _, cfg := range []*ModuleConfig{{}, {CDCEnabled: true}, {CDCRepairEnabled: true}} {
		mod := &Service{cfg: cfg, logger: slogt.New(t)}
		rr := httptest.NewRecorder()
		mod.handleCDCRepair(rr, httptest.NewRequest(http.MethodPost, "/lakehouse/cdc/repair", nil))
		if rr.Code != http.StatusNotFound || !strings.Contains(rr.Body.String(), "cdc_repair_enabled") {
			t.Fatalf("cfg %+v: status=%d body=%q", cfg, rr.Code, rr.Body.String())
		}
	}
}

// The repair workflow's three outcomes against stub activities: a begin that
// succeeds continues as the MANAGER (same workflow ID, the manager's type);
// a refused begin fails without any cleanup; any other begin failure runs the
// cleanup and fails.
func TestCDCRepairWorkflowOutcomes(t *testing.T) {
	const beginName, cleanupName = "lakehouse/cdc_repair_begin", "lakehouse/cdc_repair_cleanup"
	once := temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{MaximumAttempts: 1})
	run := func(t *testing.T, beginErr error) (cleanups int, err error) {
		t.Helper()
		mod := &Service{}
		mod.cdcRepairBeginFn = temporalutil.NewExecuteActivityFunc("lakehouse", "cdc_repair_begin", mod.cdcRepairBeginActivity, temporalutil.Timeout{StartToClose: time.Minute}, once)
		mod.cdcRepairCleanupFn = temporalutil.NewExecuteActivityFunc("lakehouse", "cdc_repair_cleanup", mod.cdcRepairCleanupActivity, temporalutil.Timeout{StartToClose: time.Minute}, once)
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()
		env.RegisterActivityWithOptions(func(context.Context, cdcNoArgs) (*cdcRepairBeginResult, error) {
			if beginErr != nil {
				return nil, beginErr
			}
			return &cdcRepairBeginResult{RunID: "r", Epoch: 1, ConsistentLSN: "0/40"}, nil
		}, activity.RegisterOptions{Name: beginName})
		env.RegisterActivityWithOptions(func(context.Context, cdcNoArgs) (*cdcNoResult, error) {
			cleanups++
			return &cdcNoResult{}, nil
		}, activity.RegisterOptions{Name: cleanupName})
		env.ExecuteWorkflow(mod.cdcRepairWorkflow, cdcRepairInput{})
		if !env.IsWorkflowCompleted() {
			t.Fatal("workflow did not complete")
		}
		return cleanups, env.GetWorkflowError()
	}

	cleanups, err := run(t, nil)
	var can *workflow.ContinueAsNewError
	if !errors.As(err, &can) || can.WorkflowType == nil || can.WorkflowType.Name != CDCManagerWorkflowName || cleanups != 0 {
		t.Fatalf("successful begin must continue as the manager: err=%v cleanups=%d", err, cleanups)
	}
	// The hand-off latches SeededOnce: a second slot loss during the repair
	// seed must be a self-stop, not a first bootstrap.
	var in cdcManagerInput
	if derr := converter.GetDefaultDataConverter().FromPayloads(can.Input, &in); derr != nil || !in.SeededOnce {
		t.Fatalf("hand-off input must latch SeededOnce: %+v %v", in, derr)
	}

	cleanups, err = run(t, repairRefused("no stopped-run record"))
	if err == nil || !strings.Contains(err.Error(), "no stopped-run record") || cleanups != 0 {
		t.Fatalf("refused begin must fail without cleanup: err=%v cleanups=%d", err, cleanups)
	}

	// A slot row the begin step could not read is such a refusal: the cleanup,
	// which drops the slot whatever holds it, does not run.
	cleanups, err = run(t, slotUnreadRefusal("slot", errors.New("check slot: connection reset")))
	if err == nil || !strings.Contains(err.Error(), "connection reset") || cleanups != 0 {
		t.Fatalf("a begin refused on an unread slot must fail without cleanup: err=%v cleanups=%d", err, cleanups)
	}

	cleanups, err = run(t, temporal.NewNonRetryableApplicationError("slot creation failed", "boom", nil))
	if err == nil || !strings.Contains(err.Error(), "slot creation failed") || cleanups != 1 {
		t.Fatalf("failed begin must run the cleanup once: err=%v cleanups=%d", err, cleanups)
	}

	// Cancelled (POST /stop) while the begin step runs or right after it
	// succeeded: the workflow undoes the begin step once and completes as
	// cancelled — it must never continue as the manager.
	{
		mod := &Service{}
		mod.cdcRepairBeginFn = temporalutil.NewExecuteActivityFunc("lakehouse", "cdc_repair_begin", mod.cdcRepairBeginActivity, temporalutil.Timeout{StartToClose: time.Minute}, once)
		mod.cdcRepairCleanupFn = temporalutil.NewExecuteActivityFunc("lakehouse", "cdc_repair_cleanup", mod.cdcRepairCleanupActivity, temporalutil.Timeout{StartToClose: time.Minute}, once)
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()
		cancelledCleanups := 0
		// Ordered without a wall-clock wait: the begin activity signals that it
		// is in flight and holds until the cancel has been issued, so the
		// cancel is queued ahead of the activity's result.
		beginStarted, beginRelease, testDone := make(chan struct{}, 1), make(chan struct{}), make(chan struct{})
		defer close(testDone)
		env.RegisterActivityWithOptions(func(context.Context, cdcNoArgs) (*cdcRepairBeginResult, error) {
			select {
			case beginStarted <- struct{}{}:
			default:
			}
			select {
			case <-beginRelease:
			case <-testDone:
			}
			return &cdcRepairBeginResult{RunID: "r", Epoch: 1, ConsistentLSN: "0/40"}, nil
		}, activity.RegisterOptions{Name: beginName})
		env.RegisterActivityWithOptions(func(context.Context, cdcNoArgs) (*cdcNoResult, error) {
			cancelledCleanups++
			return &cdcNoResult{}, nil
		}, activity.RegisterOptions{Name: cleanupName})
		go func() {
			select {
			case <-beginStarted:
				env.CancelWorkflow() // lands while the begin step is in flight
				close(beginRelease)
			case <-testDone:
			}
		}()
		env.ExecuteWorkflow(mod.cdcRepairWorkflow, cdcRepairInput{})
		if !env.IsWorkflowCompleted() {
			t.Fatal("cancelled repair did not complete")
		}
		if cerr := env.GetWorkflowError(); cerr != nil || cancelledCleanups != 1 {
			t.Fatalf("cancelled repair must clean up once and complete without continuing: err=%v cleanups=%d", cerr, cancelledCleanups)
		}
	}
}

// The record binds the run to the cluster AND the database. A record without
// the database identity (it could not be read when the run stopped) is
// refused — a repair must not bind the new slot to a run whose database it
// cannot prove — and so are another cluster, another database, and the same
// name recreated under another oid, each refusal naming both sides.
func TestCheckSourceIdentity(t *testing.T) {
	live := sourceIdentity{SystemID: "sys-1", Database: "maestro", DatabaseOID: 16384}
	if err := checkSourceIdentity(&cdcStoppedRun{RunID: "r", SystemID: "sys-1", Database: "maestro", DatabaseOID: 16384}, live); err != nil {
		t.Fatalf("matching identity must pass: %v", err)
	}
	for name, rec := range map[string]*cdcStoppedRun{
		"no database identity": {RunID: "r", SystemID: "sys-1"},
		"name without an oid":  {RunID: "r", SystemID: "sys-1", Database: "maestro"},
	} {
		err := checkSourceIdentity(rec, live)
		if err == nil || !cdcRepairRefused(err) || !strings.Contains(err.Error(), "no database identity") {
			t.Fatalf("%s must be refused as identity-less: %v", name, err)
		}
	}
	for name, rec := range map[string]*cdcStoppedRun{
		"other cluster":  {RunID: "r", SystemID: "sys-2", Database: "maestro", DatabaseOID: 16384},
		"other database": {RunID: "r", SystemID: "sys-1", Database: "maestro_b", DatabaseOID: 16400},
		"recreated db":   {RunID: "r", SystemID: "sys-1", Database: "maestro", DatabaseOID: 99},
	} {
		err := checkSourceIdentity(rec, live)
		if err == nil || !cdcRepairRefused(err) {
			t.Fatalf("%s must be refused: %v", name, err)
		}
		if name != "other cluster" && (!strings.Contains(err.Error(), rec.Database) || !strings.Contains(err.Error(), live.Database)) {
			t.Fatalf("%s: refusal must name both databases: %v", name, err)
		}
	}
}

// Tables the previous epoch never marked done (and are not already owed a
// full read) are recorded for a full read before the markers are cleared;
// the record remembers the check so a retry against the cleared namespace
// does not send every table to a full read.
func TestRecordTablesWithoutPreviousSeed(t *testing.T) {
	ctx := context.Background()
	cs := newMemStore()
	ck, _ := testCheckpointer(t, "20260101T000000Z")
	c := &cdcController{mc: &ModuleConfig{CDCRepairEnabled: true}, logger: slogt.New(t), st: cs}
	plans := []*tablePlan{{srcTable: "a", keyCols: []string{"id"}}, {srcTable: "b", keyCols: []string{"id"}}, {srcTable: "c", keyCols: []string{"id"}}}
	ck.markDone(ctx, "a", 10)
	rec := &cdcStoppedRun{RunID: "r", ApplierFloorLSN: "0/10", FullTables: []string{"c"}}
	if err := c.recordTablesWithoutPreviousSeed(ctx, cs, ck, plans, rec); err != nil {
		t.Fatal(err)
	}
	if strings.Join(rec.FullTables, ",") != "b,c" || !rec.PreviousSeedChecked {
		t.Fatalf("after the check: full=%v checked=%v", rec.FullTables, rec.PreviousSeedChecked)
	}
	if got, _ := readStoppedRun(ctx, cs); got == nil || strings.Join(got.FullTables, ",") != "b,c" || !got.PreviousSeedChecked {
		t.Fatalf("the decision must be persisted in the record: %+v", got)
	}
	// A retry finds the markers cleared: the recorded decision stands.
	if err := ck.clear(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.recordTablesWithoutPreviousSeed(ctx, cs, ck, plans, rec); err != nil {
		t.Fatal(err)
	}
	if strings.Join(rec.FullTables, ",") != "b,c" {
		t.Fatalf("retry must not repeat the check: %v", rec.FullTables)
	}
	// No markers at all on a fresh record: every table is owed a full read.
	fresh := &cdcStoppedRun{RunID: "r", ApplierFloorLSN: "0/10"}
	if err := c.recordTablesWithoutPreviousSeed(ctx, cs, ck, plans, fresh); err != nil {
		t.Fatal(err)
	}
	if strings.Join(fresh.FullTables, ",") != "a,b,c" {
		t.Fatalf("no markers → every table full: %v", fresh.FullTables)
	}
}

// A pending repair manifest whose slot is gone is put back to "stopped": the
// record is rewritten from the manifest at the manifest's epoch (keeping the
// old record's database identity, and the previous-seed decision the manifest
// already carries), and the manifest is removed. Without an old record the
// identity is read from the source again (fillSourceIdentity; the begin step
// refuses a record without it) — a live read, covered on the rig; here the
// source pool is nil and the restore must still produce the record.
func TestRecoverPendingManifestWithoutSlot(t *testing.T) {
	ctx := context.Background()
	cs := newMemStore()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m := &cdcManifest{RunID: "r", ConsistentLSN: "0/40", ApplierFloorLSN: "0/10", SlotName: "s", SystemID: "sys", Epoch: 2, RepairPending: true, FullTables: []string{"x"}}
	if err := writeManifest(ctx, cs, m); err != nil {
		t.Fatal(err)
	}
	rec, err := recoverPendingManifestWithoutSlot(ctx, cs, nil, nil, m, at, nil)
	if err != nil || rec.RunID != "r" || rec.Epoch != 2 || rec.ApplierFloorLSN != "0/10" || rec.SlotName != "s" || rec.SystemID != "sys" ||
		len(rec.FullTables) != 1 || rec.FullTables[0] != "x" || !rec.PreviousSeedChecked {
		t.Fatalf("restored record: %+v %v", rec, err)
	}
	if got, _ := readManifest(ctx, cs); got != nil {
		t.Fatal("the pending manifest must be removed")
	}
	if got, _ := readStoppedRun(ctx, cs); got == nil || got.Epoch != 2 {
		t.Fatalf("the record must be persisted: %+v", got)
	}
	// With the old record still present, its database identity survives.
	if err = writeManifest(ctx, cs, m); err != nil {
		t.Fatal(err)
	}
	old := &cdcStoppedRun{RunID: "r", Epoch: 1, ApplierFloorLSN: "0/10", SlotName: "s", SystemID: "sys", Database: "maestro", DatabaseOID: 16384}
	rec, err = recoverPendingManifestWithoutSlot(ctx, cs, nil, old, m, at, nil)
	if err != nil || rec.Epoch != 2 || rec.Database != "maestro" || rec.DatabaseOID != 16384 {
		t.Fatalf("restored record with an old record present: %+v %v", rec, err)
	}
}

// The fence before the destructive step: no manifest passes; any manifest —
// another attempt's or a fresh bootstrap's — is a refusal.
func TestRefuseIfManifestAppeared(t *testing.T) {
	ctx := context.Background()
	cs := newMemStore()
	if err := refuseIfManifestAppeared(ctx, cs); err != nil {
		t.Fatalf("no manifest must pass: %v", err)
	}
	if err := writeManifest(ctx, cs, &cdcManifest{RunID: "r", ConsistentLSN: "0/40", Epoch: 1, RepairPending: true}); err != nil {
		t.Fatal(err)
	}
	err := refuseIfManifestAppeared(ctx, cs)
	if err == nil || !cdcRepairRefused(err) || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("a manifest must be a refusal: %v", err)
	}
}
