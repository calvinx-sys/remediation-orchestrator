// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// QueryConditions represents the conditions for querying screentest history
type QueryConditions struct {
	OrchestrationID *int64    `json:"orchestration_id,omitempty"`
	PhaseNumber     *int      `json:"phase_number,omitempty"`
	GroupID         *string   `json:"group_id,omitempty"`
	Hostnames       []string  `json:"hostnames,omitempty"`
	EventTypes      []string  `json:"event_types,omitempty"`
	FromTime        time.Time `json:"from_time,omitempty"`
	ToTime          time.Time `json:"to_time,omitempty"`
	Limit           int       `json:"limit,omitempty"`
	Offset          int       `json:"offset,omitempty"`
}

// GetRunningOrchestrations returns all currently running orchestrations
func GetRunningOrchestrations(ctx context.Context, db pgConn) ([]*ScreenTestHistory, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := db.Query(ctx, `
		SELECT DISTINCT ON (orchestration_id)
			id, created_at, occurred_at, orchestration_id, phase_number, phase_name,
			group_id, hostname, entity_type, test_kind, event_type,
			workflow_id, run_id, tags
		FROM screentest_history
		WHERE tenant_uuid = @tenant_uuid
		  AND entity_type = 'orchestration'
		ORDER BY orchestration_id, occurred_at DESC`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		return nil, fmt.Errorf("failed to query running orchestrations: %w", err)
	}
	defer rows.Close()

	records, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByNameLax[ScreenTestHistory])
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}

	// Filter for RUNNING status
	var running []*ScreenTestHistory
	for _, rec := range records {
		if rec.EventType == EventTypeRunning {
			running = append(running, rec)
		}
	}

	return running, nil
}

// GetRunningGroups returns all running groups for an orchestration and optionally a phase
func GetRunningGroups(ctx context.Context, db pgConn, orchestrationID int64, phaseNumber *int) ([]*ScreenTestHistory, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	// This query gets the latest event for each group and filters for those still running
	query := `
		WITH latest_group_events AS (
			SELECT DISTINCT ON (group_id)
				id, created_at, occurred_at, orchestration_id, phase_number, phase_name, group_id,
				hostname, entity_type, test_kind, event_type, workflow_id, run_id, tags
			FROM screentest_history
			WHERE tenant_uuid = @tenant_uuid
			  AND orchestration_id = @orchestration_id
			  AND entity_type = 'group'`

	namedArgs := pgx.NamedArgs{
		"tenant_uuid":      tenantUUID,
		"orchestration_id": orchestrationID,
	}

	if phaseNumber != nil {
		query += " AND phase_number = @phase_number"
		namedArgs["phase_number"] = *phaseNumber
	}

	query += ` ORDER BY group_id, occurred_at DESC
		)
		SELECT * FROM latest_group_events WHERE event_type = 'RUNNING'`

	rows, err := db.Query(ctx, query, namedArgs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []*ScreenTestHistory
	for rows.Next() {
		var record ScreenTestHistory
		err := rows.Scan(
			&record.ID,
			&record.CreatedAt,
			&record.OccurredAt,
			&record.OrchestrationID,
			&record.PhaseNumber,
			&record.PhaseName,
			&record.GroupID,
			&record.Hostname,
			&record.EntityType,
			&record.TestKind,
			&record.EventType,
			&record.WorkflowID,
			&record.RunID,
			&record.Tags,
		)
		if err != nil {
			return nil, err
		}
		results = append(results, &record)
	}

	return results, rows.Err()
}

// GetGroupHosts returns all host records for a specific group
func GetGroupHosts(ctx context.Context, db pgConn, orchestrationID int64, groupID string) ([]*ScreenTestHistory, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	query := `
		SELECT id, created_at, occurred_at, orchestration_id, phase_number, phase_name, group_id,
			hostname, entity_type, test_kind, event_type, workflow_id, run_id, tags
		FROM screentest_history
		WHERE tenant_uuid = @tenant_uuid
		  AND orchestration_id = @orchestration_id
		  AND group_id = @group_id
		  AND entity_type = 'group'
		ORDER BY hostname, occurred_at DESC`

	rows, err := db.Query(ctx, query, pgx.NamedArgs{
		"tenant_uuid":      tenantUUID,
		"orchestration_id": orchestrationID,
		"group_id":         groupID,
	})
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []*ScreenTestHistory
	for rows.Next() {
		var record ScreenTestHistory
		err := rows.Scan(
			&record.ID,
			&record.CreatedAt,
			&record.OccurredAt,
			&record.OrchestrationID,
			&record.PhaseNumber,
			&record.PhaseName,
			&record.GroupID,
			&record.Hostname,
			&record.EntityType,
			&record.TestKind,
			&record.EventType,
			&record.WorkflowID,
			&record.RunID,
			&record.Tags,
		)
		if err != nil {
			return nil, err
		}
		results = append(results, &record)
	}

	return results, rows.Err()
}

// GetRunningPhases returns all currently running phases for a given orchestration
func GetRunningPhases(ctx context.Context, db pgConn, orchestrationID int64) ([]*ScreenTestHistory, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := db.Query(ctx, `
		SELECT DISTINCT ON (phase_number)
			id, created_at, occurred_at, orchestration_id, phase_number, phase_name,
			group_id, hostname, entity_type, test_kind, event_type,
			workflow_id, run_id, tags
		FROM screentest_history
		WHERE tenant_uuid = @tenant_uuid
			AND orchestration_id = @orchestration_id
			AND entity_type = 'phase'
			AND event_type = 'RUNNING'
		ORDER BY phase_number, occurred_at DESC`,
		pgx.NamedArgs{
			"tenant_uuid":      tenantUUID,
			"orchestration_id": orchestrationID,
		})
	if err != nil {
		return nil, fmt.Errorf("failed to query running phases: %w", err)
	}
	defer rows.Close()

	records, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByNameLax[ScreenTestHistory])
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}

	// Remove the filtering code since we're now filtering in the SQL query
	return records, nil
}

