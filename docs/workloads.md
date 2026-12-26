# Workloads

Status: **built up to the page in the dashboard, see [Order](#order).** The design was tried by hand on the
server on 2026-12-25, and the finished commands, API and page ran there on the same day.

Orbit runs containers (game servers, media, web apps) with rootless Podman. Orbit writes
Quadlet files, systemd runs them. Orbit itself stays a native service and never depends on them.

## Setting up a device

Needs Linux with systemd, Podman 5 or newer, `uidmap` and Tailscale. Services → Add an app creates a command
that is valid once, for 15 minutes. Run it on the device, as the user of the Orbit agent:

```bash
compute-hub-agent workloads setup --token <token>    # --memory <MB>: for all workloads together
```

It asks for `sudo` once and then creates the account, its limits and the workload agent. Nothing with
administrator rights stays behind. Run it again without a token to change the memory or repair something; what you leave out stays as it is. It
restarts the Orbit agent, which ends CI jobs that are running on it.

```bash
compute-hub-agent workloads setup --allow-own-images # also run images that do not come with Orbit; =false takes it back
compute-hub-agent workloads remove                   # refuses while there is data
compute-hub-agent workloads remove --delete-data     # also deletes worlds and other data for good
compute-hub-agent configure --allow-workloads=false  # keep everything, but open no ports and install nothing new
```

The account cannot reach the home network or the tailnet. Two addresses are let through if they are private: that
of Orbit, when it runs on another device, and that of the name server, when it is the router. Setup prints them.

## One device, two identities

| | Management | Workloads |
| --- | --- | --- |
| Account | yours | `orbit-workloads`: locked, no login, no sudo |
| Runs | Core, web, gateway, agent | A second agent in workload mode, all containers, later CI jobs |
| May do | What it may do today | Only the typed workload messages. No terminal, files, power or tunnels |

Both belong to one device in Orbit. The workload identity has its own revocable token, stored
in a new table beside the device (migration `0014`), and its own slot in the hub. It never
creates a device. An administrator can revoke it alone; revoking the device revokes both.

## Specification

Core keeps the wanted state, the agent makes it so and reports what is really there. Applying the
same revision twice changes nothing.

```text
Workload  id, name, revision, wanted (running|stopped|removed), delete_data, containers[]
Container name, image@sha256, args[], env{}, secrets[], user, writable, health, limits, volumes[], ports[], stop time
Limits    memory, cpus, pids          (required)
Health    command[], interval, start time   (templates always have one)
```

- The specification is one file, `internal/workloads/spec.go`, that is the same in core and agent. A test
  compares them.
- Not in it yet: folders of the device and UDP ports.
- A workload has a list of containers from the start; they share one private network,
  reach each other by name and start in the order of the list.
- A template (Minecraft, Jellyfin) is data that fills in this specification. Nothing in core or the
  agent knows an application by name.
- Core and agent both validate. Each value becomes one checked Quadlet field; raw Podman options,
  line breaks, quotes, `$` and systemd `%` specifiers are refused.
- Cannot be expressed: privileged mode, host network or PID, added capabilities, the runtime
  socket, host folders. Root inside the container has to be asked for and gets a fixed list of rights.
- The agent sits behind a small interface (`Info`, `Start`, `Stop`, `Remove`, `State`, `Logs`).
  Podman is the only implementation until a second one is needed.

## Any application

Templates are only a shortcut. An administrator can run any public image, or several together such as an
application with its database, under Services → Add an app (`POST /api/v1/devices/{id}/workloads/own`):

1. The owner allows it once on the device with `workloads setup --allow-own-images`. The answer is a file of
   root on the device, so somebody who takes over Orbit cannot give this permission. Taking it back stops these
   applications and keeps their data. Images of the templates need it too when they get other settings,
   arguments or secrets than the template: many images start any program that a setting names.
2. `POST …/workloads/image` turns a name such as `grafana/grafana:12` into a fixed digest and says which ports,
   folders and user the image has. The device asks the registry; core does not connect to addresses that
   somebody typed.
3. Installing and changing need the administrator's password. A change starts the containers again and keeps
   the data. Secrets that are not filled in stay as they are.

A Compose file is read in the browser (`apps/web/src/lib/compose.ts`) and only fills in the same form. Core and
agent know nothing about Compose. Things that Orbit does differently or never does, such as folders of the
device, privileged mode or the Docker socket, are listed before anything is installed.

It then runs under the same rules as a template: limits, no capabilities, no root unless allowed, private by
default, no home network.

- **User.** Without one, the image's own user counts. Images that run as root are refused, also when root has
  another name in them; choose a user such as 1000. That works for many images, but not for those that insist
  on starting as root.
- **Root inside the container** can be allowed for one container at a time (`root: true`). It then has the
  capabilities `CHOWN DAC_OVERRIDE FOWNER KILL SETGID SETUID` and no others, still `NoNewPrivileges`, and may run
  programs from `/run`. It is not root on the device: outside, it is the workload account. That is weaker than
  without it, because a program that breaks out of its container is then that account and reaches the data and
  secrets of all applications. Without root it would be a user id that at most shares folders with applications
  that have the same user number. Core's files, sudo
  and the account's limits stay out of reach. The page says so before, and the app shows it
  afterwards.
- **`/run`** is an empty folder in memory that every user may write to, because many programs leave a file there.
- **Folders** belong to the container's user. Some images that expect root work once the folder that their log
  names is kept: nginx needs `/var/cache/nginx`.
- **Web pages** get HTTPS with a real certificate from `tailscale serve --https`. Other ports are passed on as
  they are.
- **Secrets** are named in the specification and sent to the device once, on standard input to Podman. Orbit can
  make them up. Core never stores them, so it cannot show them again. Podman keeps them in the account's home,
  readable by that account and root, not encrypted. They stay as long as the data does.
- **Not possible yet:** private registries, UDP (`tailscale serve` has none), folders of the device.

## Resources

systemd limits the whole account (`user-<uid>.slice`), so no workload can take what Orbit needs,
whatever the server asks for. Inside, every container has its own limits, and core refuses to
place more memory than the account has. In the next step CI jobs move to the same account and count
against the same budget; the CI scheduler then asks that budget instead of only looking at its own jobs.

## Network

Containers publish on `127.0.0.1` only. The account's limits block the home network and the tailnet
in both directions, so who gets in is decided outside the container:

| Exposure | How | Who allows it |
| --- | --- | --- |
| Private (default) | `tailscale serve` to the loopback port, by the management agent | Admin, by installing the workload |
| Home network (later) | The management agent relays the port (TCP); the firewall opens only through `orbit-helper` or by hand | Admin, per service, with password |
| Public | Off. Web apps could use Tailscale Funnel later; Minecraft cannot, it does not speak TLS | Admin, per service, with password and a clear warning |

The containers of one workload reach each other by name. Different workloads do not reach each other.

Relays hide the client's address from the application, so IP bans do not work.

## Backups

The device makes and keeps them (`internal/workloads/backup.go` in the agent), so the daily one also works while
core is off. They are in the account's home, one folder for each: a `tar.gz` for every volume and `backup.json`
with checksums, images, the reason and the last test.

- **Consistent for every application.** The workload is stopped, its volumes are read, and it starts again. No
  application needs its own commands for this, and a database has everything in its files. The price is a break
  as long as the copy takes. Afterwards every archive is read back and compared.
- **When.** Every day at an hour in the device's time (04:00 for new workloads), or when somebody asks. A
  device that was off then makes it up after 36 hours without one. A workload that a person stopped is left alone.
- **How many.** The last 7 daily ones and the last 2 from before a restore. Those made by hand stay. An old one
  goes only after a new one is complete. 2 GB of the disk stay free.
- **Restore.** The backup is checked first, then the present data becomes a backup, then the volumes are
  replaced. If that fails, the present data comes back. A journal on the disk makes sure that an interrupted
  restore is finished before the workload starts again: never with half of its data. Meanwhile systemd does
  not start it with the device either. Settings, images and
  secrets stay as they are now.
- **Test.** A second copy starts from the backup beside the running workload, with the same secrets, on an
  internal network without a way out and without ports. When it is healthy, or without a health check has run
  for 30 seconds, the backup counts as tested. The copy is deleted again. It needs as much memory as the
  workload, on top of what is already given out.
- **Secrets** are not in a backup. They stay on the device as long as the data does.
- **Same disk.** A backup helps after a mistake or a bad update, not when the disk breaks. The page says so.
  Copies on another device are the next step.
- Failed backups, restores and tests, and applications that fail, become a notification.

Later, for updates: back up, pull the new digest, start, wait for healthy. If it fails, bring back the old image
**and** the old data, because a new version may have converted the data.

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
- Podman passes traffic between the networks of different workloads. Only `Options=isolate=true` keeps them apart.
- `MemoryHigh` slows a greedy container down for minutes instead of ending it, and that also held up
  its neighbour. Set only `MemoryMax`.
- Processes in the workload account can reach core on loopback, containers cannot. Core still asks
  for a login there.

The finished version, on the same machine:

| Check | Result |
| --- | --- |
| Setup | 6.5 s; again without a token it changes the limit and leaves the containers running |
| Reboot | Healthy 125 s after power-on, port open, world intact, nothing done by hand |
| Crash | Killed with SIGKILL, healthy again after 54 s |
| Turned off on the device | All workload ports closed, new installs refused |
| Remove | Refused while there was data; with `--delete-data` 2 s and nothing left behind |

It also showed that cron jobs of the account would run outside its limits. Setup now puts the account in
`/etc/cron.deny`, and `remove` takes it out again.

Any application, on the same machine: Grafana, Gitea with PostgreSQL, nginx, and Miniflux with PostgreSQL from a
Compose file through the page.

| Check | Result |
| --- | --- |
| Reach | All four answer over HTTPS in the tailnet, none on the home network |
| Rights | Every container without root, without capabilities, `NoNewPrivs` on |
| Between workloads | Own database reachable, another workload's container blocked (after `isolate=true`) |
| Secrets | Not in configuration files, the journal or the process list |
| Without permission on the device | Own images and image lookups refused |
| Permission taken back | All own images stopped within 5 s |
| Account restarted | All four back in 5 s |
| Image that runs as root | Refused before anything is installed, with the reason |
| Remove | Account, data, images and ports gone |

Root inside the container, on the same machine: FreshRSS and Heimdall from linuxserver.io, Vaultwarden, nginx and
PostgreSQL, unchanged and without choosing a user.

| Check | Result |
| --- | --- |
| Start | All five work, web pages answer over HTTPS |
| Rights | Exactly the six capabilities, `NoNewPrivs` on, own user namespace; root is the workload account outside |
| Refused inside | `mount`, `mknod`, `chroot`, `unshare`, changing the host name |
| Reach | Internet only; home network, tailnet, Orbit and another application's database blocked |
| Stop and start | Stopped within 8 s, data still there |
| Root taken away | Refused with the reason without a user; Vaultwarden runs on as user 1000 with the same folder, and back |

Backups, on the same machine: Gitea with PostgreSQL, and Vaultwarden with root inside its container. "Cut" means
that every process of the account was killed at once and the account started again; the machine itself kept its power.

| Check | Result |
| --- | --- |
| Backup | 9 MB of Gitea and its database: 8 to 23 s off. 1.5 GB: 38 s off |
| Restore | Later changes gone, earlier data back, owners and modes as before, same checksum of 1.5 GB |
| Test of a backup | 48 s beside the running workload; the copy reaches neither internet, router, Orbit nor other workloads, and leaves nothing behind |
| Damaged backup | Refused before the workload is stopped |
| Cut in the middle of a restore | Orbit finishes it by itself in half a minute, nothing starts before, same checksum |
| Cut during the backup before a restore | Workload back with its data unchanged; the restore has to be asked for again |
| Podman stuck after a cut | Repaired by the agent, all containers back in 20 s |
| Daily backup | Made at the chosen hour |

Not tried: Jellyfin, `/dev/dri`, several workloads under load, players on the server,
anything other than this machine.

## Order

1. **Built:** setup command, second identity, specification, Quadlet writer, private access, API, Minecraft as
   the first template.
2. **Built:** any image, several containers, secrets, the owner's permission.
3. **Built:** page: add from an image, a Compose file or a template; change, start, stop, log, open.
4. **Built:** backups, restore, tests of backups, notifications.
5. Updates with rollback, copies of backups on another device.
6. Shared budget with CI, folders of the device, home network access, UDP.
