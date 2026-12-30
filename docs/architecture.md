# Orbit Architecture

## Topology

```text
+-----------------------+          Tailscale HTTPS          +----------------------------------+
|   iPhone / Laptop     |  <----------------------------->  |   VIVO Control Plane (Ethernet)  |
|   Next.js PWA UI      |   REST /api/v1 + WS /ws/events    |   - apps/web (Next.js standalone)  |
+-----------------------+                                   |   - services/core (Go + SQLite)  |
                                                            +----------------+-----------------+
                                                                             |
                                                  +--------------------------+--------------------------+
                                                  |                                                     |
                                     UDP Magic Packet (LAN)                            WS /api/v1/agent/ws (Tailscale)
                                    Broadcast 255.255.255.255:9                         Scoped Bearer Token Auth
                                                  |                                                     |
                                                  v                                                     v
                              +--------------------------------------+          +--------------------------------------+
                              |      Home LAN Managed Devices        |          |     MacBook Pro M4 Pro (Agent)       |
                              |  - Win Desktop (7600X / RX 9070 XT)  |          |  - Per-user LaunchAgent              |
                              |  - Win Desktop (5700X3D / RTX 5060)  |          |  - Real metrics (CPU/RAM/Disk/Batt)  |
                              |  - HP ZBook Ultra G1a                |          |  - Allowlisted actions only          |
                              +--------------------------------------+          +--------------------------------------+
```

## Components

### 1. Control Plane (`services/core`)
Single Go binary using `net/http` (`http.ServeMux` Go 1.22+ pattern routing), pure-Go SQLite (`modernc.org/sqlite`), embedded versioned migrations, and `log/slog` structured logging.

Internal package boundaries:
- `internal/config`: Environment-driven configuration with safe defaults (loopback bind, no hardcoded secrets).
- `internal/db`: SQLite connection (WAL mode, foreign keys on, single writer friendly busy timeout) and embedded migration runner.
- `internal/auth`: Argon2id password hashing, SHA-256 session tokens stored in SQLite, role enforcement (`admin`, `operator`, `viewer`), one-time bootstrap setup token flow, CSRF Origin verification.
- `internal/store`: Typed SQLite repositories for users, sessions, devices, enrollment tokens, agent credentials, metrics snapshots, wake requests, device actions, and audit logs.
- `internal/hub`: In-memory WebSocket connection broker for both connected node agents (`/api/v1/agent/ws`) and authenticated dashboard subscribers (`/api/v1/ws/events`). Handles liveness heartbeats, stale-device offline transitions, round-trip `ping_agent`, and action dispatch correlation.
- `internal/wol`: Strict MAC parser, IEEE 802.3 102-byte magic packet builder, and UDP broadcast sender. Never reports "awake" on packet send—only `sent` or `failed`. Transitions to `reconnected` only when the agent actually connects back.
- `internal/actions`: Strict allowlist registry defining allowed action IDs, minimum role, whether confirmation is required, and parameter validation.
- `internal/audit`: Append-only audit log recorder.
- `internal/extensions`: Interfaces and honest stub metadata for future modules (`ServiceAdapter`, `TerminalProvider`, `FileTransferProvider`, `RemoteDesktopProvider`, `WorkflowEngine`, `MCPBridge`).
- `internal/api`: HTTP handlers, middleware, JSON error envelopes, request validation, and WebSocket upgrade handlers.
  `service*.go` is the [Service API](service-api.md) for other systems. It has its own contract, credentials and types and
  shares the workload code below them.

### 2. Node Agent (`services/agent`)
Cross-platform Go binary with build-tagged platform collectors/executors:
- `internal/config`: Owner-only JSON config storing server URL, device ID, device name, scoped agent token, and local action opt-in flags (`allow_power_actions`). `0600` on macOS/Linux; a protected DACL (current user + SYSTEM) on Windows, where POSIX modes are meaningless.
- `internal/metrics`: Build-tagged real host metric collectors — `collector_darwin.go` (`sysctl`, `vm_stat`, `pmset`, `top`), `collector_windows.go` (Win32: `GlobalMemoryStatusEx`, `GetSystemTimes`, `GetSystemPowerStatus`, `GetDiskFreeSpaceEx`, `RtlGetVersion`, registry), `collector_linux.go` (`/proc`, `/sys/class/power_supply`, `statfs`). Pure parsers live in untagged files (`procfs.go`, `winparse.go`) so they are unit-tested on every dev OS. `network.go` selects the Wake-on-LAN MAC from the NIC that routes to the control plane, skipping virtual/placeholder adapters. Missing/unreadable fields are omitted rather than fabricated.
- `internal/actions`: Build-tagged allowlisted executors (`actions_darwin.go`, `actions_windows.go`, `actions_linux.go`). `Execute` rejects anything not in `SupportedActions()` before platform code runs; power actions are advertised only with `--allow-power-actions` *and* real hardware support (e.g. Windows S3 sleep is withheld on Modern Standby PCs).
- Process model: macOS per-user LaunchAgent; Windows per-user Scheduled Task at sign-in running a windowless (`-H=windowsgui`) build with a file log; Linux systemd `--user` service (optional linger). Never root/SYSTEM.
- `internal/client`: Enrollment client (`POST /api/v1/agent/enroll`) and resilient WebSocket loop with exponential backoff + jitter, periodic heartbeats, clean disconnect signals, and graceful shutdown.

