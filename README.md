# Feature Flag Platform

**A Distributed Feature Management, Progressive Delivery, and Automated Rollback System**

Built with Go, TypeScript, React + Tailwind CSS, PostgreSQL, Redis, Server-Sent Events (SSE), Prometheus, and Grafana.

---

## Key Capabilities

- **Feature Flag Management**: Boolean, string, number, and JSON flags organized by project and isolated environments (`development`, `staging`, `production`), with flag prerequisites (cycle-checked), owners, tags, and optimistic concurrency control.
- **Deterministic Percentage Rollouts**: SHA-256 consistent bucketing (`0.000%–99.999%`) ensures stable user assignment and monotonic expansion (`5% → 25% → 50% → 100%`), combined with allowlists, blocklists, and multi-attribute targeting rules.
- **Real-Time Live Updates**: SSE streaming (`/api/v1/sdk/stream`) backed by Redis Pub/Sub pushes updates and automated rollbacks to connected Go and TypeScript SDKs in milliseconds, with `ETag` / `sinceVersion` polling fallback and monotonic version guards.
- **Automated Rollback Engine**: Monitors sliding-window error rates and p95 latency with safeguards (minimum sample size, evaluation window, cooldown period, and max consecutive rollback lock). Supports `disable`, `revert_previous`, and `reduce_percentage` mitigations.
- **Immutable Audit & Version History**: Every manual change, automated rollback, and 1-click version restoration is recorded with before/after JSON snapshots and actor attribution.
- **Polyglot SDKs**: Zero-runtime-dependency **TypeScript SDK** (`sdks/typescript`) and **Go SDK** (`sdks/go`) with local snapshot caching, offline fallback (`FALLBACK_CACHED` / `FALLBACK_DEFAULT`), evaluation reason debugging, and telemetry batching.
- **Admin Dashboard**: React + TypeScript + Tailwind CSS UI (`dashboard/`) with Overview, Feature Flag Editor & Evaluation Playground, Rollout Health Monitor (with simulated error-spike testing), and Audit Log diff viewer.

---

## Repository Structure

```text
├── backend/                    # Go backend (Management, Evaluation, Distribution, Rollback)
│   ├── cmd/server/             # Unified/modular entrypoint (SERVICE_MODE=all|management|evaluation|distribution|rollback)
│   ├── internal/
│   │   ├── api/                # REST + SSE + Prometheus HTTP server
│   │   ├── auth/               # JWT + RBAC + API key / SDK key auth
│   │   ├── cache/              # L1 Memory + Redis L2 & Pub/Sub cache
│   │   ├── distribution/       # SSE hub & fan-out
│   │   ├── domain/             # Core models
│   │   ├── evaluator/          # Pure in-memory evaluation engine + unit tests
│   │   ├── integration/        # E2E integration, failure-recovery, and load tests
│   │   ├── metrics/            # Prometheus collectors
│   │   ├── rollback/           # Automated rollback engine & safeguards
│   │   ├── service/            # Cache-aside snapshot coordinator
│   │   ├── storage/            # Store interface, seed data, memory & postgres drivers
│   │   └── telemetry/          # Sliding-window metrics tracker
│   └── migrations/             # PostgreSQL SQL schema (001_init.sql)
├── sdks/
│   ├── typescript/             # @ffp/sdk TypeScript SDK + tests
│   └── go/                     # Go SDK + race tests
├── dashboard/                  # React + TypeScript + Tailwind CSS web dashboard
├── examples/
│   ├── typescript-app/         # Sample TypeScript integration
│   └── go-app/                 # Sample Go integration
├── monitoring/                 # Prometheus scrape config & Grafana dashboard provisioning
├── docs/                       # Architecture diagrams, API docs, load test report
├── scripts/e2e_demo.sh         # Automated end-to-end demo script
└── docker-compose.yml          # Full distributed stack (Postgres, Redis, 4 Go services, Dashboard, Prometheus, Grafana)
```

---

## Quick Start

### 1. Full Stack with Docker Compose
```bash
docker compose up --build
```

> **Security Notice (Local Demo Credentials Only):**
> The default admin login (`admin@featureflags.dev` / `admin123`), PostgreSQL password (`ffp_secret_password`), JWT secret (`ffp-dev-jwt-secret-key` / `ffp-production-jwt-secret-change-me`), admin API key (`ffp-admin-key-dev`), and seeded demo SDK keys (`sdk_*_ecommerce_001`) are **local demo credentials only**. Never use them in production — override `ADMIN_PASSWORD`, `POSTGRES_PASSWORD`, `JWT_SECRET`, and `ADMIN_API_KEY` via your secrets manager or environment before deploying.
- **Dashboard**: http://localhost:3000 (default login: `admin@featureflags.dev` / `admin123`)
- **Evaluation & SDK API**: http://localhost:8080
- **Management API**: http://localhost:8081
- **Distribution SSE Service**: http://localhost:8082
- **Rollback Engine**: http://localhost:8083
- **Prometheus**: http://localhost:9090
- **Grafana**: http://localhost:3001 (`admin` / `admin`)

### 2. Local Development (Zero External Dependencies)
Start the backend in in-memory mode (auto-seeds `ecommerce-core` project and demo flags):
```bash
cd backend && STORAGE_MODE=memory go run ./cmd/server
```
In another terminal, start the dashboard:
```bash
cd dashboard && npm install && npm run dev
```
Open http://localhost:5173 and sign in with `admin@featureflags.dev` / `admin123`.

### 3. Run End-to-End Automated Demo
```bash
chmod +x scripts/e2e_demo.sh
./scripts/e2e_demo.sh
```

---

## SDK Usage

### TypeScript SDK
```typescript
import { FeatureFlagClient } from "@ffp/sdk";

const client = new FeatureFlagClient({
  sdkKey: "sdk_prod_ecommerce_001",
  baseUrl: "http://localhost:8080",
});
await client.init();

const enabled = await client.evaluate("new-checkout", { userId: "user-123" }, false);
if (enabled) {
  // Serve new checkout experience
}
```

### Go SDK
```go
client, err := ffpsdk.NewClient(ctx, ffpsdk.Config{
    SDKKey:  "sdk_prod_ecommerce_001",
    BaseURL: "http://localhost:8080",
})
enabled := client.EvaluateBool("new-checkout", ffpsdk.EvalContext{UserID: "user-123"}, false)
```

---

## Running Tests

```bash
# Go Backend Unit, Integration & Failure-Recovery Tests (with race detector)
cd backend && go test -race -v ./internal/evaluator/... ./internal/integration/...

# Go Load Test (160k local SDK evals + 4k concurrent HTTP evals)
cd backend && go test -v ./internal/integration -run TestHighThroughputEvaluationLoad

# Go SDK Tests
cd sdks/go && go test -race -v ./...

# TypeScript SDK Tests
cd sdks/typescript && npm test

# Dashboard Production Build Check
cd dashboard && npm run build
```

---

## Documentation
- [Architecture & Design Decisions](docs/ARCHITECTURE.md)
- [REST & SSE API Reference](docs/API.md)
- [Load Testing & Performance Report](docs/LOAD_TEST_REPORT.md)
