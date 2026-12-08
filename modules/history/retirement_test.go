// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type retirementReader struct {
	client.Client
	statuses   map[string]enums.WorkflowExecutionStatus
	errors     map[string]error
	executions map[string]*workflowpb.WorkflowExecutionInfo
	status     enums.WorkflowExecutionStatus
	err        error
	onRead     func()
}

func (r retirementReader) DescribeWorkflowExecution(_ context.Context, id, run string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	if r.onRead != nil {
		r.onRead()
	}
	if err, found := r.errors[run]; found {
		return nil, err
	}
	if info, found := r.executions[run]; found {
		return &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: info}, nil
	}
	status := r.status
	if override, found := r.statuses[run]; found {
		status = override
	}
	return &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
		Execution: &commonpb.WorkflowExecution{WorkflowId: id, RunId: run}, Status: status,
	}}, r.err
}

func TestRetireBreakfixPreservesNewerEpisode(t *testing.T) {
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	base := time.Now().Add(-time.Hour).UTC().Truncate(time.Microsecond).Add(123 * time.Nanosecond)
	tags := map[string]string{"machine_id": "original", "source": "repair"}
	original := &NodeHistory{Hostname: "worker-1", WorkflowID: "repair-worker", RunID: "old-run", EventType: ENTERED_BREAKFIX, Tags: tags, OccurredAt: base}
	open := *original
	open.EventType, open.OccurredAt = ASSIGNED_TO_ENGINEER, base.Add(time.Second)
	open.Tags = map[string]string{"ticket": "REVIEW-1", "resolved": "false"}
	newer := *original
	newer.RunID, newer.OccurredAt, newer.Tags = "new-run", base.Add(time.Minute), map[string]string{"machine_id": "replacement"}
	if err = mod.BatchInsert(ctx, []*NodeHistory{original, &open, &newer}); err != nil {
		t.Fatal(err)
	}
	_, entries, err := mod.Query(ctx, QueryConditions{Hostname: original.Hostname, EventTypes: []string{ENTERED_BREAKFIX}, SortBy: "id", SortOrder: "asc"})
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries %v, %v", entries, err)
	}
	entry := entries[0]
	args := retireBreakfixArgs{EntryID: entry.ID, Hostname: entry.Hostname, ExpectedTags: tags, Reason: "Replacement return verified", OwnerWorkflowID: original.WorkflowID, OwnerRunID: original.RunID, WorkflowID: "retirement", RunID: "follow-up", OccurredAt: time.Now().UTC()}
	completed := retirementReader{status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED}
	for _, tc := range []struct {
		name    string
		change  func(*retireBreakfixArgs)
		reader  retirementReader
		want    string
		wantErr bool
	}{
		{name: "unresolved", reader: completed, want: "assignments_pending"},
		{name: "wrong identity", change: func(a *retireBreakfixArgs) { a.ExpectedTags = map[string]string{"machine_id": "replacement"} }, reader: completed, wantErr: true},
		{name: "wrong host", change: func(a *retireBreakfixArgs) { a.Hostname = "worker-2" }, reader: completed, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := args
			if tc.change != nil {
				tc.change(&a)
			}
			got, retireErr := mod.retireBreakfix(ctx, a, tc.reader)
			if (retireErr != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("got %q, %v", got, retireErr)
			}
		})
	}
	_, assignments, err := mod.Query(ctx, QueryConditions{BreakfixID: entry.BreakfixID, EventTypes: []string{ASSIGNED_TO_ENGINEER}})
	if err != nil || len(assignments) != 1 {
		t.Fatalf("opening assignment: %v, %v", assignments, err)
	}
	// Exercise native ticket closure after a newer episode has already started.
	if err = mod.CloseTicket(ctx, assignments[0].ID, time.Now().UTC(), "Original review resolved"); err != nil {
		t.Fatal(err)
	}
	args.OccurredAt = time.Now().UTC()
	for _, tc := range []struct {
		name    string
		reader  retirementReader
		want    string
		wantErr bool
	}{
		{name: "running", reader: retirementReader{status: enums.WORKFLOW_EXECUTION_STATUS_RUNNING}, want: "workflow_pending"},
		{name: "failed owner", reader: retirementReader{status: enums.WORKFLOW_EXECUTION_STATUS_FAILED}, want: "workflow_pending"},
		{name: "unavailable", reader: retirementReader{err: fmt.Errorf("unavailable")}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := mod.retireBreakfix(ctx, args, tc.reader)
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
	other := tenantcontext.WithTenantUUIDInContext(ctx, uuid.NewString())
	if _, err := mod.retireBreakfix(other, args, completed); err == nil {
		t.Fatal("cross-tenant retirement accepted")
	}
	unrelated := args
	unrelated.OwnerRunID = "unrelated-run"
	if _, ownerErr := mod.retireBreakfix(ctx, unrelated, completed); ownerErr == nil {
		t.Fatal("unrelated retiring run accepted")
	}
	inserted := false
	raced := open
	raced.Tags = map[string]string{"ticket": "REVIEW-2", "resolved": "false"}
	raced.OccurredAt = base.Add(3 * time.Second)
	racingReader := completed
	racingReader.onRead = func() {
		if !inserted {
			inserted = true
			if insertErr := mod.Insert(ctx, &raced); insertErr != nil {
				t.Fatal(insertErr)
			}
		}
	}
	status, raceErr := mod.retireBreakfix(ctx, args, racingReader)
	if raceErr != nil || status != "assignments_pending" {
		t.Fatalf("racing review: %q, %v", status, raceErr)
	}
	_, racingAssignments, queryErr := mod.Query(ctx, QueryConditions{BreakfixID: entry.BreakfixID, EventTypes: []string{ASSIGNED_TO_ENGINEER}, Tags: map[string]string{"ticket": "REVIEW-2"}})
	if queryErr != nil || len(racingAssignments) != 1 {
		t.Fatalf("racing assignment: %v, %v", racingAssignments, queryErr)
	}
	if closeErr := mod.CloseTicket(ctx, racingAssignments[0].ID, time.Now().UTC(), "Racing review resolved"); closeErr != nil {
		t.Fatal(closeErr)
	}
	args.OccurredAt = time.Now().UTC()
	var wg sync.WaitGroup
	outcomes := make(chan string, 2)
	failures := make(chan error, 2)
	arrived := make(chan struct{}, 2)
	ready := make(chan struct{})
	release := sync.OnceFunc(func() { close(ready) })
	defer release()
	proofContext, cancelProof := context.WithTimeout(ctx, 10*time.Second)
	defer cancelProof()
	retryReader := completed
	retryReader.onRead = func() {
		arrived <- struct{}{}
		select {
		case <-ready:
		case <-proofContext.Done():
		}
	}
	for range 2 {
		wg.Go(func() {
			status, err := mod.retireBreakfix(proofContext, args, retryReader)
			outcomes <- status
			failures <- err
		})
	}
	for range 2 {
		select {
		case <-arrived:
		case <-proofContext.Done():
			t.Fatal("both retirement attempts did not reach the pre-lock proof")
		}
	}
	release()
	wg.Wait()
	close(outcomes)
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	counts := map[string]int{}
	for status := range outcomes {
		counts[status]++
	}
	if counts["retired"] != 1 || counts["already_exited"] != 1 {
		t.Fatalf("outcomes %v", counts)
	}
	for _, e := range entries {
		events, err := mod.retirementEvents(ctx, mod.pool, QueryConditions{BreakfixID: e.BreakfixID})
		if err != nil {
			t.Fatal(err)
		}
		exits := 0
		for _, ev := range events {
			if ev.EventType == EXITED_BREAKFIX {
				exits++
				if ev.BreakfixID != entry.BreakfixID || ev.Tags["machine_id"] != "original" || ev.Tags["status"] != "superseded" || !ev.OccurredAt.Equal(entries[1].OccurredAt.Add(-time.Microsecond)) {
					t.Fatalf("wrong exit %+v", ev)
				}
			}
		}
		if (e.ID == entry.ID && exits != 1) || (e.ID != entry.ID && exits != 0) {
			t.Fatalf("entry %d exits %d", e.ID, exits)
		}
	}
	latest, latestErr := mod.LastEventsByType(ctx, []string{entry.Hostname}, []string{ENTERED_BREAKFIX, EXITED_BREAKFIX})
	if latestErr != nil {
		t.Fatal(latestErr)
	}
	byType := latest[entry.Hostname]
	if byType[ENTERED_BREAKFIX].ID != entries[1].ID || !byType[EXITED_BREAKFIX].OccurredAt.Before(byType[ENTERED_BREAKFIX].OccurredAt) {
		t.Fatalf("retirement looks like a return from the newer episode: %+v", byType)
	}
	current, currentErr := mod.CurrentBreakfixEvents(ctx, entry.Hostname)
	if currentErr != nil || len(current) != 1 || current[0].ID != entries[1].ID {
		t.Fatalf("newer episode no longer open: %+v, %v", current, currentErr)
	}
}

func TestRetirementAssignmentIdentity(t *testing.T) {
	event := func(kind, ticket, resolved string) *NodeHistory {
		return &NodeHistory{EventType: kind, Tags: map[string]string{"ticket": ticket, "resolved": resolved}}
	}
	closedWithoutReceipt := event(ASSIGNED_TO_ENGINEER, "REVIEW-1", "")
	closedWithoutReceipt.Tags["status"] = "CLOSED"
	for _, tc := range []struct {
		name   string
		events []*NodeHistory
		want   string
	}{
		{"resolved", []*NodeHistory{event(ASSIGNED_TO_ENGINEER, "REVIEW-1", "false"), event(ASSIGNED_TO_ENGINEER, "REVIEW-1", "true")}, ""},
		{"reopened", []*NodeHistory{event(ASSIGNED_TO_ENGINEER, "REVIEW-1", "true"), event(ASSIGNED_TO_ENGINEER, "REVIEW-1", "false")}, "assignments_pending"},
		{"different owner", []*NodeHistory{event(ASSIGNED_TO_PROVIDER, "REVIEW-1", "false"), event(ASSIGNED_TO_ENGINEER, "REVIEW-1", "true")}, "assignments_pending"},
		{"missing ticket", []*NodeHistory{event(ASSIGNED_TO_ENGINEER, "", "true")}, "assignments_pending"},
		{"closed without receipt", []*NodeHistory{closedWithoutReceipt}, "assignments_pending"},
		{"quarantine", []*NodeHistory{{EventType: QUARANTINE}}, "assignments_pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := retirementReady(tc.events); got != tc.want {
				t.Fatalf("got %q", got)
			}
		})
	}
}

