package storage

import (
	"context"
	"errors"

	"github.com/feature-flag-platform/backend/internal/domain"
)

var (
	ErrNotFound        = errors.New("not found")
	ErrConflict        = errors.New("conflict")
	ErrVersionMismatch = errors.New("optimistic version mismatch")
	ErrCycleDetected   = errors.New("prerequisite cycle detected")
)

// CreateFlagInput contains fields needed to create a feature flag across all project environments.
type CreateFlagInput struct {
	ProjectID           string
	Key                 string
	Name                string
	Description         string
	Type                domain.FlagType
	Owner               string
	Tags                []string
	Variations          []domain.Variation
	DefaultVariationKey string
	Actor               string
}

// UpdateFlagInput updates flag-level metadata.
type UpdateFlagInput struct {
	Name                *string
	Description         *string
	Owner               *string
	Tags                []string
	Variations          []domain.Variation
	DefaultVariationKey *string
	Archived            *bool
	Actor               string
	Reason              string
}

// UpdateFlagConfigInput updates environment-specific flag configuration.
type UpdateFlagConfigInput struct {
	Enabled                 *bool
	OffVariationKey         *string
	FallthroughVariationKey *string
	RolloutPercentage       *float64
	RolloutVariationKey     *string
	Salt                    *string
	Allowlist               []string
	Blocklist               []string
	Prerequisites           []domain.Prerequisite
	TargetingRules          []domain.TargetingRule
	ExpectedVersion         *int64
	ChangeType              string // manual_update | auto_rollback | manual_rollback | restore
	Reason                  string
	Actor                   string
	ActorType               string // user | system | api_key
}

// AuditFilter filters audit log queries.
type AuditFilter struct {
	ProjectID      string
	EnvironmentKey string
	FlagKey        string
	Action         string
	Limit          int
}

// Store defines the persistence contract implemented by PostgreSQL and In-Memory backends.
type Store interface {
	Close()

	// Projects & Environments
	ListProjects(ctx context.Context) ([]domain.Project, error)
	GetProjectByKey(ctx context.Context, key string) (*domain.Project, error)
	CreateProject(ctx context.Context, key, name, description string) (*domain.Project, error)
	ListEnvironments(ctx context.Context, projectID string) ([]domain.Environment, error)
	GetEnvironment(ctx context.Context, projectID, envKey string) (*domain.Environment, error)
	GetEnvironmentByID(ctx context.Context, envID string) (*domain.Environment, error)
	GetEnvironmentBySDKKey(ctx context.Context, sdkKey string) (*domain.Environment, *domain.Project, error)

	// Flags & Configurations
	ListFlags(ctx context.Context, projectID, envID string) ([]domain.FlagWithConfig, error)
	GetFlag(ctx context.Context, projectID, envID, flagKey string) (*domain.FlagWithConfig, error)
	CreateFlag(ctx context.Context, in CreateFlagInput) (*domain.Flag, []domain.FlagConfig, error)
	UpdateFlag(ctx context.Context, projectID, flagKey string, in UpdateFlagInput) (*domain.Flag, error)
	UpdateFlagConfig(ctx context.Context, projectID, envID, flagKey string, in UpdateFlagConfigInput) (*domain.FlagWithConfig, int64, error)
	DeleteFlag(ctx context.Context, projectID, flagKey, actor string) error

	// Snapshots for evaluation & distribution
	BuildEnvironmentSnapshot(ctx context.Context, envID string) (*domain.EnvironmentSnapshot, error)

	// Version History & Restore
	ListFlagVersions(ctx context.Context, flagID, envID string, limit int) ([]domain.FlagVersion, error)
	RestoreFlagVersion(ctx context.Context, projectID, envID, flagKey string, targetVersion int64, actor, reason string) (*domain.FlagWithConfig, int64, error)

	// Rollback Policies & Events
	GetRollbackPolicy(ctx context.Context, flagID, envID string) (*domain.RollbackPolicy, error)
	UpsertRollbackPolicy(ctx context.Context, policy domain.RollbackPolicy, actor string) (*domain.RollbackPolicy, error)
	ListAllRollbackPolicies(ctx context.Context) ([]domain.RollbackPolicy, error)
	RecordRollbackEvent(ctx context.Context, event domain.RollbackEvent) (*domain.RollbackEvent, error)
	ListRollbackEvents(ctx context.Context, projectID, envID string, limit int) ([]domain.RollbackEvent, error)
	AcknowledgeRollback(ctx context.Context, eventID, actor string) error

	// Audit Logs
	AppendAuditLog(ctx context.Context, log domain.AuditLog) error
	ListAuditLogs(ctx context.Context, filter AuditFilter) ([]domain.AuditLog, error)

	// Telemetry
	SaveTelemetryBucket(ctx context.Context, envID, flagKey string, stats domain.FlagHealthStats) error
	ListTelemetryBuckets(ctx context.Context, envID, flagKey string, limit int) ([]domain.FlagHealthStats, error)

	// Users
	GetUserByEmail(ctx context.Context, email string) (*domain.User, error)
	EnsureDefaultAdmin(ctx context.Context, email, name, passwordHash string) error
}
