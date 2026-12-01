// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

var (
	errCompletionNotificationV2Skipped    = errors.New("screentest v2 completion notification skipped")
	errPipelineNotificationScopeCollision = errors.New("screentest pipeline notification scope collision")
)

// failedNodeDetail holds a failure reason and the associated node list.
type failedNodeDetail struct {
	Reason string
	Nodes  []string
	Count  int
}

type sendPipelineNotificationArgs struct {
	Channel         string
	Status          string
	ScriptName      string
	EntrypointName  string
	PipelineRunID   int64
	Phase           string
	TestName        string
	NodeHostnames   []string
	Reason          string
	Action          string
	WorkflowID      string
	FooterLinkLabel string
	FooterLinkPath  string
	NotificationKey string
	DomainName      string `json:",omitempty"`
	RackName        string `json:",omitempty"`
	// Condition and Group carry a pipeline condition's own vocabulary — the
	// condition kind and the grouping label — so a condition renders as a
	// condition instead of borrowing the test fields
	Condition string `json:",omitempty"`
	Group     string `json:",omitempty"`
}

type sendPipelineNotificationResult struct{}

type listRaisedPipelineNotificationsArgs struct {
	Channel        string
	ScriptName     string
	EntrypointName string
}

type listRaisedPipelineNotificationsResult struct {
	Conditions []pipeline.RaisedPipelineNotification
}

// listRaisedPipelineNotifications reads the channel's not-yet-cleared keyed
// conditions for one pipeline scope, so a raise naming no live group can clear
func (m *Module) listRaisedPipelineNotifications(ctx context.Context, args listRaisedPipelineNotificationsArgs) (listRaisedPipelineNotificationsResult, error) {
	if m.pool == nil {
		return listRaisedPipelineNotificationsResult{}, errors.New("screentest pipeline notification state requires a database")
	}
	raised, err := getRaisedPipelineNotifications(ctx, m.pool, args.Channel, args.ScriptName, args.EntrypointName)
	if err != nil {
		return listRaisedPipelineNotificationsResult{}, err
	}
	result := listRaisedPipelineNotificationsResult{Conditions: make([]pipeline.RaisedPipelineNotification, 0, len(raised))}
	for _, row := range raised {
		result.Conditions = append(result.Conditions, pipeline.RaisedPipelineNotification{
			NotificationKey: row.NotificationKey,
			Phase:           row.Phase,
			Hostnames:       row.NodeHostnames,
		})
	}
	return result, nil
}

type pipelineNotificationArgs struct {
	Status          string
	Phase           string
	TestName        string
	NodeHostnames   []string
	Reason          string
	Action          string
	FooterLinkLabel string
	FooterLinkPath  string
	NotificationKey string
	DomainName      string `json:",omitempty"`
	RackName        string `json:",omitempty"`
	// Condition and Group match sendPipelineNotificationArgs, so a batched
	// condition renders and hashes as the single send's does
	Condition string `json:",omitempty"`
	Group     string `json:",omitempty"`
}

type sendPipelineNotificationsArgs struct {
	Channel        string
	ScriptName     string
	EntrypointName string
	PipelineRunID  int64
	WorkflowID     string
	Notifications  []pipelineNotificationArgs
}

type sendPipelineNotificationsResult struct{}

