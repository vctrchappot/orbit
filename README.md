# Compute Hub

Self-hosted, personal, on-demand infrastructure management platform.

Control plane designed to run on an always-on **VIVO laptop** connected via Ethernet to your home router, accessed securely from anywhere (including iPhone) over **Tailscale**.

> **Status:** v0.3 — Hardware telemetry & service adapters. GPU load/memory/temperature from every platform that exposes it without elevation, 1h–7d metric history with retention, and live Ollama / Docker / SSH / Sunshine status with opt-in, audited Ollama and container control. Built on v0.2 (native macOS, Windows and Linux agents) and v0.1 (auth & RBAC, device registry, live status, Wake-on-LAN, allowlisted actions, audit log, PWA dashboard). See [Services & GPU telemetry](docs/services-and-telemetry.md).

## Monorepo Structure

```text
apps/web            Next.js dashboard (App Router, TypeScript, Tailwind CSS, PWA)
packages/ui         Shared UI primitives and status components
packages/api-client Typed REST + WebSocket client
services/core       Go control plane backend (SQLite, REST, WebSockets, WoL)
services/agent      Cross-platform Go node agent (macOS / Windows / Linux metrics & safe actions)
services/mcp        Future MCP server (architecture placeholder)
contracts           OpenAPI 3.1 spec & agent WebSocket protocol spec
deploy              Docker Compose, Dockerfiles, .env.example, Tailscale config notes
scripts             Local dev, admin bootstrap, per-user agent installers (macOS / Windows / Linux)
docs                Architecture, capabilities matrix, roadmap, setup guides
```

## Quick Start (Local Development)

Prerequisites: **Go 1.22+** and **Node.js 20+** with **pnpm**.

```bash
# 1. Install JS workspace dependencies
pnpm install

# 2. Start the backend and web app (creates local SQLite DB + bootstrap setup token)
./scripts/dev.sh
```

Or run manually — see [docs/local-development.md](docs/local-development.md).

## Documentation

- [Architecture](docs/architecture.md)
- [Device Capabilities Matrix](docs/device-capabilities.md)
- [Development Roadmap](docs/roadmap.md)
- [Local Development](docs/local-development.md)
- [Onboarding Windows & Linux devices](docs/agent-windows-linux.md)
- [Services & GPU telemetry](docs/services-and-telemetry.md)
- [Deployment (Docker Compose + Tailscale)](docs/deployment.md)
- [OpenAPI Contract](contracts/openapi.yaml)
- [Agent Protocol](contracts/agent-protocol.md)
- [Agent & Engineering Rules](AGENTS.md)

## Security Highlights

- Zero cloud dependencies (no Firebase, Vercel, or paid SaaS).
- No hardcoded credentials; passwords hashed with Argon2id, tokens stored as SHA-256 hashes.
- No unrestricted shell execution endpoint.
- Tailscale-only remote access recommended (loopback bind by default).
- FileVault, SIP, BitLocker, UAC, and OS firewalls are never weakened; agents run per-user, never as root/SYSTEM.
- Clearly labeled demo devices (`is_demo: true`) — real hardware status is never simulated.
