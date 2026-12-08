// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"testing"
	"time"

	"go.temporal.io/api/enums/v1"
)

func TestCloseTicketAfterAdministrativeRetirement(t *testing.T) {
	mod, args, _ := newResolvedRetirement(t)
	ctx := t.Context()
	entries, err := mod.retirementEvents(ctx, mod.pool, QueryConditions{ID: args.EntryID})
	if err != nil || len(entries) != 1 {
		t.Fatalf("entry: %+v, %v", entries, err)
	}
	entry := entries[0]
	next := *entry
	next.ID, next.RunID, next.OccurredAt = 0, "replacement", entry.OccurredAt.Add(30*time.Minute)
	if err = mod.Insert(ctx, &next); err != nil {
		t.Fatal(err)
	}
	status, err := mod.retireBreakfix(ctx, args, retirementReader{status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED})
	if err != nil || status != "retired" {
		t.Fatalf("retirement=%q, %v", status, err)
	}
	// A delayed review can arrive after retirement with an older event time.
	// Its parent remains the original episode, and it must still close natively.
	late := *entry
	late.ID, late.EventType, late.RunID = 0, ASSIGNED_TO_ENGINEER, "late-review"
	late.Tags = map[string]string{"ticket": "REVIEW-LATE", "status": "OPEN", "resolved": "false"}
	late.OccurredAt = entry.OccurredAt.Add(time.Minute)
	if err = mod.Insert(ctx, &late); err != nil {
		t.Fatal(err)
	}
	assignments, err := mod.retirementEvents(ctx, mod.pool, QueryConditions{Hostname: args.Hostname, Tags: map[string]string{"ticket": "REVIEW-LATE"}})
	if err != nil || len(assignments) != 1 || assignments[0].BreakfixID != entry.BreakfixID {
		t.Fatalf("late assignment: %+v, %v", assignments, err)
	}
	closeAt := args.OccurredAt.Add(time.Minute).Truncate(time.Microsecond)
	for range 2 {
		if err = mod.CloseTicket(ctx, assignments[0].ID, closeAt, "Late review resolved"); err != nil {
			t.Fatal(err)
		}
	}
	resolved, err := mod.retirementEvents(ctx, mod.pool, QueryConditions{Hostname: args.Hostname, Tags: map[string]string{"ticket": "REVIEW-LATE", "resolved": "true"}})
	if err != nil || len(resolved) != 1 || resolved[0].BreakfixID != entry.BreakfixID || !resolved[0].OccurredAt.Equal(closeAt) {
		t.Fatalf("resolution lost its actual time or parent: %+v, %v", resolved, err)
	}
	exits, err := mod.retirementEvents(ctx, mod.pool, QueryConditions{Hostname: args.Hostname, EventTypes: []string{EXITED_BREAKFIX}})
	if err != nil || len(exits) != 1 || !exits[0].OccurredAt.Equal(next.OccurredAt.Add(-time.Microsecond)) {
		t.Fatalf("late closure changed retirement: %+v, %v", exits, err)
	}
	current, err := mod.CurrentBreakfixEvents(ctx, args.Hostname)
	if err != nil || len(current) != 1 || current[0].RunID != "replacement" {
		t.Fatalf("late closure changed the replacement episode: %+v, %v", current, err)
	}
}

func TestRetirementUsesStoredTimestampPrecision(t *testing.T) {
	for _, gap := range []time.Duration{500 * time.Nanosecond, time.Microsecond} {
		t.Run(gap.String(), func(t *testing.T) {
			mod, args, assignmentID := newResolvedRetirement(t)
			if err := mod.Delete(t.Context(), assignmentID); err != nil {
				t.Fatal(err)
			}
			entries, err := mod.retirementEvents(t.Context(), mod.pool, QueryConditions{ID: args.EntryID})
			if err != nil || len(entries) != 1 {
				t.Fatalf("entry: %+v, %v", entries, err)
			}
			args.OccurredAt = entries[0].OccurredAt.Add(gap)
			status, err := mod.retireBreakfix(t.Context(), args, retirementReader{status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED})
			want := "history_changed"
			if gap == time.Microsecond {
				want = "retired"
			}
			if err != nil || status != want {
				t.Fatalf("gap=%s retirement=%q, %v; want %q", gap, status, err, want)
			}
		})
	}
}

func TestCloseBreakfixRejectsInvalidID(t *testing.T) {
	mod := newModuleWithoutDB(t)
	for _, id := range []int{0, -1} {
		if err := mod.CloseBreakfix(t.Context(), id, time.Time{}); err == nil {
			t.Fatalf("invalid episode ID %d accepted", id)
		}
	}
}