func (m *Module) sendCompletionNotificationV2(ctx context.Context, args checkpointScreentestRunArgs) error {
	if m.config == nil {
		return fmt.Errorf("%w: screentest module config is nil", errCompletionNotificationV2Skipped)
	}
	if m.config.NotificationSlackChannelV2 == "" {
		return fmt.Errorf("%w: notification_slack_channel_v2 is not configured", errCompletionNotificationV2Skipped)
	}
	if m.slackDirectSender == nil {
		return errors.New("screentest v2 completion notification configured but Slack direct sender is unavailable")
	}
	if args.Status == nil {
		return errors.New("screentest v2 completion notification status is nil")
	}
	if args.CompletedAt == nil {
		return errors.New("screentest v2 completion notification completed_at is nil")
	}
	if !isTerminalScreenTestRunStatus(*args.Status) {
		return fmt.Errorf("%w: status %s is not terminal", errCompletionNotificationV2Skipped, *args.Status)
	}

	run, err := GetScreenTestRun(ctx, m.pool, args.RunID)
	if err != nil {
		return fmt.Errorf("load screentest run %s for completion notification: %w", args.RunID, err)
	}

	if !shouldSendCompletionNotification(run.Tags, m.config.NotificationExcludedTags) {
		return nil
	}
	passedNodeNames, failDetails, err := notificationNodeDetails(args)
	if err != nil {
		return fmt.Errorf("build screentest run %s completion notification node details: %w", args.RunID, err)
	}

	allHosts, err := getRunHostnames(ctx, m.pool, args.RunID)
	if err != nil {
		return fmt.Errorf("load screentest run %s hosts for completion notification: %w", args.RunID, err)
	}

	totalNodes := intPtrValue(args.NodeCount)
	passedCount := intPtrValue(args.PassedNodeCount)
	failedCount := intPtrValue(args.FailedNodeCount)
	unknownCount := max(0, totalNodes-passedCount-failedCount)

	triggeredBy := m.determineTriggeredBy(ctx, args, run)

	msg, err := buildScreenTestNotificationMessage(
		ctx,
		*args.Status,
		run.ScriptName, run.EntrypointName,
		totalNodes, passedCount, failedCount, unknownCount,
		run.WorkflowID, m.temporalUIBaseURL,
		m.datacenter, m.maestroURL,
		triggeredBy,
		allHosts,
		run.Tags,
	)
	if err != nil && m.logger != nil {
		m.logger.WarnContext(ctx, "omitted invalid screentest completion notification links", "error", err)
	}
	threadTS, err := m.slackDirectSender.SendMessageToThreadCtx(ctx, msg, m.config.NotificationSlackChannelV2)
	if err != nil {
		return fmt.Errorf("send screentest run %s completion notification: %w", args.RunID, err)
	}

	threadMsg := buildScreenTestThreadDetail(passedNodeNames, failDetails)
	if threadTS != "" && threadMsg != "" {
		if err := m.slackDirectSender.ReplyToThreadCtx(ctx, threadMsg, m.config.NotificationSlackChannelV2, threadTS); err != nil {
			return fmt.Errorf("send screentest run %s completion notification thread: %w", args.RunID, err)
		}
	}
	return nil
}

func (m *Module) determineTriggeredBy(ctx context.Context, args checkpointScreentestRunArgs, run *ScreenTestRun) string {
	var triggeredBy string
	if isEmailAddress(run.RequestedBy) {
		triggeredBy = run.RequestedBy
		slackUserID, lookupErr := m.slackDirectSender.LookupUserByEmailCtx(ctx, run.RequestedBy)
		if slackUserID != "" {
			triggeredBy = fmt.Sprintf("<@%s>", slackUserID)
		} else if lookupErr != nil && m.logger != nil {
			m.logger.Warn("failed to lookup Slack user for screentest completion notification", "email", triggeredBy, "error", lookupErr)
		}
	} else if args.ParentWorkflowID != "" {
		triggeredBy = fmt.Sprintf("automated (%s)", args.ParentWorkflowID)
	} else {
		triggeredBy = fmt.Sprintf("scheduled (%s)", run.ScriptName)
	}
	return triggeredBy
}

func isEmailAddress(str string) bool {
	_, err := mail.ParseAddress(str)
	return err == nil
}

func shouldSendCompletionNotification(runTags, excludedTags []string) bool {
	return !slices.ContainsFunc(excludedTags, func(excludedTag string) bool {
		return slices.ContainsFunc(runTags, func(runTag string) bool {
			return strings.EqualFold(runTag, excludedTag)
		})
	})
}

func (m *Module) sendPipelineNotification(ctx context.Context, args sendPipelineNotificationArgs) error {
	pipelineName, err := m.notificationPipelineName(ctx, args)
	if err != nil {
		return err
	}
	return m.sendNamedPipelineNotification(ctx, args, pipelineName)
}

