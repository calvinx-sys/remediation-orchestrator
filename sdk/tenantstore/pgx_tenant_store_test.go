// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tenantstore

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
)

type featureFlagRow struct {
	FlagValue   bool   `db:"flag_value"`
	UpdatedBy   string `db:"updated_by"`
	IsSystem    bool   `db:"is_system"`
	Description string `db:"description"`
}

func TestTenantStore(t *testing.T) {
	pg := dbtest.NewTestPostgres(t)
	t.Cleanup(func() {
		pg.Close()
	})

	pool, err := pgxpool.New(t.Context(), pg.ConnectionURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	store := NewPgxTenantStore(pool)

	t.Run("Create", func(t *testing.T) {
		t.Run("creates tenant with pending status", func(t *testing.T) {
			id := "test-create-tenant"
			displayName := "Test Tenant"
			clusterName := "test-cluster"
			csp := "on-prem"
			clusterType := "slurm"
			createdBy := "user@example.com"

			tenant := &Tenant{
				ID:          &id,
				DisplayName: &displayName,
				ClusterName: &clusterName,
				CSP:         &csp,
				ClusterType: &clusterType,
				Status:      TenantStatusPending,
				CreatedBy:   &createdBy,
			}

			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			got, err := store.GetByUUID(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}

			if got.Status != TenantStatusPending {
				t.Errorf("got Status %q, want %q", got.Status, TenantStatusPending)
			}
			if got.ID == nil || *got.ID != id {
				t.Errorf("got ID %v, want %q", got.ID, id)
			}
			if got.DisplayName == nil || *got.DisplayName != displayName {
				t.Errorf("got DisplayName %v, want %q", got.DisplayName, displayName)
			}
			if got.ClusterName == nil || *got.ClusterName != "test-cluster" {
				t.Errorf("got ClusterName %v, want %q", got.ClusterName, "test-cluster")
			}
			if got.CSP == nil || *got.CSP != "on-prem" {
				t.Errorf("got CSP %v, want %q", got.CSP, "on-prem")
			}

			rows, err := pool.Query(t.Context(), `
				SELECT flag_value, updated_by, is_system, description
				FROM boolean_feature_flags
				WHERE tenant_uuid = @tenant_uuid
				  AND flag_name = 'maintenance_mode'
				  AND deleted_at IS NULL`,
				pgx.NamedArgs{"tenant_uuid": created.UUID},
			)
			if err != nil {
				t.Fatalf("query maintenance_mode feature flag: %v", err)
			}
			flag, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[featureFlagRow])
			if err != nil {
				t.Fatalf("get maintenance_mode feature flag: %v", err)
			}
			if flag.FlagValue {
				t.Error("maintenance_mode should be disabled by default")
			}
			if flag.UpdatedBy != "system" {
				t.Errorf("got updated_by %q, want %q", flag.UpdatedBy, "system")
			}
			if !flag.IsSystem {
				t.Error("maintenance_mode should be a system flag")
			}
			if flag.Description != "Pauses SSH commands on all nodes in the system." {
				t.Errorf("got description %q", flag.Description)
			}
		})

		t.Run("creates tenant with minimal fields", func(t *testing.T) {
			tenant := &Tenant{
				Status: TenantStatusPending,
			}

			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			got, err := store.GetByUUID(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}

			if got.ID != nil {
				t.Error("ID should be nil")
			}
			if got.DisplayName != nil {
				t.Error("DisplayName should be nil")
			}
		})

		t.Run("reuses ID only after soft delete", func(t *testing.T) {
			tenantID := "reusable-tenant-id"
			original, err := store.Create(t.Context(), &Tenant{
				ID:     &tenantID,
				Status: TenantStatusPending,
			})
			if err != nil {
				t.Fatal(err)
			}

			_, err = store.Create(t.Context(), &Tenant{
				ID:     &tenantID,
				Status: TenantStatusPending,
			})
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "23505" || pgErr.ConstraintName != "idx_tenants_id" {
				t.Fatalf("active duplicate error = %v, want idx_tenants_id unique violation", err)
			}

			if err = store.Delete(t.Context(), original.UUID); err != nil {
				t.Fatal(err)
			}
			replacement, err := store.Create(t.Context(), &Tenant{
				ID:     &tenantID,
				Status: TenantStatusPending,
			})
			if err != nil {
				t.Fatalf("reuse ID after soft delete: %v", err)
			}
			if replacement.UUID == original.UUID {
				t.Fatal("replacement tenant reused the deleted tenant UUID")
			}

			got, err := store.GetByID(t.Context(), tenantID)
			if err != nil {
				t.Fatal(err)
			}
			if got.UUID != replacement.UUID {
				t.Fatalf("GetByID UUID = %s, want replacement %s", got.UUID, replacement.UUID)
			}

			var rowCount int
			if err = pool.QueryRow(t.Context(),
				`SELECT count(*) FROM tenants WHERE id = @id`,
				pgx.NamedArgs{"id": tenantID},
			).Scan(&rowCount); err != nil {
				t.Fatal(err)
			}
			if rowCount != 2 {
				t.Fatalf("tenant rows with reused ID = %d, want 2", rowCount)
			}
		})
	})

	t.Run("GetByUUID", func(t *testing.T) {
		t.Run("existing tenant", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusPending}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			got, err := store.GetByUUID(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}

			if got.UUID != created.UUID {
				t.Errorf("got UUID %q, want %q", got.UUID, created.UUID)
			}
		})

		t.Run("non-existent tenant", func(t *testing.T) {
			_, err := store.GetByUUID(t.Context(), [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16})
			if !errors.Is(err, ErrTenantNotFound) {
				t.Errorf("got error %v, want ErrTenantNotFound", err)
			}
		})

		t.Run("soft-deleted tenant", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusPending}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}
			err = store.Delete(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}

			_, err = store.GetByUUID(t.Context(), created.UUID)
			if !errors.Is(err, ErrTenantNotFound) {
				t.Errorf("got error %v, want ErrTenantNotFound", err)
			}
		})
	})

	t.Run("GetByID", func(t *testing.T) {
		t.Run("existing tenant", func(t *testing.T) {
			tenantID := "get-by-id-test"
			tenant := &Tenant{
				ID:     &tenantID,
				Status: TenantStatusPending,
			}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			got, err := store.GetByID(t.Context(), tenantID)
			if err != nil {
				t.Fatal(err)
			}

			if got.UUID != created.UUID {
				t.Errorf("got UUID %q, want %q", got.UUID, created.UUID)
			}
		})

		t.Run("non-existent ID", func(t *testing.T) {
			_, err := store.GetByID(t.Context(), "non-existent-id")
			if !errors.Is(err, ErrTenantNotFound) {
				t.Errorf("got error %v, want ErrTenantNotFound", err)
			}
		})
	})

	t.Run("List", func(t *testing.T) {
		t.Run("list all tenants", func(t *testing.T) {
			for i := 0; i < 3; i++ {
				tenant := &Tenant{Status: TenantStatusPending}
				_, err := store.Create(t.Context(), tenant)
				if err != nil {
					t.Fatal(err)
				}
			}

			got, err := store.List(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}

			if len(got) < 3 {
				t.Errorf("got %d tenants, want at least 3", len(got))
			}
		})

		t.Run("filter by status", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusValidating}
			_, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			status := TenantStatusValidating
			got, err := store.List(t.Context(), &TenantFilter{Status: &status})
			if err != nil {
				t.Fatal(err)
			}

			for _, tenant := range got {
				if tenant.Status != TenantStatusValidating {
					t.Errorf("got status %q, want %q", tenant.Status, TenantStatusValidating)
				}
			}
		})

		t.Run("filter by updated time", func(t *testing.T) {
			recentStatus := TenantStatusSuspended
			recent, err := store.Create(t.Context(), &Tenant{Status: recentStatus})
			if err != nil {
				t.Fatal(err)
			}
			stale, err := store.Create(t.Context(), &Tenant{Status: recentStatus})
			if err != nil {
				t.Fatal(err)
			}
			_, err = pool.Exec(t.Context(),
				`UPDATE tenants SET updated_at = @updated_at WHERE uuid = @uuid`,
				pgx.NamedArgs{"updated_at": time.Now().Add(-8 * 24 * time.Hour), "uuid": stale.UUID})
			if err != nil {
				t.Fatal(err)
			}

			updatedAtOrAfter := time.Now().Add(-7 * 24 * time.Hour)
			got, err := store.List(t.Context(), &TenantFilter{
				Status:           &recentStatus,
				UpdatedAtOrAfter: &updatedAtOrAfter,
			})
			if err != nil {
				t.Fatal(err)
			}

			for _, tenant := range got {
				if tenant.UUID == stale.UUID {
					t.Errorf("List() included stale tenant %s", stale.UUID)
				}
			}
			if !slices.ContainsFunc(got, func(tenant *Tenant) bool { return tenant.UUID == recent.UUID }) {
				t.Errorf("List() omitted recent tenant %s", recent.UUID)
			}
		})

		t.Run("filter by cluster type", func(t *testing.T) {
			clusterType := "kubernetes-filter-test"
			tenant := &Tenant{
				Status:      TenantStatusPending,
				ClusterType: &clusterType,
			}
			_, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			got, err := store.List(t.Context(), &TenantFilter{ClusterType: &clusterType})
			if err != nil {
				t.Fatal(err)
			}

			if len(got) == 0 {
				t.Error("expected at least one tenant with cluster type")
			}
			for _, tenant := range got {
				if tenant.ClusterType == nil || *tenant.ClusterType != clusterType {
					t.Errorf("got cluster type %v, want %q", tenant.ClusterType, clusterType)
				}
			}
		})

		t.Run("excludes soft-deleted", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusPending}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}
			err = store.Delete(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}

			got, err := store.List(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}

			for _, tenant := range got {
				if tenant.UUID == created.UUID {
					t.Error("deleted tenant should not be in list")
				}
			}
		})
	})

	t.Run("Update", func(t *testing.T) {
		t.Run("update tenant fields", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusPending}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			newID := "updated-id"
			newDisplayName := "Updated Name"
			newClusterName := "updated-cluster"
			newCSP := "aws"
			newClusterType := "kubernetes"

			created.ID = &newID
			created.DisplayName = &newDisplayName
			created.ClusterName = &newClusterName
			created.CSP = &newCSP
			created.ClusterType = &newClusterType

			err = store.Update(t.Context(), created)
			if err != nil {
				t.Fatal(err)
			}

			got, err := store.GetByUUID(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}

			if got.ID == nil || *got.ID != newID {
				t.Errorf("got ID %v, want %q", got.ID, newID)
			}
			if got.DisplayName == nil || *got.DisplayName != newDisplayName {
				t.Errorf("got DisplayName %v, want %q", got.DisplayName, newDisplayName)
			}
			if got.ClusterName == nil || *got.ClusterName != newClusterName {
				t.Errorf("got ClusterName %v, want %q", got.ClusterName, newClusterName)
			}
			if got.CSP == nil || *got.CSP != newCSP {
				t.Errorf("got CSP %v, want %q", got.CSP, newCSP)
			}
			if got.ClusterType == nil || *got.ClusterType != newClusterType {
				t.Errorf("got ClusterType %v, want %q", got.ClusterType, newClusterType)
			}
		})
	})

	t.Run("UpdateStatus", func(t *testing.T) {
		t.Run("update status through lifecycle", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusPending}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			transitions := []TenantStatus{
				TenantStatusValidating,
				TenantStatusActive,
			}

			actorCtx := identity.WithIdentity(t.Context(), identity.ForUser("operator@example.com", ""))
			for _, newStatus := range transitions {
				err = store.UpdateStatus(actorCtx, created.UUID, newStatus)
				if err != nil {
					t.Fatalf("failed to transition to %s: %v", newStatus, err)
				}

				got, getErr := store.GetByUUID(t.Context(), created.UUID)
				if getErr != nil {
					t.Fatal(getErr)
				}
				if got.Status != newStatus {
					t.Errorf("got Status %q, want %q", got.Status, newStatus)
				}
			}

			history, err := store.ListStatusHistory(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if len(history) == 0 {
				t.Fatal("status history is empty")
			}
			if history[0].CreatedBy == nil || *history[0].CreatedBy != "operator@example.com" {
				t.Fatalf("latest status actor = %v, want operator@example.com", history[0].CreatedBy)
			}
		})

		t.Run("update to failed status", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusValidating}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			err = store.UpdateStatus(t.Context(), created.UUID, TenantStatusFailed)
			if err != nil {
				t.Fatal(err)
			}

			got, err := store.GetByUUID(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != TenantStatusFailed {
				t.Errorf("got Status %q, want %q", got.Status, TenantStatusFailed)
			}
		})
	})

	t.Run("Delete", func(t *testing.T) {
		t.Run("soft delete tenant", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusPending}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			err = store.Delete(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}

			_, err = store.GetByUUID(t.Context(), created.UUID)
			if !errors.Is(err, ErrTenantNotFound) {
				t.Errorf("got error %v, want ErrTenantNotFound after delete", err)
			}
		})

		t.Run("double delete fails", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusPending}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			err = store.Delete(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}

			err = store.Delete(t.Context(), created.UUID)
			if !errors.Is(err, ErrTenantNotFound) {
				t.Errorf("got error %v, want ErrTenantNotFound for double delete", err)
			}
		})
	})

	// UpdateIfStatus / DeleteIfStatus are the atomic compare-and-swap-on-status
	// variants the onboarding wizard uses to keep its lifecycle invariants
	// race-free against concurrent /finalize transitions. The tests below
	// exercise the three observable outcomes of each: success, status-mismatch
	// (caller's expected status no longer holds), and missing tenant.
	t.Run("UpdateIfStatus", func(t *testing.T) {
		t.Run("applies update when status matches", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusConfiguring}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			newDisplayName := "Renamed"
			created.DisplayName = &newDisplayName
			err = store.UpdateIfStatus(t.Context(), created, TenantStatusConfiguring)
			if err != nil {
				t.Fatalf("UpdateIfStatus: %v", err)
			}

			got, err := store.GetByUUID(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if got.DisplayName == nil || *got.DisplayName != newDisplayName {
				t.Errorf("got DisplayName %v, want %q", got.DisplayName, newDisplayName)
			}
		})

		t.Run("returns ErrTenantStatusChanged when status no longer matches", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusConfiguring}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			// Simulate the concurrent /finalize transition: status flips to
			// active out from under the caller that thought it was still
			// 'configuring'. The atomic SQL must refuse to write.
			if statusErr := store.UpdateStatus(t.Context(), created.UUID, TenantStatusActive); statusErr != nil {
				t.Fatal(statusErr)
			}

			renamed := "Should Not Apply"
			created.DisplayName = &renamed
			err = store.UpdateIfStatus(t.Context(), created, TenantStatusConfiguring)
			if !errors.Is(err, ErrTenantStatusChanged) {
				t.Fatalf("got error %v, want ErrTenantStatusChanged", err)
			}

			got, err := store.GetByUUID(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if got.DisplayName != nil && *got.DisplayName == renamed {
				t.Error("UpdateIfStatus mutated DisplayName despite status mismatch")
			}
		})

		t.Run("returns ErrTenantNotFound when tenant is missing", func(t *testing.T) {
			ghost := &Tenant{UUID: uuid.New(), Status: TenantStatusConfiguring}
			err := store.UpdateIfStatus(t.Context(), ghost, TenantStatusConfiguring)
			if !errors.Is(err, ErrTenantNotFound) {
				t.Fatalf("got error %v, want ErrTenantNotFound", err)
			}
		})

		t.Run("persists module selections and invalidates stale config", func(t *testing.T) {
			clusterName := "old-cluster"
			csp := "on-prem"
			created, err := store.Create(t.Context(), &Tenant{
				ClusterName: &clusterName,
				CSP:         &csp,
				Status:      TenantStatusConfiguring,
			})
			if err != nil {
				t.Fatal(err)
			}
			config, err := store.CreateConfig(t.Context(), created.UUID, "stale config", "user@example.com", nil)
			if err != nil {
				t.Fatal(err)
			}
			if validationErr := store.UpdateConfigValidation(t.Context(), config.ID, ConfigValidationValidated, nil); validationErr != nil {
				t.Fatal(validationErr)
			}

			newClusterName := "new-cluster"
			created.ClusterName = &newClusterName
			created.OnboardingSelectedModules = []string{"command", "ssh"}
			if updateErr := store.UpdateIfStatus(t.Context(), created, TenantStatusConfiguring); updateErr != nil {
				t.Fatal(updateErr)
			}

			got, err := store.GetByUUID(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.OnboardingSelectedModules, created.OnboardingSelectedModules) {
				t.Errorf("OnboardingSelectedModules = %v, want %v", got.OnboardingSelectedModules, created.OnboardingSelectedModules)
			}
			configs, err := store.ListConfigs(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if configs[0].ValidationStatus != ConfigValidationPending {
				t.Errorf("ValidationStatus = %q, want pending", configs[0].ValidationStatus)
			}
		})
	})

	t.Run("DeleteIfStatus", func(t *testing.T) {
		t.Run("soft-deletes when status matches", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusConfiguring}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			err = store.DeleteIfStatus(t.Context(), created.UUID, TenantStatusConfiguring)
			if err != nil {
				t.Fatalf("DeleteIfStatus: %v", err)
			}

			_, err = store.GetByUUID(t.Context(), created.UUID)
			if !errors.Is(err, ErrTenantNotFound) {
				t.Errorf("got error %v, want ErrTenantNotFound after soft delete", err)
			}
		})

		t.Run("returns ErrTenantStatusChanged when status no longer matches", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusConfiguring}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			if statusErr := store.UpdateStatus(t.Context(), created.UUID, TenantStatusActive); statusErr != nil {
				t.Fatal(statusErr)
			}

			err = store.DeleteIfStatus(t.Context(), created.UUID, TenantStatusConfiguring)
			if !errors.Is(err, ErrTenantStatusChanged) {
				t.Fatalf("got error %v, want ErrTenantStatusChanged", err)
			}

			// Tenant must still be live (not soft-deleted): this is the core
			// invariant the wizard's TOCTOU fix protects.
			got, err := store.GetByUUID(t.Context(), created.UUID)
			if err != nil {
				t.Fatalf("GetByUUID after refused delete: %v", err)
			}
			if got.IsDeleted() {
				t.Error("DeleteIfStatus soft-deleted a tenant whose status had changed")
			}
		})

		t.Run("returns ErrTenantNotFound for already-deleted tenant", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusConfiguring}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}
			if delErr := store.Delete(t.Context(), created.UUID); delErr != nil {
				t.Fatal(delErr)
			}

			err = store.DeleteIfStatus(t.Context(), created.UUID, TenantStatusConfiguring)
			if !errors.Is(err, ErrTenantNotFound) {
				t.Fatalf("got error %v, want ErrTenantNotFound", err)
			}
		})
	})

	t.Run("ConfigManagement", func(t *testing.T) {
		t.Run("create config versions", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusPending}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			config1, err := store.CreateConfig(t.Context(), created.UUID, "config v1", "user@example.com", nil)
			if err != nil {
				t.Fatal(err)
			}
			if config1.Version != 1 {
				t.Errorf("got Version %d, want 1", config1.Version)
			}

			reason := "Updated controller"
			config2, err := store.CreateConfig(t.Context(), created.UUID, "config v2", "user@example.com", &reason)
			if err != nil {
				t.Fatal(err)
			}
			if config2.Version != 2 {
				t.Errorf("got Version %d, want 2", config2.Version)
			}
			if config2.ChangeReason == nil || *config2.ChangeReason != reason {
				t.Errorf("got ChangeReason %v, want %q", config2.ChangeReason, reason)
			}
		})

		t.Run("list configs", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusPending}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			// Create configs with different content (different SHA = new version)
			for i := 0; i < 3; i++ {
				configContent := fmt.Sprintf("config version %d", i+1)
				_, err = store.CreateConfig(t.Context(), created.UUID, configContent, "user@example.com", nil)
				if err != nil {
					t.Fatal(err)
				}
			}

			configs, err := store.ListConfigs(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if len(configs) != 3 {
				t.Errorf("got %d configs, want 3", len(configs))
			}

			// Should be ordered by version DESC
			if configs[0].Version != 3 {
				t.Errorf("first config version should be 3, got %d", configs[0].Version)
			}
		})

		t.Run("set and get active config", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusPending}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			config, err := store.CreateConfig(t.Context(), created.UUID, "active config", "user@example.com", nil)
			if err != nil {
				t.Fatal(err)
			}

			actorCtx := identity.WithIdentity(t.Context(), identity.ForUser("operator@example.com", ""))
			err = store.SetActiveConfig(actorCtx, created.UUID, config.ID)
			if err != nil {
				t.Fatal(err)
			}

			active, err := store.GetActiveConfig(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if active.ID != config.ID {
				t.Errorf("got active config ID %d, want %d", active.ID, config.ID)
			}

			// Should also set status to active
			got, err := store.GetByUUID(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != TenantStatusActive {
				t.Errorf("got status %q, want %q", got.Status, TenantStatusActive)
			}
			history, err := store.ListStatusHistory(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if len(history) == 0 {
				t.Fatal("status history is empty")
			}
			if history[0].CreatedBy == nil || *history[0].CreatedBy != "operator@example.com" {
				t.Fatalf("activation actor = %v, want operator@example.com", history[0].CreatedBy)
			}
		})

		t.Run("rejects active config owned by another tenant", func(t *testing.T) {
			tenant, err := store.Create(t.Context(), &Tenant{Status: TenantStatusPending})
			if err != nil {
				t.Fatal(err)
			}
			configOwner, err := store.Create(t.Context(), &Tenant{Status: TenantStatusPending})
			if err != nil {
				t.Fatal(err)
			}
			config, err := store.CreateConfig(t.Context(), configOwner.UUID, "other tenant config", "user@example.com", nil)
			if err != nil {
				t.Fatal(err)
			}

			err = store.SetActiveConfig(t.Context(), tenant.UUID, config.ID)
			if !errors.Is(err, ErrConfigNotFound) {
				t.Fatalf("SetActiveConfig error = %v, want ErrConfigNotFound", err)
			}
			got, err := store.GetByUUID(t.Context(), tenant.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if got.ActiveConfigID != nil || got.Status != TenantStatusPending {
				t.Fatalf("tenant after rejected activation = %+v, want pending with no active config", got)
			}

			_, err = pool.Exec(t.Context(), `
				UPDATE tenants
				SET active_config_id = @config_id
				WHERE uuid = @tenant_uuid`,
				pgx.NamedArgs{
					"config_id":   config.ID,
					"tenant_uuid": tenant.UUID,
				},
			)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "23503" || pgErr.ConstraintName != "fk_tenants_active_config" {
				t.Fatalf("cross-tenant SQL update error = %v, want fk_tenants_active_config violation", err)
			}
		})

		t.Run("configuring tenant requires latest validated config", func(t *testing.T) {
			created, err := store.Create(t.Context(), &Tenant{Status: TenantStatusConfiguring})
			if err != nil {
				t.Fatal(err)
			}
			config1, err := store.CreateConfig(t.Context(), created.UUID, "config v1", "user@example.com", nil)
			if err != nil {
				t.Fatal(err)
			}
			if validationErr := store.UpdateConfigValidation(t.Context(), config1.ID, ConfigValidationValidated, nil); validationErr != nil {
				t.Fatal(validationErr)
			}
			if _, configErr := store.CreateConfig(t.Context(), created.UUID, "config v2", "user@example.com", nil); configErr != nil {
				t.Fatal(configErr)
			}

			err = store.SetActiveConfig(t.Context(), created.UUID, config1.ID)
			if !errors.Is(err, ErrConfigNotFinalizable) {
				t.Fatalf("SetActiveConfig error = %v, want ErrConfigNotFinalizable", err)
			}
			got, err := store.GetByUUID(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != TenantStatusConfiguring || got.ActiveConfigID != nil {
				t.Errorf("tenant after rejected activation = %+v, want configuring with no active config", got)
			}
		})

		t.Run("get config by ID", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusPending}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			config, err := store.CreateConfig(t.Context(), created.UUID, "pinned config", "user@example.com", nil)
			if err != nil {
				t.Fatal(err)
			}

			got, err := store.GetConfigByID(t.Context(), created.UUID, config.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.ID != config.ID {
				t.Errorf("got config ID %d, want %d", got.ID, config.ID)
			}
			if got.ConfigSHA != config.ConfigSHA {
				t.Errorf("got config SHA %q, want %q", got.ConfigSHA, config.ConfigSHA)
			}

			otherTenant := &Tenant{Status: TenantStatusPending}
			otherCreated, err := store.Create(t.Context(), otherTenant)
			if err != nil {
				t.Fatal(err)
			}
			_, err = store.GetConfigByID(t.Context(), otherCreated.UUID, config.ID)
			if !errors.Is(err, ErrConfigNotFound) {
				t.Fatalf("GetConfigByID() error = %v, want ErrConfigNotFound", err)
			}
		})

		t.Run("set new active config deactivates previous", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusPending}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			config1, err := store.CreateConfig(t.Context(), created.UUID, "config v1", "user@example.com", nil)
			if err != nil {
				t.Fatal(err)
			}
			err = store.SetActiveConfig(t.Context(), created.UUID, config1.ID)
			if err != nil {
				t.Fatal(err)
			}

			active, err := store.GetActiveConfig(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if active.ID != config1.ID {
				t.Errorf("got active config ID %d, want %d", active.ID, config1.ID)
			}
			firstGeneration := active.ActivationGeneration

			config2, err := store.CreateConfig(t.Context(), created.UUID, "config v2", "user@example.com", nil)
			if err != nil {
				t.Fatal(err)
			}
			err = store.SetActiveConfig(t.Context(), created.UUID, config2.ID)
			if err != nil {
				t.Fatal(err)
			}

			active, err = store.GetActiveConfig(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if active.ID != config2.ID {
				t.Errorf("got active config ID %d, want %d", active.ID, config2.ID)
			}
			if active.ID == config1.ID {
				t.Errorf("previous config (ID %d) should no longer be active", config1.ID)
			}

			// Verify the tenant's active_config_id points only to the new config
			got, err := store.GetByUUID(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if got.ActiveConfigID == nil || *got.ActiveConfigID != config2.ID {
				t.Errorf("tenant active_config_id = %v, want %d", got.ActiveConfigID, config2.ID)
			}

			// Only a change of active config advances the activation
			// generation, so reactivating config1 differs from its first activation.
			if err := store.SetActiveConfig(t.Context(), created.UUID, config2.ID); err != nil {
				t.Fatal(err)
			}
			if err := store.SetActiveConfig(t.Context(), created.UUID, config1.ID); err != nil {
				t.Fatal(err)
			}
			reactivated, err := store.GetActiveConfig(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if active.ActivationGeneration != firstGeneration+1 || reactivated.ActivationGeneration != firstGeneration+2 {
				t.Errorf("activation generations = %d, %d, %d; want consecutive", firstGeneration, active.ActivationGeneration, reactivated.ActivationGeneration)
			}
		})

		t.Run("update config validation", func(t *testing.T) {
			tenant := &Tenant{Status: TenantStatusPending}
			created, err := store.Create(t.Context(), tenant)
			if err != nil {
				t.Fatal(err)
			}

			config, err := store.CreateConfig(t.Context(), created.UUID, "config", "user@example.com", nil)
			if err != nil {
				t.Fatal(err)
			}

			// Update to passed
			err = store.UpdateConfigValidation(t.Context(), config.ID, ConfigValidationPassed, nil)
			if err != nil {
				t.Fatal(err)
			}

			configs, err := store.ListConfigs(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if configs[0].ValidationStatus != ConfigValidationPassed {
				t.Errorf("got ValidationStatus %q, want %q", configs[0].ValidationStatus, ConfigValidationPassed)
			}

			// Update to failed with error
			errMsg := "Connection refused"
			err = store.UpdateConfigValidation(t.Context(), config.ID, ConfigValidationFailed, &errMsg)
			if err != nil {
				t.Fatal(err)
			}

			configs, err = store.ListConfigs(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if configs[0].ValidationStatus != ConfigValidationFailed {
				t.Errorf("got ValidationStatus %q, want %q", configs[0].ValidationStatus, ConfigValidationFailed)
			}
			if configs[0].ValidationError == nil || *configs[0].ValidationError != errMsg {
				t.Errorf("got ValidationError %v, want %q", configs[0].ValidationError, errMsg)
			}
		})

		t.Run("conditional config creation requires matching tenant status", func(t *testing.T) {
			created, err := store.Create(t.Context(), &Tenant{Status: TenantStatusConfiguring})
			if err != nil {
				t.Fatal(err)
			}
			if err = store.UpdateStatus(t.Context(), created.UUID, TenantStatusActive); err != nil {
				t.Fatal(err)
			}

			_, err = store.CreateConfigIfStatus(t.Context(), created.UUID, "config", "user@example.com", nil, TenantStatusConfiguring)
			if !errors.Is(err, ErrTenantStatusChanged) {
				t.Fatalf("CreateConfigIfStatus() error = %v, want ErrTenantStatusChanged", err)
			}
			configs, err := store.ListConfigs(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if len(configs) != 0 {
				t.Errorf("CreateConfigIfStatus created %d configs after status changed, want 0", len(configs))
			}
		})

		t.Run("finalize activates only the latest validated config", func(t *testing.T) {
			created, err := store.Create(t.Context(), &Tenant{Status: TenantStatusConfiguring})
			if err != nil {
				t.Fatal(err)
			}
			first, err := store.CreateConfigIfStatus(t.Context(), created.UUID, "config v1", "user@example.com", nil, TenantStatusConfiguring)
			if err != nil {
				t.Fatal(err)
			}
			if err = store.UpdateConfigValidation(t.Context(), first.ID, ConfigValidationValidated, nil); err != nil {
				t.Fatal(err)
			}
			second, err := store.CreateConfigIfStatus(t.Context(), created.UUID, "config v2", "user@example.com", nil, TenantStatusConfiguring)
			if err != nil {
				t.Fatal(err)
			}

			_, err = store.FinalizeLatestConfig(t.Context(), created.UUID)
			if !errors.Is(err, ErrConfigNotFinalizable) {
				t.Fatalf("FinalizeLatestConfig() error = %v, want ErrConfigNotFinalizable", err)
			}
			tenant, err := store.GetByUUID(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if tenant.Status != TenantStatusConfiguring || tenant.ActiveConfigID != nil {
				t.Fatalf("tenant after refused finalize = %+v, want configuring with no active config", tenant)
			}

			if err = store.UpdateConfigValidation(t.Context(), second.ID, ConfigValidationValidated, nil); err != nil {
				t.Fatal(err)
			}
			finalized, err := store.FinalizeLatestConfig(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if finalized.ID != second.ID {
				t.Errorf("finalized config ID = %d, want latest ID %d", finalized.ID, second.ID)
			}
		})

		t.Run("simultaneous save and finalize cannot both succeed", func(t *testing.T) {
			created, err := store.Create(t.Context(), &Tenant{Status: TenantStatusConfiguring})
			if err != nil {
				t.Fatal(err)
			}
			first, err := store.CreateConfigIfStatus(t.Context(), created.UUID, "config v1", "user@example.com", nil, TenantStatusConfiguring)
			if err != nil {
				t.Fatal(err)
			}
			if err = store.UpdateConfigValidation(t.Context(), first.ID, ConfigValidationValidated, nil); err != nil {
				t.Fatal(err)
			}

			// Hold the tenant row's lock until PostgreSQL reports both operations
			// waiting on it. A goroutine-level barrier cannot prove either SQL
			// statement has started, so releasing one could still permit serial
			// execution without exercising the lock hand-off.
			barrier, err := pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if _, err = barrier.Exec(t.Context(),
				`SELECT 1 FROM tenants WHERE uuid = @uuid FOR UPDATE`,
				pgx.NamedArgs{"uuid": created.UUID}); err != nil {
				t.Fatal(err)
			}

			var wg sync.WaitGroup
			wg.Add(2)
			var saveErr, finalizeErr error
			go func() {
				defer wg.Done()
				_, saveErr = store.CreateConfigIfStatus(t.Context(), created.UUID, "config v2", "user@example.com", nil, TenantStatusConfiguring)
			}()
			go func() {
				defer wg.Done()
				_, finalizeErr = store.FinalizeLatestConfig(t.Context(), created.UUID)
			}()
			defer func() {
				_ = barrier.Rollback(t.Context())
				wg.Wait()
			}()

			deadline := time.Now().Add(5 * time.Second)
			for {
				var blockedOperations int
				err = pool.QueryRow(t.Context(), `
					SELECT count(DISTINCT locks.pid)
					FROM pg_locks locks
					JOIN pg_stat_activity activity ON activity.pid = locks.pid
					WHERE NOT locks.granted
					  AND activity.datname = current_database()`,
				).Scan(&blockedOperations)
				if err != nil {
					t.Fatal(err)
				}
				// This test owns its embedded PostgreSQL instance, so two waiting
				// backends prove both goroutines reached their tenant-row operation.
				if blockedOperations == 2 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("timed out waiting for 2 blocked operations; got %d", blockedOperations)
				}
			}
			if err = barrier.Rollback(t.Context()); err != nil {
				t.Fatal(err)
			}
			wg.Wait()

			tenant, err := store.GetByUUID(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			configs, err := store.ListConfigs(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}

			switch {
			case finalizeErr == nil:
				if !errors.Is(saveErr, ErrTenantStatusChanged) {
					t.Fatalf("finalize won but save error = %v, want ErrTenantStatusChanged", saveErr)
				}
				if tenant.Status != TenantStatusActive || tenant.ActiveConfigID == nil || *tenant.ActiveConfigID != first.ID {
					t.Fatalf("tenant after finalize win = %+v, want active with config %d", tenant, first.ID)
				}
				if len(configs) != 1 || configs[0].ValidationStatus != ConfigValidationActive {
					t.Fatalf("configs after finalize win = %+v, want only v1 active", configs)
				}
			case saveErr == nil:
				if !errors.Is(finalizeErr, ErrConfigNotFinalizable) {
					t.Fatalf("save won but finalize error = %v, want ErrConfigNotFinalizable", finalizeErr)
				}
				if tenant.Status != TenantStatusConfiguring || tenant.ActiveConfigID != nil {
					t.Fatalf("tenant after save win = %+v, want configuring with no active config", tenant)
				}
				if len(configs) != 2 || configs[0].ValidationStatus != ConfigValidationPending {
					t.Fatalf("configs after save win = %+v, want pending v2 as latest", configs)
				}
			default:
				t.Fatalf("both concurrent operations failed; expected one tenant-lock winner: save error: %v; finalize error: %v", saveErr, finalizeErr)
			}
		})

		t.Run("stale validation write cannot demote an active config", func(t *testing.T) {
			created, err := store.Create(t.Context(), &Tenant{Status: TenantStatusConfiguring})
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := store.CreateConfigIfStatus(t.Context(), created.UUID, "config v1", "user@example.com", nil, TenantStatusConfiguring)
			if err != nil {
				t.Fatal(err)
			}
			if err = store.UpdateConfigValidation(t.Context(), cfg.ID, ConfigValidationValidated, nil); err != nil {
				t.Fatal(err)
			}
			if _, err = store.FinalizeLatestConfig(t.Context(), created.UUID); err != nil {
				t.Fatal(err)
			}

			// A poll's recompute that decided before finalization commits its
			// write afterwards; the settled lifecycle state must win.
			if err = store.UpdateConfigValidation(t.Context(), cfg.ID, ConfigValidationValidated, nil); err != nil {
				t.Fatalf("stale validation write: %v", err)
			}
			active, err := store.GetActiveConfig(t.Context(), created.UUID)
			if err != nil {
				t.Fatal(err)
			}
			if active.ID != cfg.ID || active.ValidationStatus != ConfigValidationActive {
				t.Fatalf("active config after stale validation write = %+v, want config %d still active", active, cfg.ID)
			}

			// A missing config still reports ErrConfigNotFound.
			if err = store.UpdateConfigValidation(t.Context(), cfg.ID+999999, ConfigValidationValidated, nil); !errors.Is(err, ErrConfigNotFound) {
				t.Fatalf("missing config error = %v, want ErrConfigNotFound", err)
			}
		})
	})
}

func TestTenantIsDeleted(t *testing.T) {
	t.Run("not deleted", func(t *testing.T) {
		tenant := &Tenant{DeletedAt: nil}
		if tenant.IsDeleted() {
			t.Error("expected IsDeleted() to return false for nil DeletedAt")
		}
	})

	t.Run("deleted", func(t *testing.T) {
		now := time.Now()
		tenant := &Tenant{DeletedAt: &now}
		if !tenant.IsDeleted() {
			t.Error("expected IsDeleted() to return true for non-nil DeletedAt")
		}
	})
}

func TestUpsertDefaultTenant(t *testing.T) {
	pg := dbtest.NewTestPostgres(t)
	t.Cleanup(func() {
		pg.Close()
	})

	pool, err := pgxpool.New(t.Context(), pg.ConnectionURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	store := NewPgxTenantStore(pool)

	t.Run("creates new default tenant", func(t *testing.T) {
		tenantUUID := [16]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}
		tenantID := "default"
		configTOML := `datacenter = "test-dc"`

		err := store.UpsertDefaultTenant(t.Context(), tenantUUID, tenantID, configTOML)
		if err != nil {
			t.Fatal(err)
		}

		// Verify tenant was created
		tenant, err := store.GetByUUID(t.Context(), tenantUUID)
		if err != nil {
			t.Fatal(err)
		}

		if tenant.ID == nil || *tenant.ID != tenantID {
			t.Errorf("got ID %v, want %q", tenant.ID, tenantID)
		}
		if tenant.Status != TenantStatusActive {
			t.Errorf("got Status %q, want %q", tenant.Status, TenantStatusActive)
		}

		// Verify config was created and set as active
		config, err := store.GetActiveConfig(t.Context(), tenantUUID)
		if err != nil {
			t.Fatal(err)
		}

		if config.ConfigTOML != configTOML {
			t.Errorf("got ConfigTOML %q, want %q", config.ConfigTOML, configTOML)
		}
		if config.Version != 1 {
			t.Errorf("got Version %d, want 1", config.Version)
		}
		if config.ValidationStatus != ConfigValidationPassed {
			t.Errorf("got ValidationStatus %q, want %q", config.ValidationStatus, ConfigValidationPassed)
		}
	})

	t.Run("creates new version for different config", func(t *testing.T) {
		tenantUUID := [16]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2}
		tenantID := "default-2"
		configTOML1 := `datacenter = "dc1"`
		configTOML2 := `datacenter = "dc2"`

		// First upsert
		err := store.UpsertDefaultTenant(t.Context(), tenantUUID, tenantID, configTOML1)
		if err != nil {
			t.Fatal(err)
		}

		// Second upsert with different config (should create new version)
		err = store.UpsertDefaultTenant(t.Context(), tenantUUID, tenantID, configTOML2)
		if err != nil {
			t.Fatal(err)
		}

		// Verify two configs exist (different content = different SHA)
		configs, err := store.ListConfigs(t.Context(), tenantUUID)
		if err != nil {
			t.Fatal(err)
		}
		if len(configs) != 2 {
			t.Errorf("got %d configs, want 2 (different SHA = new version)", len(configs))
		}

		// Verify active config is the new one
		config, err := store.GetActiveConfig(t.Context(), tenantUUID)
		if err != nil {
			t.Fatal(err)
		}
		if config.ConfigTOML != configTOML2 {
			t.Errorf("got ConfigTOML %q, want %q", config.ConfigTOML, configTOML2)
		}
		if config.Version != 2 {
			t.Errorf("got Version %d, want 2", config.Version)
		}
	})

	t.Run("deduplicates identical config by SHA", func(t *testing.T) {
		tenantUUID := [16]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 4}
		tenantID := "default-4"
		configTOML := `datacenter = "same-content"`

		// First upsert
		err := store.UpsertDefaultTenant(t.Context(), tenantUUID, tenantID, configTOML)
		if err != nil {
			t.Fatal(err)
		}
		first, err := store.GetActiveConfig(t.Context(), tenantUUID)
		if err != nil {
			t.Fatal(err)
		}

		// Second upsert with same config (should not create new version)
		err = store.UpsertDefaultTenant(t.Context(), tenantUUID, tenantID, configTOML)
		if err != nil {
			t.Fatal(err)
		}

		// Verify only one config exists (same SHA = deduplicated)
		configs, err := store.ListConfigs(t.Context(), tenantUUID)
		if err != nil {
			t.Fatal(err)
		}
		if len(configs) != 1 {
			t.Errorf("got %d configs, want 1 (same SHA = deduplicated)", len(configs))
		}

		// Verify version is still 1
		config, err := store.GetActiveConfig(t.Context(), tenantUUID)
		if err != nil {
			t.Fatal(err)
		}
		if config.Version != 1 || config.ActivationGeneration != first.ActivationGeneration {
			t.Errorf("got Version %d generation %d, want 1 and %d (no new activation for same SHA)", config.Version, config.ActivationGeneration, first.ActivationGeneration)
		}
	})

	t.Run("updates tenant ID on existing tenant", func(t *testing.T) {
		tenantUUID := [16]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 3}
		tenantID1 := "default-3a"
		tenantID2 := "default-3b"
		configTOML := `datacenter = "test"`

		// First upsert
		err := store.UpsertDefaultTenant(t.Context(), tenantUUID, tenantID1, configTOML)
		if err != nil {
			t.Fatal(err)
		}

		// Second upsert with different ID
		err = store.UpsertDefaultTenant(t.Context(), tenantUUID, tenantID2, configTOML)
		if err != nil {
			t.Fatal(err)
		}

		// Verify ID was updated
		tenant, err := store.GetByUUID(t.Context(), tenantUUID)
		if err != nil {
			t.Fatal(err)
		}
		if tenant.ID == nil || *tenant.ID != tenantID2 {
			t.Errorf("got ID %v, want %q", tenant.ID, tenantID2)
		}
	})

	t.Run("preserves existing config when empty string passed", func(t *testing.T) {
		tenantUUID := [16]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 5}
		tenantID := "default-5"
		originalConfig := `datacenter = "preserve-me"`

		// First upsert with real config
		err := store.UpsertDefaultTenant(t.Context(), tenantUUID, tenantID, originalConfig)
		if err != nil {
			t.Fatal(err)
		}

		// Verify config was created
		config, err := store.GetActiveConfig(t.Context(), tenantUUID)
		if err != nil {
			t.Fatal(err)
		}
		if config.ConfigTOML != originalConfig {
			t.Errorf("got ConfigTOML %q, want %q", config.ConfigTOML, originalConfig)
		}

		// Second upsert with empty string (simulating deleted config file)
		err = store.UpsertDefaultTenant(t.Context(), tenantUUID, tenantID, "")
		if err != nil {
			t.Fatal(err)
		}

		// Verify original config is preserved (not replaced with empty)
		configAfter, err := store.GetActiveConfig(t.Context(), tenantUUID)
		if err != nil {
			t.Fatal(err)
		}
		if configAfter.ConfigTOML != originalConfig {
			t.Errorf("config was replaced! got ConfigTOML %q, want %q", configAfter.ConfigTOML, originalConfig)
		}
		if configAfter.ID != config.ID {
			t.Errorf("config ID changed! got %d, want %d (should be same config)", configAfter.ID, config.ID)
		}

		// Verify no new versions were created
		configs, err := store.ListConfigs(t.Context(), tenantUUID)
		if err != nil {
			t.Fatal(err)
		}
		if len(configs) != 1 {
			t.Errorf("got %d configs, want 1 (empty string should not create new version)", len(configs))
		}
	})
}

func TestDeleteStaleByStatus(t *testing.T) {
	pg := dbtest.NewTestPostgres(t)
	t.Cleanup(func() {
		pg.Close()
	})

	pool, err := pgxpool.New(t.Context(), pg.ConnectionURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	store := NewPgxTenantStore(pool)

	// backdate forces updated_at to age in the past for a tenant.
	backdate := func(u uuid.UUID, age time.Duration) {
		t.Helper()
		if _, execErr := pool.Exec(t.Context(),
			`UPDATE tenants SET updated_at = now() - @age::interval WHERE uuid = @uuid`,
			pgx.NamedArgs{"uuid": u, "age": fmt.Sprintf("%d seconds", int64(age.Seconds()))}); execErr != nil {
			t.Fatal(execErr)
		}
	}

	create := func(status TenantStatus) uuid.UUID {
		t.Helper()
		created, createErr := store.Create(t.Context(), &Tenant{Status: status})
		if createErr != nil {
			t.Fatal(createErr)
		}
		return created.UUID
	}

	addConfig := func(u uuid.UUID, toml string) {
		t.Helper()
		if _, cfgErr := store.CreateConfig(t.Context(), u, toml, "", nil); cfgErr != nil {
			t.Fatal(cfgErr)
		}
	}

	staleConfiguring := create(TenantStatusConfiguring)
	backdate(staleConfiguring, 20*24*time.Hour)

	freshConfiguring := create(TenantStatusConfiguring)
	backdate(freshConfiguring, 2*24*time.Hour)

	staleActive := create(TenantStatusActive)
	backdate(staleActive, 20*24*time.Hour)

	deletedConfiguring := create(TenantStatusConfiguring)
	backdate(deletedConfiguring, 20*24*time.Hour)
	if delErr := store.Delete(t.Context(), deletedConfiguring); delErr != nil {
		t.Fatal(delErr)
	}
	// Delete bumps updated_at, so re-age past the window to confirm soft-deletes stay excluded.
	backdate(deletedConfiguring, 20*24*time.Hour)

	// A stale tenant that then saves wizard progress is kept: CreateConfig
	// bumps the tenant row's updated_at, the clock the reap keys on.
	staleThenSaved := create(TenantStatusConfiguring)
	backdate(staleThenSaved, 20*24*time.Hour)
	addConfig(staleThenSaved, "[modules.noderegistry]")

	// A same-SHA re-save takes CreateConfig's dedup path (no new config row)
	// but is still user activity, so it must also refresh the tenant.
	staleThenSameShaSaved := create(TenantStatusConfiguring)
	addConfig(staleThenSameShaSaved, "[modules.noderegistry]")
	backdate(staleThenSameShaSaved, 20*24*time.Hour)
	addConfig(staleThenSameShaSaved, "[modules.noderegistry]")

	// A stale tenant whose only recent activity is a validation write
	// (smoke-test /run or /poll result) is kept: UpdateConfigValidation also
	// bumps the tenant's updated_at.
	staleThenValidated := create(TenantStatusConfiguring)
	validatedCfg, cfgErr := store.CreateConfig(t.Context(), staleThenValidated, "[modules.noderegistry]", "", nil)
	if cfgErr != nil {
		t.Fatal(cfgErr)
	}
	backdate(staleThenValidated, 20*24*time.Hour)
	if valErr := store.UpdateConfigValidation(t.Context(), validatedCfg.ID, ConfigValidationValidated, nil); valErr != nil {
		t.Fatal(valErr)
	}

	// A tenant whose last save is older than the window is reaped even though
	// it has config rows.
	staleWithOldSave := create(TenantStatusConfiguring)
	addConfig(staleWithOldSave, "[modules.noderegistry]")
	backdate(staleWithOldSave, 20*24*time.Hour)

	deleted, delErr := store.DeleteStaleByStatus(t.Context(), TenantStatusConfiguring, 14*24*time.Hour)
	if delErr != nil {
		t.Fatal(delErr)
	}

	got := map[uuid.UUID]bool{}
	for _, u := range deleted {
		got[u] = true
	}
	if len(got) != 2 || !got[staleConfiguring] || !got[staleWithOldSave] {
		t.Fatalf("got deleted %v, want %v", deleted, []uuid.UUID{staleConfiguring, staleWithOldSave})
	}

	// The reaped tenants are soft-deleted; everything else is still readable.
	for _, u := range []uuid.UUID{staleConfiguring, staleWithOldSave} {
		if _, getErr := store.GetByUUID(t.Context(), u); !errors.Is(getErr, ErrTenantNotFound) {
			t.Errorf("tenant %s: got err %v, want ErrTenantNotFound", u, getErr)
		}
	}
	for _, u := range []uuid.UUID{freshConfiguring, staleActive, staleThenSaved, staleThenSameShaSaved, staleThenValidated} {
		if _, getErr := store.GetByUUID(t.Context(), u); getErr != nil {
			t.Errorf("tenant %s should have been kept: %v", u, getErr)
		}
	}
}
