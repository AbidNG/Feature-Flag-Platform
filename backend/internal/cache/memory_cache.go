package cache

import (
	"context"
	"sync"

	"github.com/feature-flag-platform/backend/internal/domain"
)

// MemoryCache implements ConfigCache in-process with pub/sub fan-out.
type MemoryCache struct {
	mu        sync.RWMutex
	snapshots map[string]*domain.EnvironmentSnapshot
	sdkKeys   map[string]*SDKLookup

	subMu       sync.RWMutex
	subscribers map[int]chan domain.ConfigUpdateEvent
	nextSubID   int
}

// NewMemory creates an in-memory ConfigCache.
func NewMemory() *MemoryCache {
	return &MemoryCache{
		snapshots:   make(map[string]*domain.EnvironmentSnapshot),
		sdkKeys:     make(map[string]*SDKLookup),
		subscribers: make(map[int]chan domain.ConfigUpdateEvent),
	}
}

func (m *MemoryCache) GetSnapshot(_ context.Context, envID string) (*domain.EnvironmentSnapshot, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	snap, ok := m.snapshots[envID]
	return snap, ok, nil
}

func (m *MemoryCache) SetSnapshot(_ context.Context, envID string, snapshot *domain.EnvironmentSnapshot) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.snapshots[envID]; ok && existing.Version > snapshot.Version {
		return nil // ignore stale snapshot write
	}
	m.snapshots[envID] = snapshot
	return nil
}

func (m *MemoryCache) InvalidateSnapshot(_ context.Context, envID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.snapshots, envID)
	return nil
}

// ClearSnapshots clears all cached environment snapshots from memory.
func (m *MemoryCache) ClearSnapshots() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snapshots = make(map[string]*domain.EnvironmentSnapshot)
}

func (m *MemoryCache) GetSDKLookup(_ context.Context, sdkKey string) (*SDKLookup, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.sdkKeys[sdkKey]
	return v, ok, nil
}

func (m *MemoryCache) SetSDKLookup(_ context.Context, sdkKey string, lookup *SDKLookup) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sdkKeys[sdkKey] = lookup
	return nil
}

func (m *MemoryCache) PublishConfigUpdate(_ context.Context, event domain.ConfigUpdateEvent) error {
	m.subMu.RLock()
	defer m.subMu.RUnlock()
	for _, ch := range m.subscribers {
		select {
		case ch <- event:
		default:
		}
	}
	return nil
}

func (m *MemoryCache) SubscribeConfigUpdates(ctx context.Context) (<-chan domain.ConfigUpdateEvent, func()) {
	ch := make(chan domain.ConfigUpdateEvent, 64)
	m.subMu.Lock()
	id := m.nextSubID
	m.nextSubID++
	m.subscribers[id] = ch
	m.subMu.Unlock()

	cancel := func() {
		m.subMu.Lock()
		if c, ok := m.subscribers[id]; ok {
			delete(m.subscribers, id)
			close(c)
		}
		m.subMu.Unlock()
	}

	go func() {
		<-ctx.Done()
		cancel()
	}()

	return ch, cancel
}

func (m *MemoryCache) Ping(_ context.Context) error { return nil }
func (m *MemoryCache) Close() error                 { return nil }
