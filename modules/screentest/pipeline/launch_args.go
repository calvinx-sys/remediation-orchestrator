// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

// LaunchArgsFor defers launch arguments until can_launch has accepted a node
// subset, so arguments cannot target nodes that the gate refused. Returned keys
// must be declared by the validator and override its registered defaults.
type LaunchArgsFor func(launchable []string) (map[string]any, error)

// ScreenTestLaunchOptions keeps shared launch fields together across the
// Touchless boundary so new fields cannot be lost during adapter forwarding.
type ScreenTestLaunchOptions struct {
	Hostnames        []string
	Tags             []string
	MaxParallelTests int
	LaunchArgsFor    LaunchArgsFor
	MinLaunchable    int
	// PhaseName is the phase name recorded as the run's phase for dispatch launches;
	// empty for non-dispatch launches.
	PhaseName string
	// Empty preserves the pre-suite workflow ID format for ticks recorded before suite-aware naming.
	WorkflowIDPipelineName string
}