func TestRetirementDefersIndistinguishableEntries(t *testing.T) {
	for _, gap := range []time.Duration{0, time.Microsecond} {
		t.Run(gap.String(), func(t *testing.T) {
			mod, args, _ := newResolvedRetirement(t)
			entries, err := mod.retirementEvents(t.Context(), mod.pool, QueryConditions{ID: args.EntryID})
			if err != nil || len(entries) != 1 {
				t.Fatalf("entry: %+v, %v", entries, err)
			}
			next := *entries[0]
			next.ID, next.RunID, next.OccurredAt = 0, "replacement", next.OccurredAt.Add(gap)
			if insertErr := mod.Insert(t.Context(), &next); insertErr != nil {
				t.Fatal(insertErr)
			}
			status, retireErr := mod.retireBreakfix(t.Context(), args, retirementReader{status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED})
			if retireErr != nil || status != "history_changed" {
				t.Fatalf("retirement=%q, %v", status, retireErr)
			}
			exits, queryErr := mod.retirementEvents(t.Context(), mod.pool, QueryConditions{Hostname: args.Hostname, EventTypes: []string{EXITED_BREAKFIX}})
			if queryErr != nil || len(exits) != 0 {
				t.Fatalf("ambiguous chronology produced an exit: %+v, %v", exits, queryErr)
			}
		})
	}
}

