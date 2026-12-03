// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

import (
	"context"
	"errors"
	"testing"
	"time"

	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	failurepb "go.temporal.io/api/failure/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// fixStatusClock makes the status snapshot read the returned time instead of
// the wall clock, so an age in a test is exact however long the test runs.
func fixStatusClock(t *testing.T) *time.Time {
	t.Helper()
	now := time.Date(2026, 10, 27, 22, 0, 0, 0, time.UTC)
	prev := statusNow
	statusNow = func() time.Time { return now }
	t.Cleanup(func() { statusNow = prev })
	return &now
}

// The status snapshot carries what each pipeline workflow is waiting on: a
// stager whose stream activity is on its fourteenth attempt with a timeout
// reads Running, and only these fields say it is stalling.
func TestStatusSnapshotCarriesPendingActivities(t *testing.T) {
	withMemStore(t)
	now := fixStatusClock(t)
	ctx := context.Background()
	mod := &Service{cfg: &ModuleConfig{CDCEnabled: true, CDCAllTables: true, CDCSlotName: "slot", CDCPublicationName: "pub"}, tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle)}
	scheduled := timestamppb.New(now.Add(-90 * time.Second))
	fd := fakeDescriber{
		statuses: map[string]enumspb.WorkflowExecutionStatus{
			cdcManagerWorkflowID: enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING,
			cdcStagerWorkflowID:  enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING,
		},
		pending: map[string][]*workflowpb.PendingActivityInfo{
			cdcStagerWorkflowID: {{
				ActivityType:    &commonpb.ActivityType{Name: "cdc_stream"},
				State:           enumspb.PENDING_ACTIVITY_STATE_SCHEDULED,
				Attempt:         14,
				MaximumAttempts: 0,
				LastFailure:     &failurepb.Failure{Message: "dial tcp 10.0.0.1:5432: i/o timeout"},
				ScheduledTime:   scheduled,
			}},
		},
	}
	snap, err := mod.statusSnapshot(ctx, fd)
	if err != nil {
		t.Fatalf("statusSnapshot: %v", err)
	}
	got := snap.PendingActivities[cdcStagerWorkflowID]
	if len(got) != 1 {
		t.Fatalf("stager pending activities = %+v, want one", got)
	}
	pa := got[0]
	if pa.Activity != "cdc_stream" || pa.Attempt != 14 || pa.State != "Scheduled" || pa.LastFailure != "dial tcp 10.0.0.1:5432: i/o timeout" {
		t.Errorf("pending activity = %+v", pa)
	}
	if pa.ScheduledAgoSeconds != 90 {
		t.Errorf("scheduled_ago_seconds = %d, want 90", pa.ScheduledAgoSeconds)
	}
	if pa.LastStartedAgoSeconds != -1 || pa.LastHeartbeatAgoSeconds != -1 {
		t.Errorf("absent timestamps should read -1: started %d, heartbeat %d", pa.LastStartedAgoSeconds, pa.LastHeartbeatAgoSeconds)
	}
	if _, ok := snap.PendingActivities[cdcManagerWorkflowID]; ok {
		t.Errorf("a workflow with nothing pending must have no entry; got %+v", snap.PendingActivities[cdcManagerWorkflowID])
	}
	d, err := toDict(snap)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := d["pending_activities"].(map[string]any)[cdcStagerWorkflowID]; !ok {
		t.Errorf("the dict has no pending_activities for the stager: %v", d["pending_activities"])
	}
}

