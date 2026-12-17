package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/feature-flag-platform/backend/internal/api"
	"github.com/feature-flag-platform/backend/internal/auth"
	"github.com/feature-flag-platform/backend/internal/cache"
	"github.com/feature-flag-platform/backend/internal/distribution"
	"github.com/feature-flag-platform/backend/internal/domain"
	"github.com/feature-flag-platform/backend/internal/evaluator"
	"github.com/feature-flag-platform/backend/internal/rollback"
	"github.com/feature-flag-platform/backend/internal/service"
	"github.com/feature-flag-platform/backend/internal/storage"
	"github.com/feature-flag-platform/backend/internal/storage/memory"
	"github.com/feature-flag-platform/backend/internal/telemetry"
	ffpsdk "github.com/feature-flag-platform/sdk-go"
)

type testStack struct {
	store    *memory.Store
	cache    *cache.MemoryCache
	tracker  *telemetry.Tracker
	rbEngine *rollback.Engine
	snapshot *service.SnapshotService
	hub      *distribution.Hub
	srv      *httptest.Server
	adminKey string
}

func newTestStack(t *testing.T) *testStack {
	t.Helper()
	ctx := context.Background()
	store := memory.New()
	if err := storage.SeedDemoData(ctx, store, auth.HashPassword("admin123")); err != nil {
		t.Fatalf("seed failed: %v", err)
	}
	memCache := cache.NewMemory()
	evalEng := evaluator.New()
	snapSvc := service.NewSnapshotService(store, memCache)
	hub := distribution.NewHub(memCache)
	hub.Start(ctx)
	tracker := telemetry.NewTracker(store)
	rbEng := rollback.NewEngine(store, tracker, snapSvc, 500*time.Millisecond)
	authMgr := auth.NewManager("test-secret", "test-admin-key")
	httpSrv := api.NewServer(store, memCache, evalEng, snapSvc, hub, tracker, rbEng, authMgr, api.ModeAll)

	ts := httptest.NewServer(httpSrv)
	t.Cleanup(func() {
		ts.CloseClientConnections()
		ts.Close()
	})
	return &testStack{
		store:    store,
		cache:    memCache,
		tracker:  tracker,
		rbEngine: rbEng,
		snapshot: snapSvc,
		hub:      hub,
		srv:      ts,
		adminKey: "test-admin-key",
	}
}

