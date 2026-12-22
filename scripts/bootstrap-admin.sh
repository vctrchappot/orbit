#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DB_PATH="${COMPUTE_HUB_DB_PATH:-${ROOT_DIR}/data/compute-hub.db}"
EMAIL="${1:-}"
NAME="${2:-Owner}"

if [[ -z "${EMAIL}" ]]; then
  echo "Usage: $0 <admin-email> [display-name]" >&2
  exit 2
fi

cd "${ROOT_DIR}/services/core"
go run ./cmd/core bootstrap-admin --db "${DB_PATH}" --email "${EMAIL}" --name "${NAME}" --generate
