# Deployment Reference

For the step-by-step installation on a Linux server see the
[VIVO quick start](vivo-schnellstart.md). This page describes what gets installed.

## Linux server bundle (recommended)

`make dist-server` builds `bin/orbit-server-linux-amd64.tar.gz`: the control plane, the
web app, a gateway, a signed agent release and `install.sh`. The server needs only
Node.js 18.18+ and Tailscale. The installer runs without root and creates systemd user
units:

| Unit | Listens on | Purpose |
| --- | --- | --- |
| `orbit-core` | `127.0.0.1:8080` | Control plane |
| `orbit-web` | `127.0.0.1:3000` | Next.js app |
| `orbit-gateway` | `127.0.0.1:8443` | Single entry: `/api`, `/healthz`, `/readyz` (and WebSockets) to core, the rest to web |
| `orbit-backup.timer` | | Daily SQLite backup, if `sqlite3` is installed |

`tailscale serve` publishes the gateway over HTTPS inside the tailnet. The gateway exists
because Next.js rewrites do not reliably proxy WebSocket upgrades.

Never use `tailscale funnel` or a router port forward. Orbit must stay private.

Settings live in `~/.config/orbit/orbit.env`, data in `~/.local/share/orbit/data`.
If the tailnet or host name changes, update `COMPUTE_HUB_ALLOWED_ORIGINS` there.

Wake-on-LAN needs the server on the same LAN as the targets, preferably over Ethernet.

## Docker Compose (alternative, not verified)

```bash
cp deploy/.env.example deploy/.env   # set COMPUTE_HUB_ALLOWED_ORIGINS, COOKIE_SECURE=true
docker compose -f deploy/docker-compose.yml --env-file deploy/.env up -d --build
```

Put a proxy that handles WebSockets in front, for example `deploy/Caddyfile.example`,
and point `tailscale serve` at it. The Compose file uses host networking because bridge
networks drop Wake-on-LAN broadcasts.