// GetHistoryByHostnames returns all history for a given set of hostnames
func GetHistoryByHostnames(ctx context.Context, db pgConn, hostnames []string) ([]*ScreenTestHistory, error) {
	if len(hostnames) == 0 {
		return []*ScreenTestHistory{}, nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	query := `
		SELECT
			id, created_at, occurred_at, orchestration_id, phase_number, phase_name,
			group_id, hostname, entity_type, test_kind, event_type,
			workflow_id, run_id, tags
		FROM screentest_history
		WHERE tenant_uuid = @tenant_uuid
		  AND hostname = ANY(@hostnames)
		ORDER BY occurred_at DESC`

	rows, err := db.Query(ctx, query, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"hostnames":   hostnames,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query history by hostnames: %w", err)
	}
	defer rows.Close()

	return pgx.CollectRows(rows, pgx.RowToAddrOfStructByNameLax[ScreenTestHistory])
}

// CalculateDuration calculates the duration between RUNNING and PASSED/FAILED events
func CalculateDuration(ctx context.Context, db pgConn, orchestrationID int64, phaseNumber *int, groupID *string) (time.Duration, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	query := `
		SELECT occurred_at, event_type
		FROM screentest_history
		WHERE tenant_uuid = @tenant_uuid
		  AND orchestration_id = @orchestration_id`

	args := pgx.NamedArgs{
		"tenant_uuid":      tenantUUID,
		"orchestration_id": orchestrationID,
	}

	// Determine entity type based on parameters
	if groupID != nil {
		query += " AND entity_type = 'group' AND group_id = @group_id"
		args["group_id"] = *groupID
	} else if phaseNumber != nil {
		query += " AND entity_type = 'phase' AND phase_number = @phase_number"
		args["phase_number"] = *phaseNumber
	} else {
		query += " AND entity_type = 'orchestration'"
	}

	query += " ORDER BY occurred_at"

	rows, err := db.Query(ctx, query, args)
	if err != nil {
		return 0, fmt.Errorf("failed to query events for duration: %w", err)
	}
	defer rows.Close()

	var startTime, endTime time.Time
	var foundStart, foundEnd bool

	for rows.Next() {
		var occurredAt time.Time
		var eventType EventType
		if err := rows.Scan(&occurredAt, &eventType); err != nil {
			return 0, fmt.Errorf("failed to scan row: %w", err)
		}

		if eventType == EventTypeRunning && !foundStart {
			startTime = occurredAt
			foundStart = true
		} else if (eventType == EventTypePassed || eventType == EventTypeFailed || eventType == EventTypeUnknown || eventType == EventTypeSkipped) && foundStart {
			endTime = occurredAt
			foundEnd = true
			break
		}
	}

	if !foundStart || !foundEnd {
		return 0, fmt.Errorf("incomplete event sequence")
	}

	return endTime.Sub(startTime), nil
}

// ScreenTestStatusByReservation represents the status counts for a specific test kind within a reservation
type ScreenTestStatusByReservation struct {
	TestKind     string `json:"test_kind"`
	RunningCount int    `json:"running_count"`
	PassedCount  int    `json:"passed_count"`
	FailedCount  int    `json:"failed_count"`
	UnknownCount int    `json:"unknown_count"`
	SkippedCount int    `json:"skipped_count"`
}

// GetScreenTestStatusesByReservations returns the latest status counts for each test kind
// for nodes in the specified reservations, scoped to the tenant in ctx.
// Results are keyed by reservation name.
func GetScreenTestStatusesByReservations(ctx context.Context, db pgConn, reservationNames []string) (map[string][]ScreenTestStatusByReservation, error) {
	if len(reservationNames) == 0 {
		return make(map[string][]ScreenTestStatusByReservation), nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	query := `
		WITH reservation_nodes AS (
			SELECT node_id, reservation_name
			FROM slurm_nodes_reservations
			WHERE reservation_name = ANY(@reservation_names)
			  AND tenant_uuid = @tenant_uuid
		),
		node_test_latest_status AS (
			SELECT DISTINCT ON (sh.hostname, sh.test_kind)
				rn.reservation_name,
				sh.test_kind,
				sh.event_type
			FROM
				screentest_history AS sh
			JOIN
				reservation_nodes AS rn ON sh.hostname = rn.node_id
			WHERE
				sh.tenant_uuid = @tenant_uuid
			ORDER BY
				sh.hostname, sh.test_kind, sh.occurred_at DESC
		)
		SELECT
			reservation_name,
			test_kind,
			COUNT(*) FILTER (WHERE event_type = 'RUNNING') AS running_count,
			COUNT(*) FILTER (WHERE event_type = 'PASSED') AS passed_count,
			COUNT(*) FILTER (WHERE event_type = 'FAILED') AS failed_count,
			COUNT(*) FILTER (WHERE event_type = 'UNKNOWN') AS unknown_count,
			COUNT(*) FILTER (WHERE event_type = 'SKIPPED') AS skipped_count
		FROM
			node_test_latest_status
		GROUP BY
			reservation_name, test_kind
		ORDER BY
			reservation_name, test_kind`

	rows, err := db.Query(ctx, query, pgx.NamedArgs{
		"reservation_names": reservationNames,
		"tenant_uuid":       tenantUUID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query screen test statuses by reservations: %w", err)
	}
	defer rows.Close()

	result := make(map[string][]ScreenTestStatusByReservation)

	for rows.Next() {
		var reservationName string
		var status ScreenTestStatusByReservation

		err := rows.Scan(
			&reservationName,
			&status.TestKind,
			&status.RunningCount,
			&status.PassedCount,
			&status.FailedCount,
			&status.UnknownCount,
			&status.SkippedCount,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan row: %w", err)
		}

		result[reservationName] = append(result[reservationName], status)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating rows: %w", err)
	}

	return result, nil
}

// GetLatestHistoryEvents returns the latest history events associated to a specific (script, workflow) for a given set of nodes.
// If tags are provided, then we return only those history events where the screen test runs have at least one of the tags.
// If scriptName and workflowName are both empty strings, then we return events for all workflows.
func GetLatestHistoryEvents(ctx context.Context, db pgConn, scriptName, workflowName string, nodes []string, tags []string) (map[string]*ScreenTestHistory, error) {
	data, err := getHistoryEventsHelper(ctx, db, scriptName, workflowName, nodes, tags, true)
	if err != nil {
		return nil, err
	}

	result := make(map[string]*ScreenTestHistory)
	for hostname, events := range data {
		if len(events) == 0 {
			continue
		}
		// there should only be one event per node
		result[hostname] = events[0]
	}
	return result, nil
}

// GetAllHistoryEvents returns all history events associated to a specific (script, workflow) for a given set of nodes.
// If tags are provided, then we return only those history events where the screen test runs have at least one of the tags.
// If scriptName and workflowName are both empty strings, then we return events for all workflows.
func GetAllHistoryEvents(ctx context.Context, db pgConn, scriptName, workflowName string, nodes []string, tags []string) (map[string][]*ScreenTestHistory, error) {
	return getHistoryEventsHelper(ctx, db, scriptName, workflowName, nodes, tags, false)
}

// GetHistoryEventsByDatacenterNodeIDs matches events strictly by datacenter_node_id and
// returns recent events per orchestration_id, keyed by datacenter_node_id. Results
// for each datacenter_node_id are ordered newest-first by occurred_at/id; callers may
// take index 0 as the most recent event. Callers are responsible for mapping hostnames
// to DCN IDs and back. lookback > 0 filters events older than now - lookback.
func GetHistoryEventsByDatacenterNodeIDs(
	ctx context.Context,
	db pgConn,
	scriptName, workflowName string,
	datacenterNodeIDs []string,
	tags []string,
	lookback time.Duration,
	applyResets bool,
	pipelineScriptName, pipelineEntrypointName string,
) (map[string][]*ScreenTestHistory, error) {
	if len(datacenterNodeIDs) == 0 {
		return map[string][]*ScreenTestHistory{}, nil
	}

	filterSQL, args, err := buildHistoryEventsFilterForNodes(ctx, scriptName, workflowName, datacenterNodeIDs, tags, lookback, applyResets, pipelineScriptName, pipelineEntrypointName, nil, "")
	if err != nil {
		return nil, err
	}

	query := `
		SELECT h.hostname, h.datacenter_node_id, h.id, h.created_at, h.occurred_at,
		       h.orchestration_id, h.phase_number, h.phase_name, h.group_id,
		       h.entity_type, h.event_type, h.test_kind,
		       h.run_id, h.workflow_id, h.tags
		` + filterSQL
	query += " ORDER BY h.datacenter_node_id, h.orchestration_id, h.occurred_at DESC, h.id DESC"

	rows, err := db.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("failed to query screentest history by datacenter_node_id: %w", err)
	}

	events, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByNameLax[ScreenTestHistory])
	if err != nil {
		return nil, fmt.Errorf("failed to scan screentest history rows: %w", err)
	}

	grouped := make(map[string]map[int64]*ScreenTestHistory)
	for _, e := range events {
		if e.DatacenterNodeID == nil || *e.DatacenterNodeID == "" {
			continue
		}
		bucket, ok := grouped[*e.DatacenterNodeID]
		if !ok {
			bucket = make(map[int64]*ScreenTestHistory)
			grouped[*e.DatacenterNodeID] = bucket
		}
		if existing, ok := bucket[e.OrchestrationID]; !ok || isNewerScreenTestHistory(e, existing) {
			bucket[e.OrchestrationID] = e
		}
	}

	result := make(map[string][]*ScreenTestHistory, len(grouped))
	for id, bucket := range grouped {
		list := make([]*ScreenTestHistory, 0, len(bucket))
		for _, e := range bucket {
			list = append(list, e)
		}
		sort.Slice(list, func(i, j int) bool {
			return isNewerScreenTestHistory(list[i], list[j])
		})
		result[id] = list
	}
	return result, nil
}

func isNewerScreenTestHistory(a, b *ScreenTestHistory) bool {
	if a.OccurredAt.Equal(b.OccurredAt) {
		return a.ID > b.ID
	}
	return a.OccurredAt.After(b.OccurredAt)
}

func buildHistoryEventsFilterForNodes(
	ctx context.Context,
	scriptName, workflowName string,
	datacenterNodeIDs []string,
	tags []string,
	lookback time.Duration,
	applyResets bool,
	pipelineScriptName, pipelineEntrypointName string,
	eventTypes []string,
	phaseName string,
) (string, pgx.NamedArgs, error) {
	return buildHistoryEventsFilter(ctx, scriptName, workflowName, false, datacenterNodeIDs, tags, lookback, applyResets, pipelineScriptName, pipelineEntrypointName, eventTypes, phaseName)
}

// buildFleetHistoryEventsFilter omits the node predicates. The fleet shape is
// a separate entry point so an accidentally-empty ID list can never widen to
// the whole fleet
func buildFleetHistoryEventsFilter(
	ctx context.Context,
	scriptName, workflowName string,
	tags []string,
	lookback time.Duration,
	applyResets bool,
	pipelineScriptName, pipelineEntrypointName string,
	phaseName string,
) (string, pgx.NamedArgs, error) {
	return buildHistoryEventsFilter(ctx, scriptName, workflowName, true, nil, tags, lookback, applyResets, pipelineScriptName, pipelineEntrypointName, nil, phaseName)
}

func buildHistoryEventsFilter(
	ctx context.Context,
	scriptName, workflowName string,
	allNodes bool,
	datacenterNodeIDs []string,
	tags []string,
	lookback time.Duration,
	applyResets bool,
	pipelineScriptName, pipelineEntrypointName string,
	eventTypes []string,
	phaseName string,
) (string, pgx.NamedArgs, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	args := pgx.NamedArgs{
		"script_name":     scriptName,
		"entrypoint_name": workflowName,
		"tenant_uuid":     tenantUUID,
	}
	if !allNodes {
		args["datacenter_node_ids"] = datacenterNodeIDs
	}

	var workflowFragment string
	if scriptName == "" && workflowName == "" {
		// empty names select every workflow
		workflowFragment = "TRUE"
	} else {
		workflowFragment = `r2.script_name = @script_name AND r2.entrypoint_name = @entrypoint_name`
	}

	query := "FROM screentest_history h"

	if applyResets {
		if pipelineScriptName == "" || pipelineEntrypointName == "" {
			return "", nil, fmt.Errorf("applyResets requires pipeline_script_name and pipeline_entrypoint_name")
		}
		args["pipeline_script_name"] = pipelineScriptName
		args["pipeline_entrypoint_name"] = pipelineEntrypointName
		// a suite-scoped cutoff belongs to the read that names that suite as its phase; a
		// read with no phase sees only cutoffs that apply in every suite
		args["reset_suite_name"] = phaseName
		resetNodeFragment := ""
		if !allNodes {
			resetNodeFragment = `
		      AND datacenter_node_id = ANY(@datacenter_node_ids)`
		}
		query += fmt.Sprintf(`
		LEFT JOIN (
		    SELECT datacenter_node_id, MAX(reset_at) AS last_reset_at
		    FROM screentest_pipeline_resets
		    WHERE tenant_uuid = @tenant_uuid%s
		      AND script_name = @pipeline_script_name
		      AND entrypoint_name = @pipeline_entrypoint_name
		      AND (
		            test_script_name IS NULL
		         OR (test_script_name = @script_name AND test_workflow_name = @entrypoint_name
		             AND (suite_name IS NULL OR suite_name = @reset_suite_name))
		          )
		    GROUP BY datacenter_node_id
		) r ON h.datacenter_node_id = r.datacenter_node_id`, resetNodeFragment)
	}

	query += `
		WHERE h.tenant_uuid = @tenant_uuid`
	if !allNodes {
		query += `
		  AND h.datacenter_node_id = ANY(@datacenter_node_ids)`
	}

	if len(tags) > 0 {
		query += fmt.Sprintf(`
		  AND h.orchestration_id IN (
		    SELECT h2.orchestration_id
		    FROM screentest_history h2
		    JOIN screentest_runs r2 ON h2.run_id = r2.run_id AND r2.tenant_uuid = @tenant_uuid
		    JOIN screentest_run_tag rt ON r2.run_id = rt.run_id AND rt.tenant_uuid = @tenant_uuid
		    JOIN screentest_tags t ON rt.tag_id = t.id AND t.tenant_uuid = @tenant_uuid
		    WHERE h2.tenant_uuid = @tenant_uuid AND t.value = ANY(@tags) AND %s
		  )`, workflowFragment)
		args["tags"] = tags
	} else {
		query += fmt.Sprintf(`
		  AND h.orchestration_id IN (
		    SELECT h2.orchestration_id
		    FROM screentest_history h2
		    JOIN screentest_runs r2 ON h2.run_id = r2.run_id AND r2.tenant_uuid = @tenant_uuid
		    WHERE h2.tenant_uuid = @tenant_uuid AND %s
		  )`, workflowFragment)
	}

	if lookback > 0 {
		query += " AND h.occurred_at >= @lookback_cutoff"
		args["lookback_cutoff"] = time.Now().Add(-lookback)
	}

	if len(eventTypes) > 0 {
		query += " AND h.event_type = ANY(@event_types)"
		args["event_types"] = eventTypes
	}

	if applyResets {
		query += " AND h.occurred_at >= COALESCE(r.last_reset_at, '-infinity'::timestamptz)"
	}

	if phaseName != "" {
		args["phase_name"] = phaseName
		query += "\n\t\t  AND h.phase_name = @phase_name"
	}

	return query, args, nil
}

// NodeScreenTestStatus is the compact get_status view for one datacenter node,
// it intentionally carries only the latest event and run counts needed by Starlark
// callers, instead of returning every matching history row through Temporal workflow
// history. VerdictEventType/VerdictOccurredAt are the zero value when
// verdictEventTypes was empty, or no matching event was found.
type NodeScreenTestStatus struct {
	DatacenterNodeID        string
	EventType               EventType
	OccurredAt              time.Time
	NumberOfRuns            int
	NumberOfRunsByEventType map[string]int
	VerdictEventType        EventType
	VerdictOccurredAt       time.Time
}

// GetScreenTestStatusesByDatacenterNodeIDs returns compact per-node screentest
// status summaries keyed by datacenter_node_id: the latest event overall, plus
// -- when verdictEventTypes is non-empty -- the latest event of one of those
// types (e.g. the latest verdict), computed in the same query.
// phaseName must match exactly in addition to the existing any-of tags filter,
// so suites sharing a validator cannot contribute to one another's summaries.
//
// The verdict is picked after collapsing to one row per (node, orchestration),
// so it assumes an orchestration reaches at most one state that matters for a
// node: this holds for a single-phase orchestration, where that state is
// simply its only terminal event, but not for a sieve/multi-phase one, where a
// later phase can leave a non-verdict row as the orchestration's latest even
// though an earlier phase in the same orchestration produced a real verdict --
// that verdict would be silently dropped. multiPhaseDetected below guards
// exactly that: no test run through this deployment uses sieve or multiple
// fixed phases today, so a detection means the assumption broke, not that the
// result can be trusted with a caveat.
func GetScreenTestStatusesByDatacenterNodeIDs(
	ctx context.Context,
	db pgConn,
	scriptName, workflowName string,
	datacenterNodeIDs []string,
	tags []string,
	lookback time.Duration,
	applyResets bool,
	pipelineScriptName, pipelineEntrypointName string,
	verdictEventTypes []string,
	phaseName string,
) (map[string]*NodeScreenTestStatus, error) {
	if len(datacenterNodeIDs) == 0 {
		return map[string]*NodeScreenTestStatus{}, nil
	}

	// Always unfiltered: the verdict below is computed from this same
	// unfiltered per-orchestration selection via a FILTER'd aggregate, not by
	// restricting the candidate rows up front.
	filterSQL, args, err := buildHistoryEventsFilterForNodes(ctx, scriptName, workflowName, datacenterNodeIDs, tags, lookback, applyResets, pipelineScriptName, pipelineEntrypointName, nil, phaseName)
	if err != nil {
		return nil, err
	}
	args["event_type_passed"] = string(EventTypePassed)
	args["event_type_failed"] = string(EventTypeFailed)
	args["event_type_canceled"] = string(EventTypeCanceled)
	args["verdict_event_types"] = verdictEventTypes

	// aggregate within the query to avoid all rows being loaded into memory
	query := `
		WITH latest_per_orchestration AS (
			SELECT DISTINCT ON (h.datacenter_node_id, h.orchestration_id)
				h.datacenter_node_id,
				h.id,
				h.occurred_at,
				h.event_type,
				MIN(h.phase_number) OVER (PARTITION BY h.datacenter_node_id, h.orchestration_id) <>
					MAX(h.phase_number) OVER (PARTITION BY h.datacenter_node_id, h.orchestration_id) AS multi_phase
			` + filterSQL + `
			ORDER BY h.datacenter_node_id, h.orchestration_id, h.occurred_at DESC, h.id DESC
		)
		SELECT
			datacenter_node_id,
			(array_agg(event_type ORDER BY occurred_at DESC, id DESC))[1] AS event_type,
			(array_agg(occurred_at ORDER BY occurred_at DESC, id DESC))[1] AS occurred_at,
			COUNT(*) AS number_of_runs,
			COUNT(*) FILTER (WHERE event_type = @event_type_passed::screentest_event_type) AS passed_runs,
			COUNT(*) FILTER (WHERE event_type = @event_type_failed::screentest_event_type) AS failed_runs,
			COUNT(*) FILTER (WHERE event_type = @event_type_canceled::screentest_event_type) AS canceled_runs,
			(array_agg(event_type ORDER BY occurred_at DESC, id DESC) FILTER (WHERE event_type = ANY(@verdict_event_types)))[1] AS verdict_event_type,
			(array_agg(occurred_at ORDER BY occurred_at DESC, id DESC) FILTER (WHERE event_type = ANY(@verdict_event_types)))[1] AS verdict_occurred_at,
			COALESCE(bool_or(multi_phase), false) AS multi_phase_detected
		FROM latest_per_orchestration
		GROUP BY datacenter_node_id`

	rows, err := db.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("failed to query compact screentest status by datacenter_node_id: %w", err)
	}
	defer rows.Close()

	statuses := make(map[string]*NodeScreenTestStatus)
	for rows.Next() {
		var (
			datacenterNodeID   string
			eventType          EventType
			occurredAt         time.Time
			numberOfRuns       int64
			passedRuns         int64
			failedRuns         int64
			canceledRuns       int64
			verdictEventType   *EventType
			verdictOccurredAt  *time.Time
			multiPhaseDetected bool
		)
		if err := rows.Scan(&datacenterNodeID, &eventType, &occurredAt, &numberOfRuns, &passedRuns, &failedRuns, &canceledRuns,
			&verdictEventType, &verdictOccurredAt, &multiPhaseDetected); err != nil {
			return nil, fmt.Errorf("failed to scan compact screentest status row: %w", err)
		}
		// The phase-mixing hazard only affects the verdict computation below (a
		// FILTER'd aggregate over the same per-orchestration selection); the raw
		// event_type/occurred_at fields are unaffected by it. Callers that never
		// asked for a verdict must not fail over a node whose history happens to
		// be multi-phase.
		if multiPhaseDetected && len(verdictEventTypes) > 0 {
			return nil, fmt.Errorf("datacenter_node_id %s: orchestration for %s/%s spans more than one phase; "+
				"the compact verdict read assumes single-phase orchestrations and does not support sieve/multi-phase tests",
				datacenterNodeID, scriptName, workflowName)
		}

		// only include terminal event counts (keep old behavior for backwards compatibility)
		numberOfRunsByEventType := make(map[string]int)
		if passedRuns > 0 {
			numberOfRunsByEventType[string(EventTypePassed)] = int(passedRuns)
		}
		if failedRuns > 0 {
			numberOfRunsByEventType[string(EventTypeFailed)] = int(failedRuns)
		}
		if canceledRuns > 0 {
			numberOfRunsByEventType[string(EventTypeCanceled)] = int(canceledRuns)
		}

		status := &NodeScreenTestStatus{
			DatacenterNodeID:        datacenterNodeID,
			EventType:               eventType,
			OccurredAt:              occurredAt,
			NumberOfRuns:            int(numberOfRuns),
			NumberOfRunsByEventType: numberOfRunsByEventType,
		}
		if verdictEventType != nil {
			status.VerdictEventType = *verdictEventType
		}
		if verdictOccurredAt != nil {
			status.VerdictOccurredAt = *verdictOccurredAt
		}
		statuses[datacenterNodeID] = status
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read compact screentest status rows: %w", err)
	}
	return statuses, nil
}

