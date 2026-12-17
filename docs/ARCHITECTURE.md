# Architecture — Feature Flag Platform

## 1. System Overview

The **Feature Flag Platform** is a distributed progressive delivery and feature management system designed for low-latency flag evaluation, real-time configuration propagation, strict environment isolation, and automated production safety via error-rate rollback.

```mermaid
flowchart LR
    Dashboard["React + Tailwind Dashboard"] -->|JWT / REST| Mgmt["Management API (Go)"]
    Mgmt -->|Read/Write Config, Audit, Versions| PG[("PostgreSQL 16")]
    Mgmt -->|Invalidate & Publish Event| Redis[("Redis 7 Cache + Pub/Sub")]

    Redis -->|Pub/Sub Channel: ffp:config_updates| Dist["Distribution Service (Go)"]
    Dist -->|SSE /api/v1/sdk/stream| GoSDK["Go SDK (In-Memory Cache)"]
    Dist -->|SSE /api/v1/sdk/stream| TSSDK["TypeScript SDK (In-Memory Cache)"]

    GoSDK -.->|Polling Fallback / ETag| Eval["Evaluation Service (Go)"]
    TSSDK -.->|Telemetry Batches| Eval
    Eval -->|Cache-Aside Snapshots| Redis

    Eval -->|Record Errors & Latency| Telemetry["Sliding-Window Telemetry Tracker"]
    Telemetry --> Rollback["Automated Rollback Engine"]
    Rollback -->|Auto-Disable / Revert / Reduce %| PG
    Rollback -->|Broadcast Rollback Event| Redis

    Prom["Prometheus"] -->|Scrape /metrics| Mgmt
    Prom -->|Scrape /metrics| Eval
    Prom -->|Scrape /metrics| Dist
    Prom -->|Scrape /metrics| Rollback
    Grafana["Grafana"] --> Prom
```

## 2. Independently Scalable Components

The Go backend (`backend/cmd/server/main.go`) supports `SERVICE_MODE` (`all`, `management`, `evaluation`, `distribution`, `rollback`) so all components can run either as a unified binary for local development or as independently scalable microservices in Docker Compose / Kubernetes:

1. **Management API (`SERVICE_MODE=management`)**:
   - Handles projects, environments, flags, targeting rules, prerequisites, version restoration, rollback policies, and audit log queries.
   - Enforces JWT + RBAC (`admin`, `editor`, `viewer`), optimistic concurrency (`expectedVersion`), and prerequisite DAG cycle detection.
2. **Feature Evaluation Service (`SERVICE_MODE=evaluation`)**:
   - Evaluates flags purely in-memory against cached `EnvironmentSnapshot` payloads without touching PostgreSQL during normal SDK traffic.
   - Uses L1 in-memory cache + L2 Redis cache (`ffp:snapshot:<envID>`).
3. **Configuration Distribution Service (`SERVICE_MODE=distribution`)**:
   - Maintains long-lived Server-Sent Events (SSE) streams (`/api/v1/sdk/stream`) for connected Go & TypeScript SDKs.
   - Subscribes to Redis Pub/Sub (`ffp:config_updates`) so any horizontal Management API or Rollback Engine instance fans out updates to every connected SDK within milliseconds.
   - Serves `/api/v1/sdk/snapshot` with `ETag` and `sinceVersion` (`304 Not Modified`) for polling fallback.
4. **Automated Rollback Engine (`SERVICE_MODE=rollback`)**:
   - Continuously monitors sliding-window request counts, error rates, and p95 latency per `(environment, flag)`.
   - Protects production with safeguards:
     - **Minimum sample size (`minSamples`)**: prevents premature triggers on low traffic.
     - **Sliding evaluation window (`windowSeconds`)**: isolates recent regressions.
     - **Cooldown period (`cooldownSeconds`)**: prevents flapping.
     - **Loop prevention (`maxConsecutiveRollbacks` + `lockedUntilAck`)**: halts repeated auto-rollbacks until an operator acknowledges or updates the flag.
   - Supports three mitigation actions: `disable`, `revert_previous`, and `reduce_percentage`.
5. **Developer SDKs (`sdks/go`, `sdks/typescript`)**:
   - Zero-dependency local evaluators using identical SHA-256 deterministic bucketing (`SHA-256(flagKey + ":" + salt + ":" + userId)` -> `[0.000, 99.999]`).
   - Monotonic configuration version guard (`incoming.version > cached.version`) prevents stale updates.
   - Resilient fallback to local cache (`FALLBACK_CACHED`) or code defaults (`FALLBACK_DEFAULT`) during network outages.
6. **PostgreSQL & Redis**:
   - PostgreSQL stores projects, environments, flags, environment-specific configs, immutable `flag_versions`, `audit_logs`, `rollback_policies`, `rollback_events`, and `telemetry_buckets`.
   - Redis caches compiled snapshots and coordinates invalidation/push events via Pub/Sub.

## 3. Evaluation Precedence

```mermaid
flowchart TD
    A["Evaluate(flagKey, context)"] --> B{"Flag exists?"}
    B -- No --> R1["Return default / FLAG_NOT_FOUND"]
    B -- Yes --> C{"Config enabled?"}
    C -- No --> R2["Off variation / DISABLED"]
    C -- Yes --> D{"Prerequisites met?"}
    D -- No --> R3["Off variation / PREREQUISITE_FAILED"]
    D -- Yes --> E{"User in blocklist?"}
    E -- Yes --> R4["Off variation / BLOCKLIST"]
    E -- No --> F{"User in allowlist?"}
    F -- Yes --> R5["Rollout variation / ALLOWLIST"]
    F -- No --> G{"Targeting rules match?"}
    G -- Yes --> R6["Rule variation / TARGETING_MATCH"]
    G -- No --> H{"Bucket < rolloutPercentage?"}
    H -- Yes --> R7["Rollout variation / PERCENTAGE_ROLLOUT"]
    H -- No --> R8["Fallthrough variation / FALLTHROUGH"]
```

## 4. Architectural Decisions

- **Deterministic SHA-256 Bucketing**: Selected over non-cryptographic hashes because SHA-256 is standardized identically across Go (`crypto/sha256`) and TypeScript (pure TS + Web Crypto / Node), guaranteeing 100% identical bucket assignment across polyglot SDKs and monotonic expansion from `5% -> 25% -> 50% -> 100%`.
- **SDK Local Evaluation + SSE**: Instead of making network RPCs on every flag check, SDKs hold a versioned `EnvironmentSnapshot` in memory and receive deltas/snapshots via SSE. This achieves sub-microsecond evaluation latency and full resilience during control-plane outages.
- **Pluggable Storage & Cache**: `storage.Store` and `cache.ConfigCache` interfaces allow running PostgreSQL + Redis in production (`docker-compose.yml`) and deterministic zero-dependency in-memory drivers in CI/unit tests.
