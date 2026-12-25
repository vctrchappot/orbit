#!/usr/bin/env bash
set -euo pipefail
{ # read the whole script before running any of it (curl | bash)

# Installs the Orbit agent as a least-privilege systemd *user* service.
# No root, no sudo, no system unit. Power actions go through systemd-logind and
# polkit decides whether this user may suspend/reboot; nothing is reconfigured.

SERVER=""
TOKEN=""
NAME="$(hostname)"
ALLOW_POWER=""
ALLOW_SERVICE=""
ALLOW_TERMINAL=""
ALLOW_TUNNELS=""
ALLOW_SSH_KEYS=""
UPDATE_KEY=""
SERVER_UPDATE_KEY="" # filled in when the control plane serves this script
FULL_ACCESS=0
LINGER=0
UNINSTALL=0
BINARY=""
INSTALL_DIR="${HOME}/.local/bin"
CONFIG_PATH="${XDG_CONFIG_HOME:-${HOME}/.config}/compute-hub/agent.json"
UNIT_DIR="${XDG_CONFIG_HOME:-${HOME}/.config}/systemd/user"
UNIT_PATH="${UNIT_DIR}/compute-hub-agent.service"
# Empty when piped into bash.
SCRIPT="${BASH_SOURCE[0]:-}"
SCRIPT_DIR=""
ROOT_DIR=""
if [[ -n "${SCRIPT}" ]]; then
  SCRIPT_DIR="$(cd "$(dirname "${SCRIPT}")" && pwd)"
  ROOT_DIR="$(dirname "${SCRIPT_DIR}")"
fi

usage() {
  cat >&2 <<USAGE
Usage: $0 --server <URL> --token <ENROLLMENT_TOKEN> [--name <NAME>] [--allow-power-actions] [--allow-service-control] [--allow-terminal] [--allow-tunnels] [--allow-ssh-keys] [--allow-ci] [--update-key <KEY>] [--binary <path>] [--linger] [--full-access]
       $0 --uninstall

  --full-access  Terminal, screen and port access, service and power actions,
                 self-update, a shared ~/Orbit folder and --linger.
  --allow-ssh-keys  Let the dashboard add and remove SSH keys for your account.
                 Not part of --full-access.
  --linger   Start the agent at boot before you log in (runs 'loginctl enable-linger' for your user).
USAGE
}

ALLOW_CI=""
# Rootless podman starts its containers through the setuid helpers newuidmap and
# newgidmap, so CI is the one case where the service may gain privileges.
NO_NEW_PRIVILEGES=yes

while [[ $# -gt 0 ]]; do
  case "$1" in
    --server) SERVER="$2"; shift 2 ;;
    --token) TOKEN="$2"; shift 2 ;;
    --name) NAME="$2"; shift 2 ;;
    --binary) BINARY="$2"; shift 2 ;;
    --allow-power-actions) ALLOW_POWER="--allow-power-actions"; shift ;;
    --allow-service-control) ALLOW_SERVICE="--allow-service-control"; shift ;;
    --allow-terminal) ALLOW_TERMINAL="--allow-terminal"; shift ;;
    --allow-tunnels) ALLOW_TUNNELS="--allow-tunnels"; shift ;;
    --allow-ssh-keys) ALLOW_SSH_KEYS="--allow-ssh-keys"; shift ;;
    --allow-ci) ALLOW_CI="--allow-ci"; NO_NEW_PRIVILEGES=no; shift ;;
    --update-key) UPDATE_KEY="$2"; shift 2 ;;
    --linger) LINGER=1; shift ;;
    --full-access) FULL_ACCESS=1; shift ;;
    --uninstall) UNINSTALL=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown argument: $1" >&2; usage; exit 2 ;;
  esac
done

if [[ "$(id -u)" -eq 0 ]]; then
  echo "Refusing to install as root: the agent runs as your regular user." >&2
  exit 1
fi

if [[ "${UNINSTALL}" -eq 1 ]]; then
  systemctl --user disable --now compute-hub-agent.service 2>/dev/null || true
  rm -f "${UNIT_PATH}" "${INSTALL_DIR}/compute-hub-agent"
  systemctl --user daemon-reload || true
  echo "Removed user service and binary."
  echo "Config (contains the device token) kept at ${CONFIG_PATH}; delete it and revoke the device in the dashboard to fully decommission."
  exit 0
fi

