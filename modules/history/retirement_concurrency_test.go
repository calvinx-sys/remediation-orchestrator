// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/api/enums/v1"
)

type retirementQueryKey struct{}

type retirementQueryTracer struct {
	afterRead func(string)
}

func (r retirementQueryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, retirementQueryKey{}, data.SQL)
}

func (r retirementQueryTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	query, _ := ctx.Value(retirementQueryKey{}).(string)
	if data.Err == nil && strings.HasPrefix(query, "SELECT id, created_at") {
		r.afterRead(query)
	}
}

func traceRetirementReads(t *testing.T, mod *Module, afterRead func(string)) {
	t.Helper()
	config := mod.pool.Config()
	config.ConnConfig.Tracer = retirementQueryTracer{afterRead: afterRead}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	mod.pool = pool
}

func newResolvedRetirement(t *testing.T) (*Module, retireBreakfixArgs, int) {
	t.Helper()
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-time.Hour).UTC()
	entry := &NodeHistory{Hostname: "worker-race", WorkflowID: "repair", RunID: "original", EventType: ENTERED_BREAKFIX, Tags: map[string]string{"machine_id": "original"}, OccurredAt: base}
	assignment := *entry
	assignment.EventType, assignment.OccurredAt = ASSIGNED_TO_ENGINEER, base.Add(time.Second)
	assignment.Tags = map[string]string{"ticket": "REVIEW-1", "resolved": "true"}
	if insertErr := mod.BatchInsert(t.Context(), []*NodeHistory{entry, &assignment}); insertErr != nil {
		t.Fatal(insertErr)
	}
	events, err := mod.retirementEvents(t.Context(), mod.pool, QueryConditions{Hostname: entry.Hostname})
	if err != nil || len(events) != 2 {
		t.Fatalf("fixture: %+v, %v", events, err)
	}
	args := retireBreakfixArgs{
		EntryID: events[0].ID, Hostname: entry.Hostname, ExpectedTags: entry.Tags,
		OwnerWorkflowID: entry.WorkflowID, OwnerRunID: entry.RunID,
		WorkflowID: "retirement", RunID: "follow-up", Reason: "Replacement return verified", OccurredAt: time.Now().UTC(),
	}
	return mod, args, events[1].ID
}

func TestRetirementChecksSnapshotIdentity(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(context.Context, *Module, int) error
	}{
		{"identity changed", func(ctx context.Context, mod *Module, id int) error {
			return mod.SetTagValues(ctx, id, map[string]string{"machine_id": "replacement"})
		}},
		{"entry moved out of episode", func(ctx context.Context, mod *Module, id int) error {
			return mod.SetBreakfixID(ctx, id, 999999)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mod, args, _ := newResolvedRetirement(t)
			writer := *mod
			changed := false
			traceRetirementReads(t, mod, func(query string) {
				if changed || !strings.Contains(query, " AND id = ") {
					return
				}
				// Change identity after the first read, before the episode snapshot.
				changed = true
				if err := tc.mutate(t.Context(), &writer, args.EntryID); err != nil {
					t.Fatal(err)
				}
			})
			status, err := mod.retireBreakfix(t.Context(), args, retirementReader{status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED})
			if !changed || err == nil || status == "retired" {
				t.Fatalf("changed=%v retirement=%q, %v", changed, status, err)
			}
			exits, err := mod.retirementEvents(t.Context(), mod.pool, QueryConditions{Hostname: args.Hostname, EventTypes: []string{EXITED_BREAKFIX}})
			if err != nil || len(exits) != 0 {
				t.Fatalf("stale identity produced an exit: %+v, %v", exits, err)
			}
		})
	}
}

func TestHistoryCompletionLocksCheckedRows(t *testing.T) {
	for _, operation := range []string{"retire", "close_breakfix"} {
		t.Run(operation, func(t *testing.T) {
			mod, args, assignmentID := newResolvedRetirement(t)
			writer := *mod
			reads := 0
			traceRetirementReads(t, mod, func(query string) {
				if !strings.Contains(query, " AND breakfix_id = ") {
					return
				}
				reads++
				if reads != 2 {
					return
				}
				// At the final read, a separate connection must be unable to
				// replace identity or reopen an assignment before the exit commits.
				for _, edit := range []struct {
					id   int
					tags map[string]string
				}{
					{args.EntryID, map[string]string{"machine_id": "replacement"}},
					{assignmentID, map[string]string{"resolved": "false"}},
				} {
					limited, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
					err := writer.SetTagValues(limited, edit.id, edit.tags)
					cancel()
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Errorf("row %d was not protected through commit: %v", edit.id, err)
					}
				}
			})
			if operation == "retire" {
				status, err := mod.retireBreakfix(t.Context(), args, retirementReader{status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED})
				if err != nil || status != "retired" {
					t.Fatalf("retirement=%q, %v", status, err)
				}
			} else {
				events, err := writer.retirementEvents(t.Context(), writer.pool, QueryConditions{ID: args.EntryID})
				if err != nil || len(events) != 1 {
					t.Fatalf("entry: %+v, %v", events, err)
				}
				if err := mod.CloseBreakfix(t.Context(), events[0].BreakfixID, args.OccurredAt); err != nil {
					t.Fatal(err)
				}
			}
			if reads != 2 {
				t.Fatalf("final-read race was not exercised: %d reads", reads)
			}
			if err := writer.SetTagValues(t.Context(), assignmentID, map[string]string{"after_commit": "true"}); err != nil {
				t.Fatalf("row lock not released: %v", err)
			}
		})
	}
}