// HostnameLastActivity is the newest screen test history timestamp for a host.
type HostnameLastActivity struct {
	Hostname     string    `db:"hostname"`
	LastActivity time.Time `db:"last_activity"`
}

// RunParticipant is one hostname's latest recorded participation in a
// test's runs: evidence that the pipeline touched the node, usable to
// nominate nodes no placement still holds. Verdicts about a participant are
// not here — they re-derive from status evidence
type RunParticipant struct {
	Hostname         string
	DatacenterNodeID string
	LastEventAt      time.Time
}

// GetRunParticipants returns each hostname a test's runs have touched, with
// its latest event's time. Reset epochs always apply, the
// same cutoff join the compact status read uses: a reset node's old runs
// must not nominate it back into pipeline accounting
// phaseName selects one phase without changing the any-of source-tag filter.
func GetRunParticipants(ctx context.Context, db pgConn, scriptName, workflowName string, tags []string, pipelineScriptName, pipelineEntrypointName string, phaseName string) ([]RunParticipant, error) {
	if pipelineScriptName == "" || pipelineEntrypointName == "" {
		return nil, fmt.Errorf("run participants require a pipeline scope for reset epochs")
	}
	if scriptName == "" && workflowName == "" {
		// this read nominates nodes per test; an empty test identity would
		// nominate every tested node in the fleet
		return nil, fmt.Errorf("run participants require a test script and workflow name")
	}
	filterSQL, args, err := buildFleetHistoryEventsFilter(ctx, scriptName, workflowName, tags, 0, true, pipelineScriptName, pipelineEntrypointName, phaseName)
	if err != nil {
		return nil, err
	}
	query := `
		SELECT DISTINCT ON (h.hostname)
			h.hostname,
			-- the id comes from the newest row that carries one
			COALESCE(FIRST_VALUE(h.datacenter_node_id) OVER (
				PARTITION BY h.hostname ORDER BY (h.datacenter_node_id IS NULL), h.occurred_at DESC, h.id DESC
			), '') AS datacenter_node_id,
			h.occurred_at
		` + filterSQL + `
		  AND h.hostname IS NOT NULL AND h.hostname <> ''
		ORDER BY h.hostname, h.occurred_at DESC, h.id DESC`

	rows, err := db.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("failed to get run participants: %w", err)
	}
	defer rows.Close()
	participants := make([]RunParticipant, 0)
	for rows.Next() {
		var participant RunParticipant
		if err := rows.Scan(&participant.Hostname, &participant.DatacenterNodeID, &participant.LastEventAt); err != nil {
			return nil, fmt.Errorf("failed to scan run participant: %w", err)
		}
		participants = append(participants, participant)
	}
	return participants, rows.Err()
}

