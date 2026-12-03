// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

func init() {
	RegisterAfterEnvStartedSetup("history.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		now := time.Now()

		// Insert a history event with tags
		_, err := env.Pool.Exec(ctx,
			`INSERT INTO node_history (hostname, workflow_id, run_id, event_type, tags, created_at, occurred_at, breakfix_id, cluster_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, NEXTVAL('breakfix_id_seq'), $8)`,
			"test-history-node-001",
			"test-workflow-id",
			"test-run-id",
			history.ENTERED_BREAKFIX,
			map[string]string{"reason": "Test history event for UI tests", "cluster": "test-cluster", "model": "test-model"},
			now.Add(-2*time.Hour),
			now.Add(-2*time.Hour),
			"test-cluster",
		)
		if err != nil {
			env.T.Fatalf("Failed to insert history event: %v", err)
		}

		// Insert a DIAGNOSED event with tags
		_, err = env.Pool.Exec(ctx,
			`INSERT INTO node_history (hostname, workflow_id, run_id, event_type, tags, created_at, occurred_at, breakfix_id, cluster_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, NEXTVAL('breakfix_id_seq'), $8)`,
			"test-history-node-001",
			"test-workflow-id",
			"test-run-id",
			history.DIAGNOSED,
			map[string]string{"component": "GPU", "cluster": "test-cluster", "model": "test-model"},
			now.Add(-1*time.Hour),
			now.Add(-1*time.Hour),
			"test-cluster",
		)
		if err != nil {
			env.T.Fatalf("Failed to insert DIAGNOSED event: %v", err)
		}
		seedHistoryUsabilityEvents(env)
	})
}

func seedHistoryUsabilityEvents(env *integration.TestEnvironment) {
	loaded, ok := env.LoadedModules.GetModule("history")
	if !ok {
		env.T.Fatal("history module is not loaded")
	}
	mod, ok := loaded.(*history.Module)
	if !ok {
		env.T.Fatalf("history module has unexpected type %T", loaded)
	}
	now := time.Now()
	const hostname = "history-usability-node"
	const ticketID = "TEST-101"
	const ticketBaseURL = "https://tickets.example.com/browse/"
	mod.GetTicketPrefixURLMap()["TEST"] = history.TicketSettings{
		Prefix:  "TEST",
		BaseURL: ticketBaseURL,
	}
	reason := strings.Repeat("Diagnostic output with <angle brackets> & \"quotes\". ", 5) + "\nFinal diagnostic line."
	const note = "Ready"
	err := mod.BatchInsert(env.T.Context(), []*history.NodeHistory{
		{
			Hostname:   hostname,
			EventType:  history.ENTERED_BREAKFIX,
			OccurredAt: now.Add(-3 * time.Hour),
			Tags:       map[string]string{"reason": reason, "ticket": ticketID, "status": "OPEN"},
		},
		{
			Hostname:   hostname,
			EventType:  history.DIAGNOSED,
			OccurredAt: now.Add(-4 * time.Hour),
			Tags:       map[string]string{"status": "CLOSED", "note": note},
		},
	})
	if err != nil {
		env.T.Fatalf("Failed to insert history usability events: %v", err)
	}
	PassDataToPlaywrightTest(env.T, "history.spec.ts", map[string]string{
		"HISTORY_HOSTNAME":   hostname,
		"HISTORY_REASON":     reason,
		"HISTORY_NOTE":       note,
		"HISTORY_TICKET":     ticketID,
		"HISTORY_TICKET_URL": ticketBaseURL + ticketID,
	})
}
