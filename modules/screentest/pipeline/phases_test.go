// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"strings"
	"testing"
)

func TestRegisteredPhasesAreScopeSpecific(t *testing.T) {
	live := TouchlessPipelineScope()

	phases, err := RegisteredPhases(live)
	if err != nil {
		t.Fatalf("RegisteredPhases(live): %v", err)
	}
	if len(phases) == 0 {
		t.Fatal("live scope has no registered phases")
	}

	if err = ValidatePhaseForScope(live, PhaseSNST); err != nil {
		t.Errorf("SNST should be valid on the live scope: %v", err)
	}
	if err = ValidatePhaseForScope(live, PhaseNone); err != nil {
		t.Errorf("NONE should be valid on every scope: %v", err)
	}
}

// A phase registered on one scope must be rejected on another. Without this the
// registry is a global allowlist wearing a scope-shaped signature.
func TestPhaseValidOnOneScopeIsRejectedOnAnother(t *testing.T) {
	spec := TouchlessPipelineSpecScope()

	if err := ValidatePhaseForScope(spec, PhaseFastInDomain); err != nil {
		t.Fatalf("FAST_IN_DOMAIN should be valid on the spec scope: %v", err)
	}

	err := ValidatePhaseForScope(TouchlessPipelineScope(), PhaseFastInDomain)
	if err == nil {
		t.Fatal("FAST_IN_DOMAIN should be rejected on the live scope")
	}
	if !strings.Contains(err.Error(), string(PhaseFastInDomain)) {
		t.Errorf("error %q should name the rejected phase", err)
	}
	if !strings.Contains(err.Error(), TouchlessPipelineEntrypointName) {
		t.Errorf("error %q should name the scope", err)
	}
}

func TestSpecScopeRegistersItsOwnPhases(t *testing.T) {
	spec, live := TouchlessPipelineSpecScope(), TouchlessPipelineScope()
	for _, phase := range []PhaseType{PhaseFastInRack} {
		if err := ValidatePhaseForScope(spec, phase); err != nil {
			t.Errorf("%s should be valid on the spec scope: %v", phase, err)
		}
		if err := ValidatePhaseForScope(live, phase); err == nil {
			t.Errorf("%s should be rejected on the live scope", phase)
		}
	}
	level, err := ScopeLevelForPhase(spec, PhaseFastInRack)
	if err != nil || level != ScopeLevelRack {
		t.Errorf("ScopeLevelForPhase(FAST_IN_RACK) = (%q, %v), want rack", level, err)
	}
}

// An unregistered scope is an error, not an empty set. An empty set would make every
// phase check vacuously pass for any script that is not in the catalog.
func TestUnregisteredScopeIsAnError(t *testing.T) {
	unregistered := PipelineScope{ScriptName: "not_a_pipeline.star", EntrypointName: "main"}

	if _, err := RegisteredPhases(unregistered); err == nil {
		t.Fatal("RegisteredPhases on an unregistered scope should error")
	}
	if err := ValidatePhaseForScope(unregistered, PhaseSNST); err == nil {
		t.Fatal("ValidatePhaseForScope on an unregistered scope should error")
	}
}

func TestEveryRegisteredPhaseCarriesAScopeLevel(t *testing.T) {
	for _, pipeline := range RegisteredPipelines() {
		phases, err := RegisteredPhases(pipeline.Scope)
		if err != nil {
			t.Fatalf("RegisteredPhases(%s): %v", pipeline.ID, err)
		}
		for _, phase := range phases {
			if phase.ScopeLevel == "" {
				t.Errorf("%s phase %s has no scope level", pipeline.ID, phase.Name)
			}
			if phase.Label == "" {
				t.Errorf("%s phase %s has no display label", pipeline.ID, phase.Name)
			}
		}
	}
}

