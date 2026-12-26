# Interactive Sessions & Scoped File Browser (v0.4)

## Interactive SSH Sessions

Orbit's control plane brokers short-lived SSH PTY sessions (`/api/v1/devices/{id}/sessions` → `/api/v1/sessions/{id}/ws`) without adding any unrestricted shell execution API to the node agent.

### Security Controls
- **Only the device itself**: The target must be an address of the device (entered in its settings, detected, or on one of its physical adapters), so a session cannot lead around the access rules of another device or to the server.
- **Private & Tailscale targets only**: The broker validates that the target IP is RFC1918 LAN, Tailscale CGNAT (`100.64.0.0/10`), link-local, or loopback. Public internet IPs are rejected.
- **No stored user SSH keys**: Per-session PEM keys (and optional passphrases) pasted in the UI are held strictly in memory for a single handshake inside a 60-second one-time ticket, then discarded. Optionally, the owner may configure a local `0600` key file on the server via `COMPUTE_HUB_SSH_KEY_PATH`. Only an admin can use that key, and only after entering their password again.
- **Known host keys**: Orbit remembers the host key of the first connection to an address. If another one appears, it does not connect and shows the new fingerprint; you can trust it if you set the device up again.
- **Automatic timeouts & instant termination**: Sessions enforce `COMPUTE_HUB_SESSION_IDLE_TTL` (default `15m`) and `COMPUTE_HUB_SESSION_MAX_TTL` (default `60m`), and can be terminated immediately via `POST /api/v1/sessions/{id}/terminate`.
- **Full audit trail**: Every session request, open (including server host key SHA-256 fingerprint), close, failure, and termination is recorded in `remote_sessions` and `audit_logs`.

## Remote Desktop Launchers

`GET /api/v1/devices/{id}/remote-desktop` generates honest client launchers based on the device's OS, Tailscale/LAN IP, and v0.3 service probe status:
- **Native SSH**: `ssh <ip>` command and `ssh://` link.
- **macOS Screen Sharing**: `vnc://<ip>` (requires Screen Sharing enabled by the owner in System Settings).
- **Windows Remote Desktop**: downloadable `.rdp` profile and `rdp://` URI.
- **Moonlight (Sunshine)**: enabled only when the agent's Sunshine probe reports `running`.

## Scoped File Browser

Agents expose **zero directories by default**. To enable browsing on a device without weakening macOS TCC or FileVault:

```bash
compute-hub-agent configure --file-roots "~/Documents,~/Projects"
# Optional: allow admin uploads (max 5 MiB, SHA-256 verified)
compute-hub-agent configure --allow-file-write=true
```

Restart the agent after changing local opt-ins.

### Safety Guarantees
- Canonicalized `filepath.EvalSymlinks` + `filepath.Rel` checks block `..` traversal and symlinks pointing outside allowlisted roots.
- The agent's own configuration is never shared, and neither is a `.ssh` folder inside a shared one. To share `.ssh`, name it as a root yourself.
- Special files (sockets, FIFOs, devices) are skipped.
- Reads and uploads are capped at **5 MiB**, verified end-to-end with **SHA-256**, and written atomically via temp file + rename.
- Every directory listing, file read/download, and upload is RBAC-enforced (`operator`+ for read, `admin` for upload) and logged in `audit_logs`.
