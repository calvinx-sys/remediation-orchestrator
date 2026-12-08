// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParsePipelineSpecHoldPolicy(t *testing.T) {
	raw := handoffSpec()
	raw["hold_policy"] = coveredPolicy()
	spec, err := parseTestSpec(raw)
	if err != nil {
		t.Fatalf("parsePipelineSpec: %v", err)
	}
	if breakfix := spec.roles["breakfix"]; breakfix.class != roleClassAwaitedFailure || breakfix.wait != time.Minute {
		t.Errorf("breakfix = %+v, want awaited with the role's own wait", breakfix)
	}
	if quarantine := spec.roles["quarantine"]; quarantine.class != roleClassUnhealthyFailure || quarantine.wait != 0 {
		t.Errorf("quarantine = %+v, want the never entry unhealthy with no wait", quarantine)
	}
	// the return policy is the routing edge's declaration, never the
	// failure destination's
	if edge := spec.Phases[0].OnFailEdges[string(groupingUnitNode)]; edge.ToRole != "breakfix" || edge.OnReturn != returnCredit {
		t.Errorf("edge = %+v, want the declared destination with its return policy", edge)
	}
	// the graduation target carries no policy at all: hold_policy classes
	// failure destinations alone
	if healthy := spec.roles["healthy"]; healthy.class != roleClassGraduationTarget || healthy.wait != 0 {
		t.Errorf("healthy = %+v, want a policy-free graduation target", healthy)
	}
}

// a breakfix that moves its nodes to its own reservation while it repairs them
// declares that reservation as a role no route targets, classed by its entry
func TestParsePipelineSpecHoldingRole(t *testing.T) {
	t.Parallel()
	raw := handoffSpec()
	raw["bindings"] = testBindings([]string{"screening"}, []string{"breakfix", "quarantine", "healthy", "triage", "rma"})
	policy := coveredPolicy()
	policy["triage"] = map[string]any{"wait_seconds": 60}
	policy["rma"] = "never"
	raw["hold_policy"] = policy
	spec, err := parseTestSpec(raw)
	if err != nil {
		t.Fatalf("parsePipelineSpec: %v", err)
	}
	if triage := spec.roles["triage"]; triage.class != roleClassAwaitedFailure || triage.wait != time.Minute {
		t.Errorf("triage = %+v, want awaited with its own wait", triage)
	}
	if rma := spec.roles["rma"]; rma.class != roleClassUnhealthyFailure || rma.wait != 0 {
		t.Errorf("rma = %+v, want the never entry unhealthy with no wait", rma)
	}
}

func TestParsePipelineSpecHoldPolicyRefusals(t *testing.T) {
	withCoverage := func(extra map[string]any) map[string]any {
		policy := coveredPolicy()
		for role, entry := range extra {
			policy[role] = entry
		}
		return policy
	}
	tests := []struct {
		name   string
		policy any
		want   string
	}{
		{"testing role", withCoverage(map[string]any{"screening": map[string]any{"wait_seconds": 60}}), `hold_policy names testing role "screening"`},
		// a role no route targets must still be bound, so a misspelled key is refused
		{"unbound role", withCoverage(map[string]any{"limbo": map[string]any{"wait_seconds": 60}}), `role "limbo" has no entry in bindings.role_bindings`},
		// there is no fallback vocabulary: a "default" key is just a role,
		// refused like any other unbound one
		{"default key", withCoverage(map[string]any{"default": map[string]any{"wait_seconds": 60}}), `role "default" has no entry in bindings.role_bindings`},
		{"graduation target with a window", withCoverage(map[string]any{"healthy": map[string]any{"wait_seconds": 60}}), "hold_policy covers failure destinations only"},
		{"graduation target marked never", withCoverage(map[string]any{"healthy": "never"}), "hold_policy covers failure destinations only"},
		{"zero wait", withCoverage(map[string]any{"breakfix": map[string]any{"wait_seconds": 0}}), "positive wait_seconds"},
		{"fractional wait", withCoverage(map[string]any{"breakfix": map[string]any{"wait_seconds": 1.5}}), "wait_seconds must be a whole number"},
		{"missing wait_seconds", withCoverage(map[string]any{"breakfix": map[string]any{}}), "declares no wait_seconds"},
		{"unknown entry key", withCoverage(map[string]any{"breakfix": map[string]any{"wait_seconds": 60, "note": "x"}}), "unknown key"},
		{"wrong-typed entry", withCoverage(map[string]any{"breakfix": "sometimes"}), `must be "never" or a dict`},
		// on_return moved to the on_fail edge: a hold_policy entry still
		// authoring it is a stale spec, refused like any unknown key
		{"on_return in hold_policy", withCoverage(map[string]any{"breakfix": map[string]any{"wait_seconds": 60, "on_return": "reset_test"}}), "unknown key"},
		{"non-dict non-string entry", withCoverage(map[string]any{"breakfix": 60}), `must be "never" or a dict`},
		{"uncovered handoff role", map[string]any{"breakfix": map[string]any{"wait_seconds": 60}}, `declare its wait or mark it "never"`},
		{"missing section entirely", nil, `declare its wait or mark it "never"`},
		{"non-dict section", "breakfix", "must be a dict"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := handoffSpec()
			if tt.policy != nil {
				raw["hold_policy"] = tt.policy
			}
			_, err := parseTestSpec(raw)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to say %q", err, tt.want)
			}
		})
	}
}

