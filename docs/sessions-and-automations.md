# On-demand sessions and automations

Both are workflows: a list of allowlisted steps the control plane runs as a job.

## On-demand session

**Automations → New → Session**: pick a device, the apps to start and when it may sleep.
Orbit then wakes it, waits for the agent, starts each app, waits until the agent reports it
running and, last, waits until the device is unused before sending it to sleep.

Requirements on the device:

| For | Needs |
| --- | --- |
| Starting apps | `--allow-service-control`; `compute-hub-agent app add` for programs Orbit does not recognise |
| Sleeping | `--allow-power-actions` |
| Waking | Wake-on-LAN that works for this hardware (see the wake diagnostics) |

### When is a device unused?

It stays awake while any of these is true, and the idle period starts again:

- a browser terminal, screen view, file transfer or tunnel connection is open,
- CPU load is 25 % or higher,
- keyboard or mouse were used (macOS and Windows report this; Linux does not).

It never sleeps sooner than the idle period after the step started. Orbit cannot see traffic
that goes around it: if you work on a device over Tailscale directly (SSH, T3 Code, an IDE)
and it is otherwise quiet, it can be put to sleep. Choose a generous period or leave sleep
off. Cancel the run to keep the device awake. After 12 hours of use the job ends and the
device stays on. A server restart or update ends running jobs; the device stays on then too.

## Templates

**Automations → Start from a template** has ready-made sessions, routines, alerts and service tasks. Orbit fills in
the device and app that fit best. Changing the device or app in one step changes it in the whole
template. Nothing is saved or run before you press Create.

The **Runs** tab lists workflow runs, CI jobs, wakes and device actions together. Open one to see its
steps and log. `Cmd+K` / `Ctrl+K` starts workflows and actions from anywhere; whatever interrupts
something asks first.

## Automations

A workflow can start itself:

| Trigger | Fires |
| --- | --- |
| Interval | every 5 minutes to 7 days |
| Daily | at a time of day, server clock |
| Device online / offline | offline only after a minute away |
| Program stops | a service, container or registered app goes from running to stopped |

Conditions narrow it: weekdays, a time window (may cross midnight), another device being
online.

Limits, on purpose:

- Steps that ask for confirmation on every run (restart, shutdown, stopping services) cannot
  be automated. Sleep-when-idle can, after one confirmation when you save it.
- An event starts the same workflow at most once in 10 minutes, and never while it still runs.
- Events in the first two minutes after a server start are ignored, because every agent
  reconnects then.
- A daily run that was missed because the server was off is not made up for.
- No automation can open a terminal or reach files.

## Messages

Orbit sends push messages to phones and browsers, also while it is closed. Turn them on per device under **Settings → Notifications**. An iPhone offers this only to an app on the home screen: open Orbit in Safari, tap Share, then *Add to Home Screen*, and turn messages on from there. Orbit must be opened over HTTPS.

Without any setup, Orbit reports:

| What | When |
| --- | --- |
| Disk | 90 percent full for five minutes |
| Program set to *Keep running* | still stopped after three restarts |
| CI | a job failed, one message per run |
| Workflow | a run that Orbit started on its own failed |
| Server | it was off for more than ten minutes (told once it is back), its daily backup is missing, or an update failed |

A lasting problem is reported once, and disks, programs and backups once more when they are fine again. Messages during quiet hours wait and arrive as one summary. While the server is off it cannot send anything.

Push messages travel through the service of the browser's maker (Apple, Google, Mozilla or Microsoft). It is free and needs no account. The content is encrypted for the receiving device, so that service sees when a message is sent but not what it says. The server signs with a key it makes on the first start (`push.key` beside the database, mode `0600`). If that file is lost, each device subscribes again when Orbit is next opened there.
