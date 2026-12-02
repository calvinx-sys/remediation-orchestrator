// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// ErrSystemFlagNotDeletable is returned when attempting to delete a system feature flag.
var ErrSystemFlagNotDeletable = errors.New("system feature flags cannot be deleted")

// ErrTrafficPolicyConflict marks a traffic update that no longer targets a
// valid stable or active script version.
var ErrTrafficPolicyConflict = errors.New("script traffic policy conflict")

// FeatureFlag represents a feature flag with its metadata
type FeatureFlag struct {
	ID          uuid.UUID  `db:"id"`
	TenantUUID  uuid.UUID  `db:"tenant_uuid"`
	FlagName    string     `db:"flag_name"`
	FlagValue   bool       `db:"flag_value"`
	UpdatedBy   string     `db:"updated_by"`
	UpdatedAt   time.Time  `db:"updated_at"`
	DeletedAt   *time.Time `db:"deleted_at"`
	DeletedBy   *string    `db:"deleted_by"`
	IsSystem    bool       `db:"is_system"`
	Description string     `db:"description"`
}

// FeatureFlagsWithDetailsArgs is the arguments for the GetAllFeatureFlagsWithDetails method
type FeatureFlagsWithDetailsArgs struct {
	PageSize int
	Page     int

	ExactFlagNameFilter    string
	PartialFlagNameFilter  string
	PartialUpdatedByFilter string
	IsSystem               *bool
}

// FeatureFlagsWithDetailsResult is the result of the GetAllFeatureFlagsWithDetails method
type FeatureFlagsWithDetailsResult struct {
	Flags []*FeatureFlag
	Total int
}

// DependencyHealth represents a dependency health record for UI display
type DependencyHealth struct {
	DependencyName       string    `db:"dependency_name"`
	ClusterID            string    `db:"cluster_id"`
	IsDown               bool      `db:"is_down"`
	ConsecutiveFailures  int       `db:"consecutive_failures"`
	ConsecutiveSuccesses int       `db:"consecutive_successes"`
	LastChangedAt        time.Time `db:"last_changed_at"`
}

// CircuitBreakerState represents the state of a circuit breaker
type CircuitBreakerState string

const (
	CircuitBreakerStateClosed  CircuitBreakerState = "CLOSED"
	CircuitBreakerStateTripped CircuitBreakerState = "TRIPPED"
)

// Entrypoint contains the minimum information needed to load an entrypoint.
type Entrypoint struct {
	Name   string
	Type   scriptrt.EntrypointType
	Script *scriptrt.Script
}

// WorkflowKey identifies a workflow by script and workflow name.
type WorkflowKey struct {
	ScriptName   string `json:"script_name"`
	WorkflowName string `json:"workflow_name"`
}

// MaintenanceWorkflowRow holds the fields needed by the maintenance status endpoint.
type MaintenanceWorkflowRow struct {
	ScriptName            string
	WorkflowName          string
	DisabledAt            *time.Time
	MaintenanceDisabledAt *time.Time
}

// Workflow represents a workflow function that can be executed
type Workflow struct {
	ScriptName   string
	WorkflowName string
	// DisabledAt records when an operator or a maintenance pause disabled the
	// workflow. Use IsDisabled to check for either hold and MaintenanceOwnsDisable
	// to determine whether resuming maintenance releases it.
	DisabledAt *time.Time
	// MaintenanceDisabledAt fences the workflow during a maintenance pause. See
	// MaintenanceOwnsDisable for which of the two holds the workflow disabled.
	MaintenanceDisabledAt   *time.Time
	CircuitBreakerThreshold *int
	CircuitBreakerInterval  *time.Duration
	CircuitBreakerAutoReset bool
	MaxConcurrency          *int
	PauseOnMaintenance      bool
	CreatedAt               time.Time
	UpdatedAt               time.Time
}

// IsDisabled reports whether new launches of the workflow are blocked, by an
// operator disable or by a maintenance pause.
func (w *Workflow) IsDisabled() bool {
	return w.DisabledAt != nil || w.MaintenanceDisabledAt != nil
}

// MaintenanceOwnsDisable reports whether a maintenance pause, rather than an
// operator, holds a workflow disabled, so that resume re-enables it. A pause
// that disables a workflow sets both times to the same value. A fence without
// disabled_at comes from an individual enable that raced an earlier pause
// before enable checked the fence; only the pause holds that workflow.
func MaintenanceOwnsDisable(disabledAt, maintenanceDisabledAt *time.Time) bool {
	return maintenanceDisabledAt != nil && (disabledAt == nil || disabledAt.Equal(*maintenanceDisabledAt))
}

// WorkflowRegistration contains the script-owned workflow configuration.
type WorkflowRegistration struct {
	WorkflowName   string
	MaxConcurrency int
}

