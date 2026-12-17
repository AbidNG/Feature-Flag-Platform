package ffpsdk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func sampleSnapshot(version int64, rollout float64, enabled bool) EnvironmentSnapshot {
	return EnvironmentSnapshot{
		ProjectKey:     "ecommerce-core",
		EnvironmentKey: "production",
		Version:        version,
		GeneratedAt:    time.Now().UTC(),
		Flags: map[string]FlagBundle{
			"new-checkout": {
				Flag: Flag{
					ID:   "f-1",
					Key:  "new-checkout",
					Name: "New Checkout",
					Type: FlagTypeBoolean,
					Variations: []Variation{
						{Key: "on", Name: "On", Value: json.RawMessage(`true`)},
						{Key: "off", Name: "Off", Value: json.RawMessage(`false`)},
					},
					DefaultVariationKey: "off",
				},
				Config: FlagConfig{
					ID:                      "c-1",
					FlagID:                  "f-1",
					EnvironmentID:           "e-1",
					Enabled:                 enabled,
					OffVariationKey:         "off",
					FallthroughVariationKey: "off",
					RolloutPercentage:       rollout,
					RolloutVariationKey:     "on",
					Salt:                    "salt-v1",
					Allowlist:               []string{"vip-1"},
					Blocklist:               []string{"blocked-1"},
					Version:                 version,
				},
			},
		},
	}
}

func TestGoSDKLiveSSEFallbackAndConcurrency(t *testing.T) {
	var mu sync.Mutex
	currentSnap := sampleSnapshot(1, 0, true)
	var sseEvents = make(chan ConfigUpdateEvent, 8)
	var stopSSE = make(chan struct{})
	var telemetryHits atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/sdk/snapshot":
			mu.Lock()
			s := currentSnap
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(s)
		case "/api/v1/sdk/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			mu.Lock()
			s := currentSnap
			mu.Unlock()
			b, _ := json.Marshal(s)
			_, _ = fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", b)
			flusher.Flush()
			for {
				select {
				case <-r.Context().Done():
					return
				case <-stopSSE:
					return
				case ev := <-sseEvents:
					eb, _ := json.Marshal(ev)
					_, _ = fmt.Fprintf(w, "event: config_update\ndata: %s\n\n", eb)
					flusher.Flush()
				}
			}
		case "/api/v1/sdk/telemetry":
			telemetryHits.Add(1)
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	defer srv.Close()

	var updateCh = make(chan ConfigUpdateEvent, 4)
	client, err := NewClient(context.Background(), Config{
		SDKKey:                 "sdk_prod_test",
		BaseURL:                srv.URL,
		PollingInterval:        10 * time.Second,
		TelemetryFlushInterval: 10 * time.Second,
		OnUpdate: func(ev ConfigUpdateEvent) {
			updateCh <- ev
		},
	})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	defer client.Close()

	// Allowlist vs regular user at 0%
	if !client.EvaluateBool("new-checkout", EvalContext{UserID: "vip-1"}, false) {
		t.Fatalf("expected vip-1 allowlisted")
	}
	if client.EvaluateBool("new-checkout", EvalContext{UserID: "regular-1"}, false) {
		t.Fatalf("expected regular-1 false at 0%%")
	}

	// Wait for SSE stream connection
	deadline := time.Now().Add(2 * time.Second)
	for !client.IsStreamConnected() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !client.IsStreamConnected() {
		t.Fatalf("SSE stream failed to connect")
	}

	// Push live SSE update to version 2 (100% rollout)
	updatedSnap := sampleSnapshot(2, 100, true)
	mu.Lock()
	currentSnap = updatedSnap
	mu.Unlock()
	b := updatedSnap.Flags["new-checkout"]
	sseEvents <- ConfigUpdateEvent{
		Type:    "flag_updated",
		FlagKey: "new-checkout",
		Version: 2,
		Bundle:  &b,
	}

	select {
	case <-updateCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for SSE config update")
	}

	if !client.EvaluateBool("new-checkout", EvalContext{UserID: "regular-1"}, false) {
		t.Fatalf("expected regular-1 true after live 100%% update")
	}

	// Stale version 1 update must be ignored
	oldB := sampleSnapshot(1, 0, false).Flags["new-checkout"]
	sseEvents <- ConfigUpdateEvent{
		Type:    "flag_updated",
		FlagKey: "new-checkout",
		Version: 1,
		Bundle:  &oldB,
	}
	time.Sleep(40 * time.Millisecond)
	if client.CachedVersion() != 2 {
		t.Fatalf("expected cached version 2, got %d", client.CachedVersion())
	}

	// Concurrent evaluations
	var wg sync.WaitGroup
	for g := 0; g < 20; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				_ = client.EvaluateBool("new-checkout", EvalContext{UserID: fmt.Sprintf("u-%d-%d", id, i)}, false)
			}
		}(g)
	}
	wg.Wait()

	// Telemetry flush
	client.RecordError("new-checkout", 14.2)
	if err := client.FlushTelemetry(context.Background()); err != nil {
		t.Fatalf("FlushTelemetry failed: %v", err)
	}
	if telemetryHits.Load() == 0 {
		t.Fatalf("expected telemetry upload")
	}

	// Server outage fallback to local cache
	close(stopSSE)
	srv.CloseClientConnections()
	srv.Close()
	time.Sleep(40 * time.Millisecond)
	res := client.EvaluateWithReason("new-checkout", EvalContext{UserID: "regular-1"}, false)
	if string(res.Value) != "true" {
		t.Fatalf("expected cached true during outage, got %s", res.Value)
	}
}