// on_return pairs with the destination's class: required toward an awaited
// destination, illegal toward a "never" one — either mismatch is a load error
func TestParsePipelineSpecPairsOnReturnWithDestinationClass(t *testing.T) {
	missing := handoffSpec()
	missing["phases"].([]any)[0].(map[string]any)["on_fail"] = map[string]any{"node": map[string]any{"to_role": "breakfix"}}
	missing["hold_policy"] = coveredPolicy()
	if _, err := parseTestSpec(missing); err == nil || !strings.Contains(err.Error(), "without on_return") {
		t.Errorf("err = %v, want the missing on_return refused", err)
	}

	illegal := handoffSpec()
	illegal["phases"].([]any)[1].(map[string]any)["on_fail"] = map[string]any{"node": map[string]any{"to_role": "quarantine", "on_return": "credit"}}
	illegal["hold_policy"] = coveredPolicy()
	if _, err := parseTestSpec(illegal); err == nil || !strings.Contains(err.Error(), "nothing returns from an unwaited destination") {
		t.Errorf("err = %v, want on_return beside a never destination refused", err)
	}
}

// a terminal phase's edge may not declare credit: a credited return would
// graduate the node on remediation's word with no later phase re-verifying
// it, so the shape is refused at load naming the legal choices
func TestParsePipelineSpecRefusesTerminalCredit(t *testing.T) {
	raw := handoffSpec()
	raw["phases"].([]any)[1].(map[string]any)["on_fail"] = map[string]any{"node": map[string]any{"to_role": "breakfix", "on_return": "credit"}}
	raw["hold_policy"] = map[string]any{"breakfix": map[string]any{"wait_seconds": 60}}
	_, err := parseTestSpec(raw)
	if err == nil || !strings.Contains(err.Error(), "terminal phase MNST") ||
		!strings.Contains(err.Error(), `mark the destination "never"`) || !strings.Contains(err.Error(), `use "retest_phase"`) {
		t.Errorf("err = %v, want the terminal credit refused naming the choices", err)
	}

	// the same edge on a non-terminal phase stays legal: the phases after it
	// re-verify what the credit settles
	legal := handoffSpec()
	legal["phases"].([]any)[0].(map[string]any)["on_fail"] = map[string]any{"node": map[string]any{"to_role": "breakfix", "on_return": "credit"}}
	legal["hold_policy"] = coveredPolicy()
	if _, err := parseTestSpec(legal); err != nil {
		t.Errorf("non-terminal credit rejected: %v", err)
	}
}

// retestSpec is handoffSpec with SNST's edge on retest_phase and the given
// grouping units on its two phases
func retestSpec(unit, laterUnit string) map[string]any {
	raw := handoffSpec()
	phases := raw["phases"].([]any)
	phases[0].(map[string]any)["on_fail"] = map[string]any{"node": map[string]any{"to_role": "breakfix", "on_return": "retest_phase"}}
	phases[0].(map[string]any)["grouping"] = map[string]any{"unit": unit}
	phases[0].(map[string]any)["launch"] = map[string]any{"unit": "domain"}
	phases[1].(map[string]any)["grouping"] = map[string]any{"unit": laterUnit}
	phases[1].(map[string]any)["launch"] = map[string]any{"unit": "domain"}
	if unit == "node" || laterUnit == "node" {
		phases[0].(map[string]any)["min_nodes"] = 1
		phases[1].(map[string]any)["min_nodes"] = 1
	}
	raw["hold_policy"] = coveredPolicy()
	return raw
}

