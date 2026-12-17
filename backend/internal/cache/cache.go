package cache

import (
	"context"

	"github.com/feature-flag-platform/backend/internal/domain"
)

// SDKLookup caches the environment and project associated with an SDK key.
type SDKLookup struct {
	Environment domain.Environment `json:"environment"`
	Project     domain.Project     `json:"project"`
}

// ConfigCache provides fast snapshot caching and cross-instance config invalidation/pub-sub.
type ConfigCache interface {
	GetSnapshot(ctx context.Context, envID string) (*domain.EnvironmentSnapshot, bool, error)
	SetSnapshot(ctx context.Context, envID string, snapshot *domain.EnvironmentSnapshot) error
	InvalidateSnapshot(ctx context.Context, envID string) error

	GetSDKLookup(ctx context.Context, sdkKey string) (*SDKLookup, bool, error)
	SetSDKLookup(ctx context.Context, sdkKey string, lookup *SDKLookup) error

	PublishConfigUpdate(ctx context.Context, event domain.ConfigUpdateEvent) error
	SubscribeConfigUpdates(ctx context.Context) (<-chan domain.ConfigUpdateEvent, func())

	Ping(ctx context.Context) error
	Close() error
}
