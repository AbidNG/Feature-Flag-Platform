package rollback

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/feature-flag-platform/backend/internal/domain"
	"github.com/feature-flag-platform/backend/internal/metrics"
	"github.com/feature-flag-platform/backend/internal/service"
	"github.com/feature-flag-platform/backend/internal/storage"
	"github.com/feature-flag-platform/backend/internal/telemetry"
)

// Engine continuously monitors rollout health and executes automated rollbacks when thresholds breach.
type Engine struct {
	mu       sync.Mutex
	store    storage.Store
	tracker  *telemetry.Tracker
	snapshot *service.SnapshotService
	interval time.Duration
}

// NewEngine creates an automated rollback Engine.
func NewEngine(store storage.Store, tracker *telemetry.Tracker, snapshot *service.SnapshotService, interval time.Duration) *Engine {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	return &Engine{
		store:    store,
		tracker:  tracker,
		snapshot: snapshot,
		interval: interval,
	}
}

// Start runs the monitoring loop until ctx is canceled.
func (e *Engine) Start(ctx context.Context) {
	ticker := time.NewTicker(e.interval)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := e.EvaluateAll(ctx); err != nil {
					log.Printf("[rollback-engine] evaluation error: %v", err)
				}
			}
		}
	}()
}

// EvaluateAll checks all enabled rollback policies against live telemetry and returns any triggered events.
func (e *Engine) EvaluateAll(ctx context.Context) ([]domain.RollbackEvent, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	policies, err := e.store.ListAllRollbackPolicies(ctx)
	if err != nil {
		return nil, err
	}

	var triggered []domain.RollbackEvent
	now := time.Now().UTC()

	for _, pol := range policies {
		if !pol.Enabled || pol.LockedUntilAck {
			continue
		}
		if pol.LastRollbackAt != nil && pol.CooldownSeconds > 0 {
			if now.Sub(*pol.LastRollbackAt) < time.Duration(pol.CooldownSeconds)*time.Second {
				continue
			}
		}

		env, err := e.store.GetEnvironmentByID(ctx, pol.EnvironmentID)
		if err != nil {
			continue
		}
		flags, err := e.store.ListFlags(ctx, env.ProjectID, env.ID)
		if err != nil {
			continue
		}

		var target *domain.FlagWithConfig
		for i := range flags {
			if flags[i].Flag.ID == pol.FlagID {
				target = &flags[i]
				break
			}
		}
		if target == nil || !target.Config.Enabled {
			continue
		}
		if pol.Action == domain.RollbackActionReducePercentage && target.Config.RolloutPercentage <= pol.ReduceToPercentage {
			continue
		}

		stats := e.tracker.GetWindowStats(pol.EnvironmentID, target.Flag.Key, pol.WindowSeconds)
		if stats.Evaluations < int64(pol.MinSamples) {
			continue
		}

		errBreach := stats.ErrorRate > pol.ErrorRateThreshold
		latBreach := pol.LatencyP95ThresholdMs > 0 && stats.P95LatencyMs > pol.LatencyP95ThresholdMs
		if !errBreach && !latBreach {
			continue
		}

		var reason string
		if errBreach {
			reason = fmt.Sprintf(
				"Auto-rollback triggered: error rate %.2f%% exceeded threshold %.2f%% over %ds window (%d/%d failed requests)",
				stats.ErrorRate*100, pol.ErrorRateThreshold*100, pol.WindowSeconds, stats.Errors, stats.Evaluations,
			)
		} else {
			reason = fmt.Sprintf(
				"Auto-rollback triggered: p95 latency %.1fms exceeded threshold %.1fms over %ds window (%d samples)",
				stats.P95LatencyMs, pol.LatencyP95ThresholdMs, pol.WindowSeconds, stats.Evaluations,
			)
		}

		ev, err := e.executeRollback(ctx, env, target, pol, stats, "auto", "system:rollback-engine", reason)
		if err != nil {
			log.Printf("[rollback-engine] failed rollback for %s/%s: %v", env.Key, target.Flag.Key, err)
			continue
		}
		triggered = append(triggered, *ev)
	}

	return triggered, nil
}

// TriggerManualRollback executes an immediate manual rollback for a flag in an environment.
func (e *Engine) TriggerManualRollback(ctx context.Context, projectID, envID, flagKey, actor, reason string) (*domain.RollbackEvent, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	env, err := e.store.GetEnvironmentByID(ctx, envID)
	if err != nil {
		return nil, err
	}
	target, err := e.store.GetFlag(ctx, projectID, envID, flagKey)
	if err != nil {
		return nil, err
	}
	pol, err := e.store.GetRollbackPolicy(ctx, target.Flag.ID, envID)
	if err != nil || pol == nil {
		pol = &domain.RollbackPolicy{
			FlagID:        target.Flag.ID,
			EnvironmentID: envID,
			Action:        domain.RollbackActionDisable,
		}
	}
	if reason == "" {
		reason = "Manual rollback triggered by operator"
	}
	stats := e.tracker.GetWindowStats(envID, flagKey, 60)
	return e.executeRollback(ctx, env, target, *pol, stats, "manual", actor, reason)
}

