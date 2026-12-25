# Onboarding Windows & Linux Devices (v0.2)

This guide enrolls the two Ryzen desktops and the HP ZBook Ultra G1a. Everything runs as **your normal user**: no admin/root, no Windows service, no changes to BitLocker, UAC, Defender, firewall or power settings.

## One-command install (0.8.1 and later)

In the dashboard choose **Enroll a device**, pick the system and the access level, and paste the
command on the device. It downloads the agent from your own server with the enrollment token, so
no checkout, Go or file copying is needed.

SSH keys from the dashboard are not part of it: add `--allow-ssh-keys` / `-AllowSshKeys`.

**Full access** (`--full-access` / `-FullAccess`) switches on terminal, port and screen access,
service and power actions, signed self-updates and a shared `~/Orbit` folder. It is meant for your
own devices; without it the agent only reports status. CI stays separate (`--allow-ci`, Linux).

One thing no installer can do: screen sharing. On macOS turn on *System Settings → General →
Sharing → Screen Sharing* (the installer opens the page). On Windows and Linux a VNC server is needed.

The bundles below remain for installing without the server.

## 1. Build the bundles (on the control plane or any dev machine)

```bash
make dist-agent
ls bin/dist
# compute-hub-agent-windows-amd64.zip   (compute-hub-agent.exe, compute-hub-agentw.exe, install-agent-windows.ps1)
# compute-hub-agent-linux-amd64.tar.gz  (compute-hub-agent, install-agent-linux.sh)
# compute-hub-agent-linux-arm64.tar.gz
# SHA256SUMS
```

Copy the bundle to the device over your tailnet (e.g. Taildrop, or an SMB share on the LAN) and compare its hash with `SHA256SUMS` (`Get-FileHash` on Windows, `sha256sum` on Linux).

## 2. Create an enrollment token

Dashboard → **Devices → Enroll Agent**. Give it the device name (e.g. `Windows Desktop (7600X)`), pick the **Windows** or **Linux** tab, and copy the command. Tokens are single-use and expire (default 15 min).

To replace a demo entry, open that device and use **Enroll Agent** there instead: the token is then bound to the existing record and the demo flag is cleared on enrollment.

## 3a. Windows (desktops, ZBook)

In a normal (non-admin) PowerShell inside the extracted folder:

```powershell
powershell -ExecutionPolicy Bypass -File .\install-agent-windows.ps1 `
  -Server https://vivo.your-tailnet.ts.net -Token che_... -Name "Windows Desktop (7600X)"
# add -AllowPowerActions to opt in to sleep / restart / shutdown
```

`-ExecutionPolicy Bypass` applies to that single process only; the machine policy is unchanged.

What it does:
- installs binaries to `%LOCALAPPDATA%\ComputeHub\bin`
- writes `%APPDATA%\ComputeHub\agent.json`, ACL'd to you + SYSTEM only
- registers the **"Compute Hub Agent"** Scheduled Task: at your sign-in, non-elevated, restarts every minute on failure, no time limit
- prints a **read-only** Wake-on-LAN report for each physical adapter

Check it:

```powershell
& "$env:LOCALAPPDATA\ComputeHub\bin\compute-hub-agent.exe" status
Get-Content "$env:LOCALAPPDATA\ComputeHub\agent.log" -Tail 20
```

Uninstall: `.\install-agent-windows.ps1 -Uninstall`, then revoke the device in the dashboard.

## 3b. Linux

```bash
mkdir -p compute-hub-agent && tar xzf compute-hub-agent-linux-amd64.tar.gz -C compute-hub-agent && cd compute-hub-agent
./install-agent-linux.sh --server https://vivo.your-tailnet.ts.net --token che_... --name "HP ZBook Ultra G1a"
# --allow-power-actions to opt in, --linger to start at boot before login
journalctl --user -u compute-hub-agent -f
```

Uninstall: `./install-agent-linux.sh --uninstall`.

## 4. Make Wake-on-LAN work (you change these, Orbit doesn't)

Orbit sends real magic packets but only reports a device as awake when its agent reconnects. Each enrolled Windows/Linux device starts with WoL `unknown` (desktops) or `limited` (laptops) until you prove it works.

**Desktops (7600X, 5700X3D), wired Ethernet:**
1. BIOS/UEFI: enable *Wake on LAN* / *Power On By PCI-E*, and disable *ErP Ready* / deep-sleep (they cut NIC standby power).
2. Windows → Device Manager → your Ethernet adapter → *Power Management*: *Allow this device to wake the computer*, *Only allow a magic packet*. *Advanced*: *Wake on Magic Packet* = Enabled.
3. Confirm the device's MAC in the dashboard matches the Ethernet adapter in the installer's WoL report (`status` prints the agent's choice too).
4. Test: **Shut Down** (full S5) or sleep the PC, then **Wake** from your iPhone. When the agent reconnects after you sign in, the wake request flips from `sent` to `reconnected`. Then set WoL support to *supported* in the device editor.

**HP ZBook Ultra G1a:** expect WoL only on AC power through a wired dock/Ethernet adapter that supports it, with the BIOS option enabled. It is a Modern Standby laptop, so the agent will not offer `sleep`.

**Reconnect timing:** After a cold boot the Windows agent starts at **sign-in**, so a wake from shutdown is confirmed only once someone signs in. Wake from sleep reconnects immediately because the session is still signed in.