// sendNamedPipelineNotification sends args under a pipeline name already
// read. The name is read before the dedup transaction opens: the transaction
// holds a pool connection through the send, so a read on the pool inside it
// needs a second one and sends wait on each other when the pool runs out
func (m *Module) sendNamedPipelineNotification(ctx context.Context, args sendPipelineNotificationArgs, pipelineName string) error {
	if err := validatePipelineNotificationScope(args.DomainName, args.RackName); err != nil {
		return err
	}
	if strings.TrimSpace(args.Channel) == "" {
		return errors.New("screentest pipeline notification channel is required")
	}

	if args.NotificationKey == "" {
		if len(args.NodeHostnames) == 0 {
			return nil
		}
		return m.postPipelineNotification(ctx, args, pipelineName)
	}
	if m.pool == nil {
		return errors.New("screentest pipeline notification deduplication requires a database")
	}

	// Holding the per-key row lock through the Slack send prevents concurrent ticks
	// from both posting. A failed send rolls back the claimed state so a later
	// workflow invocation can try again.
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin screentest pipeline notification transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	changed, err := claimPipelineNotificationState(ctx, tx, args)
	if err != nil {
		return err
	}
	if !changed || len(args.NodeHostnames) == 0 {
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit screentest pipeline notification state: %w", err)
		}
		return nil
	}

	if err := m.postPipelineNotification(ctx, args, pipelineName); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit screentest pipeline notification state: %w", err)
	}
	return nil
}

func (m *Module) postPipelineNotification(ctx context.Context, args sendPipelineNotificationArgs, pipelineName string) error {
	if m.slackDirectSender == nil {
		return errors.New("screentest pipeline notification configured but Slack direct sender is unavailable")
	}

	msg, err := buildPipelineNotificationMessage(
		ctx,
		args,
		pipelineName,
		m.datacenter,
		m.maestroURL,
		m.temporalUIBaseURL,
		m.notificationDomainName(ctx, args.NodeHostnames),
	)
	if err != nil && m.logger != nil {
		m.logger.WarnContext(ctx, "omitted invalid screentest pipeline notification links", "error", err)
	}
	threadTS, err := m.slackDirectSender.SendMessageToThreadCtx(ctx, msg, args.Channel)
	if err != nil {
		return fmt.Errorf("send screentest pipeline notification: %w", err)
	}

	threadMsg := buildPipelineNotificationThreadDetail(args.NodeHostnames)
	if threadTS != "" && threadMsg != "" {
		if err := m.slackDirectSender.ReplyToThreadCtx(ctx, threadMsg, args.Channel, threadTS); err != nil {
			// The main message is already visible in Slack and cannot be rolled back.
			// Treating optional thread details as fatal would roll back deduplication
			// state and cause a duplicate main message on the next invocation.
			if m.logger != nil {
				m.logger.Warn("failed to send screentest pipeline notification thread detail",
					"channel", args.Channel,
					"pipeline_run_id", args.PipelineRunID,
					"phase", args.Phase,
					"test_name", args.TestName,
					"error", err,
				)
			}
		}
	}
	return nil
}