// ScriptDeletionWorkflow lets the confirmation dialog name each registration and show whether it is already disabled.
type ScriptDeletionWorkflow struct {
	WorkflowName string `json:"workflow_name"`
	Disabled     bool   `json:"disabled"`
}

// ScriptDeletionSummary gives the confirmation dialog the registrations affected by removing a script from the bundle.
type ScriptDeletionSummary struct {
	Workflows []ScriptDeletionWorkflow `json:"workflows"`
}

// WorkflowRun represents a single execution of a script workflow
type WorkflowRun struct {
	ID                      int64           `db:"id"`
	TenantUUID              uuid.UUID       `db:"tenant_uuid"`
	WorkflowID              string          `db:"workflow_id"`
	RunID                   string          `db:"run_id"`
	PreviousRunID           *string         `db:"previous_run_id"`
	ScriptID                *uuid.UUID      `db:"script_id"`
	ScriptName              string          `db:"script_name"`
	ScriptSHA256            string          `db:"script_sha256"`
	WorkflowName            *string         `db:"workflow_name"`
	ExecutionMetadata       json.RawMessage `db:"execution_metadata"`
	StartedAt               time.Time       `db:"started_at"`
	CompletedAt             *time.Time      `db:"completed_at"`
	Status                  string          `db:"status"`
	IndexedByVersion        int             `db:"indexed_by_version"`
	ScriptWorkflowIndexedAt time.Time       `db:"script_workflow_indexed_at"`
	LastAnalyzedAt          *time.Time      `db:"last_analyzed_at"`
	IndexingError           *string         `db:"indexing_error"`
	IndexingRetries         int             `db:"indexing_retries"`
	SkipIndexing            bool            `db:"skip_indexing"`
	HistoryLength           int64           `db:"history_length"`
	CreatedAt               time.Time       `db:"created_at"`
	UpdatedAt               time.Time       `db:"updated_at"`
	CreatedBy               *string         `db:"created_by"`
}

// These getters let *WorkflowRun satisfy indexer.IndexedRun without forcing the
// store package to import indexer.
func (r *WorkflowRun) GetLastAnalyzedAt() *time.Time { return r.LastAnalyzedAt }
func (r *WorkflowRun) GetIndexingError() *string     { return r.IndexingError }
func (r *WorkflowRun) GetIndexingRetries() int       { return r.IndexingRetries }
func (r *WorkflowRun) GetStatus() string             { return r.Status }
func (r *WorkflowRun) GetCompletedAt() *time.Time    { return r.CompletedAt }
func (r *WorkflowRun) GetIndexedByVersion() int      { return r.IndexedByVersion }

// ScriptWrite contains a single script version write request for atomic persistence.
type ScriptWrite struct {
	ScriptName              string
	ScriptContents          string
	DependencyEdges         []scriptrt.DependencyEdge
	LatestTrafficPercentage *int // nil means no green deployment should be created
}

// REPLSession represents a row in the repl_sessions table.
type REPLSession struct {
	ID           int64
	TenantUUID   uuid.UUID
	WorkflowID   string
	RunID        string
	UserID       string
	ClusterID    string
	DatacenterID string
	SessionName  *string
	StartedAt    time.Time
	CompletedAt  *time.Time
	Status       string
}

var ErrRowNotFound = errors.New("row not found")

// ErrMaintenancePaused means a maintenance pause holds the workflow, so it can
// only be released by resuming maintenance.
var ErrMaintenancePaused = errors.New("workflow is paused for maintenance")

// ErrScriptsManaged means a legacy writer targeted release-managed scripts.
var ErrScriptsManaged = errors.New("scripts are managed by an active release")

// DefaultUser is used when no user information is available
const DefaultUser = "unknown-user"