// HistoryQueryOptions controls ScreenTest history selection and reset filtering.
type HistoryQueryOptions struct {
	// Tags selects orchestrations matching all of these tags.
	Tags []string
	// ExcludedTagGroups excludes an orchestration matching all tags in any group.
	ExcludedTagGroups [][]string
	// ApplyResets removes history invalidated by any matching pipeline reset scope.
	ApplyResets bool
	// ResetScopes associate disjoint run selections with their owning pipeline resets.
	ResetScopes []PipelineResetScope
}

// GetHostnameLastActivities returns the newest matching history timestamp for
// every hostname. The domains summary uses the timestamps to retain whole
// domains when any of their hosts were tested recently.
func GetHostnameLastActivities(ctx context.Context, db pgConn, options HistoryQueryOptions) ([]HostnameLastActivity, error) {
	if err := validateHistoryQueryOptions(options); err != nil {
		return nil, err
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	args := pgx.NamedArgs{"tenant_uuid": tenantUUID}
	var resetJoin, resetWhere string
	if options.ApplyResets {
		resetJoin, resetWhere = pipelineResetFilter(args, options.ResetScopes)
	}
	query := `
		SELECT history.hostname, MAX(history.occurred_at) AS last_activity
		FROM screentest_history AS history` + resetJoin + `
		WHERE history.tenant_uuid = @tenant_uuid AND history.hostname IS NOT NULL`
	query = appendTagFilter(query, args, options)
	query += resetWhere
	query += `
		GROUP BY history.hostname
		ORDER BY history.hostname`

	rows, err := db.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("failed to query screentest hostname activity: %w", err)
	}
	defer rows.Close()

	activities, err := pgx.CollectRows(rows, pgx.RowToStructByName[HostnameLastActivity])
	if err != nil {
		return nil, fmt.Errorf("failed to collect screentest hostname activity rows: %w", err)
	}
	return activities, nil
}