func claimPipelineNotificationState(ctx context.Context, tx pgx.Tx, args sendPipelineNotificationArgs) (bool, error) {
	payloadHash, err := pipelineNotificationPayloadHash(args)
	if err != nil {
		return false, err
	}

	nodeHostnames := canonicalNotificationNodeHostnames(args.NodeHostnames)
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	queryArgs := pgx.NamedArgs{
		"tenant_uuid":      tenantUUID,
		"channel":          args.Channel,
		"script_name":      args.ScriptName,
		"entrypoint_name":  args.EntrypointName,
		"notification_key": args.NotificationKey,
		"payload_hash":     payloadHash,
		"node_hostnames":   nodeHostnames,
		"pipeline_run_id":  args.PipelineRunID,
		"domain_name":      args.DomainName,
		"rack_name":        args.RackName,
		"status":           args.Status,
		"phase":            args.Phase,
		"test_name":        args.TestName,
		"reason":           args.Reason,
		"action":           args.Action,
		"workflow_id":      args.WorkflowID,
	}
	if len(nodeHostnames) == 0 {
		return claimClearedPipelineNotificationState(ctx, tx, queryArgs)
	}

	// Scope is deliberately absent from the canonical identity. Guard the
	// conflict update so a malformed producer cannot move one open action
	// between racks while still permitting old unscoped rows to gain a domain.
	var changed bool
	err = tx.QueryRow(ctx, `
		INSERT INTO screentest_pipeline_notification_state AS state (
			tenant_uuid, channel, script_name, entrypoint_name, notification_key,
			payload_hash, node_hostnames, pipeline_run_id, domain_name, rack_name,
			status, phase, test_name, reason, action, workflow_id
		) VALUES (
			@tenant_uuid, @channel, @script_name, @entrypoint_name, @notification_key,
			@payload_hash, @node_hostnames, @pipeline_run_id, @domain_name, @rack_name,
			@status, @phase, @test_name, @reason, @action, @workflow_id
		)
		ON CONFLICT (tenant_uuid, channel, script_name, entrypoint_name, notification_key)
		DO UPDATE SET
			payload_hash = EXCLUDED.payload_hash,
			node_hostnames = EXCLUDED.node_hostnames,
			pipeline_run_id = EXCLUDED.pipeline_run_id,
			domain_name = EXCLUDED.domain_name,
			rack_name = EXCLUDED.rack_name,
			status = EXCLUDED.status,
			phase = EXCLUDED.phase,
			test_name = EXCLUDED.test_name,
			reason = EXCLUDED.reason,
			action = EXCLUDED.action,
			workflow_id = EXCLUDED.workflow_id,
			state_changed_at = NOW(),
			dismissed_at = NULL,
			dismissed_by = NULL,
			cleared_at = NULL,
			updated_at = NOW()
		WHERE (
				(state.domain_name = EXCLUDED.domain_name AND state.rack_name = EXCLUDED.rack_name)
				OR (
					state.domain_name = '' AND state.rack_name = ''
					AND EXCLUDED.domain_name <> '' AND EXCLUDED.rack_name = ''
				)
			)
			AND (
				state.cleared_at IS NOT NULL
				OR state.payload_hash IS DISTINCT FROM EXCLUDED.payload_hash
			)
		RETURNING TRUE
	`, queryArgs).Scan(&changed)
	if errors.Is(err, pgx.ErrNoRows) {
		result, updateErr := tx.Exec(ctx, `
			UPDATE screentest_pipeline_notification_state
			SET pipeline_run_id = @pipeline_run_id,
				domain_name = @domain_name,
				rack_name = @rack_name,
				status = @status,
				phase = @phase,
				test_name = @test_name,
				reason = @reason,
				action = @action,
				workflow_id = @workflow_id,
				updated_at = NOW()
			WHERE tenant_uuid = @tenant_uuid
				AND channel = @channel
				AND script_name = @script_name
				AND entrypoint_name = @entrypoint_name
				AND notification_key = @notification_key
				AND (
					(domain_name = @domain_name AND rack_name = @rack_name)
					OR (
						domain_name = '' AND rack_name = ''
						AND @domain_name <> '' AND @rack_name = ''
					)
				)
		`, queryArgs)
		if updateErr != nil {
			return false, fmt.Errorf("refresh unchanged screentest pipeline notification state: %w", updateErr)
		}
		if result.RowsAffected() == 0 {
			return false, pipelineNotificationScopeCollisionError(queryArgs)
		}
		if result.RowsAffected() != 1 {
			return false, fmt.Errorf("refresh unchanged screentest pipeline notification state: updated %d rows, want 1", result.RowsAffected())
		}
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim screentest pipeline notification state: %w", err)
	}
	return changed, nil
}

