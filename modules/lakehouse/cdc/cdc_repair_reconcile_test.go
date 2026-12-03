// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

import (
	"context"
	"errors"
	"strings"
	"testing"

	enumspb "go.temporal.io/api/enums/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// The begin step's slot rule, as a pure function of the observed row and the
// stager's state: a lost slot is dropped whatever holds it; a present, inactive
// slot with no stager running is the unattended remnant and is dropped (kind
// "unattended": only while it stays inactive); a held slot (active, or its
// stager still running) refuses the repair; no slot, no action.
func TestRemnantDecision(t *testing.T) {
	cases := []struct {
		name   string
		obs    slotObs
		stager bool
		drop   bool
		refuse bool
		kind   string
	}{
		{"absent", slotObs{}, false, false, false, ""},
		{"lost, inactive", slotObs{exists: true, walStatus: "lost"}, false, true, false, "lost"},
		{"lost, still attached", slotObs{exists: true, active: true, walStatus: "lost"}, true, true, false, "lost"},
		{"unattended", slotObs{exists: true, walStatus: "reserved"}, false, true, false, "unattended"},
		{"active walsender", slotObs{exists: true, active: true, walStatus: "reserved"}, false, false, true, "attended"},
		{"inactive but the stager runs", slotObs{exists: true, walStatus: "reserved"}, true, false, true, "attended"},
	}
	for _, c := range cases {
		drop, refuse, kind := remnantDecision(c.obs, c.stager)
		if drop != c.drop || refuse != c.refuse || kind != c.kind {
			t.Errorf("%s: remnantDecision = (%v, %v, %q), want (%v, %v, %q)", c.name, drop, refuse, kind, c.drop, c.refuse, c.kind)
		}
	}
}

// A pending repair manifest whose slot is present but lost restarts the begin
// step from the record (the slot cannot stream, nothing below the manifest is
// live); a present, streamable slot is an earlier attempt's finished work.
func TestPendingManifestSlotUsable(t *testing.T) {
	if pendingManifestSlotUsable(slotObs{}) {
		t.Error("an absent slot must not count as usable")
	}
	if pendingManifestSlotUsable(slotObs{exists: true, walStatus: "lost"}) {
		t.Error("a lost slot must not count as usable: the run goes back to stopped and begins again")
	}
	for _, st := range []string{"reserved", "extended", "unreserved", ""} {
		if !pendingManifestSlotUsable(slotObs{exists: true, walStatus: st}) {
			t.Errorf("a present slot with wal_status %q must count as usable", st)
		}
	}
}

// The stager's state decides only for a present slot that is neither lost nor
// held by a walsender; only there does an unreadable state fail the attempt.
func TestRemnantRestsOnStager(t *testing.T) {
	for _, tc := range []struct {
		name string
		obs  slotObs
		want bool
	}{
		{"absent", slotObs{}, false},
		{"lost, inactive", slotObs{exists: true, walStatus: "lost"}, false},
		{"lost, still attached", slotObs{exists: true, active: true, walStatus: "lost"}, false},
		{"active walsender", slotObs{exists: true, active: true, walStatus: "reserved"}, false},
		{"present and inactive", slotObs{exists: true, walStatus: "reserved"}, true},
		{"present and inactive, extended", slotObs{exists: true, walStatus: "extended"}, true},
	} {
		if got := remnantRestsOnStager(tc.obs); got != tc.want {
			t.Errorf("%s: remnantRestsOnStager = %v, want %v", tc.name, got, tc.want)
		}
		// Where it does not rest on the stager, the decision is the same for
		// either stager state.
		if !tc.want {
			d1, r1, k1 := remnantDecision(tc.obs, false)
			d2, r2, k2 := remnantDecision(tc.obs, true)
			if d1 != d2 || r1 != r2 || k1 != k2 {
				t.Errorf("%s: the decision changes with the stager's state", tc.name)
			}
		}
	}
}

// The forced drop of a lost slot is fenced by wal_status: both statements
// match the slot only while it is lost, and the row read after the drop tells
// a dropped slot from one that replaced it (kept, attempts end) and from one
// that is still lost (tried again).
func TestLostDropOutcome(t *testing.T) {
	for _, sql := range []string{terminateLostSlotSQL, dropLostSlotSQL} {
		if !strings.Contains(sql, "slot_name=$1") || !strings.Contains(sql, "wal_status='lost'") {
			t.Errorf("statement is not fenced to the named slot while it is lost: %s", sql)
		}
	}
	for _, tc := range []struct {
		name     string
		after    slotObs
		gone     bool
		replaced bool
	}{
		{"gone", slotObs{}, true, false},
		{"still lost", slotObs{exists: true, walStatus: "lost"}, false, false},
		{"still lost, walsender attached", slotObs{exists: true, active: true, walStatus: "lost"}, false, false},
		{"replaced, a walsender streams", slotObs{exists: true, active: true, walStatus: "reserved"}, false, true},
		{"replaced, nothing attached yet", slotObs{exists: true, walStatus: "reserved"}, false, true},
	} {
		if gone, replaced := lostDropOutcome(tc.after); gone != tc.gone || replaced != tc.replaced {
			t.Errorf("%s: lostDropOutcome = (%v, %v), want (%v, %v)", tc.name, gone, replaced, tc.gone, tc.replaced)
		}
	}
}

// A slot row that could not be read refuses the repair, non-retryably and
// with the cause: the repair workflow ends such a begin step without its
// cleanup, which would drop a slot the begin step never judged.
func TestSlotUnreadRefusal(t *testing.T) {
	err := slotUnreadRefusal("slot", errors.New("check slot: connection reset"))
	if !cdcRepairRefused(err) {
		t.Fatalf("an unread slot must be a refusal, got %v", err)
	}
	for _, want := range []string{`slot "slot"`, "connection reset", "changed nothing"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal lacks %q: %v", want, err)
		}
	}
}

