package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"time"

	"github.com/feature-flag-platform/backend/internal/domain"
	"github.com/redis/go-redis/v9"
)

const (
	redisSnapshotPrefix = "ffp:snapshot:"
	redisSDKPrefix      = "ffp:sdk:"
	redisPubSubChannel  = "ffp:config_updates"
	redisTelIdxPrefix   = "ffp:tel:idx:"
	redisTelBucketPref  = "ffp:tel:b:"
	redisTelLatPref     = "ffp:tel:lat:"
)

// RedisCache combines an L1 in-memory cache with Redis L2 storage, Pub/Sub coordination,
// and shared sliding-window telemetry buckets across independent service containers.
type RedisCache struct {
	client *redis.Client
	l1     *MemoryCache
	ttl    time.Duration
}

// NewRedis creates a Redis-backed ConfigCache with L1 memory acceleration.
func NewRedis(ctx context.Context, addr, password string, db int) (*RedisCache, error) {
	client := redis.NewClient(&redis.Options{
		Addr:         addr,
		Password:     password,
		DB:           db,
		DialTimeout:  3 * time.Second,
		ReadTimeout:  2 * time.Second,
		WriteTimeout: 2 * time.Second,
	})
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("ping redis: %w", err)
	}
	return &RedisCache{
		client: client,
		l1:     NewMemory(),
		ttl:    15 * time.Minute,
	}, nil
}

func (r *RedisCache) GetSnapshot(ctx context.Context, envID string) (*domain.EnvironmentSnapshot, bool, error) {
	if snap, ok, _ := r.l1.GetSnapshot(ctx, envID); ok {
		return snap, true, nil
	}
	raw, err := r.client.Get(ctx, redisSnapshotPrefix+envID).Bytes()
	if err != nil {
		if err == redis.Nil {
			return nil, false, nil
		}
		return nil, false, err
	}
	var snap domain.EnvironmentSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, false, err
	}
	_ = r.l1.SetSnapshot(ctx, envID, &snap)
	return &snap, true, nil
}

func (r *RedisCache) SetSnapshot(ctx context.Context, envID string, snapshot *domain.EnvironmentSnapshot) error {
	_ = r.l1.SetSnapshot(ctx, envID, snapshot)
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	return r.client.Set(ctx, redisSnapshotPrefix+envID, raw, r.ttl).Err()
}

func (r *RedisCache) InvalidateSnapshot(ctx context.Context, envID string) error {
	_ = r.l1.InvalidateSnapshot(ctx, envID)
	return r.client.Del(ctx, redisSnapshotPrefix+envID).Err()
}

func (r *RedisCache) GetSDKLookup(ctx context.Context, sdkKey string) (*SDKLookup, bool, error) {
	if v, ok, _ := r.l1.GetSDKLookup(ctx, sdkKey); ok {
		return v, true, nil
	}
	raw, err := r.client.Get(ctx, redisSDKPrefix+sdkKey).Bytes()
	if err != nil {
		if err == redis.Nil {
			return nil, false, nil
		}
		return nil, false, err
	}
	var lookup SDKLookup
	if err := json.Unmarshal(raw, &lookup); err != nil {
		return nil, false, err
	}
	_ = r.l1.SetSDKLookup(ctx, sdkKey, &lookup)
	return &lookup, true, nil
}

func (r *RedisCache) SetSDKLookup(ctx context.Context, sdkKey string, lookup *SDKLookup) error {
	_ = r.l1.SetSDKLookup(ctx, sdkKey, lookup)
	raw, err := json.Marshal(lookup)
	if err != nil {
		return err
	}
	return r.client.Set(ctx, redisSDKPrefix+sdkKey, raw, 30*time.Minute).Err()
}

func (r *RedisCache) PublishConfigUpdate(ctx context.Context, event domain.ConfigUpdateEvent) error {
	_ = r.l1.PublishConfigUpdate(ctx, event)
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return r.client.Publish(ctx, redisPubSubChannel, raw).Err()
}

func (r *RedisCache) SubscribeConfigUpdates(ctx context.Context) (<-chan domain.ConfigUpdateEvent, func()) {
	out := make(chan domain.ConfigUpdateEvent, 128)
	subCtx, cancel := context.WithCancel(ctx)

	go func() {
		defer close(out)
		backoff := 200 * time.Millisecond
		reconnecting := false

		for {
			if subCtx.Err() != nil {
				return
			}
			pubsub := r.client.Subscribe(subCtx, redisPubSubChannel)
			// Verify subscription handshake succeeded before listening
			if _, err := pubsub.Receive(subCtx); err != nil {
				_ = pubsub.Close()
				reconnecting = true
				log.Printf("[redis-cache] subscribe handshake failed (%v), retrying in %s", err, backoff)
				select {
				case <-subCtx.Done():
					return
				case <-time.After(backoff):
					if backoff < 5*time.Second {
						backoff *= 2
					}
					continue
				}
			}

			if reconnecting {
				// Redis restarted or connection recovered: clear L1 so stale snapshots are purged
				// and notify connected SSE SDKs to refresh from authoritative Postgres state.
				r.l1.ClearSnapshots()
				select {
				case out <- domain.ConfigUpdateEvent{
					Type:      "snapshot_refresh",
					Timestamp: time.Now().UTC(),
				}:
				default:
				}
				log.Printf("[redis-cache] reconnected to pubsub; L1 cleared and snapshot_refresh emitted")
			}

			ch := pubsub.Channel()
			backoff = 200 * time.Millisecond
		loop:
			for {
				select {
				case <-subCtx.Done():
					_ = pubsub.Close()
					return
				case msg, ok := <-ch:
					if !ok {
						_ = pubsub.Close()
						reconnecting = true
						break loop
					}
					var ev domain.ConfigUpdateEvent
					if err := json.Unmarshal([]byte(msg.Payload), &ev); err != nil {
						continue
					}
					if ev.EnvironmentID != "" {
						_ = r.l1.InvalidateSnapshot(subCtx, ev.EnvironmentID)
					}
					select {
					case out <- ev:
					default:
					}
				}
			}
			log.Printf("[redis-cache] pubsub disconnected, reconnecting in %s", backoff)
			select {
			case <-subCtx.Done():
				return
			case <-time.After(backoff):
				if backoff < 5*time.Second {
					backoff *= 2
				}
			}
		}
	}()

	return out, cancel
}