func TestRetirementRunProofFailsClosed(t *testing.T) {
	ctx := t.Context()
	events := []*NodeHistory{{ID: 1, EventType: ENTERED_BREAKFIX, WorkflowID: "repair", RunID: "original"}}
	inherited := []*NodeHistory{{ID: 1, EventType: ENTERED_BREAKFIX, WorkflowID: "repair", RunID: "inherited"}}
	repair := []*NodeHistory{{ID: 1, EventType: REPAIR, WorkflowID: "repair", RunID: "inherited", Tags: map[string]string{"status": "START"}}}
	completed := enums.WORKFLOW_EXECUTION_STATUS_COMPLETED
	foreign := &workflowpb.WorkflowExecutionInfo{
		Execution: &commonpb.WorkflowExecution{WorkflowId: "repair", RunId: "inherited"}, Status: completed,
		SearchAttributes: &commonpb.SearchAttributes{IndexedFields: map[string]*commonpb.Payload{
			core.SearchAttributeTenantUUID: {Data: []byte(fmt.Sprintf("%q", uuid.NewString()))},
		}},
	}
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		reader  retirementReader
		events  []*NodeHistory
		want    bool
		wantErr bool
	}{
		{name: "completed", ctx: ctx, reader: retirementReader{status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED}, events: events, want: true},
		{name: "inherited terminated entry", ctx: ctx, reader: retirementReader{status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED, statuses: map[string]enums.WorkflowExecutionStatus{"inherited": enums.WORKFLOW_EXECUTION_STATUS_TERMINATED}}, events: []*NodeHistory{{ID: 1, EventType: ENTERED_BREAKFIX, WorkflowID: "repair", RunID: "inherited"}}, want: true},
		{name: "retained owner and expired inherited run", ctx: ctx, reader: retirementReader{status: completed, errors: map[string]error{"inherited": serviceerror.NewNotFound("run expired")}}, events: inherited, want: true},
		{name: "expired retiring run", ctx: ctx, reader: retirementReader{status: completed, errors: map[string]error{"original": serviceerror.NewNotFound("run expired")}}, events: inherited, wantErr: true},
		{name: "running inherited run", ctx: ctx, reader: retirementReader{status: completed, statuses: map[string]enums.WorkflowExecutionStatus{"inherited": enums.WORKFLOW_EXECUTION_STATUS_RUNNING}}, events: inherited},
		{name: "running inherited repair", ctx: ctx, reader: retirementReader{status: completed, statuses: map[string]enums.WorkflowExecutionStatus{"inherited": enums.WORKFLOW_EXECUTION_STATUS_RUNNING}}, events: repair},
		{name: "completed inherited repair", ctx: ctx, reader: retirementReader{status: completed}, events: repair, want: true},
		{name: "inherited service failure", ctx: ctx, reader: retirementReader{status: completed, errors: map[string]error{"inherited": serviceerror.NewUnavailable("service unavailable")}}, events: inherited, wantErr: true},
		{name: "inherited permission denied", ctx: ctx, reader: retirementReader{status: completed, errors: map[string]error{"inherited": serviceerror.NewPermissionDenied("access denied", "")}}, events: inherited, wantErr: true},
		{name: "inherited wrong tenant", ctx: ctx, reader: retirementReader{status: completed, executions: map[string]*workflowpb.WorkflowExecutionInfo{"inherited": foreign}}, events: inherited, wantErr: true},
		{name: "wrong returned run", ctx: ctx, reader: retirementReader{executions: map[string]*workflowpb.WorkflowExecutionInfo{"original": {Execution: &commonpb.WorkflowExecution{WorkflowId: "repair", RunId: "other"}, Status: completed}}}, events: events, wantErr: true},
		{name: "missing execution info", ctx: ctx, reader: retirementReader{executions: map[string]*workflowpb.WorkflowExecutionInfo{"original": nil}}, events: events, wantErr: true},
		{name: "continued", ctx: ctx, reader: retirementReader{status: enums.WORKFLOW_EXECUTION_STATUS_CONTINUED_AS_NEW}, events: events},
		{name: "unknown", ctx: ctx, reader: retirementReader{}, events: events},
		{name: "wrong tenant", ctx: tenantcontext.WithTenantUUIDInContext(ctx, uuid.NewString()), reader: retirementReader{status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED}, events: events, wantErr: true},
		{name: "missing run", ctx: ctx, reader: retirementReader{status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED}, events: []*NodeHistory{{EventType: ASSIGNED_TO_ENGINEER, WorkflowID: "repair"}}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := retirementRunsCompleted(tc.ctx, tc.reader, tc.events, "repair", "original")
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Fatalf("got %v, %v", got, err)
			}
		})
	}
}

