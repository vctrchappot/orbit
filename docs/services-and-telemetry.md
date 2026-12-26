# Services & GPU Telemetry (v0.3)

## GPU telemetry

Every v0.3 agent reports a `gpus` array with each heartbeat (every 15 s). Nothing needs elevated rights, and anything a platform can't measure is left blank, never estimated.

| Device | What you get | Source |
| --- | --- | --- |
| MacBook Pro M4 Pro | GPU utilization, unified memory in use, core count | `ioreg` IOAccelerator statistics |
| Windows desktop, RTX 5060 | Utilization, VRAM used/total, temperature, power | `nvidia-smi` (ships with the driver) |
| Windows desktop, RX 9070 XT | Name and VRAM size only; **load shows "n/a"** | Registry |
| HP ZBook Ultra G1a (Windows) | Radeon 8060S name and memory size; load "n/a" | Registry |
| Linux with amdgpu | Utilization, VRAM, temperature, power | `/sys/class/drm` + hwmon |
| Linux with NVIDIA | As Windows NVIDIA | `nvidia-smi` |

AMD load on Windows needs the PDH "GPU Engine" counters or AMD ADLX; that's tracked on the roadmap.

### History & retention

- Each heartbeat stores CPU, memory, disk, battery and a GPU summary: the busiest GPU's load, total GPU memory in use, and the hottest temperature.
- `GET /api/v1/devices/{id}/metrics?range=1h|6h|24h|7d` returns about 120 averaged buckets with peaks.
- Buckets with no samples are omitted, and the dashboard draws them as gaps, so offline periods never look like measured data.
- Samples older than `COMPUTE_HUB_METRICS_RETENTION` (default `168h`, allowed `1h`–`8784h`) are pruned at start-up and hourly. At 15 s heartbeats that is about 40k rows per device per week.

## Service adapters

The agent probes services on loopback only. It caches results for 30 s and refreshes them immediately after `refresh_metrics` or a service action.

| Adapter | How it's detected | Control (opt-in only) |
| --- | --- | --- |
| Ollama | `/api/version` and `/api/ps` on `127.0.0.1:<port from OLLAMA_HOST, default 11434>` | Start, stop, restart, unload a loaded model |
| Docker | `docker version`, `docker ps -a` | Start, stop or restart a listed container |
| SSH server | SSH banner on `127.0.0.1:22` | Read-only (toggling sshd needs admin) |
| Sunshine | Web UI port `127.0.0.1:47990` | Read-only (usually a system service) |
| Applications | Programs you registered, plus well-known ones the agent recognises (below) | Start, stop, restart |
| Self-hosted servers | Their answer on localhost (below) | Read-only |

### Recognised programs

These appear under Applications without `app add` when they are installed in their usual place:

- **macOS:** T3 Code, Docker Desktop, OrbStack, Steam, OBS Studio, Spotify, Blender, Plex Media Server, Jellyfin, Syncthing, LM Studio
- **Windows:** T3 Code, Docker Desktop, Steam, Epic Games Launcher, GOG Galaxy, Playnite, OBS Studio, Spotify, Blender, Plex Media Server, LM Studio
- **Linux:** Jellyfin and Syncthing, if you run them as a systemd user unit

The list and its paths are part of the agent (`services/agent/internal/services/catalog.go`), so the
server still cannot name a program to run. With `--allow-service-control` they can be started and
stopped like registered ones; without it they are only listed. An entry you registered yourself wins.
Tailscale is left out because stopping it would cut off the device.

### Recognised servers

Plex, Jellyfin, Immich, Home Assistant, Syncthing, Uptime Kuma, Grafana, Portainer, PostgreSQL and
Redis, each on its default port. Orbit checks what the port answers, so another program on the same
port is not mistaken for it, and it never signs in. A server shows up once it has answered; if it
goes quiet later it is shown as stopped until the agent restarts.

### System services

Orbit also lists what the device's own system keeps running, without having to know the program. It
asks the system for its services and for the ports they listen on, as the agent's normal account and
only to read.

| System | Services | Left out |
| --- | --- | --- |
| Linux | systemd, of the system and of the agent's account | Nothing, but what every Linux has comes last |
| macOS | launchd, of the system and of the agent's account, so also what `brew services` starts | What Apple brings, and apps a person opened |
| Windows | The service manager | What is in the Windows folder, services that start on demand, and scheduled tasks |

- **Shown first:** what was installed by hand, what listens on a port, and what has failed. The rest
  is one click away. By hand means: on Linux not from a package of the distribution, on macOS with a
  file in a `LaunchDaemons` or `LaunchAgents` folder, on Windows outside the usual program folders.
- **Memory:** on macOS and Windows the sum of the service's processes. What they share counts more
  than once.
