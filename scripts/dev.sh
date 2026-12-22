#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DATA_DIR="${ROOT_DIR}/data"
mkdir -p "${DATA_DIR}"

cleanup() {
  echo ""
  echo "Stopping Compute Hub dev processes..."
  kill "${CORE_PID:-}" "${WEB_PID:-}" 2>/dev/null || true
}
trap cleanup EXIT INT TERM

echo "Starting services/core on http://127.0.0.1:8080 ..."
(
  cd "${ROOT_DIR}/services/core"
  COMPUTE_HUB_ENV=dev \
  COMPUTE_HUB_LISTEN_ADDR=127.0.0.1:8080 \
  COMPUTE_HUB_DB_PATH="${DATA_DIR}/compute-hub.db" \
  COMPUTE_HUB_ALLOWED_ORIGINS="http://localhost:3000,http://127.0.0.1:3000" \
  COMPUTE_HUB_COOKIE_SECURE=false \
  COMPUTE_HUB_SEED_DEMO="${COMPUTE_HUB_SEED_DEMO:-true}" \
  go run ./cmd/core
) &
CORE_PID=$!

echo "Starting apps/web on http://127.0.0.1:3000 ..."
(
  cd "${ROOT_DIR}"
  COMPUTE_HUB_CORE_URL=http://127.0.0.1:8080 \
  NEXT_PUBLIC_CORE_WS_URL="${NEXT_PUBLIC_CORE_WS_URL:-ws://127.0.0.1:8080}" \
  pnpm --filter @compute-hub/web dev
) &
WEB_PID=$!

wait "${CORE_PID}" "${WEB_PID}"
