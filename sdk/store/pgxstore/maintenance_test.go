// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pgxstore_test

import (
	"context"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
)

func TestBulkDisableWorkflowsForMaintenance_SetsMaintenanceDisabledAt(t *testing.T) {
	s := newTestStore(t)
	ctx := newTestTenantContext(t, s)

	for _, name := range []string{"w1", "w2"} {
		if err := s.UpsertWorkflow(ctx, "s", name, nil); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
		if err := s.SetWorkflowPauseOnMaintenance(ctx, "s", name, true); err != nil {
			t.Fatalf("set pause %s: %v", name, err)
		}
	}

	affected, err := s.BulkDisableWorkflowsForMaintenance(ctx)
	if err != nil {
		t.Fatalf("BulkDisable: %v", err)
	}
	if len(affected) != 2 {
		t.Fatalf("expected 2 affected, got %d", len(affected))
	}

	rows, err := s.GetPauseOnMaintenanceWorkflows(ctx)
	if err != nil {
		t.Fatalf("GetPauseOnMaintenanceWorkflows: %v", err)
	}
	for _, wf := range rows {
		if wf.MaintenanceDisabledAt == nil {
			t.Errorf("%s/%s: expected MaintenanceDisabledAt to be set", wf.ScriptName, wf.WorkflowName)
		}
		if wf.DisabledAt == nil {
			t.Errorf("%s/%s: expected DisabledAt to be set", wf.ScriptName, wf.WorkflowName)
		}
	}
}

func TestBulkDisableWorkflowsForMaintenance_PreservesExistingDisabledAt(t *testing.T) {
	s := newTestStore(t)
	ctx := newTestTenantContext(t, s)

	if err := s.UpsertWorkflow(ctx, "s", "w-manual", nil); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := s.SetWorkflowPauseOnMaintenance(ctx, "s", "w-manual", true); err != nil {
		t.Fatalf("set pause: %v", err)
	}
	if err := s.DisableWorkflow(ctx, "s", "w-manual"); err != nil {
		t.Fatalf("disable: %v", err)
	}

	// Capture disabled_at before bulk disable.
	rowsBefore, beforeErr := s.GetPauseOnMaintenanceWorkflows(ctx)
	if beforeErr != nil {
		t.Fatalf("GetPauseOnMaintenanceWorkflows before: %v", beforeErr)
	}
	if len(rowsBefore) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rowsBefore))
	}
	disabledAtBefore := rowsBefore[0].DisabledAt

	if _, err := s.BulkDisableWorkflowsForMaintenance(ctx); err != nil {
		t.Fatalf("BulkDisable: %v", err)
	}

	rowsAfter, err := s.GetPauseOnMaintenanceWorkflows(ctx)
	if err != nil {
		t.Fatalf("GetPauseOnMaintenanceWorkflows after: %v", err)
	}
	if len(rowsAfter) != 1 {
		t.Fatalf("expected 1 row after, got %d", len(rowsAfter))
	}
	wf := rowsAfter[0]
	if wf.MaintenanceDisabledAt == nil {
		t.Error("expected MaintenanceDisabledAt to be set after BulkDisable")
	}
	if wf.DisabledAt == nil || !wf.DisabledAt.Equal(*disabledAtBefore) {
		t.Errorf("expected DisabledAt to be preserved: before=%v after=%v", disabledAtBefore, wf.DisabledAt)
	}
}

func TestBulkEnableWorkflowsForMaintenance_ClearsMaintenanceDisabledAt(t *testing.T) {
	s := newTestStore(t)
	ctx := newTestTenantContext(t, s)

	for _, name := range []string{"w1", "w2"} {
		if err := s.UpsertWorkflow(ctx, "s", name, nil); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
		if err := s.SetWorkflowPauseOnMaintenance(ctx, "s", name, true); err != nil {
			t.Fatalf("set pause %s: %v", name, err)
		}
	}
	if _, err := s.BulkDisableWorkflowsForMaintenance(ctx); err != nil {
		t.Fatalf("BulkDisable: %v", err)
	}
	affected, err := s.BulkEnableWorkflowsForMaintenance(ctx)
	if err != nil {
		t.Fatalf("BulkEnable: %v", err)
	}
	if len(affected) != 2 {
		t.Fatalf("expected 2 re-enabled, got %d", len(affected))
	}

	rows, err := s.GetPauseOnMaintenanceWorkflows(ctx)
	if err != nil {
		t.Fatalf("GetPauseOnMaintenanceWorkflows: %v", err)
	}
	for _, wf := range rows {
		if wf.MaintenanceDisabledAt != nil {
			t.Errorf("%s/%s: expected MaintenanceDisabledAt to be cleared", wf.ScriptName, wf.WorkflowName)
		}
		if wf.DisabledAt != nil {
			t.Errorf("%s/%s: expected DisabledAt to be cleared", wf.ScriptName, wf.WorkflowName)
		}
	}
}

