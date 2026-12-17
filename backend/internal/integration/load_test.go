package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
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

func TestHighThroughputEvaluationLoad(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	store := memory.New()
	_ = storage.SeedDemoData(ctx, store, auth.HashPassword("admin123"))
	memCache := cache.NewMemory()
	evalEng := evaluator.New()
	snapSvc := service.NewSnapshotService(store, memCache)
	hub := distribution.NewHub(memCache)
	hub.Start(ctx)
	tracker := telemetry.NewTracker(store)
	rbEng := rollback.NewEngine(store, tracker, snapSvc, 5*time.Second)
	authMgr := auth.NewManager("secret", "key")
	srv := api.NewServer(store, memCache, evalEng, snapSvc, hub, tracker, rbEng, authMgr, api.ModeAll)

	ts := httptest.NewServer(srv)
	defer func() {
		ts.CloseClientConnections()
		ts.Close()
	}()

	// 1. Local SDK Load Test (simulates real production SDK evaluations across 32 concurrent workers)
	sdkClient, err := ffpsdk.NewClient(ctx, ffpsdk.Config{
		SDKKey:  "sdk_prod_ecommerce_001",
		BaseURL: ts.URL,
	})
	if err != nil {
		t.Fatalf("sdk init: %v", err)
	}
	defer sdkClient.Close()

	const workers = 32
	const opsPerWorker = 5000 // 160,000 total evaluations
	latencies := make([]float64, 0, workers*opsPerWorker)
	var latMu sync.Mutex
	var totalOps atomic.Int64

	start := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			localLat := make([]float64, 0, opsPerWorker)
			for i := 0; i < opsPerWorker; i++ {
				t0 := time.Now()
				_ = sdkClient.EvaluateBool("new-checkout", ffpsdk.EvalContext{
					UserID:       fmt.Sprintf("load-user-%d-%d", wid, i%1000),
					Organization: "acme-corp",
					Country:      "US",
				}, false)
				localLat = append(localLat, float64(time.Since(t0).Nanoseconds())/1e6)
				totalOps.Add(1)
			}
			latMu.Lock()
			latencies = append(latencies, localLat...)
			latMu.Unlock()
		}(w)
	}
	wg.Wait()
	elapsed := time.Since(start)
	throughput := float64(totalOps.Load()) / elapsed.Seconds()

	sort.Float64s(latencies)
	p50 := latencies[len(latencies)/2]
	p95 := latencies[int(float64(len(latencies))*0.95)]
	p99 := latencies[int(float64(len(latencies))*0.99)]

	t.Logf("SDK Local Load Test: %d evals in %v => %.0f evals/sec | p50=%.4fms p95=%.4fms p99=%.4fms",
		totalOps.Load(), elapsed, throughput, p50, p95, p99)

	if throughput < 10000 {
		t.Fatalf("expected >= 10,000 evals/sec, got %.0f", throughput)
	}

	// 2. Remote HTTP Evaluation Load Test (5,000 concurrent HTTP evaluations)
	const httpWorkers = 16
	const httpOpsPerWorker = 250 // 4,000 HTTP requests
	var httpTotal atomic.Int64
	var httpErrors atomic.Int64
	httpClient := &http.Client{
		Transport: &http.Transport{MaxIdleConnsPerHost: 64},
	}

	hStart := time.Now()
	var hwg sync.WaitGroup
	for w := 0; w < httpWorkers; w++ {
		hwg.Add(1)
		go func(wid int) {
			defer hwg.Done()
			payload, _ := json.Marshal(map[string]interface{}{
				"flagKey": "new-checkout",
				"context": domain.EvalContext{UserID: fmt.Sprintf("http-u-%d", wid), Country: "US"},
			})
			for i := 0; i < httpOpsPerWorker; i++ {
				req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/sdk/evaluate", bytes.NewReader(payload))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-SDK-Key", "sdk_prod_ecommerce_001")
				resp, err := httpClient.Do(req)
				if err != nil || resp.StatusCode != 200 {
					httpErrors.Add(1)
				}
				if resp != nil {
					resp.Body.Close()
				}
				httpTotal.Add(1)
			}
		}(w)
	}
	hwg.Wait()
	hElapsed := time.Since(hStart)
	hRate := float64(httpTotal.Load()) / hElapsed.Seconds()

	t.Logf("HTTP Evaluation Load Test: %d requests in %v => %.0f req/sec (errors=%d)",
		httpTotal.Load(), hElapsed, hRate, httpErrors.Load())

	if httpErrors.Load() > 0 {
		t.Fatalf("expected 0 HTTP load test errors, got %d", httpErrors.Load())
	}
}
