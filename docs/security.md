# Security and access

**Security** in the dashboard shows how well each device is protected and lets an admin
change it. This page explains what Orbit can see and change, and how it avoids locking you out.

## What works without extra rights

The agent stays an ordinary program of your user. Every 15 minutes it looks at:

- the SSH server's settings and the keys of your account
- the firewall, open ports and which program listens on them
- Tailscale, waiting updates, failed logins, sessions, accounts, disk encryption

What it cannot read is listed as "not checked" with the reason and does not count as good.

Ports of workloads that are open to your tailnet are listed under Tailscale, with `/udp` for those that the agent
passes on itself. See [Workloads](workloads.md#udp).
Ports that an admin opened further are findings of their own: low for the home network, medium for everybody. That
needs the owner's permission on the device first (`compute-hub-agent configure --workload-reach home`). See
[Beyond the tailnet](workloads.md#beyond-the-tailnet).

The **score** starts at 100. Each finding takes something away, depending on how serious it is.
A device with a critical finding is always at risk. Each finding says what to do about it.

## SSH keys

Allow it once on the device, then restart the agent (the dashboard shows the full command):

```bash
compute-hub-agent configure --allow-ssh-keys
```

- **New key**: your browser makes the key and encrypts the private half with a passphrase before
  it saves the file. The server only ever gets the public half.
- Orbit keeps its keys in a marked block of `authorized_keys`. Your own lines stay.
- A key can have an end date and work only from some networks, by default from the tailnet.
- **Rotate** puts the new key on the devices and removes the old one. **Revoke** removes it.
  Offline devices follow when they are back; an end date is enforced by SSH itself.

## Changing SSH and firewall settings

These need administrator rights. There are two ways; both use the same signed change.

### 1. With the helper

`orbit-helper` is a small separate program. You install it on the device yourself:

```bash
compute-hub-agent helper setup                # SSH and firewall
compute-hub-agent helper setup --allow ssh    # SSH only
compute-hub-agent helper remove               # --purge also deletes backups and the log
```

Your system asks for your password. Compare the key it shows with the one in the dashboard.
Run `setup` again to update it: Orbit never updates the helper on its own.

What limits it:

- It knows only typed SSH and firewall settings. It cannot run commands or write other files.
- It opens no network port. Only your account can reach its local socket.
- Each command is signed by your server for this one device, valid for five minutes, once.
- The policy on the device decides. By default it refuses anything that lowers the protection.

```bash
sudo orbit-helper status
sudo orbit-helper policy --allow firewall
sudo orbit-helper policy --allow-weaken=true
sudo orbit-helper disable          # and enable
sudo orbit-helper restore <id>     # go back to a backup, also without Orbit
```

| | Program | Policy | Backups | Log |
| --- | --- | --- | --- | --- |
| Linux | `/usr/local/libexec/orbit-helper` | `/etc/orbit-helper/` | `/var/lib/orbit-helper/` | `/var/log/orbit-helper.log` |
| macOS | `/Library/PrivilegedHelperTools/orbit-helper` | `/etc/orbit-helper/` | `/var/lib/orbit-helper/` | `/var/log/orbit-helper.log` |
| Windows | `C:\Program Files\OrbitHelper\` | `C:\ProgramData\OrbitHelper\` | `…\state\` | `…\helper.log` |

On macOS and Windows use the full path of the program. The dashboard can turn the helper off;
only you can turn it on again, on the device.

### 2. By hand (Linux and macOS)

Without the helper, the dashboard prepares the change and shows one command:

```bash
compute-hub-agent security apply <change id>
```

It shows the plan, asks for your password, applies the change with the same checks and backup,
and leaves nothing installed. A prepared change waits for 24 hours.

## How a change runs

1. **Plan.** The device says what would change. Nothing is written.
2. **Confirm** with your password.
3. **Ways in.** Orbit signs in over SSH with a key made only for this test, and lets the device
   open a new connection to Orbit (which counts if the terminal is allowed there). If neither way would survive the change, it stops here.
4. **Backup, then apply.** The SSH server checks the new configuration before it is used.
5. **Check again** with new connections. If that fails, the change is undone.
6. **Keep it?** You have five minutes. Without an answer the device goes back on its own, even
   if the server or the network is gone or the device restarts.

Refused from the start: turning off passwords when no allowed account has a key, turning off
passwords and keys together, and a firewall that blocks the SSH port in use.

## Profiles

A profile is a set of settings for several devices. **Baseline** and **Strict** are built in; copy
them to make your own. Assigning a profile changes nothing. Orbit shows where a device differs
and prepares the change; you apply it per device.

## Who may do what

Roles stay as they were (admin, operator, viewer). **Rules** take something away from a role or
a person, on all devices or one: SSH, terminal, files, remote desktop, ports, power, services,
managing or security. A rule never grants more than the role has. It takes effect at once, also
for open sessions. Tokens and automations are bound by the same rules as their owner.

Only a signed-in admin can change settings, keys, rules and people. Applying a change, adding or
rotating a key and adding a person or giving them more also need the password. API tokens and MCP
can neither read nor change the security of a device.

Creating an API token needs the password too, because a token outlives the browser session. Signing
out or changing a password ends open terminals, screens and forwards of that session at once. When a
person is disabled or gets a lower role, their automations lose the rights as well. Deleting a person
switches off what they had set up to run by itself.

Other systems can run containers through the [Service API](service-api.md), if an admin turns it on. Their accounts
have no role and no session. They get only the workloads they created, only programs an admin approved, only from
addresses on the server or in the tailnet, and nothing on this page.

## Platforms

| | Linux | macOS | Windows |
| --- | --- | --- | --- |
| SSH settings | yes | yes, except the port | yes (OpenSSH Server) |
| Firewall on/off | ufw, firewalld | application firewall | Defender Firewall |
| Firewall rules | yes | no (macOS has none per port) | yes |
| Stealth mode | no | yes | no |
| By hand, without helper | yes | yes | no, use the helper |

## Keys to back up

`helper.key` beside the database signs the changes (`COMPUTE_HUB_HELPER_KEY` moves it).
Whoever has it and an agent's connection can send changes a helper accepts, so keep it private.
If it is lost, run `helper setup` again on each device.

## Releases

CI only makes a draft. `make publish-release TAG=vX.Y.Z` runs on the machine with the release key: it
builds all programs again from the tag, compares them byte by byte with the draft, and signs only if they
are the same. Anybody can check a published release the same way:

```bash
gh release download vX.Y.Z --dir release
scripts/verify-release.sh vX.Y.Z release
```

The web app is not part of that comparison, because Next.js does not build the same bytes twice.
