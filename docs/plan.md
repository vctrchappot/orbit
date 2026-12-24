# Orbit 0.7 to 1.0 work plan

Rules: production (VIVO server, enrolled Mac agent) is only touched after the owner
approves. Existing databases and agent configs must keep working: new migrations only,
protocol additions stay backward compatible with agent 0.5.0.

## Design decisions

- **Streams**: core asks an agent over the control socket to open a second WebSocket
  (`/api/v1/agent/streams/{id}`). Terminal, port tunnel, VNC and large file transfer all
  use it. No multiplexing on the control socket.
- **Remote shell** is a deliberate exception to "no shell API": per device opt-in
  (`--allow-terminal`), admin only, password re-check, audited, never for API tokens,
  MCP or workflows.
- **Tunnels** never proxy device web apps under the Orbit origin (session cookie
  exposure). Temporary TCP listener on the tailnet address, or the CLI forwards a local
  port over the stream.
- **Network**: agents report structured interfaces; core derives LAN IP, Tailscale IP,
  broadcast address and wake MAC. Manual values always win.
- **Releases**: CI builds on tags. The signing key stays on the owner's Mac unless the
  owner adds it as a repository secret.
- **Server update**: versioned directories plus a `current` link; a separate oneshot unit
  switches, health checks and rolls back including the database backup.

## Status

- [x] Public repository `vctrchappot/orbit` (MIT)
- [x] 1. CI/releases, network detection, wake diagnostics, agent reliability
- [x] 2. Streams: terminal, tunnels, file transfer, VNC/RDP
- [x] 3. Fleet updates (server + agents), offline queue, progress, rollback
- [x] 4. Groups/tags, readiness, processes/services, monitoring/logs
- [x] 5. On-demand sessions, automations
- [x] 6. CLI, API docs, backup/recovery, migration guide, release bundle
- [x] 7. Distributed CI/CD (`docs/ci.md`); real-runtime verification is open
