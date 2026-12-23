#!/usr/bin/env bash
# Installs or updates the Orbit server for the current user on Linux (systemd).
# Re-running it updates the program and keeps your data and settings.
# It never changes firewall, power or other system settings; it only reports them.
set -euo pipefail

: "${HOME:?HOME is not set}"
SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BASE="${HOME}/.local/share/orbit"
# APP is a link to the running version, so the updater can switch and roll back.
APP="${BASE}/app"
DATA="${HOME}/.local/share/orbit/data"
ENV_FILE="${HOME}/.config/orbit/orbit.env"
UNITS="${HOME}/.config/systemd/user"
SERVICES=(orbit-core orbit-web orbit-gateway)

fail() { echo "error: $*" >&2; exit 1; }

if [[ "${1:-}" == "--uninstall" ]]; then
  systemctl --user disable --now "${SERVICES[@]}" orbit-backup.timer 2>/dev/null || true
  for s in "${SERVICES[@]}" orbit-backup; do rm -f "${UNITS:?}/${s:?}.service"; done
  rm -f "${UNITS:?}/orbit-backup.timer"
  rm -rf "${HOME:?}/.local/share/orbit/app"
  systemctl --user daemon-reload
  echo "Removed. Your data stays in ${DATA}. Stop publishing with: tailscale serve reset"
  exit 0
fi

# ---- prerequisites ----
[[ "$(uname -s)" == "Linux" && "$(uname -m)" == "x86_64" ]] || fail "this bundle is for x86_64 Linux"
[[ ${EUID} -ne 0 ]] || fail "run this as your normal user, not with sudo"
command -v systemctl >/dev/null || fail "systemd is required"
command -v node >/dev/null || fail "Node.js is missing: sudo apt install nodejs"
NODE="$(command -v node)"
node -e 'const [a,b]=process.versions.node.split(".").map(Number); process.exit(a>18||(a===18&&b>=18)?0:1)' \
  || fail "Node.js $(node -v) is too old; 18.18 or newer is required (Ubuntu 24.04 / Debian 12, or nodesource.com)"
command -v tailscale >/dev/null || fail "Tailscale is missing: curl -fsSL https://tailscale.com/install.sh | sh"

HOSTNAME_TS="$(tailscale status --json 2>/dev/null | node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>{try{console.log(JSON.parse(s).Self.DNSName.replace(/\.$/,""))}catch{console.log("")}})')"
[[ -n "${HOSTNAME_TS}" ]] || fail "Tailscale is not connected: sudo tailscale up (and enable MagicDNS in the admin console)"
URL="https://${HOSTNAME_TS}"