func claimClearedPipelineNotificationState(ctx context.Context, tx pgx.Tx, queryArgs pgx.NamedArgs) (bool, error) {
	var changed bool
	err := tx.QueryRow(ctx, `
		UPDATE screentest_pipeline_notification_state
		SET payload_hash = @payload_hash,
			pipeline_run_id = @pipeline_run_id,
			domain_name = @domain_name,
			rack_name = @rack_name,
			status = @status,
			phase = @phase,
			test_name = @test_name,
			reason = @reason,
			action = @action,
			workflow_id = @workflow_id,
			state_changed_at = NOW(),
			cleared_at = COALESCE(cleared_at, NOW()),
			updated_at = NOW()
		WHERE tenant_uuid = @tenant_uuid
			AND channel = @channel
			AND script_name = @script_name
			AND entrypoint_name = @entrypoint_name
			AND notification_key = @notification_key
			AND (
				(domain_name = @domain_name AND rack_name = @rack_name)
				OR (
					domain_name = '' AND rack_name = ''
					AND @domain_name <> '' AND @rack_name = ''
				)
			)
			AND (
				cleared_at IS NULL
				OR payload_hash IS DISTINCT FROM @payload_hash
			)
		RETURNING TRUE
	`, queryArgs).Scan(&changed)
	if errors.Is(err, pgx.ErrNoRows) {
		result, refreshErr := tx.Exec(ctx, `
			UPDATE screentest_pipeline_notification_state
			SET pipeline_run_id = @pipeline_run_id,
				domain_name = @domain_name,
				rack_name = @rack_name,
				status = @status,
				phase = @phase,
				test_name = @test_name,
				reason = @reason,
				action = @action,
				workflow_id = @workflow_id,
				updated_at = NOW()
			WHERE tenant_uuid = @tenant_uuid
				AND channel = @channel
				AND script_name = @script_name
				AND entrypoint_name = @entrypoint_name
				AND notification_key = @notification_key
				AND (
					(domain_name = @domain_name AND rack_name = @rack_name)
					OR (
						domain_name = '' AND rack_name = ''
						AND @domain_name <> '' AND @rack_name = ''
					)
				)
		`, queryArgs)
		if refreshErr != nil {
			return false, fmt.Errorf("refresh cleared screentest pipeline notification state: %w", refreshErr)
		}
		if result.RowsAffected() > 1 {
			return false, fmt.Errorf("refresh cleared screentest pipeline notification state: updated %d rows, want at most 1", result.RowsAffected())
		}
		if result.RowsAffected() == 0 {
			var identityExists bool
			if existsErr := tx.QueryRow(ctx, `
				SELECT EXISTS (
					SELECT 1
					FROM screentest_pipeline_notification_state
					WHERE tenant_uuid = @tenant_uuid
						AND channel = @channel
						AND script_name = @script_name
						AND entrypoint_name = @entrypoint_name
						AND notification_key = @notification_key
				)
			`, queryArgs).Scan(&identityExists); existsErr != nil {
				return false, fmt.Errorf("check cleared screentest pipeline notification identity: %w", existsErr)
			}
			if identityExists {
				return false, pipelineNotificationScopeCollisionError(queryArgs)
			}
		}
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim cleared screentest pipeline notification state: %w", err)
	}
	return changed, nil
}

func pipelineNotificationScopeCollisionError(queryArgs pgx.NamedArgs) error {
	return fmt.Errorf(
		"%w for key %q: requested domain %q and rack %q conflict with its existing topology scope",
		errPipelineNotificationScopeCollision,
		queryArgs["notification_key"],
		queryArgs["domain_name"],
		queryArgs["rack_name"],
	)
}

func pipelineNotificationPayloadHash(args sendPipelineNotificationArgs) (string, error) {
	// Scope only associates the state with its topology summaries. Keeping it out
	// of the delivery hash lets a deployment backfill an unscoped legacy row to
	// its Domain without re-sending Slack. Cross-scope writes are rejected above.
	payload := struct {
		Status          string
		Phase           string
		TestName        string
		NodeHostnames   []string
		Reason          string
		Action          string
		FooterLinkLabel string
		FooterLinkPath  string
		// omitempty keeps hashes stable for senders that never set these:
		// a changed encoding would re-post every standing condition on deploy
		Condition string `json:",omitempty"`
		Group     string `json:",omitempty"`
	}{
		Status:          args.Status,
		Phase:           args.Phase,
		TestName:        args.TestName,
		NodeHostnames:   canonicalNotificationNodeHostnames(args.NodeHostnames),
		Reason:          args.Reason,
		Action:          args.Action,
		FooterLinkLabel: args.FooterLinkLabel,
		FooterLinkPath:  args.FooterLinkPath,
		Condition:       args.Condition,
		Group:           args.Group,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal screentest pipeline notification payload: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(encoded)), nil
}

func validatePipelineNotificationScope(domainName, rackName string) error {
	if rackName != "" && domainName == "" {
		return errors.New("screentest pipeline notification rack_name requires domain_name")
	}
	return nil
}

func canonicalNotificationNodeHostnames(nodeHostnames []string) []string {
	canonical := dedupeStrings(nodeHostnames)
	if canonical == nil {
		return []string{}
	}
	return canonical
}

func (m *Module) notificationDomainName(ctx context.Context, hostnames []string) string {
	if m.topologyProvider == nil {
		return ""
	}

	domainName := ""
	for _, hostname := range canonicalNotificationNodeHostnames(hostnames) {
		currentDomain, err := m.topologyProvider.GetDomainName(ctx, hostname)
		if err != nil {
			// Misses and unconfigured rack naming are routine; only a failed
			// lookup is worth a trace.
			if !errors.Is(err, topology.ErrNoDomainForHostname) &&
				!errors.Is(err, topology.ErrRackNamingNotConfigured) && m.logger != nil {
				m.logger.Warn("screentest notification domain lookup failed; sending without a domain",
					"hostname", hostname, "error", err)
			}
			return ""
		}
		if currentDomain == "" {
			return ""
		}
		if domainName == "" {
			domainName = currentDomain
			continue
		}
		if currentDomain != domainName {
			return ""
		}
	}
	return domainName
}