- `internal/workloads`: Containers with rootless Podman and Quadlet, run by a second agent in an account of its own.
  The relays (`udprelay.go` for the tailnet, `home.go` and `tcprelay.go` for single ports beyond it) run in the
  management agent, because the workload account can reach neither the tailnet nor the home network. `copy.go` hands a
  backup to another device; core only connects the two. See [Workloads](workloads.md).

#### Privileged helper (optional, `cmd/helper`)
A separate program for SSH server and firewall settings, installed by a person on the device.
The agent only passes signed commands on to its local socket. `internal/posture` (what the
agent can see without rights), `internal/sshconf`, `internal/firewall` and `internal/authkeys`
hold the parsing and rendering, `internal/helper` the policy, backups and undo.
On the server, `internal/security` holds the rating, profiles, comparison and signing.
See [Security and access](security.md).

### 3. Web Dashboard (`apps/web`)
Next.js App Router app with strict TypeScript, Tailwind CSS, its own graphite-blue design built around a 24-hour track per device, Inter typography, light/dark themes, command palette (`Cmd+K` / `Ctrl+K`), a bottom tab bar with safe-area layouts for iPhone, and PWA manifest + service worker (static shell caching only—never caches authenticated API responses).

### 4. Shared Packages
- `packages/api-client`: Typed REST and WebSocket client matching `contracts/openapi.yaml`.
- `packages/ui`: Reusable neutral status badges, metric bars, cards, buttons, empty states, and confirmation modal primitives.

## Security Model

| Concern | Design |
| --- | --- |
| Exposure | Control plane binds `127.0.0.1:8080` by default; expose externally only via Tailscale Serve HTTPS. |
| Bootstrap | First admin created via CLI (`bootstrap-admin`), env vars (`COMPUTE_HUB_ADMIN_EMAIL` / `COMPUTE_HUB_ADMIN_PASSWORD`), or one-time setup token generated at startup when zero users exist. |
| Passwords | Argon2id (random 16-byte salt, time=2, memory=64 MiB, threads=1, key=32 bytes). |
| Sessions | 32-byte cryptographically random token in `HttpOnly; SameSite=Lax` cookie; only SHA-256 hash persisted. |
| CSRF | State-changing cookie-authenticated requests validate `Origin` against allowed origins (or `X-Requested-With: ComputeHub`). |
| Agent Auth | Single-use, expiring enrollment token (hashed in DB) exchanged for a device-scoped bearer token (hashed in DB, revocable instantly). |
| Actions | Fixed allowlist only; no shell strings accepted; RBAC + explicit `confirm: true` for destructive ops; opt-in local flag on agent for power actions. |
| OS Security | macOS agent runs as user LaunchAgent without root. Never modifies FileVault, SIP, Gatekeeper, or firewall settings. |
| Privileged changes | Only through the optional helper: typed, signed, single-use commands over a local socket, a policy on the device, dry run, backup, checks and automatic undo. See [security.md](security.md). |
| Other systems | Service accounts with scopes, devices, quota, networks and expiring credentials (hashed), off by default. An admin approves every image. See [service-api.md](service-api.md). |
| Access rules | Rules take permissions away from roles or people, per device. They never grant more than the role. |
| SSH keys | The server stores public keys only. Private keys are made in the browser and encrypted before they are saved. |
| Auditing | Every login, logout, failed auth, token creation, enrollment, revocation, device mutation, wake request, and action execution writes an audit record. |
| Energy | Power values are labelled measured, estimated or parts only, and never mixed. Gaps stay empty. Plugs are only read, over the home network or tailnet. See [energy.md](energy.md). |
| Honesty | Seeded demo devices carry `is_demo: true` and are labeled `DEMO` across API and UI. Demo devices reject WoL/actions rather than faking success. |
