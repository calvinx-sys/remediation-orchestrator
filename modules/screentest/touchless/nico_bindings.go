// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The NICo wrapper's own half of bindings.nico: core carries the block
// opaque, so only this file knows its keys and shape
package touchless

import (
	"fmt"
	"maps"
	"slices"
)

// nicoBindingsKeys are the knobs the NICo wrappers read out of bindings.nico.
// There are none yet; the block stays so a future knob has a home and a typo
// in it is still refused
var nicoBindingsKeys = []string{}

// nicoBindings is the NICo half of the spec's bindings
type nicoBindings struct {
	// role is the testing role, the one role the spec binds
	role string
	// dataHall is the testing role's bound value: the hall whose claimed
	// instances are the population. Whether it is one the nico module is
	// configured for is decided where that configuration is readable: the
	// first listing routes it through the module, which refuses an unknown
	// hall by name, and the population wraps that refusal with the role
	dataHall string
}

// parseNicoBindings reads bindings.nico and the testing role's binding. The
// hall is the role's bound value, so a spec that binds no hall cannot load.
// The testing role's hall is the one placement, so a spec binding anything
// else (a second role, a failure destination) asks for placements this
// platform has no way to deliver to
func parseNicoBindings(raw map[string]any, specName string, bound pipelineBindings) (nicoBindings, error) {
	context := fmt.Sprintf("pipeline spec %s: bindings.nico", specName)
	if err := rejectUnknownKeys(raw, nicoBindingsKeys, context); err != nil {
		return nicoBindings{}, err
	}
	// a maintenance request is a Kubernetes object; nico has no verb that files one
	for _, role := range slices.Sorted(maps.Keys(bound.roleIntakePolicy)) {
		if bound.roleIntakePolicy[role] == IntakeMaintenanceRequest {
			return nicoBindings{}, fmt.Errorf("pipeline spec %s: role %q has a %s role_intake_policy, which the nico platform cannot deliver", specName, role, IntakeMaintenanceRequest)
		}
	}
	if len(bound.roleBindings) != 1 {
		return nicoBindings{}, fmt.Errorf("pipeline spec %s: bindings.role_bindings binds %d roles; the nico platform has one placement, the testing role's data hall, and a failed node parks for an operator instead of moving to a failure role", specName, len(bound.roleBindings))
	}
	// the shared role-binding parse has already refused an empty value
	for role, hall := range bound.roleBindings {
		return nicoBindings{role: role, dataHall: hall}, nil
	}
	return nicoBindings{}, nil
}
