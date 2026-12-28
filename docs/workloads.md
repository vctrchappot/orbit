# Workloads

Status: **built up to the page in the dashboard, see [Order](#order).** The design was tried by hand on the
server on 2026-12-25, and the finished commands, API and page ran there on the same day. UDP, private
registries, updates, usage and kept data were added on 2026-12-28 and tried on two Linux virtual machines, not
yet on the server. [Below](#tried-on-virtual-machines) is what was tried and what was not.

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
Container name, image@sha256, args[], env{}, secrets[], user, writable, health, limits, volumes[], ports[], stop time, tag
Port      number in the container, protocol (tcp|udp), loopback port on the device
Update    revision, previous images        (only while a newer version still has to prove itself)
Limits    memory, cpus, pids          (required)
Health    command[], interval, start time   (templates always have one)
```

- The specification is one file, `internal/workloads/spec.go`, that is the same in core and agent. A test
  compares them.
- Not in it: folders of the device.
- A port without a protocol is TCP, so specifications from before UDP mean the same as before. The agent reports
  what it understands (`features`). Core refuses UDP, updates and registry logins for a device whose agents are
  older, because those would ignore the new fields and open a TCP port instead.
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
2. `POST …/workloads/image` turns a name such as `grafana/grafana:12` into a fixed digest and says which TCP and
   UDP ports, folders and user the image has. The device asks the registry; core does not connect to addresses that
   somebody typed.
3. Installing and changing need the administrator's password. A change starts the containers again and keeps
   the data. Secrets that are not filled in stay as they are.

A Compose file is read in the browser (`apps/web/src/lib/compose.ts`) and only fills in the same form. Core and
agent know nothing about Compose. Things that Orbit does differently or never does, such as folders of the
device, privileged mode or the Docker socket, are listed before anything is installed. `/udp` ports and short
ranges such as `7777-7780:7777-7780/udp` are taken over, up to 20 ports for each container.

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
- **Web pages** get HTTPS with a real certificate from `tailscale serve --https`. Other TCP ports and UDP ports
  are passed on as they are.
- **Secrets** are named in the specification and sent to the device once, on standard input to Podman. Orbit can
  make them up. Core never stores them, so it cannot show them again. Podman keeps them in the account's home,
  readable by that account and root, not encrypted. They stay as long as the data does.
- **Not possible yet:** folders of the device.

### Private registries

Services → Add an app → Private registries, or `POST /api/v1/devices/{id}/workload-registries` (admin, password).

- The device tries the login at the registry, over HTTPS, and keeps it only when the registry accepts it.
- It is in Podman's own file `~/.config/containers/auth.json` of the workload account, mode `0600`, not encrypted:
  that account and root can read it. Core passes it on once and does not store, log or show it. Containers
  cannot see the file. Use a token that can only read.
- A login is for a whole registry and for all applications of the device. It is only ever sent to that registry
  and to the token service that the registry names.
- The registry needs a public name and certificate. Addresses of the home network are refused, as for all images.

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
| Private (default) | TCP: `tailscale serve` to the loopback port. UDP: the relay below. Both by the management agent | Admin, by installing the workload |
| Home network (later) | The management agent relays the port (TCP); the firewall opens only through `orbit-helper` or by hand | Admin, per service, with password |
| Public | Off. Web apps could use Tailscale Funnel later; Minecraft cannot, it does not speak TLS | Admin, per service, with password and a clear warning |

The containers of one workload reach each other by name. Different workloads do not reach each other.

Relays hide the client's address from the application, so IP bans do not work.

### UDP

`tailscale serve` has no UDP. The management agent therefore passes the packets on itself
(`internal/workloads/udprelay.go`), without any administrator rights and without touching the firewall:

- **Only from the tailnet.** Its sockets have the device's Tailscale addresses and are tied to Tailscale's network
  interface. The address alone would not do: Linux also accepts packets for it that a neighbour sends over the
  home network. The access rules of the tailnet count as for every other port.
- **Only to workloads.** It accepts only the loopback ports 21000 to 21999 as a target and ports from 1024 on the
  outside. Core, the web app and the agent cannot be named.
- **Every player is somebody else.** Each client gets a port of its own towards the application, for as long as it
  is not silent for two minutes. Applications that recognise clients by address and port work.
- **Limits:** 32 conversations for one device of the tailnet, 256 for a port, 512 in total. When a device is at its limit, a new
  conversation replaces its quietest one that has said nothing for 10 seconds. That keeps lists of servers working,
  which ask from a new port each time.
- **Without core.** The agent remembers the ports and opens them again after a restart. When Tailscale restarts, it
  notices within 15 seconds and moves to the new interface.
- A restart of the management agent, for example for its own update, ends the conversations. Players may have to
  connect again.
- TCP and UDP can use the same number. Ways in that ask for the same number get the same one, which game servers
  with a query port need.
- The open UDP ports are listed under Security with the TCP ones.
- It needs Tailscale's normal mode with a network interface. With `--tun=userspace-networking` UDP ports stay
  closed, and the page says why.

## Backups

The device makes and keeps them (`internal/workloads/backup.go` in the agent), so the daily one also works while
core is off. They are in the account's home, one folder for each: a `tar.gz` for every volume and `backup.json`
with checksums, images, the reason and the last test.

- **Consistent for every application.** The workload is stopped, its volumes are read, and it starts again. No
  application needs its own commands for this, and a database has everything in its files. The price is a break
  as long as the copy takes. Afterwards every archive is read back and compared.
- **When.** Every day at an hour in the device's time (04:00 for new workloads), or when somebody asks. A
  device that was off then makes it up after 36 hours without one. A workload that a person stopped is left alone.
- **How many.** The last 7 daily ones and the last 2 each from before a restore and before an update. Those made by hand stay. An old one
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

## Updates

An image is pinned to a digest, so nothing changes by itself. The app's page says under Version what is installed,
looks for a newer build of the same version (tag), and can move to another version. Applications from a template
follow the version that Orbit ships. An update needs the administrator's password. The device then does the
following, and needs core for none of it:

1. Download the new image and check it, while the old version runs. A problem here changes nothing.
2. Stop the workload and back up its data (`before_update`).
3. Start the new version and wait until it is healthy, for up to 5 minutes and its start time. Without a health
   check it has to run for 30 seconds.
4. If it does not get there, bring back the old image **and** the old data, because a new version may have
   converted the data. The page and a notification say why, with the last line of the log.

- A journal on the disk makes sure that it ends one way or the other, also after a power cut.
- A version that failed is not tried again by itself.
- While a new version proves itself, it is already reachable. What people do in it is lost when it is undone. With a version that hangs,
  the workload can be unusable for those 5 minutes.
- A health check decides how much this is worth. Without one, a program that runs but does not work passes.
- Only updates have a way back. The Change form replaces the settings at once.
- There are no automatic updates.

## Removing and bringing back

Removing asks whether the data goes too. If it stays, the application is listed under Services as removed, and an
administrator can bring it back with its data, secrets and backups, or delete all of it for good. If something
else uses one of its ports by then, it gets the next free one.

## Usage

The page shows processor, memory and network against the limits, now and over up to 7 days, and how often a
container ended by itself. The numbers come from systemd and the kernel, for each container
(`internal/workloads/usage.go`). Core keeps one row a minute, as long as the metrics of devices.

- 100% of the processor is one core.
- Memory is what the container's service uses, with a few MB for Podman's own processes.
- Network is one number for both directions, because Podman passes open ports on through the container's loopback
  interface. Traffic between the processes and containers of an application counts too.
- The size of the kept folders is measured about once an hour. There is no limit for it; backups leave 2 GB of the
  disk free, but an application can fill the disk.
- A new start by hand, or of the workload agent, sets the number of restarts back to 0.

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

## Tried on virtual machines

Two virtual machines (arm64, 4 cores, 4 GB, Ubuntu 26.04, Podman 5.7.0, Tailscale 1.106.6 with Headscale 0.29.9) on
2026-12-28: one with core, both agents and the workloads, the other as player, as neighbour on the home network and
as private registry. The game server was a small test program with 60 updates a second for every player over UDP, and TCP on
the same number.

| Check | Result |
| --- | --- |
| Upgrade from 0.16.0 | Database moved on, a Redis from before kept running through it without a restart; with the old agents, UDP, updates and logins are refused |
| Players over Tailscale | 4 and 16 at once: everybody sees everybody, no packet lost. With 40 on one device, the limit of 32 holds |
| Cost of the relay | About 0.1 ms on top of 0.16 ms (median on the device itself) |
| Real game server | Luanti 5.18.1 (UDP only, root in its container): five clients at once finish the first steps of its protocol and each gets an id of its own. No complete game client was used |
| Neighbour on the home network | Reaches neither the UDP and TCP ports of the workloads nor their loopback ports nor core, also with packets addressed to the Tailscale address, which did arrive at the device |
| From inside a container | Internet only. Home network, router, tailnet, core, the relay and another workload are blocked, with TCP and UDP |
| Rights | No capabilities, `NoNewPrivs`, seccomp on, read-only system |
| Private registry | Refused without a login, wrong password refused, right one kept with mode `0600`; the password is not in core's database or the journal; unusable after deleting the login |
| Update | New version healthy 2 s after the old one ended. A program that ignores the stop signal is ended after 30 s first |
| Broken update that also spoiled the data | Undone after 5 minutes with the old image and the old data; broken image deleted |
| Power cut during a broken update, core off afterwards | Game answers over UDP within 20 s of power-on; the device undoes the update alone; core learns the result later |
| Tailscale restarted | UDP answers again after 7 s |
| Game killed with SIGKILL | Back after 11 s |
| Eight busy loops in another container | Held at its one core; players keep 0.34 ms (median) and lose nothing |
| Too much memory, too many processes | The kernel ends the greedy process; the others and the device go on |
| Stop, start, backup, restore | Later changes gone, earlier data back |
| Remove, bring back, delete for good | Same data and backups; afterwards no volume is left |
| Turned off on the device | All TCP and UDP ports closed, open again when allowed |

It also showed three mistakes, which are fixed: a list of servers that refreshes itself could use up its 32
conversations, traffic through open ports was not counted, and a removed application whose data was kept
disappeared from Orbit when the device connected again.

**Not tried:** the server itself and other x86-64 hardware with these additions, a complete game client with people, HTTPS pages
(Headscale gives no certificates; they are unchanged), registries of real providers with a login, IPv6 from another
device, a slow or lossy connection, and more than 32 clients from different devices.

## Order

1. **Built:** setup command, second identity, specification, Quadlet writer, private access, API, Minecraft as
   the first template.
2. **Built:** any image, several containers, secrets, the owner's permission.
3. **Built:** page: add from an image, a Compose file or a template; change, start, stop, log, open.
4. **Built:** backups, restore, tests of backups, notifications.
5. **Built:** UDP, private registries, updates with a way back, usage, kept data that can come back.
6. Copies of backups on another device, a limit for disk space.
7. Shared budget with CI, folders of the device, home network access.
