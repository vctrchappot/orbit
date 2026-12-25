import { formatUptime, type Gap } from "@compute-hub/api-client";

const TITLES: Record<string, string> = {
  restart: "Restarted",
  shutdown: "Shut down",
  crash: "Lost power or crashed",
  off: "Off or restarted",
  sleep: "Asleep",
  agent: "Orbit's agent was not running",
  connection: "Could not reach Orbit",
  core: "Orbit was not running",
};

const DETAILS: Record<string, string> = {
  crash: "The system did not shut down properly. A power cut, an empty battery and a crash look the same afterwards.",
  off: "The device started again, but nothing says how it went off.",
  agent: "The device itself stayed on.",
  connection: "The device was on. Its network is the usual reason.",
  core: "Nothing was recorded in this time, for any device.",
};

function cause(g: Gap): string | undefined {
  if (g.cause === "orbit") return g.by ? `Through Orbit, by ${g.by}` : "Through Orbit";
  if (g.cause === "command") return g.by ? `By ${g.by}, on the device` : "By a command on the device";
  if (g.cause === "power_button") return "With the power button";
  if (g.cause === "update") return g.kind === "agent" ? "It was being updated." : "For a system update";
  return undefined;
}

/** What to say about a time without reports. Never more than what was recorded. */
export function gapText(g: Gap): { title: string; detail?: string } {
  const title = TITLES[g.kind];
  if (!title) {
    return g.to === null
      ? { title: "Offline", detail: "The device says why once it is back." }
      : { title: "Offline", detail: "The reason was not recorded." };
  }
  return { title, detail: cause(g) ?? DETAILS[g.kind] };
}

/** "48s", "12m", "3h 5m". */
export function gapLength(g: Gap, now: number): string {
  const seconds = Math.max(0, Math.round(((g.to ? Date.parse(g.to) : now) - Date.parse(g.from)) / 1000));
  return seconds < 60 ? `${seconds}s` : formatUptime(seconds);
}