func domainsSummaryURL(maestroURL, domainName string) string {
	summaryURL := strings.TrimRight(maestroURL, "/") + "/screen-test/domains-summary"
	if domainName != "" {
		summaryURL += "?filter_domain=" + url.QueryEscape(domainName)
	}
	return summaryURL
}

func domainNotificationsURL(maestroURL, domainName string) string {
	return topologyDetailTabURL(maestroURL, "/screen-test/domain/"+url.PathEscape(domainName), "action-notifications")
}

// Slack links open outside the originating tenant's browser context. Only pin
// an explicitly resolved tenant; missing context must not imply the default.
func notificationTenantURL(ctx context.Context, link string) (string, error) {
	parsed, err := url.Parse(link)
	if err != nil {
		return "", fmt.Errorf("parse notification link: %w", err)
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		return "", fmt.Errorf("parse notification link query: %w", err)
	}
	if tenantUUID := tenantcontext.ResolveUUIDFromContext(ctx); tenantUUID != nil {
		query.Set(tenant.QueryParam, tenantUUID.String())
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

// pipelineNotificationTopologyURL opens the sending pipeline's view, named
// by the registry rather than by the notification's test name or run tags.
// An unregistered sender has no name, and its link opens the default view.
// The link must have passed notificationTenantURL validation because
// resultsViewPath panics if URL parsing fails.
func pipelineNotificationTopologyURL(link, pipelineName string) string {
	if pipelineName == "" {
		return link
	}
	return resultsViewPath(link, pipelineName, false)
}

// notificationPipelineName is the registry name of the pipeline that sent
// args, or "" for a sender no tick has registered. A failed read is an error
// rather than "": the link would open the wrong view, so the send activity
// fails and Temporal retries it
func (m *Module) notificationPipelineName(ctx context.Context, args sendPipelineNotificationArgs) (string, error) {
	if m.pool == nil {
		return "", nil
	}
	registered, err := pipeline.ListPipelineRegistrations(ctx, m.pool)
	if err != nil {
		return "", fmt.Errorf("read the notifying pipeline's name: %w", err)
	}
	scope := pipeline.PipelineScope{ScriptName: args.ScriptName, EntrypointName: args.EntrypointName}
	for _, r := range registered {
		if r.Scope == scope {
			return r.Name, nil
		}
	}
	return "", nil
}

func topologyDetailTabURL(maestroURL, detailPath, tab string) string {
	return strings.TrimRight(maestroURL, "/") + ensureLeadingSlash(detailPath) + "?tab=" + url.QueryEscape(tab)
}

func isTerminalScreenTestRunStatus(status ScreenTestRunStatus) bool {
	switch status {
	case ScreenTestRunStatusCompleted, ScreenTestRunStatusFailed, ScreenTestRunStatusCanceled, ScreenTestRunStatusTerminated, ScreenTestRunStatusTimedOut:
		return true
	default:
		return false
	}
}

func notificationNodeDetails(args checkpointScreentestRunArgs) ([]string, []failedNodeDetail, error) {
	var passedNodeNames []string
	if len(args.ConvergedList) > 0 {
		var converged []SimpleNodeGroup
		if err := json.Unmarshal(args.ConvergedList, &converged); err != nil {
			return nil, nil, fmt.Errorf("parse screentest converged list for completion notification: %w", err)
		}
		for _, g := range converged {
			passedNodeNames = append(passedNodeNames, g.Nodes...)
		}
	}

	var failDetails []failedNodeDetail
	if len(args.FailSummaries) > 0 {
		var failGroups []struct {
			Reason string
			Nodes  []string
		}
		if err := json.Unmarshal(args.FailSummaries, &failGroups); err != nil {
			return nil, nil, fmt.Errorf("parse screentest fail summaries for completion notification: %w", err)
		}
		for _, fg := range failGroups {
			failDetails = append(failDetails, failedNodeDetail{
				Reason: fg.Reason,
				Nodes:  fg.Nodes,
				Count:  len(fg.Nodes),
			})
		}
	}
	return passedNodeNames, failDetails, nil
}

func intPtrValue(value *int) int {
	if value != nil {
		return *value
	}
	return 0
}

// buildScreenTestNotificationMessage always returns the message; errors describe
// omitted optional links and must not prevent delivery of the notification.
func buildScreenTestNotificationMessage(
	ctx context.Context,
	status ScreenTestRunStatus,
	scriptName string,
	entrypointName string,
	totalNodes int,
	passedNodes int,
	failedNodes int,
	unknownNodes int,
	workflowID string,
	temporalUIBaseURL string,
	datacenter string,
	maestroURL string,
	triggeredBy string,
	allHosts []string,
	tags []string,
) (string, error) {
	var sb strings.Builder

	displayStatus, statusEmoji := resolveStatusDisplay(status, failedNodes, unknownNodes)

	dcPrefix := ""
	if datacenter != "" {
		dcPrefix = strings.ToUpper(datacenter) + " — "
	}
	fmt.Fprintf(&sb, "%s %s*%s*\n",
		statusEmoji, dcPrefix, displayStatus)
	fmt.Fprintf(&sb, "*Script:* `%s` / `%s`\n", scriptName, entrypointName)
	fmt.Fprintf(&sb, "*Nodes:* %d total · %d passed · %d failed · %d unknown\n", totalNodes, passedNodes, failedNodes, unknownNodes)
	if compact := slurmutil.ConvertToNodeListSyntax(allHosts); compact != "" {
		fmt.Fprintf(&sb, "*Hosts:* `%s`\n", compact)
	}
	if len(tags) > 0 {
		quoted := make([]string, len(tags))
		for i, t := range tags {
			quoted[i] = fmt.Sprintf("`%s`", t)
		}
		fmt.Fprintf(&sb, "*Tags:* %s\n", strings.Join(quoted, ", "))
	}

	var footer []string
	var linkErr error
	if maestroURL != "" && workflowID != "" {
		link, err := notificationTenantURL(ctx, strings.TrimRight(maestroURL, "/")+"/screen-test/status/"+url.PathEscape(workflowID))
		if err != nil {
			linkErr = err
		} else {
			footer = append(footer, fmt.Sprintf("<%s|Maestro>", link))
		}
	}
	if temporalUIBaseURL != "" && workflowID != "" {
		temporalURL := strings.TrimRight(temporalUIBaseURL, "/")
		footer = append(footer, fmt.Sprintf("<%s/workflows/%s|Temporal>", temporalURL, workflowID))
	}
	if triggeredBy != "" {
		footer = append(footer, fmt.Sprintf("Triggered by: %s", triggeredBy))
	}
	if len(footer) > 0 {
		sb.WriteString(strings.Join(footer, " • "))
	}

	return sb.String(), linkErr
}

// buildPipelineNotificationMessage keeps the alert even if optional links are
// invalid. Its error reports omitted links, not a failure to build the message.
func buildPipelineNotificationMessage(ctx context.Context, args sendPipelineNotificationArgs, pipelineName, datacenter, maestroURL, temporalUIBaseURL, domainName string) (string, error) {
	var sb strings.Builder

	status := strings.ToUpper(strings.TrimSpace(args.Status))
	if status == "" {
		status = pipeline.NotificationStatusNeedsAction
	}

	dcPrefix := ""
	if datacenter != "" {
		dcPrefix = strings.ToUpper(datacenter) + " — "
	}
	fmt.Fprintf(&sb, "%s %s*%s*\n", pipelineNotificationEmoji(status), dcPrefix, status)
	if args.ScriptName != "" || args.EntrypointName != "" {
		fmt.Fprintf(&sb, "*Script:* `%s` / `%s`\n", args.ScriptName, args.EntrypointName)
	}
	if args.PipelineRunID > 0 {
		fmt.Fprintf(&sb, "*Pipeline run:* `%d`\n", args.PipelineRunID)
	}
	if args.Phase != "" {
		fmt.Fprintf(&sb, "*Phase:* `%s`\n", args.Phase)
	}
	if args.Condition != "" {
		fmt.Fprintf(&sb, "*Condition:* `%s`\n", args.Condition)
	}
	if args.TestName != "" {
		fmt.Fprintf(&sb, "*Test:* `%s`\n", args.TestName)
	}
	if args.Group != "" {
		fmt.Fprintf(&sb, "*Group:* `%s`\n", args.Group)
	}
	if len(args.NodeHostnames) > 0 {
		fmt.Fprintf(&sb, "*Nodes:* %d affected\n", len(args.NodeHostnames))
		if compact := slurmutil.ConvertToNodeListSyntax(args.NodeHostnames); compact != "" {
			fmt.Fprintf(&sb, "*Hosts:* `%s`\n", compact)
		}
	}
	if args.Reason != "" {
		fmt.Fprintf(&sb, "*Reason:* %s\n", args.Reason)
	}
	if args.Action != "" {
		fmt.Fprintf(&sb, "*Action:* %s\n", args.Action)
	}

	var footer []string
	var linkErrors []error
	if maestroURL != "" {
		baseURL := strings.TrimRight(maestroURL, "/")
		link := domainsSummaryURL(baseURL, "")
		label := "Maestro Domains Summary"
		if domainName != "" {
			link = domainNotificationsURL(baseURL, domainName)
			label = "Maestro Domain Notifications"
		}
		link, err := notificationTenantURL(ctx, link)
		if err != nil {
			linkErrors = append(linkErrors, err)
		} else {
			footer = append(footer, fmt.Sprintf("<%s|%s>", pipelineNotificationTopologyURL(link, pipelineName), label))
		}
		if args.FooterLinkPath != "" {
			label := strings.TrimSpace(args.FooterLinkLabel)
			if label == "" {
				label = "Details"
			}
			link, err := notificationTenantURL(ctx, baseURL+ensureLeadingSlash(args.FooterLinkPath))
			if err != nil {
				linkErrors = append(linkErrors, err)
			} else {
				footer = append(footer, fmt.Sprintf("<%s|%s>", link, label))
			}
		}
	}
	if temporalUIBaseURL != "" && args.WorkflowID != "" {
		temporalURL := strings.TrimRight(temporalUIBaseURL, "/")
		footer = append(footer, fmt.Sprintf("<%s/workflows/%s|Temporal>", temporalURL, args.WorkflowID))
	}
	if len(footer) > 0 {
		sb.WriteString(strings.Join(footer, " • "))
	}

	return sb.String(), errors.Join(linkErrors...)
}

func ensureLeadingSlash(path string) string {
	if strings.HasPrefix(path, "/") {
		return path
	}
	return "/" + path
}

func pipelineNotificationEmoji(status string) string {
	switch strings.ToUpper(status) {
	case "FAILED":
		return ":x:"
	case "BLOCKED", pipeline.NotificationStatusNeedsAction, "PAUSED":
		return ":warning:"
	default:
		return ":information_source:"
	}
}

func buildPipelineNotificationThreadDetail(nodeHostnames []string) string {
	if len(nodeHostnames) == 0 {
		return ""
	}
	return fmt.Sprintf("*Affected nodes (%d):* `%s`", len(nodeHostnames), slurmutil.ConvertToNodeListSyntax(nodeHostnames))
}

// buildScreenTestThreadDetail builds the thread reply with node details.
// Hostnames are rendered in Slurm nodelist syntax (e.g. "node-[01-17]")
// so large runs stay readable.
func buildScreenTestThreadDetail(passedNodes []string, failedByReason []failedNodeDetail) string {
	var sb strings.Builder

	if len(passedNodes) > 0 {
		fmt.Fprintf(&sb, "*Passed (%d):* `%s`\n", len(passedNodes), slurmutil.ConvertToNodeListSyntax(passedNodes))
	}

	if len(failedByReason) > 0 {
		for _, detail := range failedByReason {
			fmt.Fprintf(&sb, "*Failed - %s (%d):* `%s`\n", detail.Reason, detail.Count, slurmutil.ConvertToNodeListSyntax(detail.Nodes))
		}
	}

	return sb.String()
}

func resolveStatusDisplay(status ScreenTestRunStatus, failedNodes int, unknownNodes int) (string, string) {
	displayStatus := string(status)
	statusEmoji := ":white_check_mark:"
	switch {
	case status == ScreenTestRunStatusFailed:
		statusEmoji = ":x:"
	case status == ScreenTestRunStatusCanceled:
		statusEmoji = ":warning:"
	case status == ScreenTestRunStatusCompleted && (failedNodes > 0 || unknownNodes > 0):
		statusEmoji = ":x:"
		displayStatus = "COMPLETED_WITH_FAILURES"
	}
	return displayStatus, statusEmoji
}
