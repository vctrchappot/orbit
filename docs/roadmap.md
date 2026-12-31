# Development Roadmap

## v0.1 — Core Vertical Slice
- [x] Monorepo structure, shared contracts, architecture docs, `AGENTS.md`
- [x] Go control plane (`services/core`) with pure-Go SQLite & embedded migrations
- [x] Argon2id auth, session cookies, CSRF checks, RBAC (`admin`, `operator`, `viewer`), one-time setup token
- [x] Persistent device registry with explicit `is_demo` separation
- [x] Authenticated, single-use enrollment token flow + revocable scoped agent tokens
- [x] Cross-platform Go agent (`services/agent`) with real macOS metrics & LaunchAgent installer
- [x] Live WebSocket status updates (agent -> core -> dashboard)
- [x] Real IEEE 802.3 Wake-on-LAN UDP magic packet dispatch + honest reconnection tracking
- [x] Allowlisted, predefined device actions (`ping_agent`, `refresh_metrics`, `lock_screen`, opt-in `sleep`/`restart`/`shutdown`)
- [x] Append-only audit logging & structured `slog` logging
- [x] Responsive, PWA-ready Next.js dashboard (light/dark themes, command palette, Inter, Lucide)
- [x] Docker Compose deployment, Tailscale Serve guidance, automated Go & TS tests

## v0.2 — Windows & Linux Agent Parity
- [x] Windows native metrics collector (Win32 APIs: CPU, RAM, disk, uptime, battery/AC, NICs, OS build)
- [x] Linux native metrics collector (`/proc`, `/sys/class/power_supply`, `statfs`)
- [x] Least-privilege installers: Windows per-user Scheduled Task (not a SYSTEM service), Linux systemd user unit; uninstall paths
- [x] Safe Windows actions (`LockWorkStation`, `SetSuspendState` only when S3 exists, `shutdown.exe /r|/s`) and Linux logind actions
- [x] `wake_screen` on all systems and opt-in `unlock_screen` on Linux
- [x] Wake-on-LAN MAC chosen from the NIC routing to the control plane (no more Hyper-V/Docker/placeholder MACs)
- [x] Agent-side allowlist enforced in `Execute`; control plane strictly gates on advertised actions
- [x] Windows config protected by owner-only DACL; laptop/desktop detection from battery presence
- [x] Cross-compiled release bundles (`make dist-agent`) and per-OS install commands in the enroll dialog
- [ ] Enroll Windows Desktops (7600X / 5700X3D) & HP ZBook Ultra G1a on real hardware and confirm WoL per device (manual, see `docs/agent-windows-linux.md`)
- [x] Optional secondary Tailscale subnet/LAN reachability probe (completed in v0.6.1)
- [ ] Code-signed Windows binaries (currently unsigned; SmartScreen may prompt)

## v0.3 — Hardware Telemetry & Service Adapters
- [x] GPU telemetry without elevation: Apple Silicon (`ioreg`), NVIDIA (`nvidia-smi`, Windows/Linux), AMD/Intel on Linux (amdgpu sysfs + hwmon), Windows adapter names + VRAM (registry); virtual adapters filtered
- [x] Metric history: GPU columns (migration `0002`), `GET /devices/{id}/metrics?range=1h|6h|24h|7d` downsampling, hourly retention pruning (`COMPUTE_HUB_METRICS_RETENTION`, default 7 days)
- [x] Dashboard trends with a real time axis; gaps (device offline) are drawn as gaps, never interpolated
- [x] Service adapters: Ollama (version, loaded models), Docker (engine + containers), SSH server and Sunshine (read-only)
- [x] Opt-in service control (`--allow-service-control`, or `compute-hub-agent configure`): Ollama start/stop/restart + model unload, Docker container start/stop/restart. Double-validated params, RBAC (operator), confirmation for stop/restart/unload, audit details, post-condition verification
- [x] Live Services page and per-device services section
- [x] Hardening: agents can only complete their own device's in-flight actions
- [ ] AMD Radeon load/temperature on Windows (needs PDH GPU-engine counters or ADLX; registry gives name + VRAM only)
- [ ] Verify Ollama/Docker control on the Windows desktops and Sunshine detection with real installs (manual)
- [x] Optional secondary Tailscale subnet/LAN reachability probe (completed in v0.6.1)

## v0.4 — Interactive Sessions & Files
- [x] Short-lived, audited SSH session brokering over Tailscale/LAN (`Sessions`) with private/tailnet IP SSRF guard, per-session in-memory PEM keys (or optional `COMPUTE_HUB_SSH_KEY_PATH`), idle/max timeouts, and instant admin termination
- [x] Remote desktop launch helpers (`ssh://`, macOS `vnc://`, Windows `.rdp` profile + `rdp://`, Moonlight with live Sunshine status)
- [x] Root-allowlisted scoped file browser (`Files`) over the authenticated agent channel (`--file-roots`, `--allow-file-write`), symlink/traversal protection, inline text preview, SHA-256 verified downloads/uploads (5 MiB cap), and audit logging
- [x] Optional secondary Tailscale subnet/LAN reachability probe (completed in v0.6.1)

