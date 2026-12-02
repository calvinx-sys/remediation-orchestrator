// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"strconv"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

// The burnup groups hosts into domains with the tenant's rack naming pattern,
// so the pattern has to be configured or every host resolves to no domain and
// the page renders empty.
const burnupSlurmConfig = `
topology_enabled = true
sync_interval = "5m"
breakfix_batch_size = 5
scontrol_node_tag = "scontrol-host"
managed_cluster_ids = ["burnup-cluster"]

[rack_naming_pattern]
node_id_pattern = "(rack-.)-(\\d+)"
rack_name_match_group = 1
node_index_match_group = 2
nodes_per_rack = 2
`

// burnupDomain is one seeded domain: when its hosts arrived in the census, and
// when they left it for good.
type burnupDomain struct {
	Name           string
	EnteredDaysAgo int
	// ExitedDaysAgo is zero for a domain still in screen test.
	ExitedDaysAgo int
}

func (d burnupDomain) hosts() []string {
	return []string{d.Name + "-1", d.Name + "-2"}
}

func (d burnupDomain) inProgress() bool {
	return d.ExitedDaysAgo == 0
}

// burnupFleet is the seeded fleet. Every domain arrives on its own date and
// stays for its own span, and two are still in screen test, so the spec can
// assert the order the page lists them in, the spans it renders, and the
// in-progress dashes as exact values. The names run against the dates so an
// alphabetical listing could not pass for a chronological one.
//
// The spec restates what these dates produce, so changing this table means
// changing tests/screen-test-domains-burnup.spec.ts with it.
var burnupFleet = []burnupDomain{
	{Name: "rack-c", EnteredDaysAgo: 40, ExitedDaysAgo: 12}, // 4w
	{Name: "rack-a", EnteredDaysAgo: 30, ExitedDaysAgo: 24}, // 6d
	{Name: "rack-e", EnteredDaysAgo: 20, ExitedDaysAgo: 6},  // 2w
	{Name: "rack-d", EnteredDaysAgo: 15},                    // still in screen test
	{Name: "rack-b", EnteredDaysAgo: 10},                    // still in screen test
}

// burnupCensusEvent dates a census row exactly, in whole 24 hour steps rather
// than calendar days, so a daylight saving boundary between two dates cannot
// shift the span the page renders between them.
func burnupCensusEvent(clusterID, hostname, eventType string, daysAgo int, now time.Time) *history.NodeHistory {
	occurredAt := now.Add(-time.Duration(daysAgo) * 24 * time.Hour)
	return &history.NodeHistory{
		ClusterID:  clusterID,
		Hostname:   hostname,
		WorkflowID: "burnup-seed",
		RunID:      "burnup-seed-run",
		EventType:  eventType,
		CreatedAt:  occurredAt,
		OccurredAt: occurredAt,
	}
}

func init() {
	RegisterBeforeEnvStartedSetup("screen-test-domains-burnup.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithModuleConfig("screentest", ``),
			integration.WithModuleConfig("slurm", burnupSlurmConfig),
			integration.WithModuleConfig("history", ``),
			integration.WithModuleConfig("noderegistry", ``),
		}
	})

	RegisterAfterEnvStartedSetup("screen-test-domains-burnup.spec.ts", func(env *integration.TestEnvironment) {
		ctx := context.Background()
		const clusterID = "burnup-cluster"

		loaded, ok := env.LoadedModules.GetModule("history")
		if !ok {
			env.T.Fatal("history module is not loaded")
		}
		historyModule, ok := loaded.(*history.Module)
		if !ok {
			env.T.Fatalf("history module has unexpected type %T", loaded)
		}

		// The census rows carry explicit dates rather than being driven through
		// RecordSeenNodes. The page measures how long a domain spent in screen
		// test, and writes made during the test run would date every domain to
		// the same instant and collapse every span to milliseconds. The
		// SEEN/UNSEEN alternation those writes produce is covered by the
		// history module's own tests; what this fixture owes the page is rows
		// in that shape, which is what it writes.
		now := time.Now()
		records := make([]*history.NodeHistory, 0, len(burnupFleet)*4)
		inProgress := 0
		for _, domain := range burnupFleet {
			if domain.inProgress() {
				inProgress++
			}
			for _, hostname := range domain.hosts() {
				records = append(records, burnupCensusEvent(clusterID, hostname, history.SEEN, domain.EnteredDaysAgo, now))
				if !domain.inProgress() {
					records = append(records, burnupCensusEvent(clusterID, hostname, history.UNSEEN, domain.ExitedDaysAgo, now))
				}
			}
		}
		if err := historyModule.BatchInsert(ctx, records); err != nil {
			env.T.Fatalf("failed to seed the census: %v", err)
		}

		PassDataToPlaywrightTest(env.T, "screen-test-domains-burnup.spec.ts", map[string]string{
			"BURNUP_EXPECTED_DOMAINS":     strconv.Itoa(len(burnupFleet)),
			"BURNUP_EXPECTED_IN_PROGRESS": strconv.Itoa(inProgress),
		})
	})
}
