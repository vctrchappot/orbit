import { formatUptime, type Uptime } from "@compute-hub/api-client";

/** "96%". Rounds down, so a device that was away for a moment never shows 100%. */
export function formatShare({ online_seconds: on, total_seconds: total }: Uptime): string {
  if (total <= 0 || on <= 0) return "0%";
  // Times are cut to whole seconds, so one second is not an outage.
  if (total - on <= 1) return "100%";
  const share = (on / total) * 100;
  if (share < 1) return "<1%";
  return share >= 99 ? `${Math.min(99.9, Math.floor(share * 10) / 10).toFixed(1)}%` : `${Math.floor(share)}%`;
}

const span = (seconds: number) => (seconds > 0 && seconds < 60 ? "under 1m" : formatUptime(seconds));

/** "17h 20m of 18h 0m", and since when if the device was not there for all of it. */
export function uptimeText(u: Uptime, periodStart: number): string {
  const late = Date.parse(u.from) - periodStart > 60_000;
  return `${span(u.online_seconds)} of ${span(u.total_seconds)}${late ? " since first seen" : ""}`;
}
