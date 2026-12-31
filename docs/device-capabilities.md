# Device Capabilities Matrix

Orbit reports capabilities honestly per device and never simulates unsupported hardware operations.

| Device | Platform | Role | Agent (v0.3) | Live Metrics | GPU telemetry (v0.3) | Wake-on-LAN | Safe Actions | Services (v0.3) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| **VIVO Laptop** | Linux / Windows (Ethernet) | Always-on control plane | Optional (Linux/Windows agent works for host stats) | CPU, RAM, disk, uptime, battery, NICs (+ load on Linux) | Per its OS/GPU below | N/A (always on) | Same as its OS column below | Ollama/Docker/SSH/Sunshine detection |
| **MacBook Pro M4 Pro (24 GB)** | macOS arm64 | Primary managed laptop | **Supported, verified** | CPU, RAM, disk, uptime, load, battery, AC power, NICs | **Verified:** load, unified memory in use, 16 cores (`ioreg`); no temperature/power without root | **Limited / Hardware-dependent** (see note below) | `ping_agent`, `refresh_metrics`, `lock_screen`; `sleep`/`restart`/`shutdown` opt-in | Ollama (app or `brew services`), Docker Desktop, Remote Login (SSH) status |
| **Windows Desktop (Ryzen 5 7600X, RX 9070 XT)** | Windows x64 | Managed workstation | **Supported** (code complete; not yet verified on this hardware) | CPU, RAM, disk, uptime, NICs, AC (no load avg on Windows) | Name + 16 GB VRAM size only (registry); **load n/a** until PDH/ADLX support | **Expected via Ethernet**, starts `unknown` until a real wake succeeds | `ping_agent`, `refresh_metrics`, `lock_screen`; `sleep` (if S3), `restart`, `shutdown` opt-in | Ollama tray app, Docker Desktop, OpenSSH Server and Sunshine status |
| **Windows Desktop (Ryzen 7 5700X3D, RTX 5060)** | Windows x64 | Managed workstation | **Supported** (code complete; not yet verified on this hardware) | As above | Full: load, VRAM, temperature, power (`nvidia-smi`) | **Expected via Ethernet**, starts `unknown` until a real wake succeeds | As above | As above |
| **HP ZBook Ultra G1a** | Windows x64 (or Linux) | Managed laptop | **Supported** (code complete; not yet verified on this hardware) | CPU, RAM, disk, uptime, battery, AC, NICs | Windows: name + memory size only. Linux: full via amdgpu sysfs | **Limited**: dock/Ethernet + AC only; Wi-Fi/Modern Standby wake rarely reliable | `lock_screen`; `restart`/`shutdown` opt-in; `sleep` withheld if Modern Standby (no S3) | As its OS |

Service control (Ollama start/stop/restart and model unload, Docker container start/stop/restart) is available only on agents started with `--allow-service-control`. SSH and Sunshine are always read-only. See [Services & GPU telemetry](services-and-telemetry.md).

## Honest Caveats

### Wake-on-LAN on MacBook Pro M4 Pro (Apple Silicon)
- True cold-boot (`shutdown`) Wake-on-LAN is **not** reliably supported over Wi-Fi on modern Apple Silicon MacBooks.
- Wake-from-sleep can work when connected via Ethernet (USB-C/Thunderbolt dock with WoL support) or with Apple Power Nap / "Wake for network access" enabled, **and** when the device is sleeping rather than fully powered off.
- Sending a magic packet only confirms the UDP packet left the control plane (`status: sent`). Orbit **never** reports the MacBook as "awake" until the node agent actually reconnects over WebSocket (`status: reconnected`).

### FileVault on macOS
- Orbit **never** disables FileVault or enables automatic login.
- After a full reboot (`restart`) or power-on from `shutdown`, macOS waits at the pre-boot FileVault unlock screen; user-space agents (LaunchAgents) and Tailscale will not start until the disk is unlocked locally (or via a separately managed MDM/authenticated restart mechanism performed by the owner).

### Waking and unlocking the screen
- **Device asleep or off:** use Wake (Wake-on-LAN). The screen actions need a connected agent.
- **Screen off:** `wake_screen` turns the display on. A locked session stays locked. On macOS the result is checked; Windows and Linux only take the request.
- **Locked, Linux:** `unlock_screen` opens the desktop if you allowed it on the device: `compute-hub-agent configure --allow-unlock`, then restart the agent. It needs an `admin` with their Orbit password. Whoever stands at the device then has an open desktop. Not part of `--full-access`. Some screen lockers accept only the password; Orbit then reports `failed`.
- **Locked, macOS and Windows (and Linux without that opt-in):** Unlock types the password of the device into its lock screen through its own screen sharing (VNC, `--allow-tunnels`). You enter it each time; it goes from the browser through the screen connection and is not stored. Orbit types it once, only while the agent reports the screen as locked, and then checks the result.
  - macOS: turn on Screen Sharing. The sign-in for it also opens the lock screen.
  - Windows: needs a VNC server that runs as a service, for example TightVNC; otherwise it cannot reach the lock screen.
  - Characters other than letters and digits depend on the keyboard layout. If the screen stays locked, type the password in the open screen view.
- **After a restart** nothing of this helps until someone signs in, because the agent starts with the session.

### Windows specifics
- The agent runs as a **per-user Scheduled Task at sign-in**, not a service. After a cold boot or `restart`, the agent reconnects only once you sign in (BitLocker PIN, if configured, also comes first). Orbit never enables auto-logon or weakens BitLocker to shorten this.
- `lock_screen` uses `LockWorkStation` and works only in the interactive session (which is where the task runs).
- `sleep` is offered only when the firmware reports S3. Modern Standby (S0ix) laptops such as the ZBook typically lack S3; the agent omits `sleep` instead of substituting hibernate or display-off.
- `shutdown` performs a full S5 shutdown (no `/hybrid`/Fast Startup), the state most desktop NICs can be woken from.
- Binaries are currently unsigned, so SmartScreen may warn on first launch.

### Linux specifics
- The agent runs as a systemd **user** service; `--linger` lets it start at boot before login.
- Power actions go through `systemctl` → logind; polkit decides. Remote/inactive sessions are often denied, and Orbit reports that as `failed` rather than using `sudo`.

### Wake-on-LAN MAC selection
- At enrollment the agent reports the MAC of the NIC that routes to the control plane. If that route is a MAC-less tunnel (Tailscale), it falls back to the best physical adapter (globally administered MAC, private IPv4, wired preferred) and skips Hyper-V/Docker/VPN/placeholder adapters.
- `compute-hub-agent status` prints the MAC it would choose. You can always override it in the device editor.

### Power Actions
- All node agents default to `allow_power_actions: false`.
- Even when enabled, `sleep`, `restart`, and `shutdown` require explicit `confirm: true` in the API request and confirmation dialog in the UI.
- `restart` and `shutdown` additionally require the `admin` role.
