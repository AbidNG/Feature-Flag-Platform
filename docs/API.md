# API Documentation — Feature Flag Platform

Base URL: `http://localhost:8080` (unified) or `http://localhost:8081` (Management API) / `http://localhost:8080` (SDK & Evaluation Service) in Docker Compose.

## 1. Authentication

### Management Endpoints
- `POST /api/v1/auth/login`
  - Request: `{ "email": "admin@featureflags.dev", "password": "admin123" }`
  - Response: `{ "token": "<jwt>", "user": { "id", "email", "name", "role" } }`
- Pass `Authorization: Bearer <jwt>` or `X-Admin-API-Key: <admin_key>` on management requests.

### SDK Endpoints
- Pass `X-SDK-Key: <env_sdk_key>` (e.g., `sdk_prod_ecommerce_001`) or `Authorization: Bearer <env_sdk_key>`.

---

## 2. Management API

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/api/v1/projects` | List all projects |
| `POST` | `/api/v1/projects` | Create project + default `development`, `staging`, `production` environments |
| `GET` | `/api/v1/projects/{projectKey}/environments` | List environments and SDK keys |
| `GET` | `/api/v1/projects/{projectKey}/environments/{envKey}/flags` | List all flags + configs + rollback policies in an environment |
| `POST` | `/api/v1/projects/{projectKey}/flags` | Create a feature flag (`boolean`, `string`, `number`, `json`) |
| `GET` | `/api/v1/projects/{projectKey}/environments/{envKey}/flags/{flagKey}` | Get flag details, config, policy, and live health |
| `PATCH` | `/api/v1/projects/{projectKey}/flags/{flagKey}` | Update flag metadata (name, description, owner, variations) |
| `DELETE` | `/api/v1/projects/{projectKey}/flags/{flagKey}` | Archive flag |
| `PATCH` | `/api/v1/projects/{projectKey}/environments/{envKey}/flags/{flagKey}/config` | Update toggle, rollout %, allowlist, blocklist, targeting rules, prerequisites (`expectedVersion` supported) |
| `GET` | `/api/v1/projects/{projectKey}/environments/{envKey}/flags/{flagKey}/versions` | List immutable version snapshots |
| `POST` | `/api/v1/projects/{projectKey}/environments/{envKey}/flags/{flagKey}/restore` | One-click restore to a previous version `{ "version": 2, "reason": "..." }` |
| `PUT` | `/api/v1/projects/{projectKey}/environments/{envKey}/flags/{flagKey}/rollback-policy` | Configure automated rollback thresholds & safeguards |
| `POST` | `/api/v1/projects/{projectKey}/environments/{envKey}/flags/{flagKey}/rollback` | Trigger immediate manual rollback |
| `GET` | `/api/v1/projects/{projectKey}/environments/{envKey}/health` | Live rollout telemetry & history per flag |
| `POST` | `/api/v1/projects/{projectKey}/environments/{envKey}/evaluate-preview` | Admin playground evaluation with reason & bucket |
| `GET` | `/api/v1/projects/{projectKey}/rollbacks` | List automated and manual rollback events |
| `POST` | `/api/v1/rollbacks/{eventID}/acknowledge` | Acknowledge rollback event & unlock policy |
| `GET` | `/api/v1/audit-logs` | Query audit logs (`projectKey`, `envKey`, `flagKey`, `action`, `limit`) |

---

## 3. SDK, Distribution & Telemetry API

### `GET /api/v1/sdk/snapshot`
Returns the full `EnvironmentSnapshot` for the authenticated SDK key.
- Supports `If-None-Match: "v<N>"` and `?sinceVersion=<N>`, returning `304 Not Modified` when unchanged.

### `GET /api/v1/sdk/stream`
Server-Sent Events (SSE) stream:
- Emits `event: snapshot` immediately on connect with the full `EnvironmentSnapshot`.
- Emits `event: config_update` with `ConfigUpdateEvent` JSON whenever any flag is created, updated, deleted, or rolled back.
- Emits `: heartbeat <unix_ts>` comments every 15 seconds.

### `POST /api/v1/sdk/evaluate`
Remote evaluation of a single flag:
```json
{
  "flagKey": "new-checkout",
  "context": {
    "userId": "user-123",
    "organization": "acme-corp",
    "country": "US",
    "attributes": { "tier": "enterprise" }
  }
}
```
Response:
```json
{
  "flagKey": "new-checkout",
  "value": true,
  "variationKey": "on",
  "reason": "TARGETING_MATCH",
  "ruleId": "rule-beta-org",
  "version": 2
}
```

### `POST /api/v1/sdk/evaluate-all`
Evaluates every flag in the environment for the supplied `context`.

### `POST /api/v1/sdk/telemetry`
Ingests batched request counts, error counts, and latency samples from SDKs:
```json
{
  "metrics": [
    {
      "flagKey": "new-checkout",
      "variationKey": "on",
      "count": 100,
      "errors": 12,
      "latencyMs": 45.2,
      "maxLatencyMs": 120.0
    }
  ]
}
```

---

## 4. Health & Observability
- `GET /healthz` — Liveness probe
- `GET /readyz` — Readiness probe (verifies store connectivity)
- `GET /metrics` — Prometheus metrics (`ffp_flag_evaluations_total`, `ffp_flag_evaluation_duration_seconds`, `ffp_sdk_errors_total`, `ffp_rollbacks_total`, `ffp_active_sse_clients`)
