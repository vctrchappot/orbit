# Orbit MCP Server (`services/mcp`)

Stdio Model Context Protocol (JSON-RPC 2.0) server exposing Orbit to AI assistants on your MacBook or workstation.

## Security Model

- Communicates **exclusively** with `services/core` REST APIs over HTTPS/Tailscale or loopback; plain `http://` to any other address is refused (never touches SQLite directly).
- Uses dedicated, scoped, revocable API tokens (`chm_...`) minted in **Settings → Access**.
- **Read-only by default**: mutating tools (`wake_device`, `run_device_action`, `run_workflow`) are hidden and rejected unless started with `--allow-mutations`.
- Even with `--allow-mutations`, the control plane independently enforces token scopes (`write:wake`, `write:actions`, `write:workflows`), RBAC, and `confirm: true` for destructive operations.
- API tokens can **never** manage users, enrollment tokens, other API tokens, device deletion, SSH sessions, or file writes.
- Every MCP call is audited with `actor_type: "mcp"`.

## Build

```bash
make build-mcp
# produces bin/compute-hub-mcp
```

## Usage (Read-Only Default)

Store your scoped token in a `0600` file (recommended) or pass via environment variable:

```bash
chmod 600 ~/.config/compute-hub/mcp.token
COMPUTE_HUB_URL="https://vivo.your-tailnet.ts.net" \
COMPUTE_HUB_MCP_TOKEN_FILE="$HOME/.config/compute-hub/mcp.token" \
./bin/compute-hub-mcp
```

To opt in to mutating tools (assuming your token also includes `write:wake`, `write:actions`, or `write:workflows`):

```bash
./bin/compute-hub-mcp --allow-mutations
```

## Available Tools

| Tool | Mode | Required Token Scope |
| --- | --- | --- |
| `list_devices` | Read | `read:devices` |
| `get_device` | Read | `read:devices` |
| `get_device_metrics` | Read | `read:devices` |
| `get_energy` | Read | `read:devices` |
| `list_workflows` | Read | `read:workflows` |
| `list_jobs` | Read | `read:workflows` |
| `get_job` | Read | `read:workflows` |
| `list_audit_logs` | Read | `read:audit` |
| `wake_device` | Mutating (`--allow-mutations`) | `write:wake` |
| `run_device_action` | Mutating (`--allow-mutations`, `confirm: true` for destructive) | `write:actions` |
| `run_workflow` | Mutating (`--allow-mutations`, `confirm: true` for destructive) | `write:workflows` |
