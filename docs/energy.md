# Energy & power

Orbit shows what each device draws, what that adds up to per hour, day, week and month, and what
it costs. Every value says where it comes from. What nobody can measure stays empty.

## Kinds of values

| Kind | Meaning | Counts towards the total |
| --- | --- | --- |
| Measured at the socket | A smart plug. Everything the device takes, also while it is off | Yes |
| Measured by the device | A sensor behind the power supply. The loss in the charger is missing | Yes |
| Estimated | Your two values, idle and full load, and the processor load in between | Yes, marked as estimated |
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

For the devices without a value: add a smart plug, or give an estimate.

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
