// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tenantstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/pgxutil"
)

// computeConfigSHA returns the SHA256 hash of the config content.
func computeConfigSHA(configTOML string) string {
	hash := sha256.Sum256([]byte(configTOML))
	return hex.EncodeToString(hash[:])
}

// ErrTenantNotFound is returned when a tenant is not found.
var ErrTenantNotFound = errors.New("tenant not found")

// ErrConfigNotFound is returned when a config is not found.
var ErrConfigNotFound = errors.New("config not found")

// ErrTenantStatusChanged is returned by status-gated mutations when the
// tenant exists but its current status no longer matches the caller's
// expected status. Handlers map it to 409 Conflict so a concurrent finalize
// transition cannot let a stale wizard operation modify an active tenant.
var ErrTenantStatusChanged = errors.New("tenant status changed")

// ErrActiveConfigChanged is returned when a day-2 configuration edit was
// based on a config that is no longer active.
var ErrActiveConfigChanged = errors.New("active configuration changed")

// ErrConfigMetadataMismatch is returned when tenant metadata does not match
// the immutable configuration selected for activation.
var ErrConfigMetadataMismatch = errors.New("tenant metadata does not match configuration")

// ErrConfigNotFinalizable is returned when the latest tenant config has not
// completed validation.
var ErrConfigNotFinalizable = errors.New("configuration is not finalizable")

// Column lists for consistent SELECT statements.
const (
	tenantColumns = `uuid, id, display_name, cluster_name, csp, cluster_type, onboarding_selected_modules, status,
	                 active_config_id, created_at, updated_at, created_by, deleted_at`
	configColumns = `id, tenant_uuid, config_toml, config_sha, version, created_at, created_by,
	                 change_reason, validation_status, validation_error, validated_at`
	statusHistoryColumns = `id, tenant_uuid, status, created_at, created_by`
)

// PgxTenantStore implements TenantStore using PostgreSQL via pgxpool.
type PgxTenantStore struct {
	pool *pgxpool.Pool
}

// NewPgxTenantStore creates a new PgxTenantStore.
func NewPgxTenantStore(pool *pgxpool.Pool) *PgxTenantStore {
	return &PgxTenantStore{pool: pool}
}