// Store is an interface for Remediation Orchestrator workflow/script management storage
// TODO[ian]: this interface should be split into several and defined at point of use.
type Store interface {
	// Scripts
	GetScript(ctx context.Context, id uuid.UUID) (*scriptrt.Script, error)
	// GetAllScripts returns all the scripts ordered by their CreatedAt field
	GetAllScripts(ctx context.Context, scriptName string) ([]*scriptrt.Script, error)
	GetLatestVersionOfScript(ctx context.Context, name string) (*scriptrt.Script, error)
	GetAllScriptNames(ctx context.Context) ([]string, error)
	AddNewScript(ctx context.Context, scriptName, scriptContents string, createdBy string) (*scriptrt.Script, error)
	WriteScriptsAtomically(ctx context.Context, writes []ScriptWrite, createdBy string) ([]*scriptrt.Script, error)
	ArchiveScriptsByName(ctx context.Context, name string, archivedBy string) error
	GetScriptDeletionSummary(ctx context.Context, name string) (*ScriptDeletionSummary, error)
	InsertScriptDependencies(ctx context.Context, scriptID uuid.UUID, edges []scriptrt.DependencyEdge, createdBy string) error
	GetScriptDependencies(ctx context.Context, scriptID uuid.UUID) ([]scriptrt.DependencyEdge, error)
	GetRecentWorkflowDistribution(ctx context.Context, scriptName string, stableID, latestID uuid.UUID, lookbackCount int) (stableCount, latestCount int, err error)
	GetActiveWorkflowCountForScript(ctx context.Context, scriptID uuid.UUID) (int, error)
	UpdateScriptTags(ctx context.Context, scriptID uuid.UUID, tags []string) error

	// Entrypoints (triggers that can start workflows)
	AddOrUpdateEntrypoint(ctx context.Context, e *scriptrt.Entrypoint) error
	GetLatestEntrypoints(ctx context.Context, et scriptrt.EntrypointType) ([]*scriptrt.Entrypoint, error)
	GetEntrypoints(ctx context.Context, et scriptrt.EntrypointType) ([]*Entrypoint, error)
	GetAllEntrypoints(ctx context.Context) ([]*Entrypoint, error)
	GetEntrypointsByScriptID(ctx context.Context, scriptID uuid.UUID, et scriptrt.EntrypointType) ([]*Entrypoint, error)

	// Workflows (starlark functions set up w/ register_workflow)
	UpsertWorkflow(
		ctx context.Context,
		scriptName, workflowName string,
		maxConcurrency *int,
	) error
	SyncWorkflowsForScript(ctx context.Context, scriptID uuid.UUID, workflows []WorkflowRegistration) error

	EnableWorkflow(ctx context.Context, scriptName, workflowName string) error
	DisableWorkflow(ctx context.Context, scriptName, workflowName string) error
	// SetWorkflowPauseOnMaintenance sets whether later pauses include the
	// workflow. It does not change an active pause's fence on the workflow.
	SetWorkflowPauseOnMaintenance(ctx context.Context, scriptName, workflowName string, pause bool) error
	BulkDisableWorkflowsForMaintenance(ctx context.Context) ([]WorkflowKey, error)
	// BulkEnableWorkflowsForMaintenance lifts every fence of the tenant,
	// whatever the workflow's current pause_on_maintenance setting.
	BulkEnableWorkflowsForMaintenance(ctx context.Context) ([]WorkflowKey, error)
	// GetPauseOnMaintenanceWorkflows returns the workflows set to pause on
	// maintenance and any workflow an active pause still fences.
	GetPauseOnMaintenanceWorkflows(ctx context.Context) ([]MaintenanceWorkflowRow, error)
	GetWorkflows(ctx context.Context) ([]*Workflow, error)
	GetWorkflow(ctx context.Context, scriptName, workflowName string) (*Workflow, error)

	// Circuit Breakers (integral to workflows themsevles)
	// CheckIncrementAndTripCircuitBreaker reports wasTripped, the breaker state it read under its lock, so callers can
	// tell whether this call tripped the breaker or auto-reset it.
	CheckIncrementAndTripCircuitBreaker(ctx context.Context, scriptName, workflowName string) (shouldReject, wasTripped bool, err error)
	ResetCircuitBreaker(ctx context.Context, scriptName, workflowName string) error
	GetCircuitBreakerInfo(ctx context.Context, scriptName, workflowName string) (*CircuitBreakerInfo, error)
	GetAllCircuitBreakers(ctx context.Context) ([]CircuitBreakerInfo, error)

	// Circuit Breaker Configuration Management
	UpdateCircuitBreakerConfig(ctx context.Context, scriptName, workflowName string, threshold *int, interval *time.Duration, autoReset bool) error
	RemoveCircuitBreakerConfig(ctx context.Context, scriptName, workflowName string) error

	// Dependency Health (per dependency and cluster)
	// Extended status: sets is_down and consecutive counters atomically.
	SetDependencyStatus(ctx context.Context, dependencyName, clusterID string, isDown bool, failures int, successes int) error
	// Reads is_down and consecutive counters.
	GetDependencyStatus(ctx context.Context, dependencyName, clusterID string) (isDown bool, failures int, successes int, err error)
	// ListDependencyHealth returns all dependency health records for UI display.
	ListDependencyHealth(ctx context.Context) ([]DependencyHealth, error)

	GetFeatureFlag(ctx context.Context, flagName string) (bool, error)
	FeatureFlagExists(ctx context.Context, flagName string) (bool, error)
	GetAllFeatureFlags(ctx context.Context) (map[string]bool, error)
	GetAllFeatureFlagsWithDetails(ctx context.Context, args *FeatureFlagsWithDetailsArgs) (*FeatureFlagsWithDetailsResult, error)
	SetFeatureFlag(ctx context.Context, flagName string, enabled bool) error
	SetFeatureFlagWithUser(ctx context.Context, flagName string, enabled bool, updatedBy string) (*FeatureFlag, bool, error)
	DeleteFeatureFlag(ctx context.Context, flagName string, deletedBy string) error

	InsertWorkflowRun(ctx context.Context, workflowID, runID string, scriptName string, executionMetadata json.RawMessage, startedAt time.Time, previousRunID *string, skipIndexing bool) (int64, error)
	InsertTemporalWorkflowRun(ctx context.Context, workflowID, runID, workflowType string, startedAt time.Time, parentWorkflowID, parentRunID *string) error
	UpdateWorkflowRunScriptID(ctx context.Context, workflowID, runID string, scriptID uuid.UUID) error
	UpdateSkippedWorkflowRunCompletedAt(ctx context.Context, workflowID, runID string, completedAt time.Time) error
	GetWorkflowRun(ctx context.Context, workflowID, runID string) (*WorkflowRun, error)
	GetRunningWorkflowRuns(ctx context.Context) ([]WorkflowRun, error)

	// REPL Sessions
	InsertREPLSession(ctx context.Context, workflowID, runID, userID, clusterID, datacenterID, sessionName string, startedAt time.Time) (int64, error)
	UpdateREPLSessionStatus(ctx context.Context, workflowID, runID, status string, completedAt *time.Time) error
	ListREPLSessions(ctx context.Context, userID string) ([]*REPLSession, error)
	GetREPLSessionName(ctx context.Context, workflowID string) (*string, error)
	UpdateREPLSessionName(ctx context.Context, workflowID, sessionName string) error

	// Blue-Green Deployment Methods
	GetScriptVersionConfig(ctx context.Context, scriptID uuid.UUID) (*ScriptVersionConfig, error)
	GetStableAndLatestVersions(ctx context.Context, scriptName string) (stable *ScriptVersionInfo, latest *ScriptVersionInfo, err error)
	UpdateVersionTrafficPercentage(ctx context.Context, scriptID uuid.UUID, designation ScriptVersionDesignation, percentage int, updatedBy string) error
	ClearStableDesignation(ctx context.Context, scriptName string, updatedBy string) error

	// RunInTransaction executes the given function within a database transaction.
	// All Store methods called within the function will use the same transaction.
	RunInTransaction(ctx context.Context, fn func(context.Context) error) error
}

