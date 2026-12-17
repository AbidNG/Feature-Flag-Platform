package telemetry

import (
	"context"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/feature-flag-platform/backend/internal/domain"
	"github.com/feature-flag-platform/backend/internal/metrics"
	"github.com/feature-flag-platform/backend/internal/storage"
)

// DistributedMetrics allows multiple evaluation, management, and rollback containers
// to share live sliding-window telemetry via Redis.
type DistributedMetrics interface {
	RecordSecondBucket(ctx context.Context, envID, flagKey string, epochSec int64, count, errors int64, latencySum, maxLatencyMs float64) error
	ReadWindowBuckets(ctx context.Context, envID, flagKey string, fromSec, toSec int64) (int64, int64, float64, []float64, error)
	ResetFlagBuckets(ctx context.Context, envID, flagKey string) error
}

type secondBucket struct {
	epochSec   int64
	count      int64
	errors     int64
	latencySum float64
	latencies  []float64
}

type flagSeries struct {
	mu      sync.Mutex
	buckets map[int64]*secondBucket
	lastAt  time.Time
}

// Tracker aggregates real-time evaluation counts, errors, and latencies in 1-second sliding buckets.
type Tracker struct {
	mu     sync.RWMutex
	series map[string]*flagSeries // key: envID + ":" + flagKey
	store  storage.Store
	dist   DistributedMetrics
}

// NewTracker creates a Tracker. Pass an optional DistributedMetrics (e.g. RedisCache) for multi-instance coordination.
func NewTracker(store storage.Store, dist ...DistributedMetrics) *Tracker {
	var dm DistributedMetrics
	if len(dist) > 0 {
		dm = dist[0]
	}
	return &Tracker{
		series: make(map[string]*flagSeries),
		store:  store,
		dist:   dm,
	}
}

func seriesKey(envID, flagKey string) string {
	return envID + ":" + flagKey
}

func (t *Tracker) getOrCreate(envID, flagKey string) *flagSeries {
	k := seriesKey(envID, flagKey)
	t.mu.RLock()
	fs, ok := t.series[k]
	t.mu.RUnlock()
	if ok {
		return fs
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if fs, ok = t.series[k]; ok {
		return fs
	}
	fs = &flagSeries{buckets: make(map[int64]*secondBucket)}
	t.series[k] = fs
	return fs
}

// Record records a batch of telemetry samples for an environment.
func (t *Tracker) Record(envID, envKey string, m domain.TelemetryMetric) {
	if m.FlagKey == "" || m.Count <= 0 {
		return
	}
	fs := t.getOrCreate(envID, m.FlagKey)
	now := time.Now().UTC()
	sec := now.Unix()
	latSum := m.LatencyMs * float64(m.Count)
	latSample := m.MaxLatencyMs
	if latSample <= 0 {
		latSample = m.LatencyMs
	}

	fs.mu.Lock()
	b, ok := fs.buckets[sec]
	if !ok {
		b = &secondBucket{epochSec: sec}
		fs.buckets[sec] = b
	}
	b.count += m.Count
	b.errors += m.Errors
	b.latencySum += latSum
	if latSample > 0 && len(b.latencies) < 512 {
		b.latencies = append(b.latencies, latSample)
	}
	fs.lastAt = now

	cutoff := sec - 3600
	for k := range fs.buckets {
		if k < cutoff {
			delete(fs.buckets, k)
		}
	}
	fs.mu.Unlock()

	if t.dist != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		_ = t.dist.RecordSecondBucket(ctx, envID, m.FlagKey, sec, m.Count, m.Errors, latSum, latSample)
		cancel()
	}

	if m.Errors > 0 && envKey != "" {
		metrics.SDKErrorsTotal.WithLabelValues(envKey, m.FlagKey).Add(float64(m.Errors))
	}
}

// ResetWindow clears recent telemetry for a flag+environment after rollback.
func (t *Tracker) ResetWindow(envID, flagKey string) {
	k := seriesKey(envID, flagKey)
	t.mu.RLock()
	fs, ok := t.series[k]
	t.mu.RUnlock()
	if ok {
		fs.mu.Lock()
		fs.buckets = make(map[int64]*secondBucket)
		fs.mu.Unlock()
	}
	if t.dist != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		_ = t.dist.ResetFlagBuckets(ctx, envID, flagKey)
		cancel()
	}
}

// GetWindowStats computes health stats for the last windowSeconds.
func (t *Tracker) GetWindowStats(envID, flagKey string, windowSeconds int) domain.FlagHealthStats {
	if windowSeconds <= 0 {
		windowSeconds = 60
	}
	now := time.Now().UTC()
	nowSec := now.Unix()
	cutoff := nowSec - int64(windowSeconds)

	stats := domain.FlagHealthStats{
		FlagKey:       flagKey,
		EnvironmentID: envID,
		WindowSeconds: windowSeconds,
		LastUpdatedAt: now,
	}

	if t.dist != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		count, errs, totalLat, lats, err := t.dist.ReadWindowBuckets(ctx, envID, flagKey, cutoff, nowSec)
		cancel()
		if err == nil {
			stats.Evaluations = count
			stats.Errors = errs
			finalizeStats(&stats, totalLat, lats)
			return stats
		}
	}

	t.mu.RLock()
	fs, ok := t.series[seriesKey(envID, flagKey)]
	t.mu.RUnlock()
	if !ok {
		return stats
	}

	var allLatencies []float64
	var totalLat float64

	fs.mu.Lock()
	for sec, b := range fs.buckets {
		if sec < cutoff {
			continue
		}
		stats.Evaluations += b.count
		stats.Errors += b.errors
		totalLat += b.latencySum
		allLatencies = append(allLatencies, b.latencies...)
	}
	if !fs.lastAt.IsZero() {
		stats.LastUpdatedAt = fs.lastAt
	}
	fs.mu.Unlock()

	finalizeStats(&stats, totalLat, allLatencies)
	return stats
}

func finalizeStats(stats *domain.FlagHealthStats, totalLat float64, allLatencies []float64) {
	if stats.Evaluations > 0 {
		stats.ErrorRate = float64(stats.Errors) / float64(stats.Evaluations)
		stats.AvgLatencyMs = totalLat / float64(stats.Evaluations)
	}
	if len(allLatencies) > 0 {
		sort.Float64s(allLatencies)
		idx := int(math.Ceil(0.95*float64(len(allLatencies)))) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(allLatencies) {
			idx = len(allLatencies) - 1
		}
		stats.P95LatencyMs = allLatencies[idx]
	}
}

// StartFlusher periodically persists 1-minute telemetry summaries to the Store for historical charts.
func (t *Tracker) StartFlusher(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 15 * time.Second
	}
	ticker := time.NewTicker(interval)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				t.FlushAll(ctx)
			}
		}
	}()
}

// FlushAll persists current active window snapshots into storage.
func (t *Tracker) FlushAll(ctx context.Context) {
	if t.store == nil {
		return
	}
	t.mu.RLock()
	keys := make([]string, 0, len(t.series))
	for k := range t.series {
		keys = append(keys, k)
	}
	t.mu.RUnlock()

	for _, k := range keys {
		for i := 0; i < len(k); i++ {
			if k[i] == ':' {
				envID := k[:i]
				flagKey := k[i+1:]
				st := t.GetWindowStats(envID, flagKey, 60)
				if st.Evaluations > 0 {
					_ = t.store.SaveTelemetryBucket(ctx, envID, flagKey, st)
				}
				break
			}
		}
	}
}