func TestBulkDisableWorkflowsForMaintenance_TenantIsolation(t *testing.T) {
	s := newTestStore(t)
	ctxA := newTestTenantContext(t, s)
	ctxB := newTestTenantContext(t, s)

	for _, name := range []string{"w1", "w2"} {
		if err := s.UpsertWorkflow(ctxA, "s", name, nil); err != nil {
			t.Fatalf("upsert A/%s: %v", name, err)
		}
		if err := s.SetWorkflowPauseOnMaintenance(ctxA, "s", name, true); err != nil {
			t.Fatalf("set pause A/%s: %v", name, err)
		}
		if err := s.UpsertWorkflow(ctxB, "s", name, nil); err != nil {
			t.Fatalf("upsert B/%s: %v", name, err)
		}
		if err := s.SetWorkflowPauseOnMaintenance(ctxB, "s", name, true); err != nil {
			t.Fatalf("set pause B/%s: %v", name, err)
		}
	}

	// Disable only tenant A.
	affected, err := s.BulkDisableWorkflowsForMaintenance(ctxA)
	if err != nil {
		t.Fatalf("BulkDisable A: %v", err)
	}
	if len(affected) != 2 {
		t.Fatalf("expected 2 affected for tenant A, got %d", len(affected))
	}

	// Tenant B workflows must be unaffected.
	rowsB, err := s.GetPauseOnMaintenanceWorkflows(ctxB)
	if err != nil {
		t.Fatalf("GetPauseOnMaintenanceWorkflows B: %v", err)
	}
	for _, wf := range rowsB {
		if wf.MaintenanceDisabledAt != nil {
			t.Errorf("B/%s: should not be maintenance-disabled", wf.WorkflowName)
		}
	}
}

// NOW() is fixed within a transaction, so a manual disable and a pause in the
// same transaction must still leave the disable operator-owned, in either order.
func TestMaintenancePauseKeepsManualDisableInSameTransaction(t *testing.T) {
	s := newTestStore(t)
	ctx := newTestTenantContext(t, s)
	if _, err := s.AddNewScript(ctx, "s", "version one", store.DefaultUser); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"w-before", "w-after"} {
		if err := s.UpsertWorkflow(ctx, "s", name, nil); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
		if err := s.SetWorkflowPauseOnMaintenance(ctx, "s", name, true); err != nil {
			t.Fatalf("set pause %s: %v", name, err)
		}
	}
	if err := s.RunInTransaction(ctx, func(txCtx context.Context) error {
		if err := s.DisableWorkflow(txCtx, "s", "w-before"); err != nil {
			return err
		}
		if _, err := s.BulkDisableWorkflowsForMaintenance(txCtx); err != nil {
			return err
		}
		return s.DisableWorkflow(txCtx, "s", "w-after")
	}); err != nil {
		t.Fatalf("transaction: %v", err)
	}

	affected, err := s.BulkEnableWorkflowsForMaintenance(ctx)
	if err != nil {
		t.Fatalf("BulkEnable: %v", err)
	}
	if len(affected) != 0 {
		t.Fatalf("resumed %v, want none", affected)
	}
	for _, name := range []string{"w-before", "w-after"} {
		wf, err := s.GetWorkflow(ctx, "s", name)
		if err != nil {
			t.Fatalf("get %s: %v", name, err)
		}
		if wf.DisabledAt == nil || wf.MaintenanceDisabledAt != nil {
			t.Errorf("%s should stay manually disabled after resume: %+v", name, wf)
		}
	}
}