// retest_phase scopes its reset to the phase's own grouping unit, so a node,
// rack or domain unit is accepted and a unit that never narrows later is legal
func TestParsePipelineSpecAcceptsRetestPhaseOnAnyUnit(t *testing.T) {
	for _, tc := range []struct{ name, retest, later string }{
		{"node then node", "node", "node"},
		{"node then domain", "node", "domain"},
		{"domain then domain", "domain", "domain"},
		{"rack then rack", "rack", "rack"},
		{"rack then domain", "rack", "domain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := parseTestSpec(retestSpec(tc.retest, tc.later))
			if err != nil {
				t.Fatalf("parsePipelineSpec: %v", err)
			}
			if edge := spec.Phases[0].OnFailEdges[string(groupingUnitNode)]; edge.OnReturn != returnRetestPhase {
				t.Errorf("edge = %+v, want retest_phase accepted", edge)
			}
		})
	}
}

// a later phase grouped finer than the retest's unit would split the unit the
// reset just brought back together
func TestParsePipelineSpecRefusesRetestPhaseWithoutAWholeUnit(t *testing.T) {
	cases := []struct {
		name, retest, later, want string
	}{
		{"domain then node", "domain", "node", "later phase MNST groups by node"},
		{"domain then rack", "domain", "rack", "later phase MNST groups by rack"},
		{"rack then node", "rack", "node", "later phase MNST groups by node"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseTestSpec(retestSpec(tc.retest, tc.later))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want it to say %q", err, tc.want)
			}
		})
	}
}

// the finer-grouping check follows the passing edges: a phase before the
// retest phase is none of its unit's business
func TestParsePipelineSpecRetestScopeIgnoresEarlierPhases(t *testing.T) {
	raw := handoffSpec()
	raw["suites"].(map[string]any)["wlst"] = map[string]any{"script_name": "st", "workflow_name": "wlst"}
	raw["bindings"] = testBindings([]string{"screening"}, []string{"breakfix", "healthy"})
	raw["phases"] = []any{
		map[string]any{
			"name": "SNST", "role": "screening", "suites": []any{"snst"},
			"grouping": map[string]any{"unit": "node"}, "launch": map[string]any{"unit": "node"}, "min_nodes": 1, "max_test_runs": 1,
			"on_pass": map[string]any{"to": "MNST", "via": "history"},
		},
		map[string]any{
			"name": "MNST", "role": "screening", "suites": []any{"mnst"},
			"grouping": map[string]any{"unit": "domain"}, "launch": map[string]any{"unit": "domain"}, "min_nodes": 2, "max_test_runs": 1,
			"on_pass": map[string]any{"to": "WLST", "via": "history"},
			"on_fail": map[string]any{"node": map[string]any{"to_role": "breakfix", "on_return": "retest_phase"}},
		},
		map[string]any{
			"name": "WLST", "role": "screening", "suites": []any{"wlst"},
			"grouping": map[string]any{"unit": "domain"}, "launch": map[string]any{"unit": "domain"}, "min_nodes": 2, "max_test_runs": 1,
			"on_pass": map[string]any{"to_role": "healthy"},
		},
	}
	raw["hold_policy"] = map[string]any{"breakfix": map[string]any{"wait_seconds": 60}}
	if _, err := parseTestSpec(raw); err != nil {
		t.Errorf("a node-grouped phase before the retest was refused: %v", err)
	}
}

// retest_phase is legal on a terminal phase's edge: the rerun tests the
// returned node itself, unlike credit, which would graduate it on remediation's word
func TestParsePipelineSpecAllowsTerminalRetestPhase(t *testing.T) {
	raw := handoffSpec()
	raw["phases"].([]any)[1].(map[string]any)["on_fail"] = map[string]any{"node": map[string]any{"to_role": "breakfix", "on_return": "retest_phase"}}
	raw["bindings"] = testBindings([]string{"screening"}, []string{"breakfix", "healthy"})
	raw["hold_policy"] = map[string]any{"breakfix": map[string]any{"wait_seconds": 60}}
	if _, err := parseTestSpec(raw); err != nil {
		t.Errorf("terminal retest_phase refused: %v", err)
	}
}