// GetPhaseNamesByFirstSeen returns every phase_name the matching node-level
// history records, oldest first by when it was first recorded and then by
// name. Results pages without a spec use them as their phase columns
func GetPhaseNamesByFirstSeen(ctx context.Context, db pgConn, options HistoryQueryOptions) ([]string, error) {
	if err := validateHistoryQueryOptions(options); err != nil {
		return nil, err
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	args := pgx.NamedArgs{"tenant_uuid": tenantUUID}
	var resetJoin, resetWhere string
	if options.ApplyResets {
		resetJoin, resetWhere = pipelineResetFilter(args, options.ResetScopes)
	}
	query := `
		SELECT history.phase_name
		FROM screentest_history AS history` + resetJoin + `
		WHERE history.tenant_uuid = @tenant_uuid
		  AND history.datacenter_node_id IS NOT NULL
		  AND history.phase_name <> ''`
	query = appendTagFilter(query, args, options)
	query += resetWhere
	query += `
		GROUP BY history.phase_name
		ORDER BY MIN(history.occurred_at), history.phase_name`

	rows, err := db.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("failed to query screentest phase names: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("failed to collect screentest phase names: %w", err)
	}
	return names, nil
}

// GetLatestHistoryEventsByRun returns the latest hostname-level event for each
// node that participated in a specific orchestration workflow run.
func GetLatestHistoryEventsByRun(ctx context.Context, db pgConn, runID string) (map[string]*ScreenTestHistory, error) {
	if runID == "" {
		return map[string]*ScreenTestHistory{}, nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	args := pgx.NamedArgs{
		"run_id":      runID,
		"tenant_uuid": tenantUUID,
	}

	query := `
		WITH target_orchestrations AS (
			SELECT DISTINCT orchestration_id
			FROM screentest_history
			WHERE tenant_uuid = @tenant_uuid
				AND run_id = @run_id
				AND entity_type = 'orchestration'
		)
		SELECT DISTINCT ON (h.hostname)
			h.hostname, h.datacenter_node_id, h.id, h.created_at, h.occurred_at,
			h.orchestration_id, h.phase_number, h.phase_name, h.group_id,
			h.entity_type, h.event_type, h.test_kind,
			h.run_id, h.workflow_id, h.tags
			FROM screentest_history h
			JOIN target_orchestrations t ON h.orchestration_id = t.orchestration_id
			WHERE h.hostname IS NOT NULL
			  AND h.tenant_uuid = @tenant_uuid
			ORDER BY h.hostname, h.occurred_at DESC, h.id DESC`

	rows, err := db.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("failed to query screentest history by run_id %q: %w", runID, err)
	}

	events, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByNameLax[ScreenTestHistory])
	if err != nil {
		return nil, fmt.Errorf("failed to scan screentest history rows by run_id %q: %w", runID, err)
	}

	result := make(map[string]*ScreenTestHistory, len(events))
	for _, event := range events {
		if event.Hostname == nil || *event.Hostname == "" {
			continue
		}
		result[*event.Hostname] = event
	}
	return result, nil
}

