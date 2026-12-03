// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

func init() {
	// Override insights config to use partition names that match PrepopulateDB output.
	// PrepopulateDB creates partitions named "partition1", "partition2", etc.
	// The default unattendance rules require "batch" or "interactive", which would
	// cause all seeded nodes to be classified as UNATTENDED and filtered from the page.
	RegisterBeforeEnvStartedSetup("insights-host-determination.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithModuleConfig("insights", `
unattendance_rules = [
    "partition !~ partition => NOT_GPU",
    "hostname =~ cpu => NOT_GPU",
    "reservation =~ ^oos_ => OOS",
]
provider_issue_base_url = "https://support.example.com/tickets/"
`),
		}
	})

	RegisterAfterEnvStartedSetup("insights-host-determination.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()

		nodeCount := 50
		partitionCount := 3
		reservationCount := 2

		created, err := slurm.PrepopulateDB(ctx, env.Pool, nodeCount, partitionCount, reservationCount, false, false, false)
		if err != nil {
			env.T.Fatalf("Failed to prepopulate slurm database: %v", err)
		}
		env.T.Logf("Seeded %d slurm nodes for insights-host-determination tests", created)

		loaded, ok := env.LoadedModules.GetModule("history")
		if !ok {
			env.T.Fatal("history module is not loaded")
		}
		historyModule, ok := loaded.(*history.Module)
		if !ok {
			env.T.Fatalf("history module has unexpected type %T", loaded)
		}
		const ticketHostname = "gpu1-00008"
		const ticketID = "123e4567-e89b-12d3-a456-426614174000"
		const ticketBaseURL = "https://support.example.com/tickets/"
		now := time.Now()
		if err := historyModule.BatchInsert(ctx, []*history.NodeHistory{
			{
				ClusterID:  "cluster01",
				Hostname:   ticketHostname,
				EventType:  history.ENTERED_BREAKFIX,
				OccurredAt: now.Add(-2 * time.Minute),
			},
			{
				ClusterID:  "cluster01",
				Hostname:   ticketHostname,
				EventType:  history.ASSIGNED_TO_PROVIDER,
				OccurredAt: now.Add(-time.Minute),
				Tags: map[string]string{
					"ticket":   ticketID,
					"resolved": "false",
					"status":   "OPEN",
				},
			},
		}); err != nil {
			env.T.Fatalf("Failed to seed provider ticket history: %v", err)
		}
		PassDataToPlaywrightTest(env.T, "insights-host-determination.spec.ts", map[string]string{
			"HOST_DETERMINATION_TICKET_HOSTNAME": ticketHostname,
			"HOST_DETERMINATION_TICKET_ID":       ticketID,
			"HOST_DETERMINATION_TICKET_URL":      ticketBaseURL + ticketID,
		})
	})
}
