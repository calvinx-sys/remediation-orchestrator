// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type retireBreakfixArgs struct {
	EntryID         int
	OwnerWorkflowID string
	OwnerRunID      string
	Hostname        string
	ExpectedTags    map[string]string
	Reason          string
	WorkflowID      string
	RunID           string
	OccurredAt      time.Time
}

type retireBreakfixResult struct {
	Status string
}

func (mod *Module) activityRetireBreakfix(ctx context.Context, args retireBreakfixArgs) (*retireBreakfixResult, error) {
	result, err := mod.retireBreakfix(ctx, args, activity.GetClient(ctx))
	if err != nil {
		return nil, err
	}
	return &retireBreakfixResult{Status: result}, nil
}

// lockHistoryHostnames orders appends with retirement's final evidence check.
// One ordered lock query also avoids per-host round trips in large batches.
func lockHistoryHostnames(ctx context.Context, pg postgresOperator, hostnames []string) error {
	_, err := pg.Exec(ctx, `SELECT pg_advisory_xact_lock(lock_key) FROM (
        SELECT DISTINCT hashtextextended(@tenant_uuid || ':' || hostname, 0) AS lock_key
        FROM unnest(@hostnames::text[]) AS hostname ORDER BY lock_key
    ) locks`, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID).String(), "hostnames": hostnames,
	})
	return err
}

func (mod *Module) retirementEvents(ctx context.Context, pg postgresOperator, filter QueryConditions) ([]*NodeHistory, error) {
	filter.SortBy, filter.SortOrder = "occurred_at", "asc"
	return mod.query(ctx, pg, filter, false)
}

func retirementReady(events []*NodeHistory) string {
	for _, ev := range events {
		if ev.EventType == EXITED_BREAKFIX {
			return "already_exited"
		}
	}
	pending := map[string]bool{}
	for _, ev := range events {
		if ev.EventType == QUARANTINE {
			return "assignments_pending"
		}
		if !ev.IsAssignmentEvent() {
			continue
		}
		key := ev.EventType + ":" + ev.Tags["ticket"]
		// An assignment without a ticket has no unambiguous resolution receipt.
		if ev.Tags["ticket"] == "" {
			return "assignments_pending"
		}
		pending[key] = !strings.EqualFold(ev.Tags["resolved"], "true") && (ev.Tags["resolved"] != "" || !strings.EqualFold(ev.Tags["status"], "CLOSED"))
	}
	for _, unresolved := range pending {
		if unresolved {
			return "assignments_pending"
		}
	}
	return ""
}

func retirementRunsCompleted(ctx context.Context, reader client.Client, events []*NodeHistory, ownerWorkflowID, ownerRunID string) (bool, error) {
	if len(events) > 10000 {
		return false, fmt.Errorf("retirement episode exceeds event bound")
	}
	owner := [2]string{ownerWorkflowID, ownerRunID}
	events = append([]*NodeHistory{{EventType: ENTERED_BREAKFIX, WorkflowID: ownerWorkflowID, RunID: ownerRunID}}, events...)
	seen := map[[2]string]bool{}
	for _, ev := range events {
		if ev.EventType != ENTERED_BREAKFIX && !ev.IsAssignmentEvent() && ev.EventType != AUTOMATED_REMEDIATION && ev.EventType != VALIDATION {
			continue
		}
		key := [2]string{ev.WorkflowID, ev.RunID}
		if seen[key] {
			continue
		}
		seen[key] = true
		if len(seen) > 100 {
			return false, fmt.Errorf("retirement episode exceeds owning run bound")
		}
		if key[0] == "" || key[1] == "" {
			return false, fmt.Errorf("history event %d lacks an exact owning run", ev.ID)
		}
		info, err := core.DescribeWorkflowForTenant(ctx, reader, key[0], key[1])
		if err != nil {
			var notFound *serviceerror.NotFound
			// Retention removes closed inherited runs. The retiring run still
			// needs positive completion proof, and tenant mismatches are errors.
			if key != owner && errors.As(err, &notFound) {
				continue
			}
			return false, fmt.Errorf("describe owning run: %w", err)
		}
		if info.GetExecution().GetWorkflowId() != key[0] || info.GetExecution().GetRunId() != key[1] {
			return false, fmt.Errorf("owning run identity does not match event %d", ev.ID)
		}
		if key == owner {
			if info.GetStatus() != enums.WORKFLOW_EXECUTION_STATUS_COMPLETED {
				return false, nil
			}
		} else {
			switch info.GetStatus() {
			case enums.WORKFLOW_EXECUTION_STATUS_COMPLETED, enums.WORKFLOW_EXECUTION_STATUS_FAILED, enums.WORKFLOW_EXECUTION_STATUS_CANCELED, enums.WORKFLOW_EXECUTION_STATUS_TERMINATED, enums.WORKFLOW_EXECUTION_STATUS_TIMED_OUT:
			default:
				return false, nil
			}
		}
	}
	return true, nil
}