// scanTenant scans a single row into a Tenant struct (for QueryRow).
func scanTenant(row pgx.Row) (*Tenant, error) {
	var t Tenant
	err := row.Scan(
		&t.UUID, &t.ID, &t.DisplayName, &t.ClusterName, &t.CSP, &t.ClusterType, &t.OnboardingSelectedModules,
		&t.Status, &t.ActiveConfigID, &t.CreatedAt,
		&t.UpdatedAt, &t.CreatedBy, &t.DeletedAt,
	)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// scanTenantRow scans a row into a Tenant struct (for pgx.CollectRows).
func scanTenantRow(row pgx.CollectableRow) (*Tenant, error) {
	return scanTenant(row)
}

// scanConfig scans a single row into a TenantConfig struct (for QueryRow).
func scanConfig(row pgx.Row) (*TenantConfig, error) {
	var c TenantConfig
	err := row.Scan(
		&c.ID, &c.TenantUUID, &c.ConfigTOML, &c.ConfigSHA, &c.Version,
		&c.CreatedAt, &c.CreatedBy, &c.ChangeReason,
		&c.ValidationStatus, &c.ValidationError, &c.ValidatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// scanConfigRow scans a row into a TenantConfig struct (for pgx.CollectRows).
func scanConfigRow(row pgx.CollectableRow) (*TenantConfig, error) {
	return scanConfig(row)
}

// scanStatusChangeRow scans a row into a TenantStatusChange struct (for pgx.CollectRows).
func scanStatusChangeRow(row pgx.CollectableRow) (*TenantStatusChange, error) {
	var sc TenantStatusChange
	err := row.Scan(&sc.ID, &sc.TenantUUID, &sc.Status, &sc.CreatedAt, &sc.CreatedBy)
	if err != nil {
		return nil, err
	}
	return &sc, nil
}

// Create creates a new tenant and returns the created tenant with DB-generated fields.
func (s *PgxTenantStore) Create(ctx context.Context, tenant *Tenant) (*Tenant, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	row := tx.QueryRow(ctx, `
		INSERT INTO tenants (id, display_name, cluster_name, csp, cluster_type, onboarding_selected_modules, status, created_by)
		VALUES (@id, @display_name, @cluster_name, @csp, @cluster_type,
		        COALESCE(@onboarding_selected_modules, '{}'::text[]), @status, @created_by)
		RETURNING `+tenantColumns,
		pgx.NamedArgs{
			"id":                          tenant.ID,
			"display_name":                tenant.DisplayName,
			"cluster_name":                tenant.ClusterName,
			"csp":                         tenant.CSP,
			"cluster_type":                tenant.ClusterType,
			"onboarding_selected_modules": tenant.OnboardingSelectedModules,
			"status":                      tenant.Status,
			"created_by":                  tenant.CreatedBy,
		},
	)
	created, err := scanTenant(row)
	if err != nil {
		return nil, fmt.Errorf("failed to create tenant: %w", err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO tenant_status_history (tenant_uuid, status, created_by)
		VALUES (@tenant_uuid, @status, @created_by)`,
		pgx.NamedArgs{
			"tenant_uuid": created.UUID,
			"status":      created.Status,
			"created_by":  created.CreatedBy,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("failed to record initial status history: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}
	return created, nil
}

// getTenantByField retrieves a tenant by a specific field (excludes soft-deleted).
func (s *PgxTenantStore) getTenantByField(ctx context.Context, field string, value any) (*Tenant, error) {
	query := fmt.Sprintf(`SELECT %s FROM tenants WHERE %s = @val AND deleted_at IS NULL`, tenantColumns, field)
	row := s.pool.QueryRow(ctx, query, pgx.NamedArgs{"val": value})
	tenant, err := scanTenant(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTenantNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get tenant: %w", err)
	}
	return tenant, nil
}

// GetByUUID retrieves a tenant by UUID (excludes soft-deleted).
func (s *PgxTenantStore) GetByUUID(ctx context.Context, tenantUUID uuid.UUID) (*Tenant, error) {
	return s.getTenantByField(ctx, "uuid", tenantUUID)
}

// GetByID retrieves a tenant by readable ID (excludes soft-deleted).
func (s *PgxTenantStore) GetByID(ctx context.Context, id string) (*Tenant, error) {
	return s.getTenantByField(ctx, "id", id)
}

// List retrieves tenants matching the filter (excludes soft-deleted).
// Pass nil or empty filter to retrieve all tenants.
func (s *PgxTenantStore) List(ctx context.Context, filter *TenantFilter) ([]*Tenant, error) {
	fb := pgxutil.NewFilterBuilder()
	if filter != nil {
		if filter.Status != nil {
			fb.Eq("status", *filter.Status)
		}
		if filter.ClusterType != nil {
			fb.Eq("cluster_type", *filter.ClusterType)
		}
		if filter.CreatedBy != nil {
			fb.Eq("created_by", *filter.CreatedBy)
		}
	}

	conditions, args := fb.Build()
	if filter != nil && filter.UpdatedAtOrAfter != nil {
		conditions += " AND updated_at >= @updated_at_or_after"
		args["updated_at_or_after"] = *filter.UpdatedAtOrAfter
	}
	query := fmt.Sprintf(`SELECT %s FROM tenants WHERE deleted_at IS NULL%s ORDER BY created_at DESC`,
		tenantColumns, conditions)

	rows, err := s.pool.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("failed to list tenants: %w", err)
	}
	return pgx.CollectRows(rows, scanTenantRow)
}

// DeleteStaleByStatus soft-deletes tenants in the given status whose
// updated_at is older than olderThan, returning the deleted UUIDs.
// tenants.updated_at is the single activity clock: every wizard save goes
// through CreateConfig, which bumps it — including a same-SHA re-save that
// produces no new config row. Keeping the staleness predicate on the target
// row (rather than a subquery over tenant_configs) is what makes the reap
// race-free under READ COMMITTED: a concurrent CreateConfig holds the tenant
// row's lock while bumping updated_at, so this UPDATE either sees the fresh
// value in its snapshot or blocks on the lock and re-evaluates the predicate
// against the updated tuple — a subquery on another table would be evaluated
// against the statement's original snapshot and miss a concurrently
// committed config row. Status, staleness, and the soft-delete are one
// atomic statement, so a concurrent /finalize is skipped rather than
// clobbered. The cutoff is computed in Go rather than with now() so the
// comparison is a plain timestamptz predicate and does not depend on pgx
// interval encoding. This is a reaper-only operation and intentionally not
// part of the TenantStore interface; tenantreaper declares its own narrow
// interface.
func (s *PgxTenantStore) DeleteStaleByStatus(ctx context.Context, status TenantStatus, olderThan time.Duration) ([]uuid.UUID, error) {
	cutoff := time.Now().Add(-olderThan)
	rows, err := s.pool.Query(ctx, `
		UPDATE tenants
		SET deleted_at = now(), updated_at = now()
		WHERE deleted_at IS NULL
		  AND status = @status
		  AND updated_at < @cutoff
		RETURNING uuid`,
		pgx.NamedArgs{"status": status, "cutoff": cutoff})
	if err != nil {
		return nil, fmt.Errorf("failed to delete stale tenants: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (uuid.UUID, error) {
		var u uuid.UUID
		scanErr := row.Scan(&u)
		return u, scanErr
	})
}

// Update updates a tenant's basic info.
func (s *PgxTenantStore) Update(ctx context.Context, tenant *Tenant) error {
	result, err := s.pool.Exec(ctx, `
		UPDATE tenants
		SET id = @id,
		    display_name = @display_name,
		    cluster_name = @cluster_name,
		    csp = @csp,
		    cluster_type = @cluster_type,
		    updated_at = now()
		WHERE uuid = @uuid AND deleted_at IS NULL`,
		pgx.NamedArgs{
			"uuid":         tenant.UUID,
			"id":           tenant.ID,
			"display_name": tenant.DisplayName,
			"cluster_name": tenant.ClusterName,
			"csp":          tenant.CSP,
			"cluster_type": tenant.ClusterType,
		},
	)
	if err != nil {
		return fmt.Errorf("failed to update tenant: %w", err)
	}
	if result.RowsAffected() == 0 {
		return ErrTenantNotFound
	}
	return nil
}

// UpdateIfStatus locks the tenant before checking its lifecycle state. When
// config-affecting onboarding fields changed, it also revokes finalizability
// from older configs in the same transaction so a concurrent activation sees
// either the old tenant plus validated config or the new tenant plus pending
// config, never a mixture of both.
func (s *PgxTenantStore) UpdateIfStatus(ctx context.Context, tenant *Tenant, expectedStatus TenantStatus) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin tenant update transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentStatus TenantStatus
	var currentClusterName, currentCSP *string
	var currentSelectedModules []string
	err = tx.QueryRow(ctx, `
		SELECT status, cluster_name, csp, onboarding_selected_modules
		FROM tenants
		WHERE uuid = @uuid AND deleted_at IS NULL
		FOR UPDATE`,
		pgx.NamedArgs{"uuid": tenant.UUID},
	).Scan(&currentStatus, &currentClusterName, &currentCSP, &currentSelectedModules)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrTenantNotFound
	}
	if err != nil {
		return fmt.Errorf("failed to lock tenant for update: %w", err)
	}
	if currentStatus != expectedStatus {
		return ErrTenantStatusChanged
	}

	configChanged := !optionalStringsEqual(currentClusterName, tenant.ClusterName) ||
		!optionalStringsEqual(currentCSP, tenant.CSP) ||
		!slices.Equal(currentSelectedModules, tenant.OnboardingSelectedModules)

	result, err := tx.Exec(ctx, `
		UPDATE tenants
		SET id = @id,
		    display_name = @display_name,
		    cluster_name = @cluster_name,
		    csp = @csp,
		    cluster_type = @cluster_type,
		    onboarding_selected_modules = COALESCE(@onboarding_selected_modules, '{}'::text[]),
		    updated_at = now()
		WHERE uuid = @uuid AND deleted_at IS NULL AND status = @expected_status`,
		pgx.NamedArgs{
			"uuid":                        tenant.UUID,
			"id":                          tenant.ID,
			"display_name":                tenant.DisplayName,
			"cluster_name":                tenant.ClusterName,
			"csp":                         tenant.CSP,
			"cluster_type":                tenant.ClusterType,
			"onboarding_selected_modules": tenant.OnboardingSelectedModules,
			"expected_status":             expectedStatus,
		},
	)
	if err != nil {
		return fmt.Errorf("failed to update tenant: %w", err)
	}
	if result.RowsAffected() == 0 {
		return ErrTenantStatusChanged
	}

	if configChanged {
		_, err = tx.Exec(ctx, `
			UPDATE tenant_configs
			SET validation_status = @pending,
			    validation_error = NULL,
			    validated_at = NULL
			WHERE tenant_uuid = @tenant_uuid
			  AND validation_status IN (@passed, @validated, @active)`,
			pgx.NamedArgs{
				"tenant_uuid": tenant.UUID,
				"pending":     ConfigValidationPending,
				"passed":      ConfigValidationPassed,
				"validated":   ConfigValidationValidated,
				"active":      ConfigValidationActive,
			},
		)
		if err != nil {
			return fmt.Errorf("failed to invalidate tenant configs: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit tenant update: %w", err)
	}
	return nil
}

func optionalStringsEqual(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func auditActorFromContext(ctx context.Context) *string {
	actorID := strings.TrimSpace(identity.FromContext(ctx).ActorID)
	if actorID == "" {
		return nil
	}
	return &actorID
}

// UpdateStatus updates the status of a tenant and records the change in history.
func (s *PgxTenantStore) UpdateStatus(ctx context.Context, tenantUUID uuid.UUID, status TenantStatus) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	result, err := tx.Exec(ctx, `
		UPDATE tenants
		SET status = @status, updated_at = now()
		WHERE uuid = @uuid AND deleted_at IS NULL`,
		pgx.NamedArgs{
			"uuid":   tenantUUID,
			"status": status,
		},
	)
	if err != nil {
		return fmt.Errorf("failed to update tenant status: %w", err)
	}
	if result.RowsAffected() == 0 {
		return ErrTenantNotFound
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO tenant_status_history (tenant_uuid, status, created_by)
		VALUES (@tenant_uuid, @status, @created_by)`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"status":      status,
			"created_by":  auditActorFromContext(ctx),
		},
	)
	if err != nil {
		return fmt.Errorf("failed to record status history: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}

// Delete soft-deletes a tenant by setting the deleted_at timestamp.
func (s *PgxTenantStore) Delete(ctx context.Context, tenantUUID uuid.UUID) error {
	result, err := s.pool.Exec(ctx, `
		UPDATE tenants
		SET deleted_at = now(), updated_at = now()
		WHERE uuid = @uuid AND deleted_at IS NULL`,
		pgx.NamedArgs{"uuid": tenantUUID},
	)
	if err != nil {
		return fmt.Errorf("failed to delete tenant: %w", err)
	}
	if result.RowsAffected() == 0 {
		return ErrTenantNotFound
	}
	return nil
}

// DeleteIfStatus soft-deletes the tenant only when its current status equals
// expectedStatus, atomically. The wizard's Discard / cleanup paths use this
// to guarantee they cannot soft-delete a tenant that a concurrent /finalize
// has already transitioned to active. Disambiguates 404 vs 409 the same way
// UpdateIfStatus does.
func (s *PgxTenantStore) DeleteIfStatus(ctx context.Context, tenantUUID uuid.UUID, expectedStatus TenantStatus) error {
	result, err := s.pool.Exec(ctx, `
		UPDATE tenants
		SET deleted_at = now(), updated_at = now()
		WHERE uuid = @uuid AND deleted_at IS NULL AND status = @expected_status`,
		pgx.NamedArgs{
			"uuid":            tenantUUID,
			"expected_status": expectedStatus,
		},
	)
	if err != nil {
		return fmt.Errorf("failed to delete tenant: %w", err)
	}
	if result.RowsAffected() == 0 {
		if _, getErr := s.GetByUUID(ctx, tenantUUID); errors.Is(getErr, ErrTenantNotFound) {
			return ErrTenantNotFound
		}
		return ErrTenantStatusChanged
	}
	return nil
}

// CreateConfig creates a new config version for a tenant.
// If the latest version has the same SHA (identical content), returns the existing config.
//
// Either way the tenant row's updated_at is bumped first, inside the same
// transaction: updated_at is the single activity clock the reaper's
// DeleteStaleByStatus keys on, and a same-SHA re-save is still user activity
// even though it produces no new config row. Bumping the tenant row up front
// also takes its row lock for the duration of the transaction, so a
// concurrent reap either commits before this save (and the save fails on the
// now-deleted tenant) or blocks on the lock and re-evaluates its staleness
// predicate against the refreshed updated_at.
func (s *PgxTenantStore) CreateConfig(ctx context.Context, tenantUUID uuid.UUID, configTOML, createdBy string, changeReason *string) (*TenantConfig, error) {
	return s.createConfig(ctx, tenantUUID, configTOML, createdBy, changeReason, nil)
}

// CreateConfigIfStatus creates a new config version only if the tenant is
// still in expectedStatus. Locking the tenant row before reading or writing
// config versions serializes the wizard save with finalization.
func (s *PgxTenantStore) CreateConfigIfStatus(ctx context.Context, tenantUUID uuid.UUID, configTOML, createdBy string, changeReason *string, expectedStatus TenantStatus) (*TenantConfig, error) {
	return s.createConfig(ctx, tenantUUID, configTOML, createdBy, changeReason, &expectedStatus)
}

func (s *PgxTenantStore) createConfig(ctx context.Context, tenantUUID uuid.UUID, configTOML, createdBy string, changeReason *string, expectedStatus *TenantStatus) (*TenantConfig, error) {
	configSHA := computeConfigSHA(configTOML)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin config transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	markActivityQuery := `
		UPDATE tenants SET updated_at = now()
		WHERE uuid = @uuid AND deleted_at IS NULL`
	args := pgx.NamedArgs{"uuid": tenantUUID}
	if expectedStatus != nil {
		markActivityQuery += ` AND status = @expected_status`
		args["expected_status"] = *expectedStatus
	}
	touched, err := tx.Exec(ctx, markActivityQuery, args)
	if err != nil {
		return nil, fmt.Errorf("failed to mark tenant activity: %w", err)
	}
	// A missing or soft-deleted tenant (e.g. the reaper won a race with this
	// save) must fail the save rather than silently persist a config row for
	// a tenant that no longer exists.
	if touched.RowsAffected() == 0 {
		if expectedStatus != nil {
			// This read only distinguishes a missing tenant from a lost status
			// precondition. It never authorizes a write, so locking the row cannot
			// improve correctness and would only add contention to finalization.
			var currentStatus TenantStatus
			err = tx.QueryRow(ctx, `
				SELECT status FROM tenants
				WHERE uuid = @uuid AND deleted_at IS NULL`,
				pgx.NamedArgs{"uuid": tenantUUID},
			).Scan(&currentStatus)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrTenantNotFound
			}
			if err != nil {
				return nil, fmt.Errorf("failed to check tenant status: %w", err)
			}
			return nil, ErrTenantStatusChanged
		}
		return nil, ErrTenantNotFound
	}

	// Check if the latest version has the same SHA
	var latestConfig TenantConfig
	err = tx.QueryRow(ctx, `
		SELECT `+configColumns+`
		FROM tenant_configs
		WHERE tenant_uuid = @tenant_uuid
		ORDER BY version DESC
		LIMIT 1`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	).Scan(
		&latestConfig.ID, &latestConfig.TenantUUID, &latestConfig.ConfigTOML, &latestConfig.ConfigSHA,
		&latestConfig.Version, &latestConfig.CreatedAt, &latestConfig.CreatedBy, &latestConfig.ChangeReason,
		&latestConfig.ValidationStatus, &latestConfig.ValidationError, &latestConfig.ValidatedAt,
	)

	// If latest config exists and has same SHA, return it (no new version needed)
	if err == nil && latestConfig.ConfigSHA == configSHA {
		if commitErr := tx.Commit(ctx); commitErr != nil {
			return nil, fmt.Errorf("failed to commit config transaction: %w", commitErr)
		}
		return &latestConfig, nil
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("failed to check latest config: %w", err)
	}

	// Create new version
	row := tx.QueryRow(ctx, `
		INSERT INTO tenant_configs (tenant_uuid, config_toml, config_sha, version, created_by, change_reason, validation_status)
		SELECT @tenant_uuid, @config_toml, @config_sha, COALESCE(MAX(version), 0) + 1, @created_by, @change_reason, 'pending'
		FROM tenant_configs
		WHERE tenant_uuid = @tenant_uuid
		RETURNING `+configColumns,
		pgx.NamedArgs{
			"tenant_uuid":   tenantUUID,
			"config_toml":   configTOML,
			"config_sha":    configSHA,
			"created_by":    createdBy,
			"change_reason": changeReason,
		},
	)
	config, err := scanConfig(row)
	if err != nil {
		return nil, fmt.Errorf("failed to create config: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit config transaction: %w", err)
	}
	return config, nil
}

// GetActiveConfig retrieves the currently active config for a tenant.
// The config's ActivationGeneration comes from the same row read, so it always
// belongs to the returned config's activation.
func (s *PgxTenantStore) GetActiveConfig(ctx context.Context, tenantUUID uuid.UUID) (*TenantConfig, error) {
	var c TenantConfig
	err := s.pool.QueryRow(ctx, `
		SELECT c.id, c.tenant_uuid, c.config_toml, c.config_sha, c.version, c.created_at, c.created_by,
		       c.change_reason, c.validation_status, c.validation_error, c.validated_at,
		       t.active_config_generation
		FROM tenant_configs c
		JOIN tenants t ON t.active_config_id = c.id
		WHERE t.uuid = @uuid AND t.deleted_at IS NULL`,
		pgx.NamedArgs{"uuid": tenantUUID},
	).Scan(
		&c.ID, &c.TenantUUID, &c.ConfigTOML, &c.ConfigSHA, &c.Version,
		&c.CreatedAt, &c.CreatedBy, &c.ChangeReason,
		&c.ValidationStatus, &c.ValidationError, &c.ValidatedAt,
		&c.ActivationGeneration,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrConfigNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get active config: %w", err)
	}
	return &c, nil
}

// GetConfigByID retrieves one config version for a tenant.
func (s *PgxTenantStore) GetConfigByID(ctx context.Context, tenantUUID uuid.UUID, configID int64) (*TenantConfig, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+configColumns+`
		FROM tenant_configs
		WHERE tenant_uuid = @tenant_uuid AND id = @id`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"id":          configID,
		},
	)
	config, err := scanConfig(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrConfigNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get config by ID: %w", err)
	}
	return config, nil
}

// ListConfigs retrieves all config versions for a tenant.
func (s *PgxTenantStore) ListConfigs(ctx context.Context, tenantUUID uuid.UUID) ([]*TenantConfig, error) {
	query := fmt.Sprintf(`SELECT %s FROM tenant_configs WHERE tenant_uuid = @tenant_uuid ORDER BY version DESC`,
		configColumns)
	rows, err := s.pool.Query(ctx, query, pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		return nil, fmt.Errorf("failed to list configs: %w", err)
	}
	return pgx.CollectRows(rows, scanConfigRow)
}

// ListStatusHistory retrieves the status change history for a tenant, newest first.
func (s *PgxTenantStore) ListStatusHistory(ctx context.Context, tenantUUID uuid.UUID) ([]*TenantStatusChange, error) {
	query := fmt.Sprintf(`SELECT %s FROM tenant_status_history WHERE tenant_uuid = @tenant_uuid ORDER BY created_at DESC`,
		statusHistoryColumns)
	rows, err := s.pool.Query(ctx, query, pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		return nil, fmt.Errorf("failed to list status history: %w", err)
	}
	return pgx.CollectRows(rows, scanStatusChangeRow)
}

// SetActiveConfig sets the active config for a tenant. It atomically:
//   - Locks and reads the tenant's current active_config_id
//   - Updates the tenant's active_config_id and status to active
//   - Marks the old config (if any) as deactivated
//   - Marks the new config as active
//   - Records the status transition in tenant_status_history
func (s *PgxTenantStore) SetActiveConfig(ctx context.Context, tenantUUID uuid.UUID, configID int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	// Lock the tenant row and read current state
	var oldConfigID *int64
	var currentStatus TenantStatus
	err = tx.QueryRow(ctx, `
		SELECT active_config_id, status FROM tenants
		WHERE uuid = @uuid AND deleted_at IS NULL
		FOR UPDATE`,
		pgx.NamedArgs{"uuid": tenantUUID},
	).Scan(&oldConfigID, &currentStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrTenantNotFound
	}
	if err != nil {
		return fmt.Errorf("failed to lock tenant: %w", err)
	}

	// Locking through both identifiers gives callers a stable domain error and
	// preserves the tenant boundary even before PostgreSQL evaluates the
	// composite foreign key during the write.
	var selectedValidationStatus ConfigValidationStatus
	err = tx.QueryRow(ctx, `
		SELECT validation_status
		FROM tenant_configs
		WHERE id = @config_id AND tenant_uuid = @tenant_uuid
		FOR UPDATE`,
		pgx.NamedArgs{
			"config_id":   configID,
			"tenant_uuid": tenantUUID,
		},
	).Scan(&selectedValidationStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConfigNotFound
	}
	if err != nil {
		return fmt.Errorf("failed to lock config: %w", err)
	}

	// Already pointing at this config — nothing to do
	if oldConfigID != nil && *oldConfigID == configID {
		return nil
	}

	if currentStatus == TenantStatusConfiguring {
		var latestConfigID int64
		err = tx.QueryRow(ctx, `
			SELECT id
			FROM tenant_configs
			WHERE tenant_uuid = @tenant_uuid
			ORDER BY version DESC
			LIMIT 1
			FOR UPDATE`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID},
		).Scan(&latestConfigID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConfigNotFinalizable
		}
		if err != nil {
			return fmt.Errorf("failed to lock latest config: %w", err)
		}
		if latestConfigID != configID || !isFinalizableConfigStatus(selectedValidationStatus) {
			return ErrConfigNotFinalizable
		}
	}

	if err := activateConfig(ctx, tx, tenantUUID, configID, oldConfigID, currentStatus); err != nil {
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}

// FinalizeLatestConfig atomically selects and activates the latest finalizable
// config while the tenant is still configuring. The tenant lock serializes
// this selection with CreateConfigIfStatus, so finalization cannot activate a
// stale config while a wizard save creates a newer version.
func (s *PgxTenantStore) FinalizeLatestConfig(ctx context.Context, tenantUUID uuid.UUID) (*TenantConfig, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin finalize transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var oldConfigID *int64
	var currentStatus TenantStatus
	err = tx.QueryRow(ctx, `
		SELECT active_config_id, status FROM tenants
		WHERE uuid = @uuid AND deleted_at IS NULL
		FOR UPDATE`,
		pgx.NamedArgs{"uuid": tenantUUID},
	).Scan(&oldConfigID, &currentStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTenantNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to lock tenant for finalize: %w", err)
	}
	if currentStatus != TenantStatusConfiguring {
		return nil, ErrTenantStatusChanged
	}

	latest, err := scanConfig(tx.QueryRow(ctx, `
		SELECT `+configColumns+`
		FROM tenant_configs
		WHERE tenant_uuid = @tenant_uuid
		ORDER BY version DESC
		LIMIT 1
		FOR UPDATE`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrConfigNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get latest config for finalize: %w", err)
	}
	switch latest.ValidationStatus {
	case ConfigValidationValidated, ConfigValidationActive, ConfigValidationPassed:
	default:
		return nil, fmt.Errorf("%w: latest configuration has validation_status=%q; smoke tests must pass before finalize", ErrConfigNotFinalizable, latest.ValidationStatus)
	}

	if err := activateConfig(ctx, tx, tenantUUID, latest.ID, oldConfigID, currentStatus); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit finalize transaction: %w", err)
	}
	latest.ValidationStatus = ConfigValidationActive
	return latest, nil
}

// FinalizeConfigEdit atomically promotes a validated draft created by the
// onboarding wizard and applies the tenant metadata collected by that wizard.
func (s *PgxTenantStore) FinalizeConfigEdit(ctx context.Context, tenant *Tenant, expectedActiveConfigID, configID int64, changeReason *string) (*TenantConfig, error) {
	if tenant == nil {
		return nil, errors.New("tenant is required")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin config edit transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var oldConfigID *int64
	var currentStatus TenantStatus
	err = tx.QueryRow(ctx, `
		SELECT active_config_id, status FROM tenants
		WHERE uuid = @uuid AND deleted_at IS NULL
		FOR UPDATE`,
		pgx.NamedArgs{"uuid": tenant.UUID},
	).Scan(&oldConfigID, &currentStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTenantNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to lock tenant for config edit: %w", err)
	}
	if currentStatus != TenantStatusActive {
		return nil, ErrTenantStatusChanged
	}
	if oldConfigID == nil || *oldConfigID != expectedActiveConfigID {
		return nil, ErrActiveConfigChanged
	}

	latest, err := scanConfig(tx.QueryRow(ctx, `
		SELECT `+configColumns+`
		FROM tenant_configs
		WHERE tenant_uuid = @tenant_uuid
		ORDER BY version DESC
		LIMIT 1
		FOR UPDATE`,
		pgx.NamedArgs{"tenant_uuid": tenant.UUID},
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrConfigNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get latest config for edit: %w", err)
	}
	if latest.ID != configID {
		return nil, ErrActiveConfigChanged
	}
	if !isFinalizableConfigStatus(latest.ValidationStatus) {
		return nil, fmt.Errorf("%w: configuration has validation_status=%q; smoke tests must pass before saving", ErrConfigNotFinalizable, latest.ValidationStatus)
	}
	if metadataErr := validateConfigTenantMetadata(latest.ConfigTOML, tenant); metadataErr != nil {
		return nil, metadataErr
	}
	if latest.ID != expectedActiveConfigID {
		_, err = tx.Exec(ctx, `
			UPDATE tenant_configs
			SET change_reason = @change_reason
			WHERE id = @config_id AND tenant_uuid = @tenant_uuid`,
			pgx.NamedArgs{
				"change_reason": changeReason,
				"config_id":     latest.ID,
				"tenant_uuid":   tenant.UUID,
			},
		)
		if err != nil {
			return nil, fmt.Errorf("failed to update config edit reason: %w", err)
		}
		latest.ChangeReason = changeReason
	}

	_, err = tx.Exec(ctx, `
		UPDATE tenants
		SET id = @id,
		    display_name = @display_name,
		    cluster_name = @cluster_name,
		    csp = @csp,
		    cluster_type = @cluster_type,
		    onboarding_selected_modules = COALESCE(@onboarding_selected_modules, '{}'::text[]),
		    updated_at = now()
		WHERE uuid = @uuid AND deleted_at IS NULL`,
		pgx.NamedArgs{
			"uuid":                        tenant.UUID,
			"id":                          tenant.ID,
			"display_name":                tenant.DisplayName,
			"cluster_name":                tenant.ClusterName,
			"csp":                         tenant.CSP,
			"cluster_type":                tenant.ClusterType,
			"onboarding_selected_modules": tenant.OnboardingSelectedModules,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("failed to update tenant during config edit: %w", err)
	}

	if err := activateConfig(ctx, tx, tenant.UUID, latest.ID, oldConfigID, currentStatus); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit config edit: %w", err)
	}
	latest.ValidationStatus = ConfigValidationActive
	return latest, nil
}

func activateConfig(ctx context.Context, tx pgx.Tx, tenantUUID uuid.UUID, configID int64, oldConfigID *int64, currentStatus TenantStatus) error {
	// Swap the active config and set tenant status to active
	_, err := tx.Exec(ctx, `
		UPDATE tenants
		SET active_config_id = @config_id,
		    status = 'active',
		    updated_at = now()
		WHERE uuid = @uuid`,
		pgx.NamedArgs{
			"uuid":      tenantUUID,
			"config_id": configID,
		},
	)
	if err != nil {
		return fmt.Errorf("failed to update tenant active config: %w", err)
	}

	// Deactivate the old config if one existed
	if oldConfigID != nil && *oldConfigID != configID {
		_, err = tx.Exec(ctx, `
			UPDATE tenant_configs
			SET validation_status = @status
			WHERE id = @id`,
			pgx.NamedArgs{
				"id":     *oldConfigID,
				"status": ConfigValidationDeactivated,
			},
		)
		if err != nil {
			return fmt.Errorf("failed to deactivate old config: %w", err)
		}
	}

	// Mark the new config as active
	_, err = tx.Exec(ctx, `
		UPDATE tenant_configs
		SET validation_status = @status
		WHERE id = @id`,
		pgx.NamedArgs{
			"id":     configID,
			"status": ConfigValidationActive,
		},
	)
	if err != nil {
		return fmt.Errorf("failed to activate new config: %w", err)
	}

	// Only record a status history row when the tenant is actually transitioning to active
	if currentStatus != TenantStatusActive {
		_, err = tx.Exec(ctx, `
			INSERT INTO tenant_status_history (tenant_uuid, status, created_by)
			VALUES (@tenant_uuid, @status, @created_by)`,
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
				"status":      TenantStatusActive,
				"created_by":  auditActorFromContext(ctx),
			},
		)
		if err != nil {
			return fmt.Errorf("failed to record status history: %w", err)
		}
	}

	return nil
}

func isFinalizableConfigStatus(status ConfigValidationStatus) bool {
	switch status {
	case ConfigValidationPassed, ConfigValidationValidated, ConfigValidationActive:
		return true
	default:
		return false
	}
}

// UpdateConfigValidation updates the validation status of a config. The
// owning tenant's updated_at is bumped first, in the same transaction:
// validation writes are wizard activity (smoke-test /run and /poll results),
// and updated_at is the clock the reaper's DeleteStaleByStatus keys on. As in
// CreateConfig, holding the tenant row's lock while writing serializes a
// concurrent reap, whose predicate re-check then sees the fresh value. The
// bump matching zero rows is not an error: the config update below still
// enforces existence via ErrConfigNotFound.
func (s *PgxTenantStore) UpdateConfigValidation(ctx context.Context, configID int64, status ConfigValidationStatus, errorMsg *string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin validation transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err = tx.Exec(ctx, `
		UPDATE tenants SET updated_at = now()
		FROM tenant_configs c
		WHERE c.id = @id AND tenants.uuid = c.tenant_uuid AND tenants.deleted_at IS NULL`,
		pgx.NamedArgs{"id": configID},
	); err != nil {
		return fmt.Errorf("failed to mark tenant activity: %w", err)
	}

	// 'active' and 'deactivated' are lifecycle states owned by activation
	// (FinalizeLatestConfig / SetActiveConfig), not by validation. Guarding
	// them here closes a decide-then-write race: a poll's recompute can read
	// the config as pending, lose the CPU while finalize activates it, and
	// only then issue this write — an unconditional UPDATE would demote the
	// now-active config back to 'validated'. The skipped write is a success,
	// not an error: the validation result is moot once the config's lifecycle
	// has been settled by activation.
	result, err := tx.Exec(ctx, `
		UPDATE tenant_configs
		SET validation_status = @status,
		    validation_error = @error_msg,
		    validated_at = now()
		WHERE id = @id
		  AND validation_status NOT IN ('active', 'deactivated')`,
		pgx.NamedArgs{
			"id":        configID,
			"status":    status,
			"error_msg": errorMsg,
		},
	)
	if err != nil {
		return fmt.Errorf("failed to update config validation: %w", err)
	}
	if result.RowsAffected() == 0 {
		var exists bool
		if err = tx.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM tenant_configs WHERE id = @id)`,
			pgx.NamedArgs{"id": configID},
		).Scan(&exists); err != nil {
			return fmt.Errorf("failed to check config existence: %w", err)
		}
		if !exists {
			return ErrConfigNotFound
		}
	}
	return tx.Commit(ctx)
}

// UpsertDefaultTenant creates or updates the default tenant with the given config.
// If the latest config version has the same SHA (identical content), no new version is created.
// The tenant is created with the given UUID and ID if it doesn't exist.
// This method is safe to call concurrently from multiple pods - it includes an early exit
// check to avoid transaction contention when the tenant is already correctly configured.
func (s *PgxTenantStore) UpsertDefaultTenant(ctx context.Context, tenantUUID uuid.UUID, tenantID string, configTOML string) error {
	// If no config provided, check if tenant already has an active config.
	// This preserves existing config when config file is deleted.
	if configTOML == "" {
		var hasActiveConfig bool
		err := s.pool.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM tenants t
				JOIN tenant_configs c ON t.active_config_id = c.id
				WHERE t.uuid = @uuid
			)`,
			pgx.NamedArgs{"uuid": tenantUUID},
		).Scan(&hasActiveConfig)
		if err == nil && hasActiveConfig {
			// Tenant exists with config, preserve it
			return nil
		}
		// No existing config - continue to create tenant with empty config
	}

	configSHA := computeConfigSHA(configTOML)

	// Fast path: check if tenant already exists with correct config SHA.
	// This avoids transaction contention when multiple pods start simultaneously.
	var activeSHA string
	err := s.pool.QueryRow(ctx, `
		SELECT c.config_sha FROM tenants t
		JOIN tenant_configs c ON t.active_config_id = c.id
		WHERE t.uuid = @uuid AND t.id = @id`,
		pgx.NamedArgs{"uuid": tenantUUID, "id": tenantID},
	).Scan(&activeSHA)
	if err == nil && activeSHA == configSHA {
		// Tenant exists with correct config, nothing to do
		return nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	// Upsert the tenant record
	_, err = tx.Exec(ctx, `
		INSERT INTO tenants (uuid, id, display_name, status, created_by)
		VALUES (@uuid, @id, @display_name, 'active', 'system')
		ON CONFLICT (uuid) DO UPDATE SET
			id = @id,
			display_name = @display_name,
			updated_at = now()`,
		pgx.NamedArgs{
			"uuid":         tenantUUID,
			"id":           tenantID,
			"display_name": "Default Tenant",
		},
	)
	if err != nil {
		return fmt.Errorf("failed to upsert tenant: %w", err)
	}

	// Check if the latest version has the same SHA
	var latestConfigID int64
	var latestSHA string
	err = tx.QueryRow(ctx, `
		SELECT id, config_sha FROM tenant_configs
		WHERE tenant_uuid = @tenant_uuid
		ORDER BY version DESC
		LIMIT 1`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	).Scan(&latestConfigID, &latestSHA)

	var configID int64
	if err == nil && latestSHA == configSHA {
		// Latest config has same SHA, reuse it
		configID = latestConfigID
	} else {
		// Create new config version
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("failed to check latest config: %w", err)
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO tenant_configs (tenant_uuid, config_toml, config_sha, version, created_by, validation_status)
			SELECT @tenant_uuid, @config_toml, @config_sha, COALESCE(MAX(version), 0) + 1, 'system', 'passed'
			FROM tenant_configs
			WHERE tenant_uuid = @tenant_uuid
			RETURNING id`,
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
				"config_toml": configTOML,
				"config_sha":  configSHA,
			},
		).Scan(&configID)
		if err != nil {
			return fmt.Errorf("failed to create config: %w", err)
		}
	}

	// Set the config as active (idempotent - only updates if different)
	_, err = tx.Exec(ctx, `
		UPDATE tenants
		SET active_config_id = @config_id, updated_at = now()
		WHERE uuid = @uuid AND (active_config_id IS NULL OR active_config_id != @config_id)`,
		pgx.NamedArgs{
			"uuid":      tenantUUID,
			"config_id": configID,
		},
	)
	if err != nil {
		return fmt.Errorf("failed to set active config: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}
