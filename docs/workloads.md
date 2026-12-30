# Workloads

Status: **built up to the page in the dashboard, see [Order](#order).** The design was tried by hand on the
server on 2026-12-25, and the finished commands, API and page ran there on the same day. UDP, private
registries, updates, usage and kept data were added on 2026-12-28; ways in beyond the tailnet, live logs, restart
rules, own templates, going back to earlier versions, the choice of a device and copies between devices on
2026-12-30. Both were tried on two Linux virtual machines, not yet on the server. [Below](#tried-on-virtual-machines) is what was tried and what was not.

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
compute-hub-agent configure --workload-reach home    # an admin may open single ports to the home network; also: public, tailnet (default)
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
Container name, image@sha256, args[], env{}, secrets[], user, writable, health, limits, volumes[], ports[],
          stop time, stop signal, restart (always|on-failure|no), tag
Port      number in the container, protocol (tcp|udp), loopback port on the device
Update    revision, previous images        (only while a newer version still has to prove itself)
Limits    memory, cpus, pids          (required)
Health    command[], interval, start time, exec (without a shell)   (templates always have one)
```

- The specification is one file, `internal/workloads/spec.go`, that is the same in core and agent. A test
  compares them.
- Not in it: folders of the device.
- A port without a protocol is TCP, so specifications from before UDP mean the same as before. The agent reports
  what it understands (`features`). Core refuses UDP, updates, registry logins, restart rules, stop signals and
  copies for a device whose agents are older, because those would ignore the new fields and, for example, open a
  TCP port instead.
- `exec` runs the health check directly, so it works in images without a shell. Blueprints of the
  [Service API](service-api.md) set it. Older agents ignore it and use the shell as before.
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

### Starting, stopping and restarting

- **When it ends by itself:** start again always (default), only after an error, or never. With "never" it still
  starts with the device and when a person starts it.
- **Stopping** sends the image's own signal, or one of `SIGTERM SIGINT SIGQUIT SIGHUP SIGUSR1 SIGUSR2`, and waits for
  the stop time (up to 5 minutes) before the program is ended by force. Some game servers only save their world after `SIGINT`.
- **Compose:** `restart`, `stop_signal` and `stop_grace_period` are taken over.

### Own templates

An administrator can save an application as a template and install it again, also on another device
(`/api/v1/workload-templates/own`). A template has the images with their digests, settings, folders, limits and ways in.
It names the secrets but never has their values. It gives no rights: installing needs the password and the owner's
permission as always, and nothing changes in applications when their template does.
**Settings are saved as they are**, so a password belongs into the secrets, not into the settings.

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

## Choosing a device

Services → Add an app shows for each device whether the application fits, why not, and recommends one
(`POST /api/v1/workload-placements`). A device fits when

- it is online, set up, and its owner allows these images,
- its agents understand everything that the application uses, and 2 GB of the disk are free,
- the account has the memory left that the application asks for,
- the images exist for its processor (the device asks the registry).

The one with the most memory left (70%) and the least busy processor (30%) is recommended. A person decides:
Orbit never moves or starts an application on another device by itself, because its data is on one device only.

## Network

Containers publish on `127.0.0.1` only. The account's limits block the home network and the tailnet
in both directions, so who gets in is decided outside the container:

| Exposure | How | Who allows it |
| --- | --- | --- |
| Private (default) | TCP: `tailscale serve` to the loopback port. UDP: the relay below. Both by the management agent | Admin, by installing the workload |
| Home network | The management agent relays TCP and UDP on the device's own IPv4 addresses | The owner on the device (`--workload-reach home`) **and** an admin, per port, with password |
| Public | The same relay for everybody. Web pages: Tailscale Funnel | The owner (`--workload-reach public`) **and** an admin, per port, with password and a clear warning |

The containers of one workload reach each other by name. Different workloads do not reach each other.

Relays hide the client's address from the application, so IP bans do not work.

### Beyond the tailnet

On the app's page, an administrator opens one port at a time (`PUT /api/v1/devices/{id}/workloads/{workload}/reach`). The tailnet
keeps working beside it.

- **Two people have to agree.** The owner allows it on the device with a command. Nothing in Orbit can change
  that, and without it everything stays private. Taking it back closes the ports.
- **Home network** means that only private addresses of the network that the device itself is in are let in. What a
  router passes on from the internet has another sender and is refused.
- **Public** lets everybody in who reaches the device. Orbit does not touch the router: from the internet it
  only works after you forward the port there yourself. Orbit cannot check that and says so.
- **Web pages** for everybody go through Tailscale Funnel with HTTPS. Funnel only has the ports 8443 and 10000 for this, and
  the access rules of the tailnet have to allow it. In the home network a page is
  open without encryption (`http`).
- **The device's firewall** is never changed or checked. If it blocks the port, open it under Security (with
  `orbit-helper`) or by hand.
- **Only workloads.** The same limits as [below](#udp) keep core, the web app and the agent from being named.
- **Limits** for TCP: 64 connections for one address and 256 for a port. For UDP they are those below. They keep the
  device usable, but they are no protection against a flood of traffic, and an open game server is found by scanners within hours.
- **It ends with the application.** Stopping closes the port, starting opens it again. New, brought back and copied applications are
  private.
- **Closing while the device is off** takes effect when it is back. Until the device confirms it, the page says that the port may still be open.
- Every open port is a finding under Security: low for the home network, medium for everybody. Every change is audited.
- The agent remembers the ports, opens them again without core and follows when the device gets another address.

### UDP

`tailscale serve` has no UDP. The management agent therefore passes the packets on itself
(`internal/workloads/udprelay.go`), without any administrator rights and without touching the firewall:

- **Only from the tailnet**, unless the port was [opened further](#beyond-the-tailnet). Its sockets have the device's Tailscale addresses and are tied to Tailscale's network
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
  A copy on another device, below, helps then. It is made by hand, not every day.
- Failed backups, restores and tests, and applications that fail, become a notification.

### Copying to another device

A backup can become a new application on another device: to move it, to share the load, or to have a second one. The
original does not change and keeps running.

- An administrator starts it from the list of backups, with the password. The other device has to
  [fit](#choosing-a-device).
- The data goes from one workload account through core to the other. Core passes it on without
  storing it. The other device checks the size and every checksum before anything is installed.
- **Secrets** go along, encrypted for the other device with a key that it makes for this one copy. They do not appear in
  core's database, files or log. Core passes that key on, so a core that somebody else controls could put its
  own in its place. This protects against reading along, not against that.
- The copy gets free ports, is private and starts from the backup. Without enough memory it stays stopped.
- If anything breaks off, the other device deletes what it has. Then start it again; it does not
  continue in the middle.
- To move an application, stop it, make a backup, copy that, and remove the original once the new one works. Otherwise
  both run, and what people do in the old one after the backup is not in the new one.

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
- **Earlier versions.** Orbit remembers the last 5 versions of the images. Going back to one is an update like any other: with a
  backup first, and undone when the old version does not run. The data stays that of today. If the old version cannot read it,
  restore the backup from before the update.
- Settings have no way back. The Change form replaces them at once. When it changes to other images,
  the earlier versions are no longer offered.
- There are no automatic updates.

## Removing and bringing back

Removing asks whether the data goes too. If it stays, the application is listed under Services as removed, and an
administrator can bring it back with its data, secrets and backups, or delete all of it for good. If something
else uses one of its ports by then, it gets the next free one.

## Log

The page shows the last lines of each container and can follow them live: new lines appear as they are written, without
loading the old ones again. The device waits up to 12 seconds for a new line before it answers, so an open page costs
little. The lines come from the device's journal. Core does not store them. Viewers cannot see them, because programs sometimes
write secrets into their log.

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

### Added on 2026-12-30

The same kind of machines (arm64, 3 cores, 4 GB, the same versions), one with core, the applications a TCP and a UDP echo server
and Redis.

| Check | Result |
| --- | --- |
| Upgrade from 0.16.0 | No container restarted. With the old agents, opening ports is refused and logs work without following |
| Not allowed by the owner | Nothing opens. After allowing it the ports are still closed until an admin opens one |
| Home network | TCP and UDP open 0.1 s after the request, the tailnet goes on. A sender from outside the network is refused |
| Public | The same sender gets an answer |
| Closing | Closed when the application stops, when an admin closes it and when the owner takes the permission back |
| Agent restarted, core off | The ports are open again after 2.5 s |
| Live log | New lines at once, none twice |
| Restart rules | After SIGKILL: back after 11 s with "after an error", off with "never". After a clean end: off with "after an error" |
| Choosing a device | The one with more memory is recommended; too little memory and an unknown image are named as reasons |
| Copy | 700 MB in 3 s, running after 15 s, the same checksum, Redis with its data and its secret; the original did not notice |
| Core killed during a copy | Nothing is installed, nothing is left on the other device, and copying again works |
| Update and back | Redis 7.4.12 → 7.4.0 → 7.4.12, about 35 s each, the data of today is kept |
| Version that cannot read the data | Redis 6.0 ignores the newer folder and starts empty. Without a health check that counted as a success; going back to 7.4.12 brought the data back |
| Own template | Saved, installed from it, deleted; the application goes on |
| Broken update | Redis 6.0 does not know a setting and ends: undone after 39 s with the old version and data |
| Page | In a browser without a window, 1280 and 390 pixels wide: install, compare devices, open a port, copy, save a template, live log |

It showed four mistakes, which are fixed: a port that was closed while the device was off looked closed at once,
a request to a device that disconnected waited until its time was up, a copy that arrived while core restarted
stayed on the other device for a day, and the dashboard could miss one of two events that arrived together.

**Not tried:** Tailscale Funnel (Headscale has none), forwarding on a real router and visitors from the internet, copies between
x86-64 and arm64, a device with a firewall of its own, and everything under "Not tried" above.

### Service API

Tried on 2026-12-30 with `make e2e-service`: one virtual machine (Ubuntu 26.04, arm64, Podman 5.7) with core, both agents, a
private registry with a login and TLS, and a second device of the tailnet that calls the API and plays. The
application is a small TCP and UDP server without a shell in its image.

| Check | Result |
| --- | --- |
| Other device of the tailnet | Refused, also with a forged `X-Forwarded-For`; gets in once its address was allowed |
| Not approved, over the quota, old revision | Refused |
| Private image | Not found without a login, wrong password refused, found with it |
| Deployment | Running 11 s after the request, reachable over UDP and TCP, with parameter, secret and data |
| Core off | The application goes on, and is back 11 s after SIGKILL |
| Backup | Made, tested and restored with the older data |
| Update | Succeeds with the data; a broken version that spoiled the data is undone with the old data |
| Going back | The first version with the data of today |
| Removed and brought back | With its data; deleted for good, no volume is left |
| Account disabled | Requests are refused, the application goes on |
| Secrets | Application secret, registry password and credential are neither in the database nor in the journal |

It showed one mistake, which is fixed: health checks needed a shell, so an image without one was never healthy.

**Not tried:** x86-64, the server itself, registries of real providers with a login, and HTTPS pages.

## Order

1. **Built:** setup command, second identity, specification, Quadlet writer, private access, API, Minecraft as
   the first template.
2. **Built:** any image, several containers, secrets, the owner's permission.
3. **Built:** page: add from an image, a Compose file or a template; change, start, stop, log, open.
4. **Built:** backups, restore, tests of backups, notifications.
5. **Built:** UDP, private registries, updates with a way back, usage, kept data that can come back.
6. **Built:** home network and public access for single ports, live log, restart rules, own templates, earlier versions, choice of a
   device, copies to another device.
7. **Built:** [Service API](service-api.md) for other systems, with accounts, quotas and approvals.
8. Daily backups on another device, a limit for disk space.
9. Shared budget with CI, folders of the device.