// wait_seconds is bounded like stagger_seconds: past the cap the nanosecond
// multiply wraps, and a giant negative would wrap positive and read as a
// legal awaited window
func TestParsePipelineSpecHoldPolicyWaitBounds(t *testing.T) {
	withWait := func(wait any) map[string]any {
		raw := handoffSpec()
		policy := coveredPolicy()
		policy["breakfix"] = map[string]any{"wait_seconds": wait}
		raw["hold_policy"] = policy
		return raw
	}
	spec, err := parseTestSpec(withWait(int64(maxWholeSeconds)))
	if err != nil {
		t.Fatalf("boundary wait: %v", err)
	}
	if wait := spec.roles["breakfix"].wait; wait != time.Duration(maxWholeSeconds)*time.Second {
		t.Errorf("boundary wait = %v, want the cap itself accepted", wait)
	}
	for name, wait := range map[string]int64{"overflowing": maxWholeSeconds + 1, "wrapping negative": -maxWholeSeconds - 1} {
		if _, err := parseTestSpec(withWait(wait)); err == nil || !strings.Contains(err.Error(), "does not fit in a duration") {
			t.Errorf("%s wait err = %v, want it refused by name", name, err)
		}
	}
}

// a hold_policy key is spec data like the suite keys: matched trimmed, so a
// padded key classes its failure destination instead of false-refusing
func TestParsePipelineSpecTrimsHoldPolicyKeys(t *testing.T) {
	raw := handoffSpec()
	raw["hold_policy"] = map[string]any{
		" breakfix ": map[string]any{"wait_seconds": 60},
		"quarantine": "never",
	}
	spec, err := parseTestSpec(raw)
	if err != nil {
		t.Fatalf("parsePipelineSpec: %v", err)
	}
	if breakfix := spec.roles["breakfix"]; breakfix.class != roleClassAwaitedFailure || breakfix.wait != time.Minute {
		t.Errorf("breakfix = %+v, want the padded key classed under the trimmed name", breakfix)
	}

	// two keys landing on one trimmed name would silently keep one policy
	dup := handoffSpec()
	dup["hold_policy"] = map[string]any{
		" breakfix":  "never",
		"breakfix":   map[string]any{"wait_seconds": 60},
		"quarantine": "never",
	}
	_, err = parseTestSpec(dup)
	if err == nil || !strings.Contains(err.Error(), `"breakfix"`) || !strings.Contains(err.Error(), "twice") {
		t.Errorf("err = %v, want the trim collision refused by name", err)
	}
}

// an on_fail target that is some phase's testing role is refused at load: a
// failure routed into a testing role would land indistinguishable from that
// phase's own cohort and be relaunched instead of parked
func TestParsePipelineSpecRefusesTestingRoleFailureDestination(t *testing.T) {
	tests := []struct {
		name   string
		target string
		phase  string
	}{
		{"another phase's testing role", "multirack", "MNST"},
		{"the phase's own testing role", "screening", "SNST"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := handoffSpec()
			raw["hold_policy"] = coveredPolicy()
			phases := raw["phases"].([]any)
			phases[0].(map[string]any)["on_pass"] = map[string]any{"to": "MNST", "via": "move"}
			phases[0].(map[string]any)["on_fail"] = map[string]any{"node": map[string]any{"to_role": tt.target}}
			phases[1].(map[string]any)["role"] = "multirack"
			_, err := parseTestSpec(raw)
			want := "routes failures to role \"" + tt.target + "\", which is phase " + tt.phase + "'s testing role; a failure destination must be a handoff role"
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("err = %v, want it to say %q", err, want)
			}
		})
	}
}

// a role cannot be both a graduation target and an on_fail destination: the
// graduation target would silently take on the failure destination's policy
func TestParsePipelineSpecRefusesGraduationTargetClaimedAsFailureDestination(t *testing.T) {
	raw := handoffSpec()
	raw["phases"].([]any)[1].(map[string]any)["on_pass"] = map[string]any{"to_role": "quarantine"}
	raw["hold_policy"] = coveredPolicy()
	_, err := parseTestSpec(raw)
	if err == nil || !strings.Contains(err.Error(), "exactly one class") ||
		!strings.Contains(err.Error(), `"quarantine"`) {
		t.Fatalf("error = %v, want the double-claimed role refused naming both claims", err)
	}

	// a finish-in-place terminal beside failure routes to other roles keeps
	// both claims on separate roles and stays legal
	inPlace := handoffSpec()
	inPlace["phases"].([]any)[1].(map[string]any)["on_pass"] = map[string]any{"to_role": "screening"}
	inPlace["hold_policy"] = coveredPolicy()
	inPlace["bindings"] = autoBindings(inPlace)
	if _, err := parseTestSpec(inPlace); err != nil {
		t.Errorf("finish-in-place terminal with failure routes elsewhere rejected: %v", err)
	}
}

