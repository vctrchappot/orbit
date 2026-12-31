# Orbit Agent WebSocket Protocol (v1)

## Overview

Agents enroll once over HTTPS/HTTP (`POST /api/v1/agent/enroll`), receiving a unique, device-scoped bearer token. Thereafter, the agent maintains a persistent outbound WebSocket connection to the control plane (`GET /api/v1/agent/ws`), allowing full operation across NAT and Tailscale without exposing listening ports on managed devices.

## Authentication

- **Enrollment:** `POST /api/v1/agent/enroll` with JSON body containing `token` (single-use, expiring enrollment token) and device metadata.
- **WebSocket:** `GET /api/v1/agent/ws` with header `Authorization: Bearer <agent_token>`.
- **Revocation:** Revoking a device's agent immediately closes any active socket and causes future handshakes to fail with `401 Unauthorized`.

## Message Envelope

All frames are UTF-8 JSON objects:

```json
{
  "type": "heartbeat",
  "id": "optional-correlation-id",
  "timestamp": "2026-12-21T16:20:00Z",
  "payload": {}
}
```

## Agent → Control Plane Messages

### `heartbeat`
Sent immediately upon connect and every `heartbeat_interval_seconds` (default 15s).
```json
{
  "type": "heartbeat",
  "timestamp": "2026-12-21T16:20:00Z",
  "payload": {
    "agent_version": "0.2.0",
    "hostname": "MacBook-Pro.local",
    "os": "darwin",
    "os_version": "macOS 27.2.1",
    "arch": "arm64",
    "uptime_seconds": 14820,
    "boot_time": "2026-12-21T12:13:00Z",
    "cpu_model": "Apple M4 Pro",
    "cpu_cores": 14,
    "cpu_usage_percent": 12.4,
    "load_avg_1": 1.82,
    "load_avg_5": 1.65,
    "load_avg_15": 1.49,
    "memory_total_bytes": 25769803776,
    "memory_used_bytes": 14201823232,
    "disk_total_bytes": 994662584320,
    "disk_used_bytes": 412316860416,
    "battery_percent": 86,
    "battery_charging": false,
    "on_ac_power": true,
    "ip_addresses": ["192.168.1.42", "100.64.0.12"],
    "mac_addresses": ["aa:bb:cc:dd:ee:ff"],
    "capabilities": {
      "actions": ["ping_agent", "refresh_metrics", "lock_screen"],
      "power_actions_enabled": false,
      "metrics": ["cpu", "memory", "disk", "uptime", "battery", "network"]
    }
  }
}
```
Numeric fields the OS cannot report are omitted (`omitempty`) rather than fabricated.

#### Per-platform collection (v0.2)

| Field | macOS (`darwin`) | Windows (`windows`) | Linux (`linux`) |
| --- | --- | --- | --- |
| `os_version` | `sw_vers` | `RtlGetVersion` + registry (`Windows 11 Pro 24H2 (build 26100.2605)`) | `/etc/os-release` `PRETTY_NAME` |
| `cpu_model` | `sysctl machdep.cpu.brand_string` | registry `ProcessorNameString` | `/proc/cpuinfo` |
| `cpu_usage_percent` | `top -l 1` | `GetSystemTimes` delta (400 ms) | `/proc/stat` delta (400 ms) |
| `load_avg_*` | `sysctl vm.loadavg` | **omitted** (no OS equivalent) | `/proc/loadavg` |
| memory | `hw.memsize` + `vm_stat` | `GlobalMemoryStatusEx` | `/proc/meminfo` (`MemTotal − MemAvailable`) |
| disk | `statfs /` | `GetDiskFreeSpaceEx %SystemDrive%` | `statfs /` |
| uptime / boot | `kern.boottime` | `GetTickCount64` | `/proc/uptime` |
| battery / AC | `pmset -g batt` | `GetSystemPowerStatus` | `/sys/class/power_supply` (peripheral batteries ignored) |

`capabilities.metrics` lists exactly the families the platform collects (Windows omits `load`).
`mac_addresses` excludes placeholder (`02:00:00:00:00:00`), all-zero and multicast addresses.

#### Per-platform actions (v0.2)

`capabilities.actions` is the agent-side allowlist; the control plane rejects (`409`) any action not in it, and the agent re-checks before executing.

