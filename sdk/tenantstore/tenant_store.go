// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package tenantstore provides storage for tenant records.
// Tenants can be datacenters, organizations, or other entity types.
// See docs/multitenancy-onboarding-plan.md for details.
package tenantstore

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// TenantStatus represents the lifecycle status of a tenant.
// Maps to the tenant_status ENUM in PostgreSQL.
type TenantStatus string

const (
	// TenantStatusPending indicates tenant created, awaiting validation.
	TenantStatusPending TenantStatus = "pending"
	// TenantStatusValidating indicates connectivity test in progress.
	TenantStatusValidating TenantStatus = "validating"
	// TenantStatusActive indicates fully operational, workflows available.
	TenantStatusActive TenantStatus = "active"
	// TenantStatusFailed indicates validation failed, needs attention.
	TenantStatusFailed TenantStatus = "failed"
	// TenantStatusSuspended indicates temporarily disabled by admin.
	TenantStatusSuspended TenantStatus = "suspended"

	// TenantStatusConfiguring indicates a tenant created by the onboarding
	// wizard from the General step that does not yet have an active config.
	// Workers and tenant-iteration paths skip configuring tenants by default
	// because their module set is partial and may fail to construct (see
	// onboarding/server.go finalize handler and module_schedule_sync.go).
	TenantStatusConfiguring TenantStatus = "configuring"
	// TenantStatusInProgress indicates tenant initially created, awaiting configuration.
	TenantStatusCreating TenantStatus = "creating"
	// TenantStatusInProgress indicates tenant creation or setup in progress.
	TenantStatusInProgress TenantStatus = "in_progress"
	// TenantStatusRegistered indicates tenant is registered.
	TenantStatusRegistered TenantStatus = "registered"
	// TenantStatusErrorCreate indicates error during tenant creation.
	TenantStatusErrorCreate TenantStatus = "error_create"
	// TenantStatusErrorFatal indicates a fatal error for the tenant.
	TenantStatusErrorFatal TenantStatus = "error_fatal"
	// TenantStatusConnInProgress indicates connection setup in progress.
	TenantStatusConnInProgress TenantStatus = "conn_in_progress"
	// TenantStatusConnConfigured indicates connection is configured.
	TenantStatusConnConfigured TenantStatus = "conn_configured"
	// TenantStatusConnError indicates connection error.
	TenantStatusConnError TenantStatus = "conn_error"
	// TenantStatusActivateReady indicates tenant is ready to be activated.
	TenantStatusActivateReady TenantStatus = "activate_ready"
	// TenantStatusActivated indicates tenant is activated.
	TenantStatusActivated TenantStatus = "activated"
	// TenantStatusUserCancelled indicates operation was cancelled by the user.
	TenantStatusUserCancelled TenantStatus = "user_cancelled"
	// TenantStatusDeleted indicates tenant is deleted/tombstone.
	TenantStatusDeleted TenantStatus = "deleted"
)

// ConfigValidationStatus represents the validation state of a tenant config.
type ConfigValidationStatus string

const (
	// ConfigValidationPending indicates config awaiting validation.
	ConfigValidationPending ConfigValidationStatus = "pending"
	// ConfigValidationValidating indicates validation in progress.
	ConfigValidationValidating ConfigValidationStatus = "validating"
	// ConfigValidationPassed indicates validation succeeded.
	ConfigValidationPassed ConfigValidationStatus = "passed"
	// ConfigValidationValidated indicates a pending config has cleared every
	// eligible smoke test and is eligible to be activated. The onboarding
	// wizard's /finalize endpoint requires the latest config to be in this
	// state. PR 5 owns the runner that sets this status; PR 4 only consumes
	// it in the finalize handler and tests seed it directly via
	// UpdateConfigValidation.
	ConfigValidationValidated ConfigValidationStatus = "validated"
	// ConfigValidationFailed indicates validation failed.
	ConfigValidationFailed ConfigValidationStatus = "failed"
	// ConfigValidationActive indicates config is the current active config.
	ConfigValidationActive ConfigValidationStatus = "active"
	// ConfigValidationDeactivated indicates config was replaced by a newer active config.
	ConfigValidationDeactivated ConfigValidationStatus = "deactivated"
)

