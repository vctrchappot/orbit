import type { DevicePower, EnergyBucket, EnergyPeriod, EnergyReport, EnergyState, MeterKind, PowerKind } from "@compute-hub/api-client";
import type { BarPoint } from "@compute-hub/ui";

/** Short: where the value comes from and how far to trust it. */
export const KIND_LABEL: Record<PowerKind, string> = {
  wall: "Measured at the socket",
  system: "Measured by the device",
  estimate: "Estimated",
  parts: "Processor and graphics only",
};

export const STATE_LABEL: Record<EnergyState, string> = {
  idle: "Idle",
  load: "Under load",
  job: "Running a job",
  off: "Off or asleep",
  unknown: "Activity unknown",
};
export const STATE_ORDER: EnergyState[] = ["idle", "load", "job", "off", "unknown"];

export const PERIODS: { value: EnergyPeriod; label: string }[] = [
  { value: "hour", label: "Hours" },
  { value: "day", label: "Days" },
  { value: "week", label: "Weeks" },
  { value: "month", label: "Months" },
];

export const RANGE_LABEL: Record<EnergyPeriod, string> = {
  hour: "Last 24 hours",
  day: "Last 30 days",
  week: "Last 12 weeks",
  month: "Last 12 months",
};

export const METER_LABEL: Record<MeterKind, string> = {
  shelly: "Shelly",
  tasmota: "Tasmota",
  mystrom: "myStrom",
  homeassistant: "Home Assistant",
};

export const timeZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";

export function formatWatts(w: number): string {
  return `${w.toFixed(w > 0 && w < 10 ? 1 : 0)} W`;
}

export function formatEnergy(wh: number): string {
  if (wh === 0) return "0 Wh";
  if (wh < 1) return "under 1 Wh";
  if (wh < 999.5) return `${wh.toFixed(wh < 10 ? 1 : 0)} Wh`;
  const kwh = wh / 1000;
  return `${kwh.toFixed(kwh < 100 ? 2 : 0)} kWh`;
}

export function formatCost(chf: number): string {
  return chf > 0 && chf < 0.005 ? "under CHF 0.01" : `CHF ${chf.toFixed(2)}`;
}

/** The labels of an axis keep one unit. */
export function energyAxis(maxWh: number): (wh: number) => string {
  return maxWh >= 1000 ? (wh) => `${+(wh / 1000).toFixed(2)} kWh` : (wh) => `${+wh.toFixed(1)} Wh`;
}

export function formatHours(seconds: number): string {
  const min = Math.round(seconds / 60);
  if (min < 60) return `${min} min`;
  const h = seconds / 3600;
  return h < 48 ? `${h.toFixed(h < 10 ? 1 : 0)} h` : `${(h / 24).toFixed(h < 240 ? 1 : 0)} days`;
}

/** Why there is no value for the whole device, and what helps. */
export function whyUnknown(p?: DevicePower): string {
  switch (p?.note) {
    case "agent_old":
      return "Update the agent to see what this device draws.";
    case "on_mains":
      return "This device can tell its draw only while it runs on battery.";
    case "stale":
      return "The sensor of this device gives no fresh value right now.";
    default:
      return "This device has no sensor for its whole draw.";
  }
}

function names(per: EnergyPeriod, start: Date): { label: string; tick: string } {
  const day: Intl.DateTimeFormatOptions = { day: "numeric", month: "short" };
  switch (per) {
    case "hour": {
      const time = (d: Date) => d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
      return { label: `${time(start)} to ${time(new Date(start.getTime() + 3600_000))}`, tick: time(start) };
    }
    case "day":
      return { label: start.toLocaleDateString([], { weekday: "short", ...day }), tick: start.toLocaleDateString([], day) };
    case "week":
      return { label: `week from ${start.toLocaleDateString([], day)}`, tick: start.toLocaleDateString([], day) };
    case "month":
      return { label: start.toLocaleDateString([], { month: "long", year: "numeric" }), tick: start.toLocaleDateString([], { month: "short" }) };
  }
}

/** What a report is about: whole devices, or only the parts that measure themselves. */
export function bucketValue(r: EnergyReport, b: EnergyBucket): number {
  return r.basis === "total" ? b.wh : b.parts_wh;
}

export function energyBars(r: EnergyReport): BarPoint[] {
  return r.buckets.map((b) => {
    const value = bucketValue(r, b);
    const notes = [
      b.estimated_wh > 0 && r.basis === "total" ? (b.estimated_wh >= b.wh * 0.999 ? "estimated" : `${formatEnergy(b.estimated_wh)} of it estimated`) : "",
      b.cost_chf != null && b.wh > 0 ? formatCost(b.cost_chf) : "",
    ];
    return {
      ...names(r.per, new Date(b.start)),
      value,
      soft: r.basis === "total" ? b.estimated_wh : 0,
      missing: r.basis === "total" ? b.seconds === 0 : b.parts_wh === 0,
      note: notes.filter(Boolean).join(", ") || undefined,
    };
  });
}

/** The price that applies on a day, given as YYYY-MM-DD. The first one also counts before its day. */
export function priceOn(tariffs: { from: string; chf_per_kwh: number }[], day: string) {
  const sorted = [...tariffs].sort((a, b) => a.from.localeCompare(b.from));
  return sorted.filter((t) => t.from <= day).at(-1) ?? sorted[0];
}

/** Reads a typed number, with a comma or a point. */
export function typedNumber(text: string): number | null {
  const t = text.trim().replace(",", ".");
  return /^\d+(\.\d+)?$/.test(t) ? Number(t) : null;
}

/** Today on the clock of this browser, as YYYY-MM-DD. */
export function today(now = new Date()): string {
  const two = (n: number) => String(n).padStart(2, "0");
  return `${now.getFullYear()}-${two(now.getMonth() + 1)}-${two(now.getDate())}`;
}

/** A scenario at constant load and today's tariff, independent of historical gaps. */
export function project30Days(watts: number, tariffs: EnergyReport["tariffs"], day: string) {
  const wh = watts * 24 * 30;
  const price = priceOn(tariffs, day)?.chf_per_kwh;
  return { wh, cost: price == null ? undefined : (wh / 1000) * price };
}
