// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nodeprobe

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

// FindHealthyNodeArgs contains parameters for finding a healthy node.
type FindHealthyNodeArgs struct {
	// Nodes to test for health
	Nodes []*noderegistry.DatacenterNode
	// CommandArgs for testing each node
	CommandArgs command.ExecuteCommandArgs
	// DisableRandomization prevents shuffling nodes (useful for tests)
	DisableRandomization bool
}

// FindHealthyNodeResult contains the first healthy node found.
type FindHealthyNodeResult struct {
	// Node that successfully executed the command
	Node *noderegistry.DatacenterNode
}

// FindHealthyNode takes a list of DatacenterNodes and tests them with the given command until
// it finds one that executes successfully (err == nil && result.ExitCode == 0).
// The node list is randomized before testing to distribute load (unless DisableRandomization is true).
//
// # TODO: Investigate doing multithreaded nodeprobe
//
// Returns:
// - The first node that successfully executes the command
// - An error if no node could successfully execute the command
func FindHealthyNode(ctx workflow.Context, executor command.CommandExecutor, args FindHealthyNodeArgs) (*FindHealthyNodeResult, error) {
	if len(args.Nodes) == 0 {
		return nil, fmt.Errorf("no nodes provided to search")
	}

	// Copy nodes to avoid modifying the original slice
	nodes := make([]*noderegistry.DatacenterNode, len(args.Nodes))
	copy(nodes, args.Nodes)

	// Randomize order to distribute load
	if !args.DisableRandomization {
		rng := temporalutil.NewTemporalRandomNumberGenerator(ctx)
		rng.Shuffle(len(nodes), func(i, j int) {
			nodes[i], nodes[j] = nodes[j], nodes[i]
		})
	}

	// Test each node until one succeeds
	var lastErr error
	for _, node := range nodes {
		// Set node-specific fields in command args
		cmdArgs := args.CommandArgs
		cmdArgs.NodeID = node.DatacenterNodeID
		cmdArgs.Hostname = node.Hostname
		cmdArgs.IP = node.IP

		result, err := executor.ExecuteCommand(ctx, cmdArgs)

		// Return on success
		if err == nil && result.ExitCode == 0 {
			return &FindHealthyNodeResult{Node: node}, nil
		}

		// Track last error for final error message
		if err != nil {
			lastErr = err
		} else {
			lastErr = fmt.Errorf("command failed with exit code %d on node %s: stdout=%s, stderr=%s",
				result.ExitCode, node.DatacenterNodeID, result.Stdout, result.Stderr)
		}
	}

	return nil, fmt.Errorf("no healthy node found, last error: %w", lastErr)
}
