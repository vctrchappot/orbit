#!/usr/bin/env bash
set -euo pipefail
{ # read the whole script before running any of it (curl | bash)

# Installs Orbit agent as a least-privilege per-user macOS LaunchAgent.
# Never modifies FileVault, SIP, Gatekeeper, or system firewall settings.

SERVER=""
TOKEN=""
NAME="$(scutil --get ComputerName 2>/dev/null || hostname)"
ALLOW_POWER=""
ALLOW_SERVICE=""
ALLOW_TERMINAL=""
ALLOW_TUNNELS=""
ALLOW_SSH_KEYS=""
UPDATE_KEY=""
SERVER_UPDATE_KEY="" # filled in when the control plane serves this script
FULL_ACCESS=0
BINARY=""
INSTALL_DIR="${HOME}/.local/bin"
CONFIG_PATH="${HOME}/.config/compute-hub/agent.json"
PLIST_PATH="${HOME}/Library/LaunchAgents/io.computehub.agent.plist"
LOG_DIR="${HOME}/Library/Logs/ComputeHub"
# Empty when piped into bash.
SCRIPT="${BASH_SOURCE[0]:-}"
ROOT_DIR=""
[[ -n "${SCRIPT}" ]] && ROOT_DIR="$(cd "$(dirname "${SCRIPT}")/.." && pwd)"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --server) SERVER="$2"; shift 2 ;;
    --token) TOKEN="$2"; shift 2 ;;
    --name) NAME="$2"; shift 2 ;;
    --allow-power-actions) ALLOW_POWER="--allow-power-actions"; shift ;;
    --allow-service-control) ALLOW_SERVICE="--allow-service-control"; shift ;;
    --allow-terminal) ALLOW_TERMINAL="--allow-terminal"; shift ;;
    --allow-tunnels) ALLOW_TUNNELS="--allow-tunnels"; shift ;;
    --allow-ssh-keys) ALLOW_SSH_KEYS="--allow-ssh-keys"; shift ;;
    --update-key) UPDATE_KEY="$2"; shift 2 ;;
    --binary) BINARY="$2"; shift 2 ;;
    --full-access) FULL_ACCESS=1; shift ;;
    *) echo "Unknown argument: $1" >&2; exit 2 ;;
  esac
done

if [[ -z "${SERVER}" || -z "${TOKEN}" ]]; then
  echo "Usage: $0 --server <URL> --token <ENROLLMENT_TOKEN> [--name <NAME>] [--allow-power-actions] [--allow-service-control] [--allow-terminal] [--allow-tunnels] [--allow-ssh-keys] [--update-key <KEY>] [--full-access] [--binary <path>]" >&2
  exit 2
fi

mkdir -p "${INSTALL_DIR}" "${LOG_DIR}" "$(dirname "${CONFIG_PATH}")" "$(dirname "${PLIST_PATH}")"

FILE_ARGS=()
if [[ "${FULL_ACCESS}" -eq 1 ]]; then
  ALLOW_POWER="--allow-power-actions"
  ALLOW_SERVICE="--allow-service-control"
  ALLOW_TERMINAL="--allow-terminal"
  ALLOW_TUNNELS="--allow-tunnels"
  UPDATE_KEY="${UPDATE_KEY:-${SERVER_UPDATE_KEY}}"
  # A folder of its own, so macOS asks for no extra privacy permission.
  mkdir -p "${HOME}/Orbit"
  FILE_ARGS=(--file-roots "${HOME}/Orbit" --allow-file-write)
fi

if [[ -n "${BINARY}" ]]; then
  install -m 0755 "${BINARY}" "${INSTALL_DIR}/compute-hub-agent"
elif [[ -d "${ROOT_DIR}/services/agent" ]] && command -v go >/dev/null 2>&1; then
  echo "Building compute-hub-agent..."
  (cd "${ROOT_DIR}/services/agent" && go build -o "${INSTALL_DIR}/compute-hub-agent" ./cmd/agent)
else
  if [[ "$(uname -m)" != "arm64" ]]; then
    echo "Orbit ships the macOS agent for Apple Silicon only." >&2
    exit 1
  fi
  echo "Downloading the agent from ${SERVER}..."
  DOWNLOAD="$(mktemp)"
  curl -fsS -H "Authorization: Bearer ${TOKEN}" -o "${DOWNLOAD}" \
    "${SERVER%/}/api/v1/agent/install/files/darwin-arm64/compute-hub-agent"
  install -m 0755 "${DOWNLOAD}" "${INSTALL_DIR}/compute-hub-agent"
  rm -f "${DOWNLOAD}"
fi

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
  ${ALLOW_SSH_KEYS} \
  ${FILE_ARGS[@]+"${FILE_ARGS[@]}"} \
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

# Screen Sharing can only be switched on by a person, so open the right page.
if [[ -n "${ALLOW_TUNNELS}" ]] && ! nc -z 127.0.0.1 5900 >/dev/null 2>&1; then
  echo
  echo "One switch left, to see this Mac's screen in Orbit:"
  echo "  System Settings > General > Sharing > Screen Sharing: on"
  open "x-apple.systempreferences:com.apple.Sharing-Settings.extension" 2>/dev/null || true
fi
}