// the classes have one derivation: testing roles, failure destinations, and
// graduation targets come from deriveRoles, and every consumer reads them
// off the role records
func TestDeriveRoles(t *testing.T) {
	raw := handoffSpec()
	raw["hold_policy"] = coveredPolicy()
	spec, err := parseTestSpec(raw)
	if err != nil {
		t.Fatalf("parsePipelineSpec: %v", err)
	}
	classes := map[string]roleClass{}
	for name, record := range spec.roles {
		classes[name] = record.class
	}
	want := map[string]roleClass{
		"screening":  roleClassTesting,
		"breakfix":   roleClassAwaitedFailure,
		"quarantine": roleClassUnhealthyFailure,
		"healthy":    roleClassGraduationTarget,
	}
	if !maps.Equal(classes, want) {
		t.Errorf("classes = %v, want %v", classes, want)
	}
}

// every listed class is reachable and every reachable class is listed: the
// canonical list cannot go stale in either direction
func TestRoleClassVocabularyIsCanonical(t *testing.T) {
	raw := handoffSpec()
	raw["hold_policy"] = coveredPolicy()
	spec, err := parseTestSpec(raw)
	if err != nil {
		t.Fatalf("parsePipelineSpec: %v", err)
	}
	derived := map[roleClass]bool{}
	for _, record := range spec.roles {
		derived[record.class] = true
	}
	for _, class := range allRoleClasses {
		if !derived[class] {
			t.Errorf("class %s is listed but the handoff fixture derives no role of it", class)
		}
	}
	if len(derived) != len(allRoleClasses) {
		t.Errorf("derived classes = %v, want exactly the canonical list %v", derived, allRoleClasses)
	}
}

// a terminal to_role naming another phase's testing role is refused where
// the taxonomy derives: that phase's evidence walk would judge a graduate
// the spec says is done
func TestDeriveRolesRefusesTerminalToRoleInAnotherTestingRole(t *testing.T) {
	_, _, err := deriveRoles("e2e", []phaseSpec{
		{Name: "A", Role: "r1", OnPassToGraduationRole: "r2"},
		{Name: "B", Role: "r2", OnPassToGraduationRole: "healthy"},
	})
	if err == nil || !strings.Contains(err.Error(), "phase B's testing role") {
		t.Errorf("error = %v, want the testing-role terminal refused naming the phase", err)
	}
}

// to_role naming the phase's own role is the declared finish-in-place shape
// and stays legal, even when a sibling phase shares that role; it mints no
// graduation target, because the role stays a testing role
func TestDeriveRolesAllowsFinishInPlaceTerminal(t *testing.T) {
	roles, _, err := deriveRoles("e2e", []phaseSpec{
		{Name: "A", Role: "shared", OnPassTo: "B"},
		{Name: "B", Role: "shared", OnPassToGraduationRole: "shared"},
	})
	if err != nil {
		t.Fatalf("finish-in-place terminal rejected: %v", err)
	}
	if roles["shared"].class != roleClassTesting || len(roles) != 1 {
		t.Errorf("roles = %v, want the shared role alone, still a testing role", roles)
	}
}

// the derivation invariant, pinned: wait is positive exactly when the class
// is awaited failure — no record carries a window nobody reads, and no
// awaited destination holds its groups forever on a zero one
func TestRoleRecordsHoldTheDerivationInvariant(t *testing.T) {
	raw := handoffSpec()
	raw["hold_policy"] = coveredPolicy()
	spec, err := parseTestSpec(raw)
	if err != nil {
		t.Fatalf("parsePipelineSpec: %v", err)
	}
	for _, name := range slices.Sorted(maps.Keys(spec.roles)) {
		record := spec.roles[name]
		if awaited := record.class == roleClassAwaitedFailure; awaited != (record.wait > 0) {
			t.Errorf("role %q = %+v; wait must be positive exactly on awaited failure destinations", name, record)
		}
	}
}