// Tenant represents a tenant registered with Remediation Orchestrator.
type Tenant struct {
	UUID                      uuid.UUID    `db:"uuid"`                        // Auto-generated unique identifier
	ID                        *string      `db:"id"`                          // Readable identifier (e.g., "pdx-prod")
	DisplayName               *string      `db:"display_name"`                // Human-readable name shown in UI
	ClusterName               *string      `db:"cluster_name"`                // Cluster name collected during onboarding
	CSP                       *string      `db:"csp"`                         // Optional cloud service provider hint
	ClusterType               *string      `db:"cluster_type"`                // For datacenter type: "slurm" or "kubernetes"
	OnboardingSelectedModules []string     `db:"onboarding_selected_modules"` // Explicit module selections retained while onboarding is incomplete
	Status                    TenantStatus `db:"status"`                      // Lifecycle status
	ActiveConfigID            *int64       `db:"active_config_id"`            // FK to tenant_configs
	CreatedAt                 time.Time    `db:"created_at"`
	UpdatedAt                 time.Time    `db:"updated_at"`
	CreatedBy                 *string      `db:"created_by"` // Email of user who created
	DeletedAt                 *time.Time   `db:"deleted_at"` // Soft delete timestamp (nil = not deleted)
}

// IsDeleted returns true if the tenant has been soft-deleted.
func (t *Tenant) IsDeleted() bool {
	return t.DeletedAt != nil
}

// TenantConfig represents a versioned configuration for a tenant.
type TenantConfig struct {
	ID               int64                  `db:"id"`
	TenantUUID       uuid.UUID              `db:"tenant_uuid"`
	ConfigTOML       string                 `db:"config_toml"` // Full TOML configuration blob
	ConfigSHA        string                 `db:"config_sha"`  // SHA256 hash for deduplication
	Version          int                    `db:"version"`     // Incrementing version number per tenant
	CreatedAt        time.Time              `db:"created_at"`
	CreatedBy        *string                `db:"created_by"`        // Email of user who created this version
	ChangeReason     *string                `db:"change_reason"`     // Optional note explaining the change
	ValidationStatus ConfigValidationStatus `db:"validation_status"` // see ConfigValidation* constants: pending, validating, passed, validated, failed, active, deactivated
	ValidationError  *string                `db:"validation_error"`  // Error message if validation failed
	ValidatedAt      *time.Time             `db:"validated_at"`      // When validation completed
	// ActivationGeneration is the tenant's active_config_generation, read with
	// the config by GetActiveConfig; zero from other reads. It advances each
	// time the tenant's active config changes, including back to an earlier one.
	ActivationGeneration int64 `db:"-"`
}

// TenantStatusChange represents a single status transition for a tenant.
type TenantStatusChange struct {
	ID         int64        `db:"id"`
	TenantUUID uuid.UUID    `db:"tenant_uuid"`
	Status     TenantStatus `db:"status"`
	CreatedAt  time.Time    `db:"created_at"`
	CreatedBy  *string      `db:"created_by"`
}

// TenantFilter specifies optional criteria for listing tenants.
// All fields are optional - nil means "don't filter on this field".
type TenantFilter struct {
	Status           *TenantStatus
	ClusterType      *string
	CreatedBy        *string
	UpdatedAtOrAfter *time.Time
}

