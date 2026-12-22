# Deployment Guide (VIVO Laptop + Tailscale + iPhone PWA)

## Overview

Run Compute Hub on the always-on **VIVO laptop** connected via Ethernet to your home router. Ethernet is strongly recommended so Wake-on-LAN UDP broadcasts reach the LAN reliably.

## 1. Environment Setup

```bash
cp deploy/.env.example deploy/.env
```

Edit `deploy/.env`:
- Set `COMPUTE_HUB_ALLOWED_ORIGINS` to your Tailscale HTTPS URL (e.g., `https://vivo.<tailnet>.ts.net`).
- Leave `COMPUTE_HUB_BIND_ADDR=127.0.0.1` so ports are **never** exposed directly to the LAN/internet.
- Set `COMPUTE_HUB_COOKIE_SECURE=true` once serving over Tailscale HTTPS.
- Leave `COMPUTE_HUB_SEED_DEMO=false` for production.

> **Note on Wake-on-LAN with Docker:** Bridge networks drop Layer-3/subnet UDP broadcasts (`255.255.255.255:9`). The Compose file uses `network_mode: host` on Linux for `core` (or set `COMPUTE_HUB_WOL_BROADCAST` to your LAN subnet broadcast like `192.168.1.255` if running in bridge mode). On `network_mode: host`, `COMPUTE_HUB_LISTEN_ADDR=127.0.0.1:8080` keeps HTTP loopback-only while allowing UDP WoL broadcasts out the Ethernet interface.

## 2. Start with Docker Compose

```bash
docker compose -f deploy/docker-compose.yml --env-file deploy/.env up -d --build
```

Check logs for the one-time setup token (first boot only):
```bash
docker compose -f deploy/docker-compose.yml logs core | grep -i setup
```

Or create the admin account via CLI:
```bash
docker compose -f deploy/docker-compose.yml exec core \
  /app/compute-hub-core bootstrap-admin --email you@example.com --name "Owner" --generate
```

## 3. Expose Privately via Tailscale Serve

On the VIVO laptop (with Tailscale connected and HTTPS Certificates enabled in the Tailscale admin console):

```bash
# Proxy Tailscale HTTPS root -> Next.js web app (which proxies /api & /healthz -> core)
tailscale serve --bg --https=443 http://127.0.0.1:3000
```

Verify:
```bash
tailscale serve status
```

**Do NOT use `tailscale funnel`** — Funnel exposes endpoints to the public internet. Compute Hub must remain private to your tailnet.

> **WebSockets Note:** Next.js `rewrites` do not proxy WebSocket upgrades reliably in standalone mode. For production Tailscale HTTPS deployments, route `/api/v1/agent/ws` and `/api/v1/ws/events` directly to `core` on `127.0.0.1:8080` using either `tailscale serve --set-path` or the provided `deploy/Caddyfile.example`.

## 4. Access from iPhone & Install as PWA

1. Install **Tailscale** on your iPhone and sign into the same tailnet.
2. Open Safari and visit `https://vivo.<tailnet>.ts.net`.
3. Complete first-run setup (using the one-time setup token) or sign in.
4. Tap **Share → Add to Home Screen** to install Compute Hub as a standalone PWA.

## 5. Enroll Your MacBook Pro M4 Pro

1. In Compute Hub, open **Devices → Enroll Device**.
2. Create a single-use token (valid for 15 minutes by default).
3. On your MacBook (connected to Tailscale), install the agent:
```bash
./scripts/install-agent-macos.sh \
  --server https://vivo.<tailnet>.ts.net \
  --token <ENROLLMENT_TOKEN>
```
4. The MacBook will appear `Online` with real CPU, memory, disk, battery, and uptime metrics within seconds.

## Backups

All persistent state lives in a single SQLite database inside the `core_data` volume (`/data/compute-hub.db`). Back it up cleanly with:
```bash
sqlite3 /path/to/compute-hub.db ".backup '/path/to/backup/compute-hub-$(date +%F).db'"
```
