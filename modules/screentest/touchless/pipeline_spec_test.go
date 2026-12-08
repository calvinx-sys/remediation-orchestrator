// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"strings"
	"testing"
	"time"
)

func TestSpecPhaseNamedRefusesUnknownPhases(t *testing.T) {
	spec, err := parseTestSpec(rootDict())
	if err != nil {
		t.Fatalf("parsePipelineSpec: %v", err)
	}
	if _, err := spec.phaseByName("WLST"); err == nil || !strings.Contains(err.Error(), "SNST") {
		t.Errorf("err = %v, want a refusal naming the spec's phases", err)
	}
}

// the order is the declared passing edges, nothing else: forward reaches,
// backward and self do not
func TestPhaseAdvancesToFollowsDeclaredEdges(t *testing.T) {
	spec, err := parseTestSpec(rootDict())
	if err != nil {
		t.Fatalf("parsePipelineSpec: %v", err)
	}
	if !spec.phaseAdvancesTo("SNST", "MNST") {
		t.Error("SNST must advance to MNST along its declared edge")
	}
	if spec.phaseAdvancesTo("MNST", "SNST") || spec.phaseAdvancesTo("SNST", "SNST") {
		t.Error("backward and self are not advances")
	}
	if spec.phaseAdvancesTo("SNST", "NEVER_DECLARED") {
		t.Error("an unknown phase is not reachable")
	}
}

// roleFor answers for every role the spec names — a testing role and a
// graduation target read policy-free, a failure destination reads its own
// policy — and refuses by name a role the spec knows nothing about
func TestSpecRoleForRefusesUnknownRoles(t *testing.T) {
	raw := handoffSpec()
	raw["hold_policy"] = coveredPolicy()
	raw["bindings"] = autoBindings(raw)
	spec, err := parseTestSpec(raw)
	if err != nil {
		t.Fatalf("parsePipelineSpec: %v", err)
	}
	testing, testingErr := spec.roleFor("screening")
	if testingErr != nil || testing.class != roleClassTesting || testing.wait != 0 {
		t.Errorf("testing role = (%+v, %v), want the policy-free testing record", testing, testingErr)
	}
	awaited, awaitedErr := spec.roleFor("breakfix")
	if awaitedErr != nil || awaited.class != roleClassAwaitedFailure || awaited.wait != time.Minute {
		t.Errorf("breakfix = (%+v, %v), want the declared wait", awaited, awaitedErr)
	}
	if unhealthy, unhealthyErr := spec.roleFor("quarantine"); unhealthyErr != nil || unhealthy.class != roleClassUnhealthyFailure {
		t.Errorf("quarantine = (%+v, %v), want unhealthy", unhealthy, unhealthyErr)
	}
	graduated, graduatedErr := spec.roleFor("healthy")
	if graduatedErr != nil || graduated.class != roleClassGraduationTarget || graduated.wait != 0 {
		t.Errorf("healthy = (%+v, %v), want the policy-free graduation record", graduated, graduatedErr)
	}
	if _, unknownErr := spec.roleFor("limbo"); unknownErr == nil || !strings.Contains(unknownErr.Error(), `"limbo"`) {
		t.Errorf("err = %v, want the unknown role refused by name", unknownErr)
	}
}

// entryPhase, directly: one root resolves, several refuse by name
func TestSpecEntryPhase(t *testing.T) {
	spec, err := parseTestSpec(rootDict())
	if err != nil {
		t.Fatalf("parsePipelineSpec: %v", err)
	}
	entry, err := spec.entryPhase()
	if err != nil || entry.Name != "SNST" {
		t.Fatalf("entryPhase = (%v, %v), want the phase nothing graduates into", entry.Name, err)
	}
	twoRoots := &pipelineSpec{Name: "e2e", Phases: []phaseSpec{{Name: "A", Role: "r1"}, {Name: "B", Role: "r2"}}}
	if _, err := twoRoots.entryPhase(); err == nil || !strings.Contains(err.Error(), "entry phases") {
		t.Errorf("error = %v, want the two roots refused by name", err)
	}
}