if [[ -z "${SERVER}" || -z "${TOKEN}" ]]; then
  usage
  exit 2
fi

mkdir -p "${INSTALL_DIR}" "$(dirname "${CONFIG_PATH}")" "${UNIT_DIR}"
chmod 700 "$(dirname "${CONFIG_PATH}")"

FILE_ARGS=()
if [[ "${FULL_ACCESS}" -eq 1 ]]; then
  ALLOW_POWER="--allow-power-actions"
  ALLOW_SERVICE="--allow-service-control"
  ALLOW_TERMINAL="--allow-terminal"
  ALLOW_TUNNELS="--allow-tunnels"
  UPDATE_KEY="${UPDATE_KEY:-${SERVER_UPDATE_KEY}}"
  LINGER=1
  mkdir -p "${HOME}/Orbit"
  FILE_ARGS=(--file-roots "${HOME}/Orbit" --allow-file-write)
fi

if [[ -z "${BINARY}" && -n "${SCRIPT_DIR}" && -x "${SCRIPT_DIR}/compute-hub-agent" ]]; then
  BINARY="${SCRIPT_DIR}/compute-hub-agent"   # release tarball layout
fi

if [[ -n "${BINARY}" ]]; then
  install -m 0755 "${BINARY}" "${INSTALL_DIR}/compute-hub-agent"
elif command -v go >/dev/null 2>&1 && [[ -d "${ROOT_DIR}/services/agent" ]]; then
  echo "Building compute-hub-agent..."
  (cd "${ROOT_DIR}/services/agent" && go build -trimpath -o "${INSTALL_DIR}/compute-hub-agent" ./cmd/agent)
else
  case "$(uname -m)" in
    x86_64) ARCH=amd64 ;;
    aarch64|arm64) ARCH=arm64 ;;
    *) echo "No agent for $(uname -m)." >&2; exit 1 ;;
  esac
  echo "Downloading the agent from ${SERVER}..."
  DOWNLOAD="$(mktemp)"
  curl -fsS -H "Authorization: Bearer ${TOKEN}" -o "${DOWNLOAD}" \
    "${SERVER%/}/api/v1/agent/install/files/linux-${ARCH}/compute-hub-agent"
  # A running agent keeps its binary busy; install replaces the file instead.
  install -m 0755 "${DOWNLOAD}" "${INSTALL_DIR}/compute-hub-agent"
  rm -f "${DOWNLOAD}"
fi

systemctl --user stop compute-hub-agent.service 2>/dev/null || true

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
  ${ALLOW_CI} \
  ${FILE_ARGS[@]+"${FILE_ARGS[@]}"} \
  --update-key "${UPDATE_KEY}"
chmod 600 "${CONFIG_PATH}"

cat > "${UNIT_PATH}" <<UNIT
[Unit]
Description=Orbit node agent (per-user, least privilege)
After=network-online.target
Wants=network-online.target
StartLimitIntervalSec=0

[Service]
Type=simple
ExecStart=${INSTALL_DIR}/compute-hub-agent run --config ${CONFIG_PATH}
Restart=always
RestartSec=5
NoNewPrivileges=${NO_NEW_PRIVILEGES}

[Install]
WantedBy=default.target
UNIT

systemctl --user daemon-reload
systemctl --user enable --now compute-hub-agent.service

if [[ "${LINGER}" -eq 1 ]]; then
  loginctl enable-linger "$(id -un)" && echo "Linger enabled: agent starts at boot." ||
    echo "Could not enable linger; the agent starts when you log in."
fi

echo "Installed user service: ${UNIT_PATH}"
echo "Logs:   journalctl --user -u compute-hub-agent -f"
echo "Status: ${INSTALL_DIR}/compute-hub-agent status --config ${CONFIG_PATH}"
echo
echo "Wake-on-LAN readiness (read-only):"
for nic in /sys/class/net/*; do
  n="$(basename "${nic}")"
  [[ -e "${nic}/device" ]] || continue   # physical NICs only
  mac="$(cat "${nic}/address" 2>/dev/null || echo '?')"
  wol="$(ethtool "${n}" 2>/dev/null | awk -F': ' '/^\s*Wake-on:/{print $2; exit}')"
  echo "  ${n}  ${mac}  Wake-on: ${wol:-unknown (ethtool missing or needs root)}  ('g' = magic packet)"
done
echo "  Orbit marks WoL as verified only after a real wake brings this agent back online."
}