// RecordSecondBucket persists a 1-second telemetry slice into Redis so separate evaluation
// and rollback containers share identical rolling health metrics.
func (r *RedisCache) RecordSecondBucket(
	ctx context.Context,
	envID, flagKey string,
	epochSec int64,
	count, errors int64,
	latencySum, maxLatencyMs float64,
) error {
	idxKey := redisTelIdxPrefix + envID + ":" + flagKey
	bKey := fmt.Sprintf("%s%s:%s:%d", redisTelBucketPref, envID, flagKey, epochSec)
	lKey := fmt.Sprintf("%s%s:%s:%d", redisTelLatPref, envID, flagKey, epochSec)
	secStr := strconv.FormatInt(epochSec, 10)

	pipe := r.client.Pipeline()
	pipe.ZAdd(ctx, idxKey, redis.Z{Score: float64(epochSec), Member: secStr})
	pipe.ZRemRangeByScore(ctx, idxKey, "-inf", strconv.FormatInt(epochSec-3600, 10))
	pipe.Expire(ctx, idxKey, 2*time.Hour)

	pipe.HIncrBy(ctx, bKey, "count", count)
	pipe.HIncrBy(ctx, bKey, "errors", errors)
	pipe.HIncrByFloat(ctx, bKey, "latency_sum", latencySum)
	pipe.Expire(ctx, bKey, 90*time.Minute)

	if maxLatencyMs > 0 {
		pipe.LPush(ctx, lKey, strconv.FormatFloat(maxLatencyMs, 'f', 3, 64))
		pipe.LTrim(ctx, lKey, 0, 255)
		pipe.Expire(ctx, lKey, 90*time.Minute)
	}
	_, err := pipe.Exec(ctx)
	return err
}

// ReadWindowBuckets reads all active 1-second buckets in [fromSec, toSec] from Redis.
func (r *RedisCache) ReadWindowBuckets(
	ctx context.Context,
	envID, flagKey string,
	fromSec, toSec int64,
) (int64, int64, float64, []float64, error) {
	idxKey := redisTelIdxPrefix + envID + ":" + flagKey
	secs, err := r.client.ZRangeByScore(ctx, idxKey, &redis.ZRangeBy{
		Min: strconv.FormatInt(fromSec, 10),
		Max: strconv.FormatInt(toSec, 10),
	}).Result()
	if err != nil {
		return 0, 0, 0, nil, err
	}
	if len(secs) == 0 {
		return 0, 0, 0, nil, nil
	}

	pipe := r.client.Pipeline()
	hCmds := make([]*redis.MapStringStringCmd, len(secs))
	lCmds := make([]*redis.StringSliceCmd, len(secs))
	for i, sec := range secs {
		hCmds[i] = pipe.HGetAll(ctx, fmt.Sprintf("%s%s:%s:%s", redisTelBucketPref, envID, flagKey, sec))
		lCmds[i] = pipe.LRange(ctx, fmt.Sprintf("%s%s:%s:%s", redisTelLatPref, envID, flagKey, sec), 0, 255)
	}
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return 0, 0, 0, nil, err
	}

	var totalCount, totalErrors int64
	var totalLat float64
	var samples []float64
	for i := range secs {
		m, err := hCmds[i].Result()
		if err == nil {
			if c, e := strconv.ParseInt(m["count"], 10, 64); e == nil {
				totalCount += c
			}
			if er, e := strconv.ParseInt(m["errors"], 10, 64); e == nil {
				totalErrors += er
			}
			if ls, e := strconv.ParseFloat(m["latency_sum"], 64); e == nil {
				totalLat += ls
			}
		}
		if lats, err := lCmds[i].Result(); err == nil {
			for _, s := range lats {
				if v, e := strconv.ParseFloat(s, 64); e == nil {
					samples = append(samples, v)
				}
			}
		}
	}
	return totalCount, totalErrors, totalLat, samples, nil
}

// ResetFlagBuckets clears Redis telemetry windows for a flag after rollback.
func (r *RedisCache) ResetFlagBuckets(ctx context.Context, envID, flagKey string) error {
	idxKey := redisTelIdxPrefix + envID + ":" + flagKey
	secs, err := r.client.ZRange(ctx, idxKey, 0, -1).Result()
	if err != nil {
		return err
	}
	pipe := r.client.Pipeline()
	for _, sec := range secs {
		pipe.Del(ctx, fmt.Sprintf("%s%s:%s:%s", redisTelBucketPref, envID, flagKey, sec))
		pipe.Del(ctx, fmt.Sprintf("%s%s:%s:%s", redisTelLatPref, envID, flagKey, sec))
	}
	pipe.Del(ctx, idxKey)
	_, err = pipe.Exec(ctx)
	return err
}

func (r *RedisCache) Ping(ctx context.Context) error {
	return r.client.Ping(ctx).Err()
}

func (r *RedisCache) Close() error {
	_ = r.l1.Close()
	return r.client.Close()
}