# ---- files ----
umask 077
[[ -f "${SRC}/VERSION" ]] || fail "VERSION is missing from the bundle"
VERSION="$(tr -cd '0-9.' < "${SRC}/VERSION")"
[[ "${VERSION}" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "unexpected version in the bundle"
VERSIONS="${BASE}/versions"
TARGET="${VERSIONS}/${VERSION}"
STAMP="$(date +%Y%m%d-%H%M%S)"
mkdir -p "${VERSIONS}" "${DATA}/releases" "${DATA}/backups" "${DATA}/updates" "$(dirname "${ENV_FILE}")" "${UNITS}"
systemctl --user stop "${SERVICES[@]}" 2>/dev/null || true
# Nothing is overwritten in place: earlier folders are moved aside.
if [[ -e "${TARGET}" ]]; then
  mv "${TARGET}" "${TARGET}.replaced-${STAMP}"
fi
mkdir -p "${TARGET}"
cp -R "${SRC}/compute-hub-core" "${SRC}/web" "${SRC}/gateway.mjs" "${SRC}/VERSION" "${TARGET}/"
chmod 700 "${TARGET}/compute-hub-core"
if [[ -f "${SRC}/releases/manifest.json" ]]; then
  cp -R "${SRC}/releases" "${TARGET}/"
  cp -R "${SRC}/releases/." "${DATA}/releases/"
fi
# Installs before 0.7 used a plain folder here.
if [[ -d "${APP}" && ! -L "${APP}" ]]; then
  mv "${APP}" "${VERSIONS}/before-updates-${STAMP}"
fi
ln -sfn "${TARGET}" "${APP}"
# The key every later update must be signed with. An existing one is never replaced.
if [[ -f "${SRC}/update.pub" ]]; then
  if [[ ! -f "${DATA}/update.pub" ]]; then
    cp "${SRC}/update.pub" "${DATA}/update.pub"
  elif ! cmp -s "${SRC}/update.pub" "${DATA}/update.pub"; then
    echo "note: this bundle is signed with another key than this server trusts (${DATA}/update.pub)."
    echo "      Updates from the dashboard keep requiring the old key."
  fi
fi

if [[ ! -f "${ENV_FILE}" ]]; then
  cat > "${ENV_FILE}" <<CONF
# Orbit server settings. Restart after editing: systemctl --user restart orbit-core
COMPUTE_HUB_ENV=production
COMPUTE_HUB_LISTEN_ADDR=127.0.0.1:8080
COMPUTE_HUB_DB_PATH=${DATA}/compute-hub.db
COMPUTE_HUB_ALLOWED_ORIGINS=${URL}
COMPUTE_HUB_COOKIE_SECURE=true
COMPUTE_HUB_SEED_DEMO=false
COMPUTE_HUB_SETUP_TOKEN_FILE=${DATA}/setup-token
CONF
fi

# ---- services ----
unit() { # name description command extra
  cat > "${UNITS}/$1.service" <<UNIT
[Unit]
Description=$2

[Service]
ExecStart=$3
Restart=always
RestartSec=5
NoNewPrivileges=yes
UMask=0077
$4
[Install]
WantedBy=default.target
UNIT
}
# Orbit goes first: CI jobs on this machine get what is left.
PRIORITY="CPUWeight=900
IOWeight=900"
UPDATER_ENV="Environment=COMPUTE_HUB_UPDATER_UNIT=orbit-update.service COMPUTE_HUB_APP_DIR=${APP}"
unit orbit-core "Orbit control plane" "${APP}/compute-hub-core" "EnvironmentFile=${ENV_FILE}
${UPDATER_ENV}
StandardOutput=append:${DATA}/core.log
StandardError=append:${DATA}/core.log
MemoryLow=384M
${PRIORITY}"
unit orbit-web "Orbit web app" "${NODE} ${APP}/web/apps/web/server.js" "Environment=NODE_ENV=production HOSTNAME=127.0.0.1 PORT=3000
${PRIORITY}"
unit orbit-gateway "Orbit gateway" "${NODE} ${APP}/gateway.mjs" "${PRIORITY}"

# Runs apart from the control plane, so it can restart it and roll back.
cat > "${UNITS}/orbit-update.service" <<UNIT
[Unit]
Description=Orbit server update

[Service]
Type=oneshot
EnvironmentFile=${ENV_FILE}
${UPDATER_ENV}
ExecStart=${APP}/compute-hub-core apply-update
NoNewPrivileges=yes
UMask=0077
TimeoutStartSec=15min
UNIT

# The backup scripts live outside the version folders, so updates keep them.
# The server binary does the copying, so nothing else has to be installed.
cat > "${BASE}/backup.sh" <<BACKUP
#!/usr/bin/env bash
set -euo pipefail
set -a; . "${ENV_FILE}"; set +a
exec "${APP}/compute-hub-core" backup "\$@"
BACKUP
cat > "${BASE}/restore.sh" <<RESTORE
#!/usr/bin/env bash
# Puts a backup back: restore.sh /path/to/orbit-YYYY-MM-DD.db
set -euo pipefail
[[ \$# -eq 1 && -f "\$1" ]] || { echo "usage: \$0 <backup file>" >&2; exit 1; }
FILE="\$(cd "\$(dirname "\$1")" && pwd)/\$(basename "\$1")"
set -a; . "${ENV_FILE}"; set +a
systemctl --user stop orbit-core
trap 'systemctl --user start orbit-core' EXIT
"${APP}/compute-hub-core" restore "\${FILE}"
RESTORE
chmod 700 "${BASE}/backup.sh" "${BASE}/restore.sh"
cat > "${UNITS}/orbit-backup.service" <<UNIT
[Unit]
Description=Orbit database backup

[Service]
Type=oneshot
ExecStart=${BASE}/backup.sh
UNIT
cat > "${UNITS}/orbit-backup.timer" <<UNIT
[Unit]
Description=Daily Orbit database backup

[Timer]
OnCalendar=daily
Persistent=true

[Install]
WantedBy=timers.target
UNIT

systemctl --user daemon-reload
systemctl --user enable "${SERVICES[@]}" >/dev/null
systemctl --user restart "${SERVICES[@]}"
systemctl --user enable --now orbit-backup.timer >/dev/null

# Start at boot, without anyone signing in.
loginctl enable-linger "$(id -un)" 2>/dev/null || echo "note: run 'sudo loginctl enable-linger $(id -un)' so Orbit starts at boot"

ok=0
for _ in $(seq 1 30); do
  if node -e 'fetch("http://127.0.0.1:8443/readyz").then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))'; then ok=1; break; fi
  sleep 1
done
[[ ${ok} -eq 1 ]] || fail "Orbit did not come up. See: journalctl --user -u 'orbit-*' and ${DATA}/core.log"

# ---- publish inside the tailnet only (never 'funnel') ----
if ! tailscale serve --bg http://127.0.0.1:8443; then
  echo "note: publishing needs permission. Run: sudo tailscale serve --bg http://127.0.0.1:8443"
fi

echo
echo "Orbit is running: ${URL}"
if node -e 'fetch("http://127.0.0.1:8443/api/v1/auth/status").then(r=>r.json()).then(j=>process.exit(j.needs_setup?0:1)).catch(()=>process.exit(1))'; then
  echo "Create your admin account there with this one-time setup token:"
  echo "  $(cat "${DATA}/setup-token" 2>/dev/null || echo "see ${DATA}/core.log")"
fi
echo "Backups: daily in ${DATA}/backups (${BASE}/backup.sh now, ${BASE}/restore.sh to go back)."
echo "Copy one to another machine now and then: a backup on the same disk does not survive the disk."

# A sleeping laptop is an unreachable server. Report, do not change.
if ! grep -qsE '^HandleLidSwitch(ExternalPower)?=ignore' /etc/systemd/logind.conf /etc/systemd/logind.conf.d/*.conf; then
  echo
  echo "Keep the laptop awake with the lid closed (needs sudo, your decision):"
  echo "  sudo mkdir -p /etc/systemd/logind.conf.d"
  echo "  printf '[Login]\\nHandleLidSwitch=ignore\\nHandleLidSwitchExternalPower=ignore\\n' | sudo tee /etc/systemd/logind.conf.d/orbit.conf"
  echo "  sudo reboot"
  echo "Also turn off automatic suspend in your desktop's power settings."
fi
