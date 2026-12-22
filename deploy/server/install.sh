#!/usr/bin/env bash
# Installs or updates the Orbit server for the current user on Linux (systemd).
# Re-running it updates the program and keeps your data and settings.
# It never changes firewall, power or other system settings; it only reports them.
set -euo pipefail

: "${HOME:?HOME is not set}"
SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP="${HOME}/.local/share/orbit/app"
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
mkdir -p "${APP}" "${DATA}/releases" "${DATA}/backups" "$(dirname "${ENV_FILE}")" "${UNITS}"
systemctl --user stop "${SERVICES[@]}" 2>/dev/null || true
rm -rf "${HOME:?}/.local/share/orbit/app"
mkdir -p "${APP}"
cp -R "${SRC}/compute-hub-core" "${SRC}/web" "${SRC}/gateway.mjs" "${APP}/"
chmod 700 "${APP}/compute-hub-core"
if [[ -f "${SRC}/releases/manifest.json" ]]; then
  cp -R "${SRC}/releases/." "${DATA}/releases/"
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
unit orbit-core "Orbit control plane" "${APP}/compute-hub-core" "EnvironmentFile=${ENV_FILE}
StandardOutput=append:${DATA}/core.log
StandardError=append:${DATA}/core.log"
unit orbit-web "Orbit web app" "${NODE} ${APP}/web/apps/web/server.js" "Environment=NODE_ENV=production HOSTNAME=127.0.0.1 PORT=3000"
unit orbit-gateway "Orbit gateway" "${NODE} ${APP}/gateway.mjs" ""

if command -v sqlite3 >/dev/null; then
  cat > "${APP}/backup.sh" <<BACKUP
#!/usr/bin/env bash
set -euo pipefail
umask 077
sqlite3 "${DATA}/compute-hub.db" ".backup '${DATA}/backups/orbit-\$(date +%F).db'"
ls -1t "${DATA}"/backups/orbit-*.db | tail -n +15 | xargs -r rm --
BACKUP
  chmod 700 "${APP}/backup.sh"
  cat > "${UNITS}/orbit-backup.service" <<UNIT
[Unit]
Description=Orbit database backup

[Service]
Type=oneshot
ExecStart=${APP}/backup.sh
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
fi

systemctl --user daemon-reload
systemctl --user enable "${SERVICES[@]}" >/dev/null
systemctl --user restart "${SERVICES[@]}"
if [[ -f "${UNITS}/orbit-backup.timer" ]]; then
  systemctl --user enable --now orbit-backup.timer >/dev/null
fi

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
[[ -f "${UNITS}/orbit-backup.timer" ]] || echo "note: no backups yet. Install sqlite3 (sudo apt install sqlite3) and run this again."

# A sleeping laptop is an unreachable server. Report, do not change.
if ! grep -qsE '^HandleLidSwitch(ExternalPower)?=ignore' /etc/systemd/logind.conf /etc/systemd/logind.conf.d/*.conf; then
  echo
  echo "Keep the laptop awake with the lid closed (needs sudo, your decision):"
  echo "  sudo mkdir -p /etc/systemd/logind.conf.d"
  echo "  printf '[Login]\\nHandleLidSwitch=ignore\\nHandleLidSwitchExternalPower=ignore\\n' | sudo tee /etc/systemd/logind.conf.d/orbit.conf"
  echo "  sudo reboot"
  echo "Also turn off automatic suspend in your desktop's power settings."
fi
