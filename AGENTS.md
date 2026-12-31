# AGENTS.md

Guidelines for humans and AI coding agents working in the Orbit repository.

## Project Summary

Orbit is a self-hosted, personal, on-demand infrastructure management platform.
- Control plane (`services/core`) runs on an always-on VIVO laptop connected via Ethernet to the home router.
- Node agent (`services/agent`) runs on managed personal devices: macOS (MacBook Pro M4 Pro), Windows (Ryzen desktops, HP ZBook Ultra G1a) and Linux.
- Web dashboard (`apps/web`) is a responsive, PWA-ready Next.js app accessed from desktop or iPhone over Tailscale.
- No Firebase, Vercel, or paid cloud dependencies.

## Repository Layout

- `apps/web`: Next.js (App Router), strict TypeScript, Tailwind CSS, shadcn-style UI, Lucide icons, PWA.
- `packages/ui`: Shared React UI components and design tokens (`@compute-hub/ui`).
- `packages/api-client`: Typed REST and WebSocket client (`@compute-hub/api-client`).
- `services/core`: Go control plane backend, SQLite (pure Go via `modernc.org/sqlite`), embedded migrations, REST + WebSockets.
- `services/agent`: Cross-platform Go node agent. Platform code is build-tagged (`*_darwin.go`, `*_windows.go`, `*_linux.go`); keep pure parsing logic in untagged files so it is tested on every OS.
- `services/agent/cmd/helper` + `internal/helper`: The optional privileged helper (`orbit-helper`), a separate program. See [docs/security.md](docs/security.md).
- `services/mcp`: Stdio MCP server that talks to core only over its REST API.
- `contracts`: OpenAPI 3.1 specification, agent WebSocket protocol documentation and the versioned contract of the Service API (`contracts/service-api`). Within `/v1` it only grows; see [docs/service-api.md](docs/service-api.md).
- `deploy`: Docker Compose, Dockerfiles, Tailscale Serve guidance, `.env.example`.
- `scripts`: Local dev, bootstrap, and macOS LaunchAgent installation scripts.
- `docs`: Architecture, device capabilities, roadmap, local development, and deployment docs.

## Non-Negotiable Security Rules

1. **No hardcoded credentials or secrets.** Generate secrets at runtime or read them from environment/config files (`0600` permissions).
2. **No publicly exposed management endpoints.** Bind to loopback (`127.0.0.1`) or tailnet interface by default; expose externally only over Tailscale HTTPS.
   - A workload (a container that a person runs with Orbit, such as a game server) is not a management endpoint. It is private by default: published on loopback and reachable only over the tailnet. It may be opened to the home network or the public only one service at a time, by an `admin` who re-enters their password, and stays listed under Security. This never applies to core, the web app, the agent or the runtime's API.
3. **No unrestricted shell execution API.** Management actions must be registered in the explicit allowlist both server-side and agent-side.
   - The one deliberate exception is the interactive browser terminal. It exists only on devices that opted in with `--allow-terminal`, only for an `admin` with a browser session who re-enters their password, and is audited. Never make it reachable with API tokens, MCP, workflows or automations.
   - Workloads need `--allow-workloads` on the device. They are typed specifications, checked by core and again by the agent, and come from the built-in templates or from an `admin`. A specification cannot express raw runtime options, privileged mode, the host's network or processes, added capabilities, the runtime's socket or free host paths. The one exception is `root: true` for a single container, off by default: an `admin` allows it with their password and the owner's permission below, it is shown on the app and audited, and it gives root inside the container only, with the fixed list `RootCapabilities` and `NoNewPrivileges`. No template uses it, it never becomes root on the device, and the list grows only by the owner's decision. Images that Orbit does not ship need an `admin` with a browser session who re-enters their password **and** the owner's permission on the device (`workloads setup --allow-own-images`), which is kept in a file of root that neither core nor the workload account can change. Every image is pinned to a digest. Secrets go to the device once and are never stored by core, returned, logged or put into arguments or unit files.
4. **Never weaken OS security.** Do not disable or modify FileVault, SIP, Gatekeeper, BitLocker, UAC, Defender, polkit, or firewall defaults to enable remote access. Installers may *report* WoL/NIC settings but must not change them.
   - SSH server and firewall settings may change only through the helper exception below, only at an administrator's explicit request, and never as a side effect of enabling remote access.