func TestCloseTicketSharesRetirementLock(t *testing.T) {
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	base := time.Now().Add(-time.Hour).UTC()
	entry := &NodeHistory{Hostname: "worker-lock-test", WorkflowID: "repair", RunID: "original", EventType: ENTERED_BREAKFIX, OccurredAt: base}
	opening := *entry
	opening.EventType, opening.OccurredAt = ASSIGNED_TO_ENGINEER, base.Add(time.Second)
	opening.Tags = map[string]string{"ticket": "REVIEW-1", "resolved": "false"}
	if err = mod.BatchInsert(ctx, []*NodeHistory{entry, &opening}); err != nil {
		t.Fatal(err)
	}
	_, events, err := mod.Query(ctx, QueryConditions{Hostname: entry.Hostname, SortBy: "id", SortOrder: "asc"})
	if err != nil || len(events) != 2 {
		t.Fatalf("fixture: %v, %v", events, err)
	}
	held, err := mod.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Rollback(ctx)
	if err = lockHistoryHostnames(ctx, held, []string{entry.Hostname}); err != nil {
		t.Fatal(err)
	}
	// The deadline proves closure waits for retirement's database lock.
	limited, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	closeErr := mod.CloseTicket(limited, events[1].ID, time.Now().UTC(), "Resolved")
	cancel()
	if !errors.Is(closeErr, context.DeadlineExceeded) {
		t.Fatalf("closure did not wait for retirement lock: %v", closeErr)
	}
	if _, unchanged, queryErr := mod.Query(ctx, QueryConditions{Hostname: entry.Hostname}); queryErr != nil || len(unchanged) != len(events) {
		t.Fatalf("blocked closure changed history: %v, %v", unchanged, queryErr)
	}
	if err = held.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err = mod.CloseTicket(ctx, events[1].ID, time.Now().UTC(), "Resolved"); err != nil {
		t.Fatal(err)
	}
	_, final, err := mod.Query(ctx, QueryConditions{Hostname: entry.Hostname, SortBy: "id", SortOrder: "asc"})
	if err != nil || len(final) != 3 || final[2].BreakfixID != events[1].BreakfixID || final[2].Tags["resolved"] != "true" {
		t.Fatalf("closure after lock release: %v, %v", final, err)
	}
}
