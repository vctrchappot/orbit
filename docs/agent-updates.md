# Agent updates

Agents can update themselves from the dashboard. Because this installs code on your devices, it is off until you opt in per device, and every release must be signed with a key that the control plane does not have.

## One-time setup

On the machine where you build agents (your Mac, not the server):

```bash
make release-key
```

The private key is written to `~/.config/compute-hub/release.key` (mode 0600). Back it up, and never copy it to the server. The printed public key is what devices trust.

## Enable a device

Agents older than 0.5.0 have no updater, so install the current version once. Then either pass `--update-key <PUBLIC_KEY>` to the installer (`-UpdateKey` on Windows), or on an enrolled device:

```bash
compute-hub-agent configure --allow-self-update=true --update-key <PUBLIC_KEY>
```

and restart the agent. `--allow-self-update=false` turns it off.

## Publish a release

1. Raise `AgentVersion` in `services/agent/internal/client/client.go`.
2. Run `make release-agent`. It builds all platforms and writes the signed release to `data/releases`.
3. If the control plane runs elsewhere, copy that directory to it (`RELEASE_DIR=… make release-agent` changes the output; the server reads `COMPUTE_HUB_RELEASE_DIR`, default `releases/` next to its database).
4. In the dashboard, open **Devices** and choose **Update all**, or update one device from its page. This needs the admin role.

## Safety behaviour

- The agent rejects unsigned or foreign-signed releases, older or equal versions, and files that differ from the signed size or SHA-256.
- A new binary that cannot run `version` is never installed.
- If the new version does not reach the control plane within 3 minutes, or restarts more than 3 times without connecting, the previous one is restored and the action is reported as failed. An unreachable control plane therefore also causes a rollback.
- API and MCP tokens cannot trigger updates, and workflows cannot contain them.

## Limits

- On macOS and Linux the process replaces itself, so launchd and systemd keep tracking it. On Windows it starts the new binary as a detached process; the Scheduled Task shows as not running until the next sign-in.
- Automatic rollback needs the new binary to start at least far enough to run its updater. On Windows a crash after that is not retried until the next sign-in.
- Losing the private key means re-running `configure --update-key` on every device with a new one.
