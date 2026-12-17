# Load Testing & Performance Report

## Test Environment
- **Platform**: Darwin arm64 (Apple Silicon)
- **Go Runtime**: `go1.27.5`
- **Test Harness**: `backend/internal/integration/load_test.go` (`TestHighThroughputEvaluationLoad`)
- **Evaluation Target**: `new-checkout` boolean flag with allowlist, blocklist, targeting rule, and 25% SHA-256 rollout.

## 1. Go SDK Local Cache Evaluation (32 Concurrent Goroutines — Local Benchmark)
- **Total Evaluations**: `160,000` (32 workers × 5,000 evaluations)
- **Total Duration**: `69.86 ms`
- **Measured Local Throughput**: **2,290,209 evaluations / second**
- **Latency Distribution**:
  - **p50**: `0.0012 ms`
  - **p95**: `0.0271 ms`
  - **p99**: `0.3490 ms`
- **Errors**: `0`

## 2. Remote HTTP Evaluation Service (16 Concurrent Workers — Local Benchmark)
- **Total Requests**: `4,000` (`POST /api/v1/sdk/evaluate`)
- **Total Duration**: `62.95 ms`
- **Measured Local Throughput**: **63,544 requests / second**
- **Errors**: `0`

> Note: These are local Mac benchmark measurements on `127.0.0.1` (`httptest.Server`), not production throughput guarantees.

## 3. Correctness, Parity & Docker Distributed Verification
- `cd backend && go test -race -v ./internal/evaluator/...` — Passed.
- `cd backend && go test -race -v ./internal/integration -run "TestEndToEnd|TestSnapshotRefresh"` — Passed (`TestEndToEndLiveUpdatesRollbackAuditAndRecovery` + `TestSnapshotRefreshBroadcastOnReconnectRecovery`).
- `cd sdks/go && go test -race -v ./...` — Passed (`0.11s`).
- `cd sdks/typescript && npm test` — Passed (3/3 suites).
- `node scripts/verify_sdk_parity.mjs` — Passed (100% identical SHA-256 buckets, values, and reasons across 503 contexts / 1,006 evaluations).
- **Docker Compose 9-Container Stack** (`postgres:16-alpine`, `redis:7-alpine`, `management-api`, `evaluation-service`, `distribution-service`, `rollback-engine`, `dashboard`, `prometheus`, `grafana`):
  - All 9 containers started and passed `/healthz`, `/readyz`, and Prometheus `up` target checks.
  - PostgreSQL migrations created all 10 tables and seeded 1 project, 3 environments, 4 flags, 12 configs, and 12 rollback policies.
  - Live cross-container push (`management-api` → Redis Pub/Sub → `distribution-service` SSE → TypeScript SDK via Nginx gateway) verified.
  - Redis restart recovery (`docker compose restart redis`) verified: L1 cache cleared, `snapshot_refresh` emitted, and connected TypeScript SDK converged to updated PostgreSQL state.
  - Cross-container real SDK telemetry (`evaluation-service` → Redis sliding window → `rollback-engine` → PostgreSQL + Redis Pub/Sub → `distribution-service` SSE → TypeScript SDK) verified (`12/35` failed requests, `34.29%` error rate > `5.00%` threshold triggered automatic rollback).