// WorkflowRunAnalysisUpdate contains script-specific fields updated after analysis.
// IndexerStore.UpdateRun writes them together with the generic indexing state.
type WorkflowRunAnalysisUpdate struct {
	ScriptID     *uuid.UUID
	ScriptSHA256 string
	WorkflowName *string
}

// CircuitBreakerInfo is a read-only view of circuit breaker data for querying
type CircuitBreakerInfo struct {
	ScriptName   string `json:"script_name"`
	WorkflowName string `json:"workflow_name"`

	State      CircuitBreakerState `json:"state"`
	Generation int                 `json:"generation"`
	Count      int                 `json:"count"`

	TrippedAt   *time.Time `json:"tripped_at"`
	LastEventAt *time.Time `json:"last_event_at"`

	Threshold int           `json:"threshold"`
	Interval  time.Duration `json:"interval"`
	AutoReset bool          `json:"auto_reset"`
}

// ScriptVersionDesignation represents the designation of a script's status in blue-green deployment
type ScriptVersionDesignation string

const (
	ScriptVersionDesignationStable ScriptVersionDesignation = "stable"
	ScriptVersionDesignationLatest ScriptVersionDesignation = "latest"
)

// ScriptVersionConfig represents the configuration for a script version in the blue-green deployment
type ScriptVersionConfig struct {
	ScriptID          uuid.UUID                `json:"script_id" db:"script_id"`
	ScriptName        string                   `json:"script_name" db:"script_name"`
	Designation       ScriptVersionDesignation `json:"designation" db:"designation"`
	TrafficPercentage int                      `json:"traffic_percentage" db:"traffic_percentage"`
	UpdatedAt         time.Time                `json:"updated_at" db:"updated_at"`
	UpdatedBy         string                   `json:"updated_by" db:"updated_by"`
}

// ScriptVersionInfo contains information about a script version in the blue-green deployment
type ScriptVersionInfo struct {
	Script              *scriptrt.Script     `json:"script"`
	Config              *ScriptVersionConfig `json:"config,omitempty"`
	ActiveWorkflowCount int                  `json:"active_workflow_count"`
}