5. **Least privilege.** Run agents per-user: macOS LaunchAgent, Windows Scheduled Task (never a SYSTEM service), Linux systemd `--user` unit (never root/sudo). Gate power actions (`sleep`, `restart`, `shutdown`) behind explicit opt-in (`--allow-power-actions`), terminals behind `--allow-terminal` and port tunnels (localhost on the device only) behind `--allow-tunnels` and only advertise actions the hardware genuinely supports. SSH keys for the agent's own account need `--allow-ssh-keys`. Unlocking the agent user's own session (`unlock_screen`, Linux through logind only) needs `--allow-unlock` and an `admin` with a browser session who re-enters their password, never API tokens, MCP or workflows. Orbit never stores a system password. The browser may type it into a lock screen through the device's own screen sharing, only when an `admin` enters it for that one time, only once, and only while the agent reports the screen as locked.
   - **The one exception is `orbit-helper`**, and it applies to that program alone. The agent, core, web app, MCP server and installers stay unprivileged without exception and must never ask for, store or pass on administrator rights. The helper may run as root/SYSTEM only while all of this holds:
     - A person installs it on the device, separately, and grants the rights there. No installer, update, workflow or remote request installs, updates, enables or widens it. It can be turned off from the dashboard but only turned on again on the device, and it can be removed completely.
     - It does only the typed changes in `internal/helper` (SSH server and firewall settings). No shell strings, no free-form paths, arguments or configuration text, no generic "run" or "write file".
     - It listens on a local socket for the agent's account only and opens no network port. Every command is signed by the control plane for that one device, expires and works once.
     - The policy on the device has the last word. It limits the areas and refuses changes that lower the protection unless the owner allowed that on the device.
     - Every change has a dry run, a backup, a check of the ways in with new connections, and is undone automatically unless it is confirmed in time.
     - Both the control plane and the device keep a log of it.
     - A new kind of change needs its own type, validation, plan, undo and tests, and its own area in the policy. Anything outside this list needs the owner's decision first.
   - Without the helper, the same signed change is applied once by a person at the device (`compute-hub-agent security apply`). Nothing stays installed.
   - **The workload account is not a second exception for a running program.** `compute-hub-agent workloads setup` is started by a person on the device, who grants the rights for that one run. It creates one locked account without login or sudo, that account's limits, and installs the unprivileged workload agent in it, and nothing else. `compute-hub-agent workloads remove` takes all of it away again and deletes data only when told to. No installer, update, workflow, remote request or running agent starts either command, and nothing with administrator rights stays behind.
6. **Authenticate and authorize everything.** Every management endpoint enforces session auth and RBAC (`admin`, `operator`, `viewer`). Agent connections use unique, revocable, scoped bearer tokens.
   - Other systems use the Service API (`/api/service/v1`) with service accounts instead of a session and role. It is off until an `admin` turns it on, and answers only on loopback or the tailnet, only to the addresses of the account. Credentials are stored as a hash, always expire and are revocable. An account has scopes, devices and a quota, sees only what it created, and never has more rights than the `admin` who vouches for it. It runs only blueprints that an `admin` with a browser session approved with their password; a new image needs a new approval. It never reaches terminals, files, power, security settings, people or the opening of ports beyond the tailnet.
7. **Audit security-sensitive events.** Log auth events, enrollment, revocation, wake requests, device actions, and device registry mutations to `audit_logs`.
8. **Require confirmation for destructive operations.** Enforce `confirm: true` on the API and explicit confirmation dialogs in the UI.
9. **Honesty over simulation.** Never fake online status, metrics, or successful Wake-on-LAN / action execution. Clearly label any seeded demo devices (`is_demo: true`).

## Engineering Conventions

- **Go**: Idiomatic Go 1.22+, `log/slog` structured logging, explicit context propagation, parameterized SQL only, table-driven tests.
- **TypeScript**: `strict: true`, no `any` in public API surfaces, keep `packages/api-client` synchronized with `contracts/openapi.yaml`.
- **Database**: Embedded SQL migrations in `services/core/internal/db/migrations/` numbered `0001_...sql`, `0002_...sql`, etc. Never edit an applied migration; add a new one.
- **Extension Points**: Future modules (service adapters, terminal/SSH, SFTP, remote desktop, workflows, MCP) belong behind interfaces in `services/core/internal/extensions/`.

## Common Commands

```bash
# Run Go backend tests
cd services/core && go test ./...

# Run Go agent tests
cd services/agent && go test ./...

# Vet + compile agent tests for darwin, linux and windows (required after touching platform code)
make vet-agent-cross

# Cross-compiled agent bundles for device onboarding
make dist-agent

# Typecheck & build web workspace
pnpm install
pnpm typecheck
pnpm build

# Run local dev stack
./scripts/dev.sh
```