func (s *testStack) apiDo(t *testing.T, method, path string, body interface{}) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, s.srv.URL+path, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Admin-API-Key", s.adminKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestEndToEndLiveUpdatesRollbackAuditAndRecovery(t *testing.T) {
	ts := newTestStack(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1. Connect Go SDK to production environment
	updateCh := make(chan ffpsdk.ConfigUpdateEvent, 16)
	sdkClient, err := ffpsdk.NewClient(ctx, ffpsdk.Config{
		SDKKey:                 "sdk_prod_ecommerce_001",
		BaseURL:                ts.srv.URL,
		PollingInterval:        10 * time.Second,
		TelemetryFlushInterval: 10 * time.Second,
		OnUpdate: func(ev ffpsdk.ConfigUpdateEvent) {
			updateCh <- ev
		},
	})
	if err != nil {
		t.Fatalf("sdk init: %v", err)
	}
	defer sdkClient.Close()

	// Wait for SSE stream
	deadline := time.Now().Add(2 * time.Second)
	for !sdkClient.IsStreamConnected() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !sdkClient.IsStreamConnected() {
		t.Fatalf("expected SSE stream connected")
	}

	// 2. Verify environment isolation: staging is 100%, production is 25% + allowlist/blocklist
	if !sdkClient.EvaluateBool("new-checkout", ffpsdk.EvalContext{UserID: "vip-alice"}, false) {
		t.Fatalf("expected vip-alice allowlisted in prod")
	}
	if sdkClient.EvaluateBool("new-checkout", ffpsdk.EvalContext{UserID: "legacy-bot"}, false) {
		t.Fatalf("expected legacy-bot blocklisted in prod")
	}

	// Staging SDK client sees 100% rollout
	stgClient, err := ffpsdk.NewClient(ctx, ffpsdk.Config{
		SDKKey:  "sdk_stg_ecommerce_001",
		BaseURL: ts.srv.URL,
	})
	if err != nil {
		t.Fatalf("stg sdk init: %v", err)
	}
	defer stgClient.Close()
	if !stgClient.EvaluateBool("new-checkout", ffpsdk.EvalContext{UserID: "random-stg-user"}, false) {
		t.Fatalf("expected staging 100%% enabled")
	}

	// 3. Create a brand new flag via Management API and verify live push
	resp := ts.apiDo(t, http.MethodPost, "/api/v1/projects/ecommerce-core/flags", map[string]interface{}{
		"key":         "instant-pay",
		"name":        "Instant Pay",
		"description": "One-click checkout payment",
		"type":        "boolean",
		"owner":       "payments",
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating flag, got %d", resp.StatusCode)
	}

	// Enable instant-pay to 100% in production
	resp = ts.apiDo(t, http.MethodPatch, "/api/v1/projects/ecommerce-core/environments/production/flags/instant-pay/config", map[string]interface{}{
		"enabled":           true,
		"rolloutPercentage": 100,
		"reason":            "Enable instant-pay for rollout test",
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 updating flag config, got %d", resp.StatusCode)
	}

	// Wait for SSE update on Go SDK
	gotEnabled := false
	timeout := time.After(2 * time.Second)
	for !gotEnabled {
		if sdkClient.EvaluateBool("instant-pay", ffpsdk.EvalContext{UserID: "user-99"}, false) {
			gotEnabled = true
			break
		}
		select {
		case <-updateCh:
		case <-timeout:
			t.Fatalf("SDK did not receive live instant-pay update in time")
		}
	}

	// 4. Configure tight rollback policy (minSamples=20, threshold=10%)
	resp = ts.apiDo(t, http.MethodPut, "/api/v1/projects/ecommerce-core/environments/production/flags/instant-pay/rollback-policy", map[string]interface{}{
		"enabled":                 true,
		"errorRateThreshold":      0.10,
		"windowSeconds":           60,
		"minSamples":              20,
		"cooldownSeconds":         60,
		"action":                  "disable",
		"maxConsecutiveRollbacks": 2,
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 updating policy, got %d", resp.StatusCode)
	}

	// Below minSamples (10 requests, 50% error) must NOT trigger rollback
	for i := 0; i < 10; i++ {
		sdkClient.RecordOutcome("instant-pay", i%2 == 0, 20)
	}
	_ = sdkClient.FlushTelemetry(ctx)
	events, err := ts.rbEngine.EvaluateAll(ctx)
	if err != nil {
		t.Fatalf("EvaluateAll: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("expected 0 rollbacks below minSamples, got %d", len(events))
	}

	// Exceed minSamples with 40% error spike -> must trigger automatic rollback!
	for i := 0; i < 20; i++ {
		sdkClient.RecordOutcome("instant-pay", i >= 8, 120)
	}
	_ = sdkClient.FlushTelemetry(ctx)

	events, err = ts.rbEngine.EvaluateAll(ctx)
	if err != nil {
		t.Fatalf("EvaluateAll spike: %v", err)
	}
	if len(events) != 1 || events[0].FlagKey != "instant-pay" || events[0].TriggerType != "auto" {
		t.Fatalf("expected auto-rollback for instant-pay, got %+v", events)
	}

	// Verify SDK receives rollback notification over SSE and disables instant-pay
	deadline = time.Now().Add(2 * time.Second)
	for sdkClient.EvaluateBool("instant-pay", ffpsdk.EvalContext{UserID: "user-99"}, true) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if sdkClient.EvaluateBool("instant-pay", ffpsdk.EvalContext{UserID: "user-99"}, true) {
		t.Fatalf("expected instant-pay disabled on SDK after auto rollback")
	}

	// 5. Verify audit history contains auto-rollback and manual updates
	logs, err := ts.store.ListAuditLogs(ctx, storage.AuditFilter{FlagKey: "instant-pay"})
	if err != nil || len(logs) < 3 {
		t.Fatalf("expected audit logs for instant-pay, got %d (err=%v)", len(logs), err)
	}
	hasAuto := false
	for _, l := range logs {
		if l.Action == "flag.auto_rollback" && l.ActorType == "system" {
			hasAuto = true
		}
	}
	if !hasAuto {
		t.Fatalf("expected flag.auto_rollback in audit logs")
	}

	// 6. One-click version restore back to v2 (enabled 100%)
	resp = ts.apiDo(t, http.MethodPost, "/api/v1/projects/ecommerce-core/environments/production/flags/instant-pay/restore", map[string]interface{}{
		"version": 2,
		"reason":  "Hotfix deployed, restoring v2",
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 restoring version, got %d", resp.StatusCode)
	}

	// 7. Simulate cache restart / invalidation -> verify recovery from persistent Store
	prodEnv, _ := ts.store.GetEnvironment(ctx, logs[0].ProjectID, "production")
	_ = ts.cache.InvalidateSnapshot(ctx, prodEnv.ID)
	recoveredSnap, err := ts.snapshot.GetSnapshot(ctx, prodEnv.ID)
	if err != nil || recoveredSnap.Flags["instant-pay"].Config.Enabled != true {
		t.Fatalf("expected snapshot recovered from store after cache clear, err=%v", err)
	}

	// 8. Concurrent configuration updates optimistic lock test
	var conflicts atomic.Int32
	var successes atomic.Int32
	var wg sync.WaitGroup
	currentFlag, _ := ts.store.GetFlag(ctx, prodEnv.ProjectID, prodEnv.ID, "instant-pay")
	expectedVer := currentFlag.Config.Version
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r := ts.apiDo(t, http.MethodPatch, "/api/v1/projects/ecommerce-core/environments/production/flags/instant-pay/config", map[string]interface{}{
				"rolloutPercentage": 10 * (idx + 1),
				"expectedVersion":   expectedVer,
				"reason":            fmt.Sprintf("concurrent-%d", idx),
			})
			r.Body.Close()
			if r.StatusCode == http.StatusConflict {
				conflicts.Add(1)
			} else if r.StatusCode == http.StatusOK {
				successes.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if successes.Load() != 1 || conflicts.Load() != 4 {
		t.Fatalf("expected 1 success and 4 conflicts on concurrent optimistic updates, got %d successes / %d conflicts", successes.Load(), conflicts.Load())
	}

	// 9. Disconnect server -> verify SDK local cache resilience
	ts.srv.CloseClientConnections()
	ts.srv.Close()
	time.Sleep(50 * time.Millisecond)
	offlineRes := sdkClient.EvaluateWithReason("new-checkout", ffpsdk.EvalContext{UserID: "vip-alice"}, false)
	if string(offlineRes.Value) != "true" {
		t.Fatalf("expected cached true during server outage, got %s", offlineRes.Value)
	}
	_ = domain.ReasonFallbackCached
}

func TestSnapshotRefreshBroadcastOnReconnectRecovery(t *testing.T) {
	ts := newTestStack(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	refreshSeen := make(chan ffpsdk.ConfigUpdateEvent, 4)
	sdkClient, err := ffpsdk.NewClient(ctx, ffpsdk.Config{
		SDKKey:  "sdk_prod_ecommerce_001",
		BaseURL: ts.srv.URL,
		OnUpdate: func(ev ffpsdk.ConfigUpdateEvent) {
			refreshSeen <- ev
		},
	})
	if err != nil {
		t.Fatalf("sdk init: %v", err)
	}
	defer sdkClient.Close()

	deadline := time.Now().Add(2 * time.Second)
	for !sdkClient.IsStreamConnected() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	// Simulate an out-of-band DB update while Redis was down, followed by Redis pubsub reconnect
	// emitting a cluster-wide snapshot_refresh (EnvironmentID == "").
	proj, _ := ts.store.GetProjectByKey(ctx, "ecommerce-core")
	env, _ := ts.store.GetEnvironment(ctx, proj.ID, "production")
	pct := 100.0
	_, _, err = ts.store.UpdateFlagConfig(ctx, proj.ID, env.ID, "new-checkout", storage.UpdateFlagConfigInput{
		RolloutPercentage: &pct,
		Reason:            "Out-of-band update during cache outage",
		Actor:             "admin@featureflags.dev",
	})
	if err != nil {
		t.Fatalf("UpdateFlagConfig: %v", err)
	}
	_ = ts.cache.InvalidateSnapshot(ctx, env.ID)

	// Emit cluster-wide snapshot_refresh (empty EnvironmentID)
	_ = ts.cache.PublishConfigUpdate(ctx, domain.ConfigUpdateEvent{
		Type:      "snapshot_refresh",
		Timestamp: time.Now().UTC(),
	})

	select {
	case ev := <-refreshSeen:
		if ev.Type != "snapshot_refresh" {
			t.Fatalf("expected snapshot_refresh event, got %s", ev.Type)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for snapshot_refresh broadcast")
	}

	// SDK should now fetch the updated snapshot and evaluate new-checkout at 100%
	deadline = time.Now().Add(2 * time.Second)
	for !sdkClient.EvaluateBool("new-checkout", ffpsdk.EvalContext{UserID: "any-user-after-recovery"}, false) && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if !sdkClient.EvaluateBool("new-checkout", ffpsdk.EvalContext{UserID: "any-user-after-recovery"}, false) {
		t.Fatalf("expected SDK to recover latest 100%% config after snapshot_refresh")
	}
}
