# Orbit

Self-hosted, personal, on-demand infrastructure management platform.

Control plane designed to run on an always-on **VIVO laptop** connected via Ethernet to your home router, accessed securely from anywhere (including iPhone) over **Tailscale**.

> **Status:** v0.7 in progress. Native macOS, Windows and Linux agents, GPU telemetry and service adapters, SSH sessions and files, jobs and workflows, an MCP server, and signed agent self-updates. Not yet verified on the real server and devices, see the [roadmap](docs/roadmap.md).

**Install on the server:** [VIVO quick start (German)](docs/vivo-schnellstart.md).

## Monorepo Structure

```text
apps/web            Next.js dashboard (App Router, TypeScript, Tailwind CSS, PWA)
packages/ui         Shared UI primitives and status components
packages/api-client Typed REST + WebSocket client
services/core       Go control plane backend (SQLite, REST, WebSockets, WoL)
services/agent      Cross-platform Go node agent (macOS / Windows / Linux metrics & safe actions)
services/mcp        MCP server (stdio, read-only by default)
contracts           OpenAPI 3.1 spec & agent WebSocket protocol spec
deploy              Linux server installer, Docker Compose, .env.example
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
- [Energy & power](docs/energy.md)
- [VIVO quick start (German)](docs/vivo-schnellstart.md)
- [Security & access](docs/security.md)
- [Workloads: containers on your devices](docs/workloads.md)
- [Service API: let other systems run containers](docs/service-api.md)
- [Deployment reference](docs/deployment.md)
- [Sessions & files](docs/sessions-and-files.md)
- [On-demand sessions & automations](docs/sessions-and-automations.md)
- [Command line](docs/cli.md)
- [CI/CD on your own devices (German)](docs/ci.md)
- [Upgrading to 0.8 (German)](docs/upgrade-0.8.md)
- [Agent self-updates](docs/agent-updates.md)
- [MCP server](services/mcp/README.md)
- [OpenAPI Contract](contracts/openapi.yaml)
- [Service API Contract](contracts/service-api/v1.yaml)
- [Agent Protocol](contracts/agent-protocol.md)
- [Agent & Engineering Rules](AGENTS.md)

## Security Highlights

- Zero cloud dependencies (no Firebase, Vercel, or paid SaaS).
- No hardcoded credentials; passwords hashed with Argon2id, tokens stored as SHA-256 hashes.
- No unrestricted shell execution endpoint.
- CI jobs (opt-in per device, private repositories only) run in limited, unprivileged, single-use containers.
- Tailscale-only remote access recommended (loopback bind by default).
- FileVault, SIP, BitLocker, UAC, and OS firewalls are never weakened; agents run per-user, never as root/SYSTEM.
- Changing SSH or firewall settings needs a separate, optional helper that you install and limit on the device ([how it works](docs/security.md)).
- Clearly labeled demo devices (`is_demo: true`) — real hardware status is never simulated.

## License

[MIT](LICENSE)
