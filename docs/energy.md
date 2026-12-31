# Energy & power

Orbit shows what each device draws, what that adds up to per hour, day, week and month, and what
it costs. Every value says where it comes from. What nobody can measure stays empty.

## Energy Tracking

An administrator enables **Energy → Energy Tracking** once. Core saves the choice in SQLite
and uses it for every heartbeat, including newly enrolled devices. Disabling it restores the
existing sensor, manual meter and manual estimate behaviour. It does not erase history.
Agents report readable hardware inputs with their normal telemetry. No driver is installed.

Set the all-in CHF/kWh price and effective date under **Energy → Electricity price**. Without a tariff,
cost remains unknown. The last column of the daily or monthly view covers the current
calendar period. The 30-day outlook assumes uninterrupted operation at the current draw and
today's tariff for 720 hours. It does not fill holes in the history.

### How the estimate works

A whole-system sensor takes precedence over component readings. Otherwise the model adds a
platform baseline, memory, disk and network activity, the internal panel when applicable, and
separate CPU and GPU contributions. A package reading replaces the CPU estimate. A combined
chip replaces both its CPU and integrated GPU. A manual load curve remains available when
there are no component readings. Without a firmware limit, the initial CPU budget uses chassis
and logical CPU count. A Linux long-term power limit is a proxy for TDP.

The initial assumptions are 90% conversion efficiency and a 15% reduction in modelled DC
demand on battery. Discharge is divided by efficiency to express equivalent mains energy.
This is not a contemporaneous socket reading. The tracker learns a separate multiplier for
each power mode for the estimated remainder from valid meter or discharge observations, with 10% weight for a new ratio.
It ignores charging and ratios outside 0.25–4. It saves the first update and checkpoints
at most every five minutes. The other mode supplies an initial multiplier until one is learned.

Indicative uncertainty is ±5% for external meters, ±15% for system sensors, ±20% for
battery equivalents or parts, ±35% for mixed estimates and ±60% for load estimates.
These are heuristic allowances, not validated accuracy specifications or confidence intervals.
History retains the largest reported allowance per aggregate. Legacy samples have no allowance.
Neither unknown time nor future changes in load or tariff are included.

## Kinds of values

| Kind | Meaning | Counts towards the total |
| --- | --- | --- |
| Measured at the socket | A smart plug. Everything the device takes, also while it is off | Yes |
| Measured by the device | A sensor behind the power supply. The loss in the charger is missing | Yes |
| Estimated | Automatic hardware model, optionally with component sensors, or a manual load curve | Yes, marked as estimated |
| Processor and graphics only | Sensors of single parts | No, it is less than the device uses |

For each moment the best one is used, in this order. They are stored apart and never mixed.

## What devices can tell

| Device | Whole draw | Parts |
| --- | --- | --- |
| Mac laptop | On battery and on mains (`ioreg`, average of about a minute) | none |
| Mac desktop | none | none |
| Linux laptop | On battery; on mains only with an ACPI power meter | Processor if readable, graphics (NVIDIA, AMD) |
| Linux desktop, server | Only with an ACPI power meter | Processor if readable, graphics (NVIDIA, AMD) |
| Windows laptop | On battery | Graphics (NVIDIA) |
| Windows desktop | none | Graphics (NVIDIA) |

Linux shows the processor's counters (RAPL) only to root, because they can leak secrets of other
programs. The agent runs without rights and Orbit does not loosen this. It only says so.

The Windows agent also reads CPU Package power when an existing LibreHardwareMonitor WMI
provider exposes it. It does not start the provider. Platform inputs are optional. Linux reads
cpufreq, powercap, DMI, block counters, network counters and backlight data. Windows queries
CIM for CPU clock, brightness and I/O. Macs use battery controller and framebuffer telemetry,
iostat and netstat. Orbit never invokes privileged powermetrics. A missing input stays
unavailable in the device source list.

## Automatic meter discovery

With tracking enabled, core browses local IPv4 mDNS announcements every five minutes.
It recognizes Shelly (channel 0), Tasmota and myStrom by advertised name on HTTP port 80.
NUT on loopback or advertised via `_nut._tcp` or `_upsd._tcp` on port 3493 is queried
using only `LIST UPS` and `GET VAR … ups.realpower`. VA and load percentages are ignored.
The UPS reports output to all attached loads. A shared UPS cannot establish per-outlet power.
Discovery needs multicast visibility from core. Unadvertised, isolated or password-protected
meters may require manual integration. No network range is scanned.

The tracker compares changes over up to 60 observations. It requires at least 24 paired
intervals, six changes of 3 W or more on both sides, cosine similarity of at least 0.94 and
a margin of 0.15 over the runner-up. Two matching meters cancel the assignment. A match
is provisional and rechecked on every poll. Rebooting clears the matching window. Correlation
cannot prove electrical topology, so a manual meter takes precedence.

## Smart plugs

Open the device, then **Energy → Add a smart plug or estimate**. **Test** asks the plug once
without saving.

| Kind | Request |
| --- | --- |
| Shelly, first generation | `GET /meter/<channel>` |
| Shelly Plus, Pro and newer | `GET /rpc/Switch.GetStatus` or `/rpc/PM1.GetStatus` |
| Tasmota | `GET /cm?cmnd=Status%208` |
| myStrom | `GET /report` |
| Home Assistant | `GET /api/states/<sensor>` with a long-lived token; W or kW |

- The server asks each plug every 15 seconds, and only reads. It never switches anything.
- Only addresses in your home network, your tailnet or on the server itself are allowed. This is
  checked again after the name is resolved, and redirects are not followed.
- Plugs with a password are not supported directly. Use Home Assistant for them.
- One plug belongs to one device. With several devices behind it, the energy cannot be divided.
- The token is kept in `energy-meters.json` (`0600`) beside the database. It is not in backups and
  never shown again.
- If a plug does not answer, Orbit uses what the device reports and says so.

## How energy is counted

- Energy is the draw multiplied by the time between two samples. A gap of more than two minutes
  stays empty. The page tells how much of the time is covered.
- **Idle**: less than 10% load on processor and graphics. **Under load**: more. **Running a job**:
  a CI run or a workflow step on the device. **Off or asleep**: a plug still measures, but the
  device does not report.
- Days, weeks (from Monday) and months follow the time zone of your browser.
- The cost uses the price of its day. The first price also applies to the time before it.
- Values per minute are kept as long as the other metrics (7 days by default). Values per hour are
  kept for good; they take at most about 2 MB per device and year.

## API

`GET /api/v1/energy` and `GET /api/v1/devices/{id}/energy` take `per=hour|day|week|month` and `tz`,
and work with a `read:devices` token. Settings and prices can only be changed by an administrator
in the browser. See `contracts/openapi.yaml`.

### Linux model refinements in 0.19.0

The agent averages readable CPU clocks and reports the highest firmware frequency,
C3 and deeper residency between samples, peak core temperature, ACPI lid state,
disk type and runtime suspension, Ethernet speed and active NVIDIA PCI devices.
A closed lid suppresses the internal panel estimate. PCI activity is a fallback
when the GPU collector returns no adapters. It provides no measured GPU watts.
The i7-740QM profile uses a 45 W design budget.

Each mode now learns a normalized linear correction for the unmeasured remainder
from CPU utilization, disk and network throughput, deep idle and temperature.
After 30 accepted references the allowance uses twice the smoothed relative
prediction error plus 15 percentage points, bounded to 35–100% for load
models or 25–100% for component models. This does not validate mains accuracy.