// TenantStore provides CRUD operations for tenant records.
type TenantStore interface {
	// Create creates a new tenant and returns the created tenant with DB-generated fields.
	Create(ctx context.Context, tenant *Tenant) (*Tenant, error)

	// GetByUUID retrieves a tenant by UUID (excludes soft-deleted).
	GetByUUID(ctx context.Context, tenantUUID uuid.UUID) (*Tenant, error)

	// GetByID retrieves a tenant by readable ID (excludes soft-deleted).
	GetByID(ctx context.Context, id string) (*Tenant, error)

	// List retrieves tenants matching the filter (excludes soft-deleted).
	// Pass nil or empty filter to retrieve all tenants.
	List(ctx context.Context, filter *TenantFilter) ([]*Tenant, error)

	// Update updates a tenant's basic info (display name, cluster type).
	Update(ctx context.Context, tenant *Tenant) error

	// UpdateIfStatus is the compare-and-swap-on-status variant of Update used
	// by callers that hold a per-status invariant (e.g. the onboarding wizard,
	// which only edits a tenant while it is still in TenantStatusConfiguring).
	// It applies the same field updates as Update but only if the row's
	// current status matches expectedStatus, in a single SQL statement so the
	// status check + write are atomic. Returns ErrTenantStatusChanged if the
	// status no longer matches and ErrTenantNotFound if the tenant is missing
	// or soft-deleted.
	UpdateIfStatus(ctx context.Context, tenant *Tenant, expectedStatus TenantStatus) error

	// UpdateStatus updates the status of a tenant.
	UpdateStatus(ctx context.Context, tenantUUID uuid.UUID, status TenantStatus) error

	// Delete soft-deletes a tenant by setting deleted_at timestamp.
	Delete(ctx context.Context, tenantUUID uuid.UUID) error

	// DeleteIfStatus is the compare-and-swap-on-status variant of Delete.
	// It soft-deletes the tenant only if its current status matches
	// expectedStatus, atomically. Returns ErrTenantStatusChanged if the
	// status no longer matches and ErrTenantNotFound if the tenant is missing
	// or already soft-deleted.
	DeleteIfStatus(ctx context.Context, tenantUUID uuid.UUID, expectedStatus TenantStatus) error

	// CreateConfig creates a new config version for a tenant.
	CreateConfig(ctx context.Context, tenantUUID uuid.UUID, configTOML, createdBy string, changeReason *string) (*TenantConfig, error)

	// CreateConfigIfStatus creates a new config version only while the tenant
	// remains in expectedStatus. The status check and config write are atomic.
	CreateConfigIfStatus(ctx context.Context, tenantUUID uuid.UUID, configTOML, createdBy string, changeReason *string, expectedStatus TenantStatus) (*TenantConfig, error)

	// GetActiveConfig retrieves the currently active config for a tenant.
	GetActiveConfig(ctx context.Context, tenantUUID uuid.UUID) (*TenantConfig, error)

	// GetConfigByID retrieves one config version for a tenant.
	GetConfigByID(ctx context.Context, tenantUUID uuid.UUID, configID int64) (*TenantConfig, error)

	// ListConfigs retrieves all config versions for a tenant.
	ListConfigs(ctx context.Context, tenantUUID uuid.UUID) ([]*TenantConfig, error)

	// SetActiveConfig sets the active config for a tenant (after validation passes).
	SetActiveConfig(ctx context.Context, tenantUUID uuid.UUID, configID int64) error

	// FinalizeLatestConfig atomically activates the latest finalizable config of
	// a configuring tenant.
	FinalizeLatestConfig(ctx context.Context, tenantUUID uuid.UUID) (*TenantConfig, error)

	// UpdateConfigValidation updates the validation status of a config.
	UpdateConfigValidation(ctx context.Context, configID int64, status ConfigValidationStatus, errorMsg *string) error

	// ListStatusHistory retrieves the status change history for a tenant, newest first.
	ListStatusHistory(ctx context.Context, tenantUUID uuid.UUID) ([]*TenantStatusChange, error)

	// UpsertDefaultTenant creates or updates the default tenant with the given config.
	// Unlike CreateConfig, this replaces the config rather than versioning it.
	// The tenant is created with the given UUID and ID if it doesn't exist.
	UpsertDefaultTenant(ctx context.Context, tenantUUID uuid.UUID, tenantID string, configTOML string) error
}