// The begin activity's read of the stager's state fails closed: only an
// execution Temporal does not know, or one that ended, is "not running". A
// Describe that failed, a missing client and a workflow id that cannot be
// resolved are errors.
func TestRepairStagerRunningFailsClosed(t *testing.T) {
	ctx := context.Background()
	mod := &Service{tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle)}
	statuses := func(st enumspb.WorkflowExecutionStatus) fakeDescriber {
		return fakeDescriber{statuses: map[string]enumspb.WorkflowExecutionStatus{cdcStagerWorkflowID: st}}
	}
	for _, tc := range []struct {
		name      string
		describer workflowDescriber
		want      bool
	}{
		{"running", statuses(enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING), true},
		{"ended", statuses(enumspb.WORKFLOW_EXECUTION_STATUS_CANCELED), false},
		{"never started", fakeDescriber{}, false},
	} {
		if got, err := mod.repairStagerRunning(ctx, tc.describer); err != nil || got != tc.want {
			t.Errorf("%s: running=%v err=%v, want %v", tc.name, got, err, tc.want)
		}
	}
	unanswered := fakeDescriber{errs: map[string]error{cdcStagerWorkflowID: errors.New("temporal unavailable")}}
	if got, err := mod.repairStagerRunning(ctx, unanswered); err == nil || got || !strings.Contains(err.Error(), "temporal unavailable") {
		t.Errorf("a failed Describe: running=%v err=%v, want the error", got, err)
	}
	if got, err := mod.repairStagerRunning(ctx, nil); err == nil || got {
		t.Errorf("no client: running=%v err=%v, want an error", got, err)
	}
	// Multitenant without a tenant in the context: the id cannot be resolved.
	multi := &Service{tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti)}
	if got, err := multi.repairStagerRunning(ctx, statuses(enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING)); err == nil || got || !strings.Contains(err.Error(), "resolve the cdc-stager workflow id") {
		t.Errorf("unresolvable id: running=%v err=%v, want the resolution error", got, err)
	}
}