| Action | macOS | Windows | Linux |
| --- | --- | --- | --- |
| `lock_screen` | `pmset displaysleepnow` | `LockWorkStation` | `loginctl lock-session <graphical session>` |
| `wake_screen` | `caffeinate -u`, then checks that a display is on | `SetThreadExecutionState` + pointer nudge (not confirmed by Windows) | GNOME `PowerSaveMode`, `kscreen-doctor`, `swaymsg`, `hyprctl`, `niri`, `wlopm` or `xset` (not confirmed) |
| `unlock_screen` (opt-in `--allow-unlock`) | never advertised | never advertised | `loginctl unlock-session <own graphical session>`, then checks `LockedHint` |
| `sleep` (opt-in) | `pmset sleepnow` | `SetSuspendState` (S3), **only advertised if firmware exposes S3** — not on Modern Standby PCs | `systemctl suspend` (polkit decides) |
| `restart` (opt-in) | System Events restart | `shutdown.exe /r /t 5` | `systemctl reboot` |
| `shutdown` (opt-in) | System Events shut down | `shutdown.exe /s /t 5` (full S5, best for WoL) | `systemctl poweroff` |

`wake_screen` never unlocks. `unlock_screen` is accepted only from a signed-in `admin` who re-enters their password, never from API tokens, MCP or workflows. The agent also wakes the screen when a stream to port 5900 (screen sharing) opens.

Power actions report `succeeded` when the OS **accepted** the request; actual power state is observed only through the agent disconnecting/reconnecting.

#### GPU telemetry (v0.3)

Heartbeats carry `gpus` (always present from v0.3 agents, possibly empty). Fields a source can't measure are omitted.

```json
"gpus": [
  { "name": "Apple M4 Pro", "vendor": "apple", "utilization_percent": 27, "memory_used_bytes": 953319424,
    "memory_shared": true, "core_count": 16, "source": "ioreg" },
  { "name": "NVIDIA GeForce RTX 5060", "vendor": "nvidia", "utilization_percent": 37, "memory_used_bytes": 2147483648,
    "memory_total_bytes": 8547991552, "temperature_c": 54, "power_watts": 61.2, "source": "nvidia-smi" }
]
```

| Source | Platforms | Values |
| --- | --- | --- |
| `ioreg -c IOAccelerator` | macOS (Apple Silicon) | utilization, unified memory in use, core count |
| `nvidia-smi` (CSV query) | Windows, Linux | utilization, VRAM used/total, temperature, power |
| `/sys/class/drm/card*/device` + hwmon | Linux (amdgpu) | utilization, VRAM used/total, temperature, power |
| registry display-adapter class | Windows | **name and VRAM size only.** AMD Radeon load on Windows isn't collected in v0.3 |

Virtual display adapters (Microsoft Basic Display, Parsec, IDD drivers…) are dropped. The control plane stores the busiest GPU's utilization, the summed GPU memory in use and the hottest temperature per sample for history.

#### Service adapters (v0.3)

Heartbeats carry `services`: the latest read-only probe of the local services, cached by the agent for 30 s (forced fresh after `refresh_metrics` and after every service action).

```json
"services": [
  { "id": "ollama", "name": "Ollama", "status": "running", "version": "0.40.21", "endpoint": "127.0.0.1:11434",
    "manager": "brew", "controls": ["unload_model"], "control_note": "Ollama is running outside brew services …",
    "models": [{ "name": "llama3.2:3b", "size_bytes": 3.2e9, "vram_bytes": 3.2e9, "expires_at": "…" }],
    "checked_at": "2026-12-21T17:11:54Z" },
  { "id": "docker", "status": "running", "version": "28.1.1", "controls": ["start", "stop", "restart"],
    "containers": [{ "id": "<64 hex>", "name": "open-webui", "image": "…", "state": "running", "status": "Up 3 hours" }] },
  { "id": "sshd", "status": "stopped", "detail": "Remote Login is off (…)" },
  { "id": "sunshine", "status": "not_installed" }
]
```

`status` is one of `running`, `stopped`, `not_installed`, `unknown`. `controls` lists what this agent will do **right now**. It is empty without `--allow-service-control`, and Ollama lifecycle controls are withheld when the running instance isn't the one its manager controls (e.g. `ollama serve` in a terminal). The control plane drops unknown adapters, statuses, controls and malformed container IDs.

