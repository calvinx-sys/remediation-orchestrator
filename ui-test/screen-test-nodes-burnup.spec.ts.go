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

// nodesBurnupNode is one seeded node: when it arrived in the census, and when
// it left it for good.
type nodesBurnupNode struct {
	Hostname       string
	EnteredDaysAgo int
	// ExitedDaysAgo is zero for a node still in screen test.
	ExitedDaysAgo int
}

func (n nodesBurnupNode) inProgress() bool {
	return n.ExitedDaysAgo == 0
}

// nodesBurnupFleet mirrors burnupFleet (screen-test-domains-burnup.spec.ts.go)
// one host per row instead of two, since Nodes Burnup plots each host's own
// arrival and departure rather than a domain roll-up. Reusing the same names,
// dates, and rack naming pattern keeps the two fixtures' expected order and
// spans identical, so tests/screen-test-nodes-burnup.spec.ts can reuse the
// domains spec's DEFAULT_ORDER and DEFAULT_DURATIONS tables.
var nodesBurnupFleet = []nodesBurnupNode{
	{Hostname: "rack-c-1", EnteredDaysAgo: 40, ExitedDaysAgo: 12}, // 4w
	{Hostname: "rack-a-1", EnteredDaysAgo: 30, ExitedDaysAgo: 24}, // 6d
	{Hostname: "rack-e-1", EnteredDaysAgo: 20, ExitedDaysAgo: 6},  // 2w
	{Hostname: "rack-d-1", EnteredDaysAgo: 15},                    // still in screen test
	{Hostname: "rack-b-1", EnteredDaysAgo: 10},                    // still in screen test
}

// nodesBurnupUnplaceableHost never matches the rack naming pattern, so
// GetDomainName misses on it the way it would for a management or login host.
// It arrived before every host in nodesBurnupFleet, so if buildNodeMilestones
// regressed and stopped filtering by topology, this host would both appear as
// an extra row and drag the chart's start date back to its own arrival —
// either one fails the spec.
const nodesBurnupUnplaceableHost = "login01"

func init() {
	RegisterBeforeEnvStartedSetup("screen-test-nodes-burnup.spec.ts", func() []integration.TestOption {
		return []integration.TestOption{
			integration.WithModuleConfig("screentest", ``),
			integration.WithModuleConfig("slurm", burnupSlurmConfig),
			integration.WithModuleConfig("history", ``),
			integration.WithModuleConfig("noderegistry", ``),
		}
	})

	RegisterAfterEnvStartedSetup("screen-test-nodes-burnup.spec.ts", func(env *integration.TestEnvironment) {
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

		// Explicit dates rather than RecordSeenNodes, for the same reason
		// burnupCensusEvent's caller in screen-test-domains-burnup.spec.ts.go
		// uses it: the page measures elapsed time, and a write made during the
		// test run would date every node to the same instant.
		now := time.Now()
		records := make([]*history.NodeHistory, 0, len(nodesBurnupFleet)*2+1)
		inProgress := 0
		for _, node := range nodesBurnupFleet {
			if node.inProgress() {
				inProgress++
			}
			records = append(records, burnupCensusEvent(clusterID, node.Hostname, history.SEEN, node.EnteredDaysAgo, now))
			if !node.inProgress() {
				records = append(records, burnupCensusEvent(clusterID, node.Hostname, history.UNSEEN, node.ExitedDaysAgo, now))
			}
		}
		records = append(records, burnupCensusEvent(clusterID, nodesBurnupUnplaceableHost, history.SEEN, 100, now))
		if err := historyModule.BatchInsert(ctx, records); err != nil {
			env.T.Fatalf("failed to seed the census: %v", err)
		}

		PassDataToPlaywrightTest(env.T, "screen-test-nodes-burnup.spec.ts", map[string]string{
			"BURNUP_EXPECTED_NODES":       strconv.Itoa(len(nodesBurnupFleet)),
			"BURNUP_EXPECTED_IN_PROGRESS": strconv.Itoa(inProgress),
		})
	})
}
