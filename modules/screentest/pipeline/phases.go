// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// This file defines the phase registry: which phases each registered pipeline scope
// runs, in order, with the display metadata and scope level the operator surfaces
// need. Phase validity is scope-specific -- a phase name meaningful to one pipeline is
// not automatically meaningful to another -- so validation needs the scope in hand and
// cannot live on the phase type alone.
package pipeline

import (
	"fmt"
	"strings"
)

// ScopeLevel is the unit a phase groups nodes by. It determines the scope level a
// threshold override is filed at, and the level a rollup reports.
type ScopeLevel string

const (
	ScopeLevelRack   ScopeLevel = "rack"
	ScopeLevelDomain ScopeLevel = "domain"
)

// RegisteredPhase is one phase in one pipeline's ordered phase set.
type RegisteredPhase struct {
	Name       PhaseType
	Label      string
	ColorToken string
	// ScopeLevel is the unit this phase groups nodes by. A threshold override's
	// stored scope level derives from it at write time.
	ScopeLevel ScopeLevel
	// ReservationConfigKey names the pipeline config variable that resolves to this
	// phase's Slurm reservation. The reservation itself is per-datacenter -- different
	// clusters set different values -- so the registry carries the key and the caller
	// resolves it against the loaded pipeline config.
	ReservationConfigKey string
}

// RegisteredPhases returns the ordered phase set for scope. An unregistered scope is
// an error rather than an empty set: an empty set would make every phase check
// vacuously pass for a script outside the catalog.
func RegisteredPhases(scope PipelineScope) ([]RegisteredPhase, error) {
	phases, ok := registeredPhasesByScope()[scope]
	if !ok {
		return nil, validateRegisteredPipelineScope(scope)
	}
	return phases, nil
}

// ValidatePhaseForScope reports whether phase is one scope runs. PhaseNone is valid
// everywhere -- it is the universal no-phase value, not a pipeline stage.
func ValidatePhaseForScope(scope PipelineScope, phase PhaseType) error {
	phases, err := RegisteredPhases(scope)
	if err != nil {
		return err
	}
	if phase == PhaseNone {
		return nil
	}
	known := make([]string, 0, len(phases))
	for _, registered := range phases {
		if registered.Name == phase {
			return nil
		}
		known = append(known, string(registered.Name))
	}
	return fmt.Errorf("phase %q is not registered for pipeline scope %s/%s; registered phases: %s",
		phase, scope.ScriptName, scope.EntrypointName, strings.Join(known, ", "))
}

// ScopeLevelForPhase returns the unit phase groups by within scope.
func ScopeLevelForPhase(scope PipelineScope, phase PhaseType) (ScopeLevel, error) {
	phases, err := RegisteredPhases(scope)
	if err != nil {
		return "", err
	}
	for _, registered := range phases {
		if registered.Name == phase {
			return registered.ScopeLevel, nil
		}
	}
	return "", fmt.Errorf("phase %q is not registered for pipeline scope %s/%s",
		phase, scope.ScriptName, scope.EntrypointName)
}

// NormalizePhaseToken canonicalizes a phase name arriving from outside Go -- a
// Starlark argument, a query parameter, a stored row. It deliberately does not
// consult the registry (normalized at the boundary, validated in the store once
// scope is known).
func NormalizePhaseToken(raw string) PhaseType {
	return PhaseType(strings.ToUpper(strings.TrimSpace(raw)))
}

func registeredPhasesByScope() map[PipelineScope][]RegisteredPhase {
	return map[PipelineScope][]RegisteredPhase{
		TouchlessPipelineScope():     livePipelinePhases(),
		TouchlessPipelineSpecScope(): specPipelinePhases(),
	}
}

func livePipelinePhases() []RegisteredPhase {
	return []RegisteredPhase{
		{
			Name:                 PhaseSNST,
			Label:                "SNST",
			ColorToken:           "blue-cobalt",
			ScopeLevel:           ScopeLevelDomain,
			ReservationConfigKey: "SNST_MNST_RESERVATION",
		},
		{
			Name:                 PhaseMNST,
			Label:                "MNST",
			ColorToken:           "purple-violet",
			ScopeLevel:           ScopeLevelDomain,
			ReservationConfigKey: "SNST_MNST_RESERVATION",
		},
		{
			Name:                 PhaseMRST,
			Label:                "MRST",
			ColorToken:           "teal-cyan",
			ScopeLevel:           ScopeLevelDomain,
			ReservationConfigKey: "MRST_WLST_RESERVATION",
		},
		{
			Name:                 PhaseWLST,
			Label:                "WLST",
			ColorToken:           "green-grass",
			ScopeLevel:           ScopeLevelDomain,
			ReservationConfigKey: "MRST_WLST_RESERVATION",
		},
	}
}

// specPipelinePhases is the spec-driven pipeline's catalog. Specs bind
// reservations to roles themselves, so no phase here names a config key
func specPipelinePhases() []RegisteredPhase {
	return []RegisteredPhase{
		{Name: PhaseSNST, Label: "SNST", ColorToken: "blue-cobalt", ScopeLevel: ScopeLevelDomain},
		{Name: PhaseFastInRack, Label: "FAST_IN_RACK", ColorToken: "orange-pumpkin", ScopeLevel: ScopeLevelRack},
		{Name: PhaseMNST, Label: "MNST", ColorToken: "purple-violet", ScopeLevel: ScopeLevelDomain},
		{Name: PhaseMRST, Label: "MRST", ColorToken: "teal-cyan", ScopeLevel: ScopeLevelDomain},
		{Name: PhaseFastInDomain, Label: "FAST_IN_DOMAIN", ColorToken: "blue-sky", ScopeLevel: ScopeLevelDomain},
		{Name: PhaseFastCrossDomain, Label: "FAST_CROSS_DOMAIN", ColorToken: "teal-seafoam", ScopeLevel: ScopeLevelDomain},
		{Name: PhaseWLST, Label: "WLST", ColorToken: "green-grass", ScopeLevel: ScopeLevelDomain},
	}
}
