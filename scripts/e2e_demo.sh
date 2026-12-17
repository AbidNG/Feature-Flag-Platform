#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PORT="${FFP_DEMO_PORT:-18080}"
BASE_URL="http://127.0.0.1:${PORT}"

echo "==> Building & starting Feature Flag Platform server on ${BASE_URL} (in-memory mode)..."
go -C "${ROOT_DIR}/backend" build -o /tmp/ffp-demo-server ./cmd/server
PORT="${PORT}" STORAGE_MODE=memory ROLLBACK_INTERVAL_MS=500 \
  /tmp/ffp-demo-server > /tmp/ffp-demo-server.log 2>&1 &
SERVER_PID=$!

cleanup() {
  echo "==> Stopping demo server (pid=${SERVER_PID})..."
  kill "${SERVER_PID}" >/dev/null 2>&1 || true
  wait "${SERVER_PID}" >/dev/null 2>&1 || true
  rm -f /tmp/ffp-demo-server
}
trap cleanup EXIT

for i in $(seq 1 30); do
  if curl -fsS "${BASE_URL}/healthz" >/dev/null 2>&1; then
    break
  fi
  sleep 0.2
done

echo "==> 1. Logging in to Management API..."
TOKEN=$(curl -fsS -X POST "${BASE_URL}/api/v1/auth/login" \
  -H "Content-Type: application/json" \
  -d '{"email":"admin@featureflags.dev","password":"admin123"}' | node -e "const d=JSON.parse(require('fs').readFileSync(0,'utf8')); console.log(d.token)")

echo "==> 2. Running TypeScript SDK sample app..."
FFP_BASE_URL="${BASE_URL}" FFP_SDK_KEY="sdk_prod_ecommerce_001" \
  node "${ROOT_DIR}/examples/typescript-app/index.ts"

echo "==> 3. Running Go SDK sample app..."
FFP_BASE_URL="${BASE_URL}" FFP_SDK_KEY="sdk_prod_ecommerce_001" \
  go -C "${ROOT_DIR}/examples/go-app" run .

echo "==> 4. Creating flag 'demo-express-pay' and enabling 25% rollout..."
curl -fsS -X POST "${BASE_URL}/api/v1/projects/ecommerce-core/flags" \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"key":"demo-express-pay","name":"Demo Express Pay","type":"boolean"}' >/dev/null

curl -fsS -X PATCH "${BASE_URL}/api/v1/projects/ecommerce-core/environments/production/flags/demo-express-pay/config" \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"enabled":true,"rolloutPercentage":25,"reason":"Canary 25% rollout"}' >/dev/null

echo "==> 5. Simulating 35% production error spike (40 samples, 14 errors)..."
curl -fsS -X POST "${BASE_URL}/api/v1/sdk/telemetry" \
  -H "X-SDK-Key: sdk_prod_ecommerce_001" \
  -H "Content-Type: application/json" \
  -d '{"metrics":[{"flagKey":"demo-express-pay","count":40,"errors":14,"latencyMs":110,"maxLatencyMs":210}]}' >/dev/null

echo "==> 6. Waiting for automated rollback engine..."
sleep 1.2

FLAG_STATE=$(curl -fsS "${BASE_URL}/api/v1/projects/ecommerce-core/environments/production/flags/demo-express-pay" \
  -H "Authorization: Bearer ${TOKEN}")
echo "Flag state after spike:"
echo "${FLAG_STATE}" | node -e "const d=JSON.parse(require('fs').readFileSync(0,'utf8')); console.log({enabled: d.config.enabled, version: d.config.version, updatedBy: d.config.updatedBy});"

echo "==> 7. Rollback events recorded:"
curl -fsS "${BASE_URL}/api/v1/projects/ecommerce-core/rollbacks?envKey=production" \
  -H "Authorization: Bearer ${TOKEN}" | node -e "const d=JSON.parse(require('fs').readFileSync(0,'utf8')); console.log(d.rollbacks.map(r=>({flagKey:r.flagKey, trigger:r.triggerType, action:r.actionTaken, reason:r.reason})));"

echo "==> End-to-end demo completed successfully!"