func TestHistoryEditsShareRetirementLock(t *testing.T) {
	for _, operation := range []string{"membership", "timestamp"} {
		t.Run(operation, func(t *testing.T) {
			mod, args, assignmentID := newResolvedRetirement(t)
			held, err := mod.pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer held.Rollback(t.Context())
			if err = lockHistoryHostnames(t.Context(), held, []string{args.Hostname}); err != nil {
				t.Fatal(err)
			}
			limited, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
			if operation == "membership" {
				err = mod.SetBreakfixID(limited, assignmentID, 999999)
			} else {
				err = mod.SetOccurredAt(limited, assignmentID, args.OccurredAt)
			}
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("edit bypassed retirement's hostname lock: %v", err)
			}
			if err = held.Rollback(t.Context()); err != nil {
				t.Fatal(err)
			}
			if operation == "membership" {
				err = mod.SetBreakfixID(t.Context(), assignmentID, 999999)
			} else {
				err = mod.SetOccurredAt(t.Context(), assignmentID, args.OccurredAt)
			}
			if err != nil {
				t.Fatalf("edit remained blocked after release: %v", err)
			}
		})
	}
}

func TestSetBreakfixIDPreservesHostnameOwnership(t *testing.T) {
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	base := time.Now().Add(-time.Hour)
	for _, hostname := range []string{"worker-a", "worker-b"} {
		if err = mod.BatchInsert(ctx, []*NodeHistory{
			{Hostname: hostname, WorkflowID: "repair", RunID: hostname, EventType: ENTERED_BREAKFIX, OccurredAt: base},
			{Hostname: hostname, WorkflowID: "repair", RunID: hostname, EventType: ASSIGNED_TO_ENGINEER, OccurredAt: base.Add(time.Second), Tags: map[string]string{"ticket": "REVIEW-" + hostname, "resolved": "false"}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(hostname string) *NodeHistory {
		t.Helper()
		rows, readErr := mod.retirementEvents(ctx, mod.pool, QueryConditions{Hostname: hostname, EventTypes: []string{ASSIGNED_TO_ENGINEER}})
		if readErr != nil || len(rows) != 1 {
			t.Fatalf("assignment: %+v, %v", rows, readErr)
		}
		return rows[0]
	}
	a, b := read("worker-a"), read("worker-b")
	if err = mod.SetBreakfixID(ctx, b.ID, a.BreakfixID); err == nil {
		t.Fatal("cross-host destination accepted")
	}
	if got := read("worker-b").BreakfixID; got != b.BreakfixID {
		t.Fatalf("rejected move changed parent: %d", got)
	}
	for _, destination := range []int{a.BreakfixID, 0, 999999} {
		if err = mod.SetBreakfixID(ctx, a.ID, destination); err != nil {
			t.Fatalf("same-host move or clear rejected: %v", err)
		}
		if got := read("worker-a").BreakfixID; got != destination {
			t.Fatalf("parent=%d, want %d", got, destination)
		}
	}
	// An assignment can establish an empty destination before its entry moves.
	// Its hostname must constrain subsequent moves just like an entry does.
	if err = mod.SetBreakfixID(ctx, b.ID, 999999); err == nil {
		t.Fatal("cross-host move into a destination without an entry accepted")
	}
}

func TestSetBreakfixIDSerializesEmptyDestination(t *testing.T) {
	mod, _, assignmentID := newResolvedRetirement(t)
	ctx := t.Context()
	held, err := mod.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Rollback(ctx)
	if err = lockHistoryEpisode(ctx, held, 999999); err != nil {
		t.Fatal(err)
	}
	limited, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	err = mod.SetBreakfixID(limited, assignmentID, 999999)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("destination edit was not serialized: %v", err)
	}
	if err = held.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err = mod.SetBreakfixID(ctx, assignmentID, 999999); err != nil {
		t.Fatalf("move into an empty destination rejected after release: %v", err)
	}
}