// getHistoryEventsHelper is a helper function that returns all history events associated to a specific (script, workflow) for a given set of nodes.
// If tags are provided, then we return only those history events where the screen test runs have at least one of the tags.
// If scriptName and workflowName are both empty strings, then we return events for all workflows.
// If latestRunOnly is true, we return only the latest event of the latest screen test run per node.
// If latestRunOnly is false, we return the latest event of each screen test run per node.
func getHistoryEventsHelper(ctx context.Context, db pgConn, scriptName, workflowName string, nodes []string, tags []string, latestRunOnly bool) (map[string][]*ScreenTestHistory, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	// by default, we return latest event per node
	distinctOn := "hostname"
	if !latestRunOnly {
		// if we are not returning latest event, we need to return all events per node (i.e. screen test run)
		distinctOn = "hostname, orchestration_id"
	}

	query := fmt.Sprintf(`
		SELECT
			DISTINCT ON (%s) h.hostname, h.id, h.created_at, h.occurred_at, h.orchestration_id, h.phase_number, h.phase_name, h.group_id,
			h.entity_type, h.event_type, h.test_kind, h.run_id, h.workflow_id, h.tags
		FROM
			screentest_history h
		WHERE
			h.tenant_uuid = @tenant_uuid
			AND hostname = ANY(@nodes)`, distinctOn)

	args := pgx.NamedArgs{
		"tenant_uuid":     tenantUUID,
		"nodes":           nodes,
		"script_name":     scriptName,
		"entrypoint_name": workflowName,
	}

	// if no script or workflow name is provided, return events for all workflows
	var workflowFragment string
	if scriptName == "" && workflowName == "" {
		workflowFragment = "TRUE"
	} else {
		workflowFragment = `
		r2.script_name = @script_name AND
		r2.entrypoint_name = @entrypoint_name
		`
	}

	// check if any tags were provided
	if len(tags) > 0 {
		query += fmt.Sprintf(`AND orchestration_id in (
				SELECT
					h2.orchestration_id
				FROM
					screentest_history h2
				JOIN
					screentest_runs r2 ON h2.run_id = r2.run_id AND r2.tenant_uuid = @tenant_uuid
				JOIN
					screentest_run_tag rt ON r2.run_id = rt.run_id AND rt.tenant_uuid = @tenant_uuid
				JOIN
					screentest_tags t on rt.tag_id = t.id AND t.tenant_uuid = @tenant_uuid
				WHERE
					h2.tenant_uuid = @tenant_uuid AND
					t.value = ANY(@tags) AND
					%s
			)`, workflowFragment)

		args["tags"] = tags
	} else {
		query += fmt.Sprintf(`AND orchestration_id in (
			SELECT
				h2.orchestration_id
			FROM
				screentest_history h2
			JOIN
				screentest_runs r2 ON h2.run_id = r2.run_id AND r2.tenant_uuid = @tenant_uuid
			WHERE
				h2.tenant_uuid = @tenant_uuid AND
				%s
		)`, workflowFragment)
	}

	if latestRunOnly {
		// When returning one row per hostname, sort by occurred_at first
		// so DISTINCT ON picks the most recent event across all orchestrations.
		query += `ORDER BY hostname, occurred_at DESC`
	} else {
		query += `ORDER BY hostname, orchestration_id, occurred_at DESC`
	}

	rows, err := db.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("failed to get latest screen test status for nodes: %w", err)
	}
	defer rows.Close()

	results := make(map[string][]*ScreenTestHistory)
	for rows.Next() {
		var history ScreenTestHistory
		err := rows.Scan(&history.Hostname, &history.ID, &history.CreatedAt, &history.OccurredAt,
			&history.OrchestrationID, &history.PhaseNumber, &history.PhaseName, &history.GroupID,
			&history.EntityType, &history.EventType, &history.TestKind,
			&history.RunID, &history.WorkflowID, &history.Tags)
		if err != nil {
			return nil, fmt.Errorf("failed to scan row: %w", err)
		}
		if history.Hostname != nil {
			results[*history.Hostname] = append(results[*history.Hostname], &history)
		}
	}

	return results, nil
}