## v0.5 — Jobs, Workflows & Automation
- [x] Persistent job queue (`jobs`, `job_logs`) with cancellation, live WebSocket log streaming (`job.updated`, `job.log`), and boot recovery for interrupted runs
- [x] Declarative multi-step workflows (`Workflows`) strictly composed from allowlisted steps (`wake_device`, `wait_for_online`, `device_action`, `service_action`, `delay`, `notify`) with Mac-first starter templates, risk/role assessment, and confirmation gates
- [x] Safe interval scheduling (destructive/confirmation-gated workflows blocked from unattended schedules)
- [x] Self-hosted notifications: live PWA Browser Notification alerts + optional `COMPUTE_HUB_NOTIFY_WEBHOOK_URL` (e.g., self-hosted ntfy/Gotify/Home Assistant — no Firebase or paid push services)

## v0.6 — MCP Server Integration & Network Probes
- [x] `services/mcp`: Pure-Go stdio MCP (JSON-RPC 2.0) server communicating exclusively with `services/core` REST APIs, read-only by default (`--allow-mutations` opt-in), with explicit `confirm: true` gates for destructive operations
- [x] Dedicated scoped, revocable `chm_` API tokens (migration `0005_api_tokens.sql`) with fine-grained scopes (`read:devices`, `read:audit`, `read:workflows`, `write:wake`, `write:actions`, `write:workflows`), strict prohibition on credential/admin escalation, `actor_type: "mcp"` audit trail, and Settings UI token manager + copyable MCP config snippet
- [x] Secondary private Tailscale/LAN reachability probe (`POST /api/v1/devices/{id}/probe`, `POST /api/v1/network/probe-all`, MCP `probe_device`, and "Check connections" on the Devices page) with strict private/tailnet SSRF guard and honest separation from agent online status

## v0.7 — Production Operation
- [x] Signed, opt-in agent self-updates with rollback (see `docs/agent-updates.md`)
- [x] Linux server bundle and per-user installer (`make dist-server`)
- [ ] Run it on the VIVO laptop (autostart, Tailscale HTTPS)
- [x] Daily database backup with a documented restore
- [x] Network interface detection, wake diagnostics with relay fallback, agent autostart and reconnect
- [x] Browser terminal, port tunnels, VNC/RDP, large file transfer (opt-in per device)
- [x] Fleet updates from the dashboard with signature check, offline queue and rollback
- [x] Registered apps, processes, keep-running, groups, tags, diagnostics
- [x] On-demand sessions and event automations
- [x] `orbit` command line, complete OpenAPI document, backup/restore without extra tools
- [ ] Upgrade the VIVO laptop to 0.8 (see `docs/upgrade-0.8.md`)
- [ ] Restore tested on the VIVO laptop
- [ ] Enroll and verify all real devices

## v0.8 — Distributed CI/CD
- [x] GitHub Actions jobs on own devices: queue, sizes, scheduling, wake and suspend (see `docs/ci.md`)
- [x] One-job runners in limited containers, live output, opt-in automatic deployment
- [ ] Verified with a real GitHub token, repository and container runtime
- [ ] Verified on the VIVO laptop, including priority of the control plane under load

## v0.9 — CI for several repositories
- [x] Up to 20 private repositories share the devices and one token
- [ ] Verified with a second real repository

## Next — Messages and phone
- [x] Push messages (Web Push, also while Orbit is closed) with alerts for disks, programs, CI, workflows, backups and server outages
- [x] Quiet hours, kinds of messages per person, one message per problem and one when it is over
- [x] Key bar and one-finger scrolling in the terminal on touch devices
- [ ] Verified on a real iPhone
- [ ] Another device notices that the server itself is down

## Next — Security and access
- [x] Security state, rating and advice per device, checked every 15 minutes
- [x] SSH server and firewall settings through an optional privileged helper, or by hand without it
- [x] SSH keys: made in the browser, spread, rotated, revoked, with an end date
- [x] Access rules per role, person and device; people and passwords in the dashboard
- [x] Security profiles and drift
- [ ] Helper verified in CI on real Linux, macOS and Windows machines (`scripts/e2e_helper.py`)
- [ ] Helper verified on own hardware

## Next — Energy
- [x] Power draw per device from its own sensors, a smart plug or an estimate, always labelled
- [x] Energy per hour, day, week and month, by activity, with cost in CHF and prices that change over time
- [ ] Verified with a real smart plug
- [ ] Verified on real Linux and Windows hardware

## Next — Workloads
- [x] Any image, Compose files, secrets, backups with tests and restore
- [x] UDP over Tailscale, private registries, updates with rollback, usage per container, bringing removed apps back
- [x] Single ports for the home network or everybody, live log, restart rules, own templates, earlier versions
- [x] Recommended device for an application, copies of an application on another device
- [x] Service API for other systems, with a versioned contract, service accounts, quotas and approvals
- [ ] The additions verified on the server, with a real game client and several people
- [ ] Tailscale Funnel and a forwarded port verified from the internet
- [ ] Daily backups on another device
- [ ] Limit for disk space

## Open
- [ ] Terminal, wake and sleep verified on real Windows and Linux hardware
- [ ] Code-signed Windows binaries