// every live-config phase's ReservationConfigKey must name a variable the
// default pipeline config defines. The spec scope is exempt: specs bind
// reservations themselves
func TestRegisteredPhaseReservationConfigKeysAreNonEmpty(t *testing.T) {
	knownConfigKeys := map[string]bool{
		"SNST_MNST_RESERVATION": true,
		"MRST_WLST_RESERVATION": true,
	}

	for _, pipeline := range RegisteredPipelines() {
		phases, err := RegisteredPhases(pipeline.Scope)
		if err != nil {
			t.Fatalf("RegisteredPhases(%s): %v", pipeline.ID, err)
		}
		for _, phase := range phases {
			if phase.Name == PhaseNone || pipeline.Scope == TouchlessPipelineSpecScope() {
				continue
			}
			if phase.ReservationConfigKey == "" {
				t.Errorf("%s phase %s has no reservation config key", pipeline.ID, phase.Name)
				continue
			}
			if !knownConfigKeys[phase.ReservationConfigKey] {
				t.Errorf("%s phase %s reservation config key %q is not a config variable any pipeline config defines",
					pipeline.ID, phase.Name, phase.ReservationConfigKey)
			}
		}
	}
}

func TestPhaseTypeValidIsTokenWellFormednessOnly(t *testing.T) {
	tests := []struct {
		name  string
		phase PhaseType
		want  bool
	}{
		{"registered non-enum phase", PhaseFastInDomain, true},
		{"empty string", PhaseType(""), false},
		{"lowercase token", PhaseType("fast_in_domain"), false},
		{"token with space", PhaseType("FAST IN DOMAIN"), false},
		{"well-formed unregistered token", PhaseType("SOME_FUTURE_PHASE"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.phase.Valid(); got != tt.want {
				t.Errorf("PhaseType(%q).Valid() = %v, want %v", tt.phase, got, tt.want)
			}
		})
	}
}

// A duplicate phase name within one scope's registered list would let the last entry
// silently shadow the earlier one in any lookup keyed by phase name -- nothing else
// catches this since the registry is a plain slice, not a map.
func TestNoScopeRegistersADuplicatePhaseName(t *testing.T) {
	for _, pipeline := range RegisteredPipelines() {
		phases, err := RegisteredPhases(pipeline.Scope)
		if err != nil {
			t.Fatalf("RegisteredPhases(%s): %v", pipeline.ID, err)
		}
		seen := make(map[PhaseType]bool, len(phases))
		for _, phase := range phases {
			if seen[phase.Name] {
				t.Errorf("%s registers phase %s more than once", pipeline.ID, phase.Name)
			}
			seen[phase.Name] = true
		}
	}
}

// ColorToken values are passed directly as the nve-badge color attribute, a closed
// enum. A registry entry with a color outside that enum silently renders wrong (or
// falls back to the component's own default) rather than failing anywhere visible,
// so this must be verified here rather than left to whichever page eventually
// renders it.
func TestRegisteredPhaseColorTokensAreValidNVEBadgeColors(t *testing.T) {
	// Mirrors nve-badge's `color` attribute enum -- update if that enum changes.
	validColors := map[string]bool{
		"red-cardinal": true, "gray-slate": true, "gray-denim": true, "blue-indigo": true,
		"blue-cobalt": true, "blue-sky": true, "teal-cyan": true, "green-mint": true,
		"teal-seafoam": true, "green-grass": true, "yellow-amber": true, "orange-pumpkin": true,
		"red-tomato": true, "pink-magenta": true, "purple-plum": true, "purple-violet": true,
		"purple-lavender": true, "pink-rose": true, "green-jade": true, "lime-pear": true,
		"yellow-nova": true, "brand-green": true,
	}
	for _, pipeline := range RegisteredPipelines() {
		phases, err := RegisteredPhases(pipeline.Scope)
		if err != nil {
			t.Fatalf("RegisteredPhases(%s): %v", pipeline.ID, err)
		}
		for _, phase := range phases {
			if !validColors[phase.ColorToken] {
				t.Errorf("%s phase %s has invalid ColorToken %q", pipeline.ID, phase.Name, phase.ColorToken)
			}
		}
	}
}

// a color names one phase within a pipeline, so the UI can tell them apart
func TestRegisteredPhaseColorTokensAreUniquePerPipeline(t *testing.T) {
	for _, registered := range RegisteredPipelines() {
		phases, err := RegisteredPhases(registered.Scope)
		if err != nil {
			t.Fatalf("RegisteredPhases(%s): %v", registered.ID, err)
		}
		owner := map[string]PhaseType{}
		for _, phase := range phases {
			if phase.Name == PhaseNone {
				continue
			}
			if first, taken := owner[phase.ColorToken]; taken {
				t.Errorf("pipeline %s: %s and %s share color %q", registered.ID, first, phase.Name, phase.ColorToken)
			}
			owner[phase.ColorToken] = phase.Name
		}
	}
}
