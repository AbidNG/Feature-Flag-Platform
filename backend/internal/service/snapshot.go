package service

import (
	"context"
	"time"

	"github.com/feature-flag-platform/backend/internal/cache"
	"github.com/feature-flag-platform/backend/internal/domain"
	"github.com/feature-flag-platform/backend/internal/storage"
)

// SnapshotService coordinates store reads, cache-aside snapshots, and live config broadcasts.
type SnapshotService struct {
	store storage.Store
	cache cache.ConfigCache
}

// NewSnapshotService creates a SnapshotService.
func NewSnapshotService(store storage.Store, c cache.ConfigCache) *SnapshotService {
	return &SnapshotService{store: store, cache: c}
}

// ResolveSDKKey returns the Environment and Project for an SDK key, cached in Redis/L1.
func (s *SnapshotService) ResolveSDKKey(ctx context.Context, sdkKey string) (*domain.Environment, *domain.Project, error) {
	if lookup, ok, err := s.cache.GetSDKLookup(ctx, sdkKey); err == nil && ok {
		e := lookup.Environment
		p := lookup.Project
		return &e, &p, nil
	}
	env, proj, err := s.store.GetEnvironmentBySDKKey(ctx, sdkKey)
	if err != nil {
		return nil, nil, err
	}
	_ = s.cache.SetSDKLookup(ctx, sdkKey, &cache.SDKLookup{Environment: *env, Project: *proj})
	return env, proj, nil
}

// GetSnapshot returns the current EnvironmentSnapshot from cache or rebuilds it from store.
func (s *SnapshotService) GetSnapshot(ctx context.Context, envID string) (*domain.EnvironmentSnapshot, error) {
	if snap, ok, err := s.cache.GetSnapshot(ctx, envID); err == nil && ok && snap != nil {
		return snap, nil
	}
	snap, err := s.store.BuildEnvironmentSnapshot(ctx, envID)
	if err != nil {
		return nil, err
	}
	_ = s.cache.SetSnapshot(ctx, envID, snap)
	return snap, nil
}

// RefreshAndPublish rebuilds the environment snapshot, updates cache, and broadcasts an update event.
func (s *SnapshotService) RefreshAndPublish(ctx context.Context, envID, eventType, flagKey string) (*domain.EnvironmentSnapshot, error) {
	_ = s.cache.InvalidateSnapshot(ctx, envID)
	snap, err := s.store.BuildEnvironmentSnapshot(ctx, envID)
	if err != nil {
		return nil, err
	}
	_ = s.cache.SetSnapshot(ctx, envID, snap)

	ev := domain.ConfigUpdateEvent{
		Type:           eventType,
		ProjectKey:     snap.ProjectKey,
		EnvironmentID:  envID,
		EnvironmentKey: snap.EnvironmentKey,
		FlagKey:        flagKey,
		Version:        snap.Version,
		Timestamp:      time.Now().UTC(),
	}
	if flagKey != "" {
		if b, ok := snap.Flags[flagKey]; ok {
			bcp := b
			ev.Bundle = &bcp
		}
	}
	_ = s.cache.PublishConfigUpdate(ctx, ev)
	return snap, nil
}

// RefreshProjectAndPublish refreshes all environments of a project after flag-level changes.
func (s *SnapshotService) RefreshProjectAndPublish(ctx context.Context, projectID, eventType, flagKey string) {
	envs, err := s.store.ListEnvironments(ctx, projectID)
	if err != nil {
		return
	}
	for _, env := range envs {
		_, _ = s.RefreshAndPublish(ctx, env.ID, eventType, flagKey)
	}
}