// The snapshot's manager_running is true only for a manager read as Running.
// It is false as well when Temporal could not answer, so the manager's entry
// in workflows is what tells a state that was not read (Unknown(...)) from a
// manager that does not run (NotFound, or a closed status).
func TestStatusSnapshotTellsUnreadManagerFromStopped(t *testing.T) {
	withMemStore(t)
	ctx := context.Background()
	mod := &Service{cfg: &ModuleConfig{CDCEnabled: true, CDCAllTables: true, CDCSlotName: "slot", CDCPublicationName: "pub"}, tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle)}
	status := func(st enumspb.WorkflowExecutionStatus) fakeDescriber {
		return fakeDescriber{statuses: map[string]enumspb.WorkflowExecutionStatus{cdcManagerWorkflowID: st}}
	}
	for _, tc := range []struct {
		name    string
		fd      fakeDescriber
		state   string
		running bool
	}{
		{"running", status(enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING), "Running", true},
		{"ended", status(enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED), "Completed", false},
		{"never started", fakeDescriber{}, "NotFound", false},
		{"unanswered", fakeDescriber{errs: map[string]error{cdcManagerWorkflowID: errors.New("context deadline exceeded")}}, "Unknown(context deadline exceeded)", false},
	} {
		snap, err := mod.statusSnapshot(ctx, tc.fd)
		if err != nil {
			t.Fatalf("%s: statusSnapshot: %v", tc.name, err)
		}
		if got := snap.Workflows[cdcManagerWorkflowID]; got != tc.state || snap.ManagerRunning != tc.running {
			t.Errorf("%s: manager state %q, manager_running %v; want %q, %v", tc.name, got, snap.ManagerRunning, tc.state, tc.running)
		}
	}
}

// steppingDescriber answers like fakeDescriber and moves the clock forward by
// step on every Describe, as time passes between the snapshot's requests.
type steppingDescriber struct {
	fakeDescriber
	clock *time.Time
	step  time.Duration
}

func (s steppingDescriber) DescribeWorkflowExecution(ctx context.Context, id, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	*s.clock = s.clock.Add(s.step)
	return s.fakeDescriber.DescribeWorkflowExecution(ctx, id, runID)
}

// An activity's ages are measured when its workflow's Describe answers, not
// once before the first request: a heartbeat recorded while the snapshot was
// describing the other workflows still has an age of zero or more.
func TestStatusSnapshotMeasuresAgesAtEachDescribe(t *testing.T) {
	withMemStore(t)
	now := fixStatusClock(t)
	start := *now
	mod := &Service{cfg: &ModuleConfig{CDCEnabled: true, CDCAllTables: true, CDCSlotName: "slot", CDCPublicationName: "pub"}, tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle)}
	// Recorded five seconds after the snapshot began; each Describe takes ten.
	heartbeat := timestamppb.New(start.Add(5 * time.Second))
	pending := []*workflowpb.PendingActivityInfo{{
		ActivityType:      &commonpb.ActivityType{Name: "cdc_stream"},
		State:             enumspb.PENDING_ACTIVITY_STATE_STARTED,
		Attempt:           1,
		LastHeartbeatTime: heartbeat,
	}}
	sd := steppingDescriber{
		fakeDescriber: fakeDescriber{
			statuses: map[string]enumspb.WorkflowExecutionStatus{
				cdcManagerWorkflowID: enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING,
				cdcStagerWorkflowID:  enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING,
				cdcApplierWorkflowID: enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING,
			},
			pending: map[string][]*workflowpb.PendingActivityInfo{
				cdcManagerWorkflowID: pending,
				cdcStagerWorkflowID:  pending,
				cdcApplierWorkflowID: pending,
			},
		},
		clock: now,
		step:  10 * time.Second,
	}
	snap, err := mod.statusSnapshot(context.Background(), sd)
	if err != nil {
		t.Fatalf("statusSnapshot: %v", err)
	}
	if len(snap.PendingActivities) != 3 {
		t.Fatalf("pending activities = %+v, want all three workflows", snap.PendingActivities)
	}
	// The manager, the stager and the applier are described first, at +10 s,
	// +20 s and +30 s: the heartbeat is 5, 15 and 25 seconds old.
	ages := map[int64]bool{}
	for id, list := range snap.PendingActivities {
		if len(list) != 1 {
			t.Fatalf("%s: pending activities = %+v, want one", id, list)
		}
		ages[list[0].LastHeartbeatAgoSeconds] = true
	}
	if len(ages) != 3 || !ages[5] || !ages[15] || !ages[25] {
		t.Errorf("heartbeat ages = %v, want 5, 15 and 25 seconds", ages)
	}
}