func requiredTagsPredicate(args pgx.NamedArgs, historyAlias, parameterPrefix string, requiredTags []string) string {
	if len(requiredTags) == 0 {
		return ""
	}
	parameter := parameterPrefix + "_required_tags"
	args[parameter] = requiredTags
	return fmt.Sprintf(`%s.orchestration_id IN (
			SELECT tagged_history.orchestration_id
			FROM screentest_history AS tagged_history
			JOIN screentest_run_tag AS run_tag
				ON run_tag.tenant_uuid = tagged_history.tenant_uuid
				AND run_tag.run_id = tagged_history.run_id
			JOIN screentest_tags AS tag
				ON tag.tenant_uuid = run_tag.tenant_uuid
				AND tag.id = run_tag.tag_id
			WHERE tagged_history.tenant_uuid = @tenant_uuid
			  AND tag.value = ANY(@%s::text[])
			GROUP BY tagged_history.orchestration_id
			HAVING COUNT(DISTINCT tag.value) = cardinality(@%s::text[])
		)`, historyAlias, parameter, parameter)
}

func appendTagFilter(query string, args pgx.NamedArgs, options HistoryQueryOptions) string {
	predicate := requiredTagsPredicate(args, "history", "history", options.Tags)
	if predicate != "" {
		query += "\n\t\t  AND " + predicate
	}
	for i, tags := range options.ExcludedTagGroups {
		predicate := requiredTagsPredicate(args, "history", fmt.Sprintf("history_excluded_%d", i), tags)
		query += "\n\t\t  AND NOT (" + predicate + ")"
	}
	return query
}

// PipelineResetScope identifies the runs owned by one pipeline and the reset
// records that can invalidate those runs. Histories matching no scope are not
// affected by pipeline resets.
type PipelineResetScope struct {
	Tags                   []string
	PipelineScriptName     string
	PipelineEntrypointName string
}

// A targeted reset identifies a child phase run rather than its sequence root,
// so keep the child run identity join coupled to the predicate that needs it.
func pipelineResetFilter(args pgx.NamedArgs, scopes []PipelineResetScope) (join, where string) {
	join = `
		LEFT JOIN screentest_runs AS screen_test
			ON screen_test.tenant_uuid = history.tenant_uuid
			AND screen_test.run_id = history.run_id`
	clauses := make([]string, 0, len(scopes))
	for i, scope := range scopes {
		prefix := fmt.Sprintf("reset_scope_%d", i)
		tagPredicate := requiredTagsPredicate(args, "history", prefix, scope.Tags)
		if tagPredicate == "" {
			tagPredicate = "TRUE"
		}
		scriptParameter := prefix + "_script_name"
		entrypointParameter := prefix + "_entrypoint_name"
		args[scriptParameter] = scope.PipelineScriptName
		args[entrypointParameter] = scope.PipelineEntrypointName
		clauses = append(clauses, fmt.Sprintf(`(%s AND EXISTS (
			SELECT 1
			FROM screentest_pipeline_resets AS reset
			WHERE reset.tenant_uuid = @tenant_uuid
			  AND reset.datacenter_node_id = history.datacenter_node_id
			  AND reset.script_name = @%s
			  AND reset.entrypoint_name = @%s
			  AND reset.reset_at > history.occurred_at
			  AND (
				(reset.test_script_name IS NULL AND reset.test_workflow_name IS NULL)
				OR (reset.test_script_name = screen_test.script_name
					AND reset.test_workflow_name = screen_test.entrypoint_name
					AND (reset.suite_name IS NULL OR reset.suite_name = history.phase_name))
			  )
		))`, tagPredicate, scriptParameter, entrypointParameter))
	}
	where = "\n\t\t  AND NOT (" + strings.Join(clauses, " OR ") + ")"
	return join, where
}

// GetLatestStatusesPerRun returns one row per screen test run — the run's
// final event — per node, test kind, and phase, newest-first within each
// group. GetLatestStatusesPerTestKind keeps only each group's newest run;
// this keeps every attempt. Matching is strictly by datacenter_node_id.
// OrchestrationID identifies the run's orchestration; pass those to
// OrchestrationWorkflowIDs to resolve the status-page link.
func GetLatestStatusesPerRun(
	ctx context.Context,
	db pgConn,
	datacenterNodeIDs []string,
	options HistoryQueryOptions,
) ([]*ScreenTestHistory, error) {
	if err := validateHistoryQueryOptions(options); err != nil {
		return nil, err
	}
	if len(datacenterNodeIDs) == 0 {
		return nil, nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	args := pgx.NamedArgs{
		"tenant_uuid":         tenantUUID,
		"datacenter_node_ids": datacenterNodeIDs,
	}
	filteredHistoryCTE := buildLatestStatusesFilteredHistoryCTE(args, options)

	rows, err := db.Query(ctx, `
		WITH `+filteredHistoryCTE+`
		SELECT latest.datacenter_node_id, latest.test_kind, latest.phase_name, latest.orchestration_id,
			CASE
				WHEN latest.event_type = 'RUNNING'
					AND (temporal.status IS NULL OR temporal.status IN ('COMPLETED', 'FAILED', 'TERMINATED', 'CANCELED', 'TIMED_OUT'))
				THEN 'UNKNOWN'::screentest_event_type
				ELSE latest.event_type
			END AS event_type,
			latest.occurred_at, latest.workflow_id, latest.run_id
		FROM (
			SELECT DISTINCT ON (history.datacenter_node_id, history.test_kind, history.phase_name, history.workflow_id, history.run_id)
				history.tenant_uuid, history.datacenter_node_id, history.test_kind,
				COALESCE(history.phase_name, '') AS phase_name, history.event_type,
				history.occurred_at, history.workflow_id, history.run_id, history.orchestration_id
			FROM filtered_history AS history
			ORDER BY history.datacenter_node_id, history.test_kind, history.phase_name, history.workflow_id, history.run_id,
				history.occurred_at DESC, history.id DESC
		) AS latest
		LEFT JOIN temporal_runs AS temporal
			ON temporal.tenant_uuid = latest.tenant_uuid
			AND temporal.workflow_id = latest.workflow_id
			AND temporal.run_id = latest.run_id
		ORDER BY latest.datacenter_node_id, latest.test_kind, latest.phase_name, latest.occurred_at DESC, latest.workflow_id, latest.run_id`, args)
	if err != nil {
		return nil, fmt.Errorf("failed to query latest statuses per run: %w", err)
	}
	statuses, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByNameLax[ScreenTestHistory])
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}
	return statuses, nil
}

