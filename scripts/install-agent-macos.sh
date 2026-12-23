#!/usr/bin/env bash
set -euo pipefail

# Installs Orbit agent as a least-privilege per-user macOS LaunchAgent.
# Never modifies FileVault, SIP, Gatekeeper, or system firewall settings.

SERVER=""
TOKEN=""
NAME="$(scutil --get ComputerName 2>/dev/null || hostname)"
ALLOW_POWER=""
ALLOW_SERVICE=""
ALLOW_TERMINAL=""
ALLOW_TUNNELS=""
UPDATE_KEY=""
INSTALL_DIR="${HOME}/.local/bin"
CONFIG_PATH="${HOME}/.config/compute-hub/agent.json"
PLIST_PATH="${HOME}/Library/LaunchAgents/io.computehub.agent.plist"
LOG_DIR="${HOME}/Library/Logs/ComputeHub"
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --server) SERVER="$2"; shift 2 ;;
    --token) TOKEN="$2"; shift 2 ;;
    --name) NAME="$2"; shift 2 ;;
    --allow-power-actions) ALLOW_POWER="--allow-power-actions"; shift ;;
    --allow-service-control) ALLOW_SERVICE="--allow-service-control"; shift ;;
    --allow-terminal) ALLOW_TERMINAL="--allow-terminal"; shift ;;
    --allow-tunnels) ALLOW_TUNNELS="--allow-tunnels"; shift ;;
    --update-key) UPDATE_KEY="$2"; shift 2 ;;
    *) echo "Unknown argument: $1" >&2; exit 2 ;;
  esac
done

if [[ -z "${SERVER}" || -z "${TOKEN}" ]]; then
  echo "Usage: $0 --server <URL> --token <ENROLLMENT_TOKEN> [--name <NAME>] [--allow-power-actions] [--allow-service-control] [--allow-terminal] [--allow-tunnels] [--update-key <KEY>]" >&2
  exit 2
fi

mkdir -p "${INSTALL_DIR}" "${LOG_DIR}" "$(dirname "${CONFIG_PATH}")" "$(dirname "${PLIST_PATH}")"

echo "Building compute-hub-agent..."
(cd "${ROOT_DIR}/services/agent" && go build -o "${INSTALL_DIR}/compute-hub-agent" ./cmd/agent)

echo "Enrolling agent with ${SERVER}..."
# shellcheck disable=SC2086
"${INSTALL_DIR}/compute-hub-agent" enroll \
  --server "${SERVER}" \
  --token "${TOKEN}" \
  --name "${NAME}" \
  --config "${CONFIG_PATH}" \
  ${ALLOW_POWER} \
  ${ALLOW_SERVICE} \
  ${ALLOW_TERMINAL} \
  ${ALLOW_TUNNELS} \
  --update-key "${UPDATE_KEY}"

chmod 600 "${CONFIG_PATH}"

cat > "${PLIST_PATH}" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>io.computehub.agent</string>
  <key>ProgramArguments</key>
  <array>
    <string>${INSTALL_DIR}/compute-hub-agent</string>
    <string>run</string>
    <string>--config</string>
    <string>${CONFIG_PATH}</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>${LOG_DIR}/agent.out.log</string>
  <key>StandardErrorPath</key>
  <string>${LOG_DIR}/agent.err.log</string>
</dict>
</plist>
EOF

launchctl bootout "gui/$(id -u)" "${PLIST_PATH}" 2>/dev/null || true
launchctl bootstrap "gui/$(id -u)" "${PLIST_PATH}"
echo "Installed LaunchAgent at ${PLIST_PATH}"
echo "Logs: ${LOG_DIR}/agent.out.log"