| Adapter | Probe | Controls (opt-in) |
| --- | --- | --- |
| `ollama` | `GET 127.0.0.1:<OLLAMA_HOST port>/api/version`, `/api/ps` | start/stop/restart via Ollama.app or `brew services` (macOS), `systemctl --user` (Linux), the per-user tray app (Windows); `unload_model` via `keep_alive: 0` |
| `docker` | `docker version`, `docker ps -a` | `docker start\|stop\|restart <id>` for a container in the fresh `ps` list |
| `sshd` | TCP banner on 127.0.0.1:22 | none, read-only |
| `sunshine` | TCP 127.0.0.1:47990 | none, read-only |
| `app` | registered programs plus the agent's built-in catalog, listed in `apps` | start/stop/restart by id |
| `plex`, `jellyfin`, `immich`, `homeassistant`, `syncthing`, `uptimekuma`, `grafana`, `portainer`, `postgres`, `redis` | identifying answer on the default port of 127.0.0.1; reported only once seen | none, read-only |
| `system` | Linux: `systemctl show`, `ss -ltnHe`. macOS: `launchctl`, `ps` and the socket list of the kernel. Windows: service manager, `netstat -ano`. Everywhere the title of a website on a port of a service; listed in `units` | none, read-only |

Each of `units` has `id` (what the system calls it), `name`, `state` (`running`, `stopped`, `failed`), `main` (installed by hand, reachable or failed), `user` (runs for the agent's account), `ports` (`port`, `local`, `web`, `title`), `memory_bytes` and `since`. At most 80 units with 8 ports each are kept. If the agent could not ask, it leaves out the whole service.

Service actions are `action_request`s with `params: {"service": "...", "target": "..."}`. The agent re-validates the params, re-reads live state, runs a fixed argv (never a shell), then **verifies the post-condition** before answering `succeeded`. For example: Ollama answers again after a start, the model is gone from `/api/ps` after an unload, and `docker inspect` agrees after a container stop.

### `file_request` / `file_response` (v0.4)
Correlated by `id`. The control plane sends `file_request` with `op` (`list` | `read` | `write`), `root_id`, and `rel_path`. The agent validates that the canonicalized, symlink-resolved path stays inside the configured `--file-roots` directory, caps transfers at 5 MiB, verifies SHA-256 checksums, and rejects `write` unless `--allow-file-write` is enabled locally. The control plane only accepts a `file_response` from the exact `device_id` that was queried.

### `action_result`
Sent in response to `action_request`. The control plane only applies a result to an action that belongs to the sending agent's device and is still `dispatched`/`queued`; anything else is ignored and logged.
```json
{
  "type": "action_result",
  "id": "act_01...",
  "timestamp": "2026-12-21T16:20:05Z",
  "payload": {
    "action_id": "act_01...",
    "action_type": "refresh_metrics",
    "status": "succeeded",
    "message": "Metrics snapshot refreshed",
    "duration_ms": 142
  }
}
```
Valid `status` values: `succeeded`, `failed`, `unsupported`.

### `prepare_sleep`
Optional signal sent before an agent-initiated sleep so the control plane marks status as `sleeping` instead of abrupt `offline`.

### `pauses`
Why the device did not report for a while, as its agent found out afterwards. Sent after connecting and when there
is a new one, with everything from the last two days (at most 20); core stores each of them once.
```json
{ "pauses": [{ "from": "2026-12-01T10:00:00Z", "to": "2026-12-01T10:00:48Z", "kind": "restart", "cause": "command", "by": "sam" }] }
```
- `kind`: `restart`, `shutdown`, `crash` (the system did not end properly), `off` (not known how), `sleep`, `agent`
  (only the agent did not run) or `connection` (core was out of reach).
- `cause`, optional: `command`, `power_button` or `update`. `by`, optional: an account of the device.

### `pong`
Sent in response to `ping` with the same `id`.

## Control Plane → Agent Messages

### `welcome`
Sent immediately after handshake succeeds. Includes `device_id`, `heartbeat_interval_seconds`, and `server_version`.

### `ping`
Round-trip connectivity probe triggered by `ping_agent` action. Agent responds immediately with `pong` echoing `id`.

### `action_request`
Dispatches an allowlisted action. No shell strings are ever sent. `params` is `{}` except for service actions (see above).
```json
{
  "type": "action_request",
  "id": "act_01...",
  "timestamp": "2026-12-21T16:20:05Z",
  "payload": {
    "action_id": "act_01...",
    "action_type": "refresh_metrics",
    "params": {}
  }
}
```

### `revoked`
Sent right before closing the connection if the admin revokes the agent token. Agent must log the revocation and stop retrying automatically.

## Added in 0.7

### Heartbeat fields
`interfaces[]` (`name`, `kind` ethernet|wifi|tailscale|…, `mac`, `up`, `default_route`,
`ipv4[]`, `private_mac`, `wake`), `wake_mac`, `machine_id` (stable device identity),
`user_idle_seconds` (seconds since keyboard or mouse input; omitted where the OS gives none),
and in `services[]` the `app` adapter with `apps[]` (`id`, `name`, `kind`, `state`, `port`).
Capabilities add `terminal`, `tunnels` and `self_update`, plus `screen_ready` (with `tunnels`:
whether a VNC server answers on `127.0.0.1:5900`).

Since 0.12 the heartbeat carries `power`, described in `docs/energy.md`:

| Field | Meaning |
| --- | --- |
| `system_watts`, `system_source` | Draw of the whole device from a sensor behind the power supply; source `telemetry` (Mac laptops), `battery` or `acpi` |
| `cpu_watts`, `cpu_source` | Processor only (`rapl` or `LibreHardwareMonitor`), where an ordinary user may read it |
| `note` | Why there is no `system_watts`: `on_mains`, `no_sensor` or `stale` |
| `clock_mhz`, `tdp_watts`, `chassis` | CPU frequency, long-term package power limit used as a TDP proxy, detected chassis |
| `disk_mb_s`, `network_mb_s` | Aggregate activity in decimal MB per second |
| `display_on`, `brightness_percent` | Panel power state and brightness relative to its reported maximum |
| `deep_idle_percent`, `max_mhz`, `cpu_temp_c` | Linux deep idle residency, maximum CPU frequency and peak temperature |
| `lid_closed`, `hdd_count`, `ssd_count`, `suspended_disks`, `link_mbps`, `active_nvidia` | Optional Linux platform hints. Suspended drives are counted separately. |
| `cpu_locked` | The processor has a sensor, but only the administrator may read it |

An agent leaves out what it cannot measure and never estimates. `gpus[].power_includes_cpu` marks
chips whose one value covers processor and graphics, so that it is not counted twice.

### Control plane → agent

| Type | Payload | Meaning |
| --- | --- | --- |
| `stream_open` (envelope `id` = stream id) | `kind` terminal\|tcp\|file_get\|file_put, `cols`, `rows`, `port`, `root_id`, `path`, `overwrite` | Open a second WebSocket to `/api/v1/agent/streams/{id}`. The agent answers there with `{"type":"ready"}` or `{"type":"error","message"}`. It checks its own opt-in again; `tcp` connects to loopback only. |
| `wake_relay` | `mac`, `broadcasts[]`, `port` | Send a Wake-on-LAN packet for a neighbour on this LAN. |
| `info_request` (envelope `id`) | `kind` processes\|logs\|screen_lock (`{locked: true\|false\|null}`), and since 0.12 the kinds below | Answer with `info_response` carrying the same `id`. |

### Agent → control plane

| Type | Payload |
| --- | --- |
| `info_response` | `processes[]` or `lines[]`, or `error` |
| `action_progress` | `action_id`, `message` (at most 200 characters), for long actions such as self-update |

## Added in 0.8 (CI)

Agents with `allow_ci` report `capabilities.ci` (`runtime`, `rootless`, `arch` x64|arm64,
`cpus`, `memory_mb`, `max_jobs`, `running[]`, `problem`) with every heartbeat. The server
schedules within these; the agent enforces them again.

| Direction | Type | Payload | Meaning |
| --- | --- | --- | --- |
| server → agent | `ci_run` | `name`, `jit_config`, `cpus`, `memory_mb`, `max_minutes`, `primary` | Run one single-use GitHub runner in a container. `jit_config` is a secret. The image and isolation flags are local settings and cannot be sent. |
| server → agent | `ci_cancel` | `name` | Remove that runner's container. Also sent for runners the server no longer tracks. |
| agent → server | `ci_status` | `name`, `state` running\|exited\|failed, `message` | Undelivered results are sent after reconnecting. |
| agent → server | `ci_log` | `name`, `lines[]` | Output in batches of at most 200 lines. |

Containers survive a dropped connection and are removed when the agent stops. An agent with
running jobs refuses `update_agent`.

## Added in 0.12 (security)

Capabilities add `security` (the agent answers the kinds below) and `ssh_keys` (the owner
allowed `--allow-ssh-keys`). Older agents have neither and are never asked.

`info_request` gets these kinds. `params` is an object; the answer is an `info_response`
with the same `id` and either the fields below or `error`.

| `kind` | `params` | Answer |
| --- | --- | --- |
| `security` | – | `report`: what the agent sees without extra rights (SSH, firewall, ports, Tailscale, updates, logins, sessions, accounts, protection, helper). Parts it cannot read are listed in `unknown` with the reason. |
| `reach` | – | Opens a **new** connection to `/healthz`. `ok`, or `error`. |
| `helper_status` | – | `response` of the helper to `status`. |
| `helper` | `envelope` | Passes a signed command to the helper unchanged. `response`: `ok`, `code`, `message`, `plan`, `status`. |
| `ssh_keys` | `grants[]` (`id`, `public_key`, `label`, `expires_at`, `from[]`, `probe`) | Replaces Orbit's block in this account's `authorized_keys`; other lines stay. `keys[]`, `user`. An empty list works even without the opt-in. |

### Signed commands

`envelope` is `{payload, signature}`, both base64. `signature` is Ed25519 over
`"orbit-helper-v1\n" + payload bytes`. The payload is JSON with no unknown fields allowed:
`v` 1, `device_id`, `nonce` (single use), `issued_at` (valid for 5 minutes), `action`,
`change_id`, `backup_id`, `change`, `keep_within_seconds`, `actor`.

`action` is one of `plan`, `apply`, `keep`, `rollback`, `restore`, `disable`.
`change` has only these typed fields:
- `ssh`: `password_auth`, `root_login`, `pubkey_auth`, `ports[]`, `allow_users[]`, `max_auth_tries`, `x11_forwarding`
- `firewall`: `enabled`, `default_inbound`, `stealth`, `rules[]` (`id`, `action`, `protocol`, `port`, `port_end`, `source`, `interface`, `label`)

After `apply` and `restore` the change is pending. Without `keep` for the same `change_id`
before the deadline the helper undoes it, also after a crash or a restart.

### Applying by hand

`compute-hub-agent security apply <change id>` uses the agent's token:
`GET /api/v1/agent/security` (the server's key), `POST …/security/changes/{id}/claim` (the signed
command, once) and `POST …/security/changes/{id}/result` (`state` applied|kept|undone|refused|failed).
The helper program itself comes from `/api/v1/agent/helper/…` and is checked against the
release key the device trusts.

## Workloads (the second identity)

A device can have a second agent, in a locked account that only runs containers (see
[docs/workloads.md](../docs/workloads.md)). It connects to `/api/v1/agent/workloads/ws` with its own token
(`chw_…`). That token opens nothing else except the signed agent releases, and the token of the ordinary
agent does not open this connection. The payload types are in `internal/workloads/spec.go`, which is the
same file in core and agent.

| Direction | Type | Payload |
| --- | --- | --- |
| core → workload agent | `workloads` | `{workloads: Workload[]}`: the whole list with revisions. Sent on connect and after every change. A workload missing from the list is left alone; removing needs `wanted: "removed"` |
| core → workload agent | `info_request` | `kind: "workload_logs"`, `params: {id, container, after?}` → `info_response` with `{lines, cursor}` or `{error}`. `after` is the cursor of the answer before; the agent then waits up to 12 seconds for new lines |
| core → workload agent | `info_request` | `kind: "image_info"`, `params: {image}` → `ImageInfo` or `{error}`. The agent asks the registry over HTTPS; addresses on private networks and the device itself are refused |
| core → workload agent | `info_request` | `kind: "workload_secrets"`, `params: {id, secrets: {name: value}}` → `{}` or `{error}`. Sent once, before the workload that uses them. Core does not store or log the values |
| core → workload agent | `info_request` | `kind: "workload_backups"`, `params: {id}` → `{backups: Backup[]}` or `{error}`. The device keeps them; core has no list of its own |
| core → workload agent | `info_request` | `kind: "workload_backup"`, `params: {id, action, backup}` with `action` create\|restore\|test\|delete → `{}` once it has started, or `{error}`. The state (`backing_up`, `restoring`), `testing`, `last_backup` and `backup_problem` then come with the reports |
| core → workload agent | `info_request` | `kind: "registry_save"`, `params: {host, username, password}` → `{}` or `{error}`. The agent tries the login at the registry over HTTPS before it keeps it. `registry_delete` takes `{host}` |
| core → workload agent | `info_request` | `kind: "copy_expect"`, `params: {id, transfer, bytes, size}` → `{key}` or `{error}`. The device that will get a copy makes room and a key (X25519) for its secrets. `copy_take` `{id, transfer}` then makes it fetch the data, `copy_drop` `{id}` delete what arrived |
| core → workload agent | `info_request` | `kind: "copy_send"`, `params: {id, backup, transfer, key}` → `{}` once it has started, or `{error}`. See "Copies" |
| core → workload agent | `update` | None. Install the published signed release, sent once per version after the ordinary agent was updated |
| core → workload agent | `ping`, `revoked` | As for the ordinary agent |
| workload agent → core | `workloads_state` | `Report`: limits of the account, a problem if nothing can run, and the state of each workload with the revision it answers. After every change and every 15 seconds |

`Report.features` names what the agent understands: `udp`, `updates`, `registries`, `lifecycle` (`restart`
and `stop_signal`), `copies`. Core refuses what a device lacks
instead of sending it, because an older agent would ignore the field and, for example, open a UDP port for TCP.

A workload with `update: {revision, previous: {container: {image, tag}}}` names images that never ran there. The
agent keeps the previous ones running until it has downloaded the new ones, then backs up, starts the new ones and
waits until they are healthy. It reports `update: {revision, ok, message, at}`. With `ok: false` the previous images
run again with the data from the backup, and the agent does not try that revision again. Core then sends the
workload without `update` and with the images that won. The agent does all of this without core.

### Copies

The device with the backup sends `PUT /api/v1/agent/workloads/copies/{transfer}`, the one that gets it reads the same
bytes at the same time with `GET`. Core stores nothing. The body is a tar archive: `manifest.json` (the backup),
`secrets` (sealed with `key`: X25519, HKDF-SHA256 and AES-256-GCM, bound to the transfer) and one compressed archive
per volume. The receiver checks the size and the checksums of every volume and reports with `POST …/result`
`{id, error}`. Only then does core create the workload, whose first start fills its folders from that backup. `404` with
the code `not_found` means that core has neither the copy nor a workload with that id, for example after a restart, and
the receiver deletes the data. Without any answer it deletes data that no workload claims within a day.

The workload agent ignores every other message, and core ignores every other message from it.

The ordinary agent opens the ports, because its account may use Tailscale: `info_request` with
`kind: "workload_ports"` and `params: {ports: [{name, port, host, web?, protocol?, reach?}]}`. With `web: true` the port is served as HTTPS with the
device's certificate, otherwise as plain TCP. The list is complete. The agent closes
other ports that lead to the range 21000 to 21999 on loopback and never touches an entry that leads elsewhere.
With `protocol: "udp"` the agent relays the packets itself, on a socket that only hears Tailscale's interface. Core
sends such ports only when the heartbeat has `capabilities.workload_udp`. The agent remembers them for a restart
without core. `reach: "home"` or `"public"` also opens the port on the device's cable and Wi-Fi addresses, `"public"`
with `web` uses Tailscale Funnel. The agent does so only as far as `capabilities.workload_reach` in its heartbeat says,
which the owner sets on the device. It answers
`{host, home?, ports: [{port, protocol?, error?, reach?, outside?}], error?}`; `outside` says why a port is not open
beyond the tailnet. Its heartbeat has `capabilities.workloads` when the owner
allowed this with `--allow-workloads`.

## Reconnect Policy

- Exponential backoff starting at 2s, multiplier 1.8, max 60s, ±20% jitter.
- On clean `1008`/`4401` or `revoked` frame, stop reconnecting until re-enrolled.
- On connection, send an immediate `heartbeat` so the control plane updates status and resolves pending Wake-on-LAN requests.

## Agent self-update (`update_agent`)

Offered only by agents with `allow_self_update` and a configured `update_public_key`.

1. The control plane sends `action_request` with `action_type: "update_agent"` (no params).
2. The agent fetches the manifest and binaries from `/api/v1/agent/releases/…`, verifies the ed25519 signature, a strictly newer version, size and SHA-256, and runs the new binary's `version`.
3. On failure it sends `action_result` with `failed` immediately. On success it swaps the binary and restarts **without** sending a result.
4. The restarted agent sends the result for the same `action_id` after receiving `welcome`: `succeeded`, or `failed` if it had to restore the previous version.

The control plane times the action out after 10 minutes without a result.