- **Name:** if a port answers with a website, its title is used, and "Open" leads to it over the
  tailnet. Orbit asks each port once per start of the service, never signs in, and follows no link.
  A port that only the device itself can reach has no link.
- **Notify me:** Orbit sends a message when that service stops or fails, and when it runs again.
- **No start or stop:** that needs administrator rights, which the agent does not have. To control a
  service of your own account, register it with `app add`.

A program that runs without a service, such as one started in a terminal, is not found.

### Enabling control

Control is off by default. Turn it on per device:

```bash
# at enrollment
./scripts/install-agent-macos.sh --server … --token … --allow-service-control
./install-agent-linux.sh        --server … --token … --allow-service-control
.\install-agent-windows.ps1     -Server …  -Token …  -AllowServiceControl

# or later, without re-enrolling (then restart the agent)
compute-hub-agent configure --allow-service-control=true
```

How Ollama is managed per platform. Everything runs as your user:

- **macOS:**
  - `Ollama.app`: `open -a Ollama` to start; quitting the app stops it.
  - Homebrew formula: `brew services start|stop|restart ollama`, which is a per-user LaunchAgent.
- **Linux:** a `systemctl --user` unit named `ollama.service`. The upstream installer creates a *system* unit instead, which needs root, so on those machines only model unloading is offered.
- **Windows:** the per-user tray app in `%LOCALAPPDATA%\Programs\Ollama`.
  - Stop ends your own `ollama app.exe` and `ollama.exe` processes.
  - Note: an Ollama started by the agent runs under the agent's Scheduled Task. If you stop that task, Ollama may stop too.

If the running Ollama isn't the managed one (for example `ollama serve` in a terminal), only **Unload model** is offered, with an explanation. That way a "stop" can never claim success for a process the agent can't control.

### Safety model

- **Two allowlists:** the server registry and the agent's advertised `capabilities.actions`. Without the opt-in, the agent doesn't advertise service actions and the server returns `409`.
- **Parameter validation on both sides:** the service must be `ollama`, `docker`, `app` or, for stopping, `process`. Container IDs must be 12–64 lowercase hex characters, and model names follow a strict pattern.
- **Targets come from real reports:** the server only accepts a container or model that the device's latest report lists. The agent re-reads live state before acting.
- **No shell:** only fixed argv (`docker stop <id>`, `brew services stop ollama`, …) or loopback HTTP calls.
- **Roles and confirmation:** operators and admins only. Stop, restart and unload require `confirm: true` and a confirmation dialog.
- **Audit:** every request is logged as `device.action.<type>` with `{service, target, target_label}`.
- **Results are verified:**
  - `succeeded` only after the post-condition is observed (Ollama answers after a start, the model is gone after an unload, `docker inspect` agrees after a container action).
  - Otherwise the result is `failed` with the reason.
- **Results are bound to the device:** an agent can only complete in-flight actions that belong to its own device.

### Verified on this release

- **On the M4 Pro Mac:**
  - GPU utilization and memory from `ioreg`.
  - Ollama detected as stopped, then running (v0.40.21) once a temporary `ollama serve` was started.
  - Server refusals checked: an unknown model (409), a stop without confirmation (400), and restart of the read-only SSH server (400).
  - A dispatched stop against an unmanaged `ollama serve` honestly came back `failed`. That result led to the unmanaged-instance detection above.
  - Remote Login (SSH) reported as off.
- **Not yet run on real hardware:**
  - Windows and Linux GPU collectors and service control.
  - Docker container control (Docker isn't installed on the test Mac).
  - Model unloading against a real loaded model.

  These are covered by unit tests with fixtures (sample `nvidia-smi`, `ioreg` and sysfs output, plus a fake Ollama server) and by cross-compiled `go vet` for darwin, linux and windows.

## Why a device was away

The timeline explains every time without reports. Point at a gap, or tap it. Nothing is guessed: if nobody knows,
it says so.

| Shown | How it is known |
| --- | --- |
| Restarted, shut down | The agent notes its last sign of life, and that the system ended it. The device started after that. Up to 5 minutes is a restart |
| Lost power or crashed | The same without the note. On Windows from its event log (41, 1074), because it does not tell the agent |
| Asleep | The running agent finds a jump in the time |
| Orbit's agent was not running | The device has been on since before |
| Could not reach Orbit | The agent was running without a connection |
| Orbit was not running | Core notes at its start when the last report of any device came in |
| Off or restarted | Only the start of the device is known, for example from an older agent |

Who caused it: an action through Orbit within the 3 minutes before; on Linux the journal (`sudo reboot`, the power
button), if the agent's account may read it; on Windows the event log. Only the kind and the name of the account
leave the device, never lines of a log. macOS does not say who.

The agent keeps its notes in `<config>.pauses.json` (`0600`) and sends those of the last two days with every
connection. Core keeps them as long as the heartbeats. The Windows part is tested with sample events only.
