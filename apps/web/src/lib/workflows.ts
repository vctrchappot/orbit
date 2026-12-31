import type { Device, Workflow, WorkflowConditions, WorkflowStep } from "@compute-hub/api-client";
import { serviceMeta } from "@/lib/services";

const DAY_NAMES = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];

export type DeviceLookup = Map<string, Device>;

function deviceName(devices: DeviceLookup, id?: string): string {
  return (id && devices.get(id)?.name) || "a device";
}

/** The name people know a service, app, container or model by. */
export function serviceName(device: Device | undefined, service?: string, target?: string): string {
  if (service === "app") return device?.services.find((s) => s.id === "app")?.apps?.find((a) => a.id === target)?.name ?? target ?? "an app";
  if (service === "docker") {
    const c = device?.services.find((s) => s.id === "docker")?.containers?.find((x) => target && x.id.startsWith(target));
    return c?.name ?? target?.slice(0, 12) ?? "a container";
  }
  return target || (service ? serviceMeta(service as Parameters<typeof serviceMeta>[0]).label : "a service");
}

function daysText(days: number[]): string {
  const key = [...days].sort().join("");
  if (key === "12345") return "on weekdays";
  if (key === "06") return "on weekends";
  return `on ${[1, 2, 3, 4, 5, 6, 0].filter((d) => days.includes(d)).map((d) => DAY_NAMES[d]).join(", ")}`;
}

function conditionsText(c: WorkflowConditions | undefined, devices: DeviceLookup): string {
  if (!c) return "";
  return [
    c.days?.length && c.days.length < 7 ? daysText(c.days) : "",
    c.from && c.to ? `between ${c.from} and ${c.to}` : "",
    c.device_online ? `if ${deviceName(devices, c.device_online)} is online` : "",
  ]
    .filter(Boolean)
    .join(", ");
}

export function runsByItself(wf: Workflow): boolean {
  return wf.schedule_kind === "interval" || Boolean(wf.trigger);
}

/** When a workflow runs, as one sentence. */
export function whenText(wf: Workflow, devices: DeviceLookup): string {
  const t = wf.trigger;
  let when = "Runs when you start it";
  if (wf.schedule_kind === "interval") when = `Every ${wf.schedule_interval_minutes ?? 60} minutes`;
  else if (t?.type === "daily") when = `Daily at ${t.time}`;
  else if (t?.type === "device_online") when = `When ${deviceName(devices, t.device_id)} comes online`;
  else if (t?.type === "device_offline") when = `When ${deviceName(devices, t.device_id)} goes offline`;
  else if (t) when = `When ${serviceName(devices.get(t.device_id ?? ""), t.service, t.target)} stops on ${deviceName(devices, t.device_id)}`;
  const only = conditionsText(wf.conditions, devices);
  return only ? `${when}, ${only}` : when;
}

const ACTION_VERB: Record<string, string> = {
  ping_agent: "Ping",
  refresh_metrics: "Refresh the measurements of",
  lock_screen: "Lock",
  wake_screen: "Wake the screen of",
  sleep: "Put to sleep:",
  restart: "Restart",
  shutdown: "Shut down",
};

/** What a step does, for steps without their own label. */
export function stepText(s: WorkflowStep, devices: DeviceLookup): string {
  if (s.label?.trim()) return s.label.trim();
  const device = devices.get(s.device_id ?? "");
  const name = deviceName(devices, s.device_id);
  switch (s.type) {
    case "wake_device":
      return `Wake ${name}`;
    case "wait_for_online":
      return `Wait until ${name} is online`;
    case "device_action":
      return `${ACTION_VERB[s.action_type ?? ""] ?? s.action_type} ${name}`;
    case "service_action": {
      const verb = { service_stop: "Stop", service_restart: "Restart", model_unload: "Unload" }[s.action_type ?? ""] ?? "Start";
      return `${verb} ${serviceName(device, s.service, s.target)}`;
    }
    case "wait_for_service":
      return `Wait until ${serviceName(device, s.service, s.target)} runs`;
    case "sleep_when_idle":
      return `Let ${name} sleep after ${s.idle_minutes ?? 20} unused minutes`;
    case "delay":
      return `Wait ${s.delay_seconds ?? 5} seconds`;
    case "notify":
      return "Notify me";
  }
}