func retirementEntry(events []*NodeHistory, args retireBreakfixArgs) (*NodeHistory, error) {
	for _, entry := range events {
		if entry.ID != args.EntryID {
			continue
		}
		if entry.EventType != ENTERED_BREAKFIX || entry.Hostname != args.Hostname || entry.BreakfixID <= 0 {
			return nil, fmt.Errorf("retirement entry does not match")
		}
		for key, value := range args.ExpectedTags {
			if key == "" || value == "" || entry.Tags[key] != value {
				return nil, fmt.Errorf("retirement identity tag %q does not match", key)
			}
		}
		return entry, nil
	}
	return nil, fmt.Errorf("retirement entry is missing from the episode")
}

func (mod *Module) retireBreakfix(ctx context.Context, args retireBreakfixArgs, reader client.Client) (string, error) {
	if args.EntryID <= 0 || args.Hostname == "" || len(args.ExpectedTags) == 0 || args.OwnerWorkflowID == "" || args.OwnerRunID == "" || args.WorkflowID == "" || args.RunID == "" || strings.TrimSpace(args.Reason) == "" || args.OccurredAt.IsZero() {
		return "", fmt.Errorf("retirement requires an exact entry, hostname, identity tags, reason and timestamp")
	}
	entries, err := mod.retirementEvents(ctx, mod.pool, QueryConditions{ID: args.EntryID})
	if err != nil {
		return "", err
	}
	entry, err := retirementEntry(entries, args)
	if err != nil {
		return "", err
	}
	events, err := mod.retirementEvents(ctx, mod.pool, QueryConditions{BreakfixID: entry.BreakfixID})
	if err != nil {
		return "", err
	}
	entry, err = retirementEntry(events, args)
	if err != nil {
		return "", err
	}
	if status := retirementReady(events); status != "" {
		return status, nil
	}
	if !slices.ContainsFunc(events, func(ev *NodeHistory) bool {
		return ev.WorkflowID == args.OwnerWorkflowID && ev.RunID == args.OwnerRunID
	}) {
		return "", fmt.Errorf("retiring run has no event in the pinned episode")
	}
	complete, err := retirementRunsCompleted(ctx, reader, events, args.OwnerWorkflowID, args.OwnerRunID)
	if err != nil {
		return "", err
	}
	if !complete {
		return "workflow_pending", nil
	}

	tx, err := mod.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if err = lockHistoryHostnames(ctx, tx, []string{args.Hostname}); err != nil {
		return "", err
	}
	// Row locks also exclude in-place tag changes, which do not take the hostname lock.
	current, err := mod.query(ctx, tx, QueryConditions{BreakfixID: entry.BreakfixID, SortBy: "occurred_at", SortOrder: "asc"}, true)
	if err != nil {
		return "", err
	}
	entry, err = retirementEntry(current, args)
	if err != nil {
		return "", err
	}
	if status := retirementReady(current); status != "" {
		return status, nil
	}
	if !slices.EqualFunc(events, current, func(a, b *NodeHistory) bool {
		return a.ID == b.ID && a.Hostname == b.Hostname && a.WorkflowID == b.WorkflowID && a.RunID == b.RunID && a.EventType == b.EventType && a.OccurredAt.Equal(b.OccurredAt) && maps.Equal(a.Tags, b.Tags)
	}) {
		return "history_changed", nil
	}
	if args.OccurredAt.Before(current[len(current)-1].OccurredAt) {
		return "history_changed", nil
	}
	// Host-level consumers compare entry and exit times across episodes. Keep
	// this administrative exit before the next episode; created_at records the append.
	exitAt := args.OccurredAt
	var nextEntryAt time.Time
	err = tx.QueryRow(ctx, `SELECT occurred_at FROM node_history
        WHERE tenant_uuid = @tenant_uuid AND hostname = @hostname
          AND event_type = @entered_breakfix AND breakfix_id != @breakfix_id
          AND (occurred_at, id) > (@occurred_at, @id)
        ORDER BY occurred_at, id LIMIT 1 FOR UPDATE`, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"hostname":    entry.Hostname, "entered_breakfix": ENTERED_BREAKFIX,
		"breakfix_id": entry.BreakfixID, "occurred_at": entry.OccurredAt, "id": entry.ID,
	}).Scan(&nextEntryAt)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if err == nil && !exitAt.Before(nextEntryAt) {
		// PostgreSQL timestamps have microsecond precision.
		exitAt = nextEntryAt.Add(-time.Microsecond)
	}
	if !exitAt.After(entry.OccurredAt) {
		return "history_changed", nil
	}
	exit := *entry
	exit.ID, exit.CreatedAt, exit.OccurredAt = 0, time.Time{}, exitAt
	exit.EventType, exit.WorkflowID, exit.RunID = EXITED_BREAKFIX, args.WorkflowID, args.RunID
	exit.Tags = maps.Clone(entry.Tags)
	exit.Tags["status"], exit.Tags["reason"] = "superseded", args.Reason
	if err := mod.insert(ctx, tx, &exit, &entry.BreakfixID); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return "retired", nil
}
