# Command line

`orbit` talks to the same REST API as the dashboard.

```bash
make build-cli                 # bin/orbit for this computer
make dist-cli                  # bin/dist/orbit-cli-<os>-<arch> for all platforms
```

## Sign in

```bash
orbit login --server https://<host>.<tailnet>.ts.net --email you@example.com
orbit login --server https://<host>.<tailnet>.ts.net --token   # API token on stdin
```

The login is stored in `~/.config/orbit/cli.json` (mode 0600). The CLI refuses plain HTTP
to any other machine and never sends saved credentials to a different server.

| Login | Can do |
| --- | --- |
| Password (browser-style session) | Everything your role allows, including `forward` |
| API token (`chm_…`) | Read, wake, allowlisted actions, run workflows, as far as its scopes go |

## Commands

```bash
orbit devices
orbit wake "Desktop"                       # already running: turns its screen on
orbit sleep "Desktop" --yes
orbit app start "MacBook Pro" "T3 Code"
orbit workflows
orbit run "MacBook Pro session" --yes      # follows the job step by step
orbit jobs
orbit forward "Desktop" 3389               # then connect to 127.0.0.1:3389
orbit forward "MacBook Pro" 3000 --local 8300
```

`forward` needs `--allow-tunnels` on the device and an admin login. It reaches ports on the
device's own loopback only.