func (e *Engine) executeRollback(
	ctx context.Context,
	env *domain.Environment,
	target *domain.FlagWithConfig,
	pol domain.RollbackPolicy,
	stats domain.FlagHealthStats,
	triggerType string,
	actor string,
	reason string,
) (*domain.RollbackEvent, error) {
	prevCfg := target.Config
	changeType := "auto_rollback"
	actorType := "system"
	if triggerType == "manual" {
		changeType = "manual_rollback"
		actorType = "user"
	}

	updateInput := storage.UpdateFlagConfigInput{
		ChangeType: changeType,
		Reason:     reason,
		Actor:      actor,
		ActorType:  actorType,
	}

	actionTaken := string(pol.Action)
	if triggerType == "manual" && actionTaken == "" {
		actionTaken = string(domain.RollbackActionDisable)
	}

	switch domain.RollbackAction(actionTaken) {
	case domain.RollbackActionReducePercentage:
		pct := pol.ReduceToPercentage
		if pct <= 0 {
			disabled := false
			zero := 0.0
			updateInput.Enabled = &disabled
			updateInput.RolloutPercentage = &zero
		} else {
			updateInput.RolloutPercentage = &pct
		}
	case domain.RollbackActionRevertPrevious:
		versions, err := e.store.ListFlagVersions(ctx, target.Flag.ID, env.ID, 10)
		var revertTarget *domain.FlagConfig
		if err == nil {
			for _, v := range versions {
				if v.Version < prevCfg.Version && v.ChangeType != "auto_rollback" && v.ChangeType != "manual_rollback" {
					cp := v.Snapshot
					revertTarget = &cp
					break
				}
			}
		}
		if revertTarget != nil {
			updateInput.Enabled = &revertTarget.Enabled
			updateInput.OffVariationKey = &revertTarget.OffVariationKey
			updateInput.FallthroughVariationKey = &revertTarget.FallthroughVariationKey
			updateInput.RolloutPercentage = &revertTarget.RolloutPercentage
			updateInput.RolloutVariationKey = &revertTarget.RolloutVariationKey
			updateInput.Allowlist = revertTarget.Allowlist
			updateInput.Blocklist = revertTarget.Blocklist
			updateInput.Prerequisites = revertTarget.Prerequisites
			updateInput.TargetingRules = revertTarget.TargetingRules
		} else {
			disabled := false
			updateInput.Enabled = &disabled
			actionTaken = string(domain.RollbackActionDisable)
		}
	default:
		disabled := false
		updateInput.Enabled = &disabled
		actionTaken = string(domain.RollbackActionDisable)
	}

	updated, _, err := e.store.UpdateFlagConfig(ctx, env.ProjectID, env.ID, target.Flag.Key, updateInput)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	if triggerType == "auto" {
		pol.LastRollbackAt = &now
		pol.ConsecutiveRollbacks++
		maxCons := pol.MaxConsecutiveRollbacks
		if maxCons <= 0 {
			maxCons = 3
		}
		if pol.ConsecutiveRollbacks >= maxCons {
			pol.LockedUntilAck = true
		}
		_, _ = e.store.UpsertRollbackPolicy(ctx, pol, actor)
	}

	ev, err := e.store.RecordRollbackEvent(ctx, domain.RollbackEvent{
		ProjectID:      env.ProjectID,
		EnvironmentID:  env.ID,
		FlagID:         target.Flag.ID,
		FlagKey:        target.Flag.Key,
		EnvironmentKey: env.Key,
		TriggerType:    triggerType,
		ActionTaken:    actionTaken,
		Reason:         reason,
		ErrorRate:      stats.ErrorRate,
		Threshold:      pol.ErrorRateThreshold,
		SampleSize:     int(stats.Evaluations),
		P95LatencyMs:   stats.P95LatencyMs,
		PreviousConfig: prevCfg,
		NewConfig:      updated.Config,
		TriggeredBy:    actor,
		Acknowledged:   triggerType == "manual",
		CreatedAt:      now,
	})
	if err != nil {
		return nil, err
	}

	// Reset sliding window so stale errors don't double-count after re-enable
	e.tracker.ResetWindow(env.ID, target.Flag.Key)

	// Immediately broadcast updated snapshot to all SDKs via SSE & Redis Pub/Sub
	if e.snapshot != nil {
		_, _ = e.snapshot.RefreshAndPublish(ctx, env.ID, "rollback", target.Flag.Key)
	}

	metrics.RollbacksTotal.WithLabelValues(env.Key, target.Flag.Key, triggerType, actionTaken).Inc()
	return ev, nil
}