// OrchestrationWorkflowIDs maps each orchestration_id to its orchestration
// workflow ID — the ID the screen test status page links to. A node event
// carries only its group-level child workflow (which that page cannot resolve)
// and the synthetic orchestration_id, so the orchestration-level history event
// is the only bridge to the real workflow. Orchestrations that recorded no
// event of their own are absent from the map (their runs link to nothing).
func OrchestrationWorkflowIDs(ctx context.Context, db pgConn, orchestrationIDs []int64) (map[int64]string, error) {
	if len(orchestrationIDs) == 0 {
		return map[int64]string{}, nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	rows, err := db.Query(ctx, `
		SELECT orchestration_id, workflow_id
		FROM (
			SELECT orchestration_id, workflow_id,
				ROW_NUMBER() OVER (PARTITION BY orchestration_id ORDER BY occurred_at DESC, id DESC) AS rn
			FROM screentest_history
			WHERE tenant_uuid = @tenant_uuid
			  AND entity_type = 'orchestration'
			  AND datacenter_node_id IS NULL
			  AND orchestration_id = ANY(@orchestration_ids)
		) latest
		WHERE latest.rn = 1`,
		pgx.NamedArgs{
			"tenant_uuid":       tenantUUID,
			"orchestration_ids": orchestrationIDs,
		})
	if err != nil {
		return nil, fmt.Errorf("failed to query orchestration workflow ids: %w", err)
	}
	defer rows.Close()

	byOrchestrationID := make(map[int64]string)
	for rows.Next() {
		var orchestrationID int64
		var workflowID string
		if err := rows.Scan(&orchestrationID, &workflowID); err != nil {
			return nil, fmt.Errorf("failed to scan orchestration workflow id: %w", err)
		}
		byOrchestrationID[orchestrationID] = workflowID
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read orchestration workflow ids: %w", err)
	}
	return byOrchestrationID, nil
}

func validateHistoryQueryOptions(options HistoryQueryOptions) error {
	for i, tags := range options.ExcludedTagGroups {
		if len(tags) == 0 {
			return fmt.Errorf("excluded tag group %d requires at least one tag", i)
		}
	}
	if !options.ApplyResets {
		return nil
	}
	if len(options.ResetScopes) == 0 {
		return fmt.Errorf("ApplyResets requires at least one pipeline reset scope")
	}
	for i, scope := range options.ResetScopes {
		if scope.PipelineScriptName == "" || scope.PipelineEntrypointName == "" {
			return fmt.Errorf("pipeline reset scope %d requires script and entrypoint names", i)
		}
	}
	return nil
}

func buildLatestStatusesFilteredHistoryCTE(args pgx.NamedArgs, options HistoryQueryOptions) string {
	var resetJoin, resetWhere string
	if options.ApplyResets {
		resetJoin, resetWhere = pipelineResetFilter(args, options.ResetScopes)
	}
	query := `filtered_history AS (
		SELECT history.id, history.tenant_uuid, history.datacenter_node_id,
			history.test_kind, history.phase_name, history.event_type,
			history.occurred_at, history.workflow_id, history.run_id,
			history.orchestration_id
		FROM screentest_history AS history` + resetJoin + `
		WHERE history.tenant_uuid = @tenant_uuid
		  AND history.datacenter_node_id = ANY(@datacenter_node_ids)`
	query = appendTagFilter(query, args, options)
	query += resetWhere
	query += `
	)`
	return query
}

// GetLatestStatusesPerTestKind returns each datacenter node's newest event per
// test kind and phase. Sequence workflows share a test kind, so phase_name is
// part of the key. Matching is strictly by datacenter_node_id so a hostname
// reused by swapped hardware never inherits the previous node's results;
// callers map hostnames to DCN IDs and back. Nodes without history are omitted
// and PhaseName is always non-nil. Only DatacenterNodeID, TestKind, PhaseName,
// EventType, and OccurredAt are populated.
func GetLatestStatusesPerTestKind(
	ctx context.Context,
	db pgConn,
	datacenterNodeIDs []string,
	options HistoryQueryOptions,
) ([]*ScreenTestHistory, error) {
	if err := validateHistoryQueryOptions(options); err != nil {
		return nil, err
	}
	if len(datacenterNodeIDs) == 0 {
		return nil, nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	args := pgx.NamedArgs{
		"tenant_uuid":         tenantUUID,
		"datacenter_node_ids": datacenterNodeIDs,
	}

	filteredHistoryCTE := buildLatestStatusesFilteredHistoryCTE(args, options)

	query := `
		WITH ` + filteredHistoryCTE + `,
		latest_statuses AS (
			SELECT DISTINCT ON (history.datacenter_node_id, history.test_kind, history.phase_name)
				history.tenant_uuid, history.datacenter_node_id, history.test_kind,
				COALESCE(history.phase_name, '') AS phase_name, history.event_type,
				history.occurred_at, history.workflow_id, history.run_id
			FROM filtered_history AS history
			ORDER BY history.datacenter_node_id, history.test_kind, history.phase_name,
				history.occurred_at DESC, history.id DESC
		)
		SELECT latest.datacenter_node_id, latest.test_kind, latest.phase_name,
			CASE
				WHEN latest.event_type = 'RUNNING'
					AND (temporal.status IS NULL OR temporal.status IN ('COMPLETED', 'FAILED', 'TERMINATED', 'CANCELED', 'TIMED_OUT'))
				THEN 'UNKNOWN'::screentest_event_type
				ELSE latest.event_type
			END AS event_type,
			latest.occurred_at
		FROM latest_statuses AS latest
		LEFT JOIN temporal_runs AS temporal
			ON temporal.tenant_uuid = latest.tenant_uuid
			AND temporal.workflow_id = latest.workflow_id
			AND temporal.run_id = latest.run_id
		ORDER BY latest.datacenter_node_id, latest.test_kind, latest.phase_name`

	// Pick the history winner before joining temporal_runs so the status lookup
	// only touches one row per (datacenter_node_id, test_kind, phase_name).
	// id DESC breaks ties between events sharing an occurred_at microsecond.
	rows, err := db.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("failed to query latest statuses per test kind: %w", err)
	}
	statuses, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByNameLax[ScreenTestHistory])
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}
	return statuses, nil
}
