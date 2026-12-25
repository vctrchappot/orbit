# Workloads (design)

Status: **design, tried on the server on 2026-12-25, not built yet.**

Orbit runs containers (game servers, media, web apps) with rootless Podman. Orbit writes
Quadlet files, systemd runs them. Orbit itself stays a native service and never depends on them.

## One device, two identities

| | Management | Workloads |
| --- | --- | --- |
| Account | yours | `orbit-workloads`: locked, no login, no sudo |
| Runs | Core, web, gateway, agent | A second agent in workload mode, all containers, later CI jobs |
| May do | What it may do today | Only the typed workload messages. No terminal, files, power or tunnels |

Both belong to one device in Orbit. The workload identity has its own revocable token, stored
in a new table beside the device (migration `0014`), and its own slot in the hub. It never
creates a device, and a dashboard shows "Containers: ready" on the existing one.

## Specification

Core keeps the wanted state, the agent makes it so and reports what is really there. Applying the
same revision twice changes nothing.

```text
Workload  id, name, device, template?, revision, wanted (running|stopped), exposure[]
Container name, image@sha256, args[], env{}, secrets[], user, health, limits, mounts[], ports[]
Limits    memory, cpus, pids          (required)
Mount     named volume | approved folder on the device (read-only by default)
Health    command[], interval, start time   (required)
Hooks     before/after backup: fixed argument lists run inside the container
```

- A workload has a list of containers from the start; they share one private network.
- A template (Minecraft, Jellyfin) is data that fills in this specification. Nothing in core or the
  agent knows an application by name.
- Core and agent both validate. Each value becomes one checked Quadlet field; raw Podman options,
  line breaks and systemd `%` specifiers are refused.
- Cannot be expressed: privileged mode, host network or PID, added capabilities, the runtime
  socket, free host paths, running as root in the container without a reason in the template.
- The agent sits behind a small interface (`apply`, `remove`, `state`, `logs`, `export`, `import`).
  Podman is the only implementation until a second one is needed.

## Resources

systemd limits the whole account (`user-<uid>.slice`), so no workload can take what Orbit needs,
whatever the server asks for. Inside, every container has its own limits, and core refuses to
place more memory than the account has. CI jobs move to the same account and count against the
same budget; the CI scheduler asks that budget instead of only looking at its own jobs.

## Network

Containers publish on `127.0.0.1` only. The account's limits block the home network and the tailnet
in both directions, so who gets in is decided outside the container:

| Exposure | How | Who allows it |
| --- | --- | --- |
| Private (default) | `tailscale serve` to the loopback port | Operator |
| Home network | The management agent relays the port (TCP); the firewall opens only through `orbit-helper` or by hand | Admin, per service, with password |
| Public | Off. Web apps could use Tailscale Funnel later; Minecraft cannot, it does not speak TLS | Admin, per service, with password and a clear warning |

Relays hide the client's address from the application, so IP bans do not work.

## Data

Backup: run the hook, export the volumes, run the hook, note the checksum and image digest.
Verify: import into a new volume and start it without network until it is healthy.
Update: back up, pull the new digest, start, wait for healthy. If it fails, bring back the old image
**and** the old data, because a new version may have converted the data.
A backup on the same disk is marked as such. Secrets are Podman secrets, sent once and never
returned by the API.

## Tried on the server

i7 Q740 (2010, no AVX), 7.2 GB memory, spinning disk, Ubuntu 26.04, Podman 5.7, with Minecraft
26.4.1 as a user without rights, read-only system, no capabilities, 3.5 GB limit.

| Check | Result |
| --- | --- |
| Agent hardening | Starting through `systemctl --user` works with `NoNewPrivileges=yes` |
| Account | Reads none of Orbit's files, no sudo |
| Account network | Internet and loopback only; home network, tailnet and SSH blocked |
| Reach | Answers over Tailscale through `tailscale serve`, not on the home network |
| Start | Healthy after 82 s with image download and new world, after 47 s at boot (simulated) |
| Priority | `/healthz` median 1.0 ms idle, 1.4 ms with 8 busy loops in a container |
| Limits | A 7 GB request stayed inside the account's limit; Orbit kept running |
| Backup | Exported with saving paused, imported into a new volume, second server became healthy |

What it taught:

- `UserNS=auto` copies the image to new user ids: 3 minutes here, with Podman blocked, and one
  container takes the whole id range. Use the account's mapping and a non-root user instead.
- Health checks from Docker images can get lost. They belong in the specification.
- Ubuntu's AppArmor profile stops Podman from ending `pasta`, so stopping the last container ends
  as "failed" although it stopped. The agent has to judge the container, not the exit code.
  Do not change the AppArmor profile.
- Network and volume units are not retried after a failed start. The agent has to check the wanted
  state when it starts and then regularly.
- `MemoryHigh` slows a greedy container down for minutes instead of ending it, and that also held up
  its neighbour. Set only `MemoryMax`.
- Processes in the workload account can reach core on loopback, containers cannot. Core still asks
  for a login there.

Not tried: a real reboot, Jellyfin, `/dev/dri`, several workloads under load, players on the server,
anything other than this machine.

## Rules this needs (owner's decision, not yet in AGENTS.md)

1. A person runs one setup command on the device, once, as administrator. It creates the account,
   its limits and nothing else. The agent never asks for these rights, and the command can remove
   everything again.
2. Workloads need `--allow-workloads` on the device. Only typed specifications, only templates at
   first. Own images need an admin, the password and a second switch on the device.
3. Management endpoints stay private. A workload may be opened to the home network or the public only
   per service, by an admin with the password, and is listed under Security.

## Order

1. Setup command, second identity, specification, Quadlet writer; Minecraft as the first template.
2. Page for workloads: install, start, stop, logs, usage, health, push messages; shared budget with CI.
3. Backups, verified restore, updates with rollback.
4. Jellyfin and home network access. Then own images and several containers per workload.
