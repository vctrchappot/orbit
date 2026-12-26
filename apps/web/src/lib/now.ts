import { formatUptime, type AuditLog, type Device, type PlannedRun } from "@compute-hub/api-client";
import { auditLabel } from "@/lib/audit";
import { installedServices } from "@/lib/services";

/** "14:05" today, otherwise with the weekday or date in front. */
export function clock(iso: string, now = new Date()): string {
  const d = new Date(iso);
  const time = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
  if (d.toDateString() === now.toDateString()) return time;
  const days = Math.abs(now.getTime() - d.getTime()) / 86_400_000;
  return `${d.toLocaleDateString([], days < 6 ? { weekday: "short" } : { day: "numeric", month: "short" })} ${time}`;
}

function join(names: string[]): string {
  return names.length > 1 ? `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}` : names[0];
}

/** What a device is doing, as its agent last reported it. */
export function doingNow(d: Device): string {
  if (d.status !== "online") {
    if (!d.agent_enrolled) return "No agent yet";
    return d.last_seen_at ? `Last seen ${clock(d.last_seen_at)}` : "Never seen";
  }
  const jobs = d.capabilities.ci?.running?.length ?? 0;
  if (jobs > 0) return jobs === 1 ? "Running a CI job" : `Running ${jobs} CI jobs`;
  const services = installedServices(d);
  const apps = services.flatMap((s) => (s.id === "app" ? (s.apps ?? []) : [])).filter((a) => a.state === "running");
  if (apps.length > 2) return `${apps.length} apps running`;
  if (apps.length > 0) return `${join(apps.map((a) => a.name))} running`;
  const running = services.filter((s) => s.id !== "app" && s.id !== "sshd" && s.id !== "system" && s.status === "running");
  if (running.length > 2) return `${running.length} services running`;
  if (running.length > 0) return `${join(running.map((s) => s.name))} running`;
  return d.metrics?.uptime_seconds != null ? `Up ${formatUptime(d.metrics.uptime_seconds)}` : "Online";
}

/** Bookkeeping that would drown out what happened to the devices. */
const ROUTINE = /^(auth\.log(in|out)$|files\.list$|enrollment_token\.|workflow\.(created|updated|deleted)$|device\.probe$|network\.)/;

export function isNews(a: AuditLog): boolean {
  return a.outcome !== "success" || !ROUTINE.test(a.action);
}

export function newsText(a: AuditLog, names: Map<string, string>): string {
  const name = a.device_id ? names.get(a.device_id) : undefined;
  if (name && a.outcome === "success") {
    if (a.action === "agent.connected") return `${name} came online`;
    if (a.action === "agent.disconnected") return `${name} went offline`;
    if (a.action === "device.wake") return `Wake sent to ${name}`;
    if (a.action === "device.wake_reconnected") return `${name} woke up`;
  }
  const text = name ? `${auditLabel(a.action)}, ${name}` : auditLabel(a.action);
  return a.outcome === "success" ? text : `${text} (${a.outcome === "denied" ? "denied" : "failed"})`;
}

export function plannedDetail(p: PlannedRun, names: Map<string, string>): string {
  const parts = p.devices.flatMap((d) => {
    const name = names.get(d.id);
    if (!name || d.effect === "run") return [];
    return [d.effect === "wake" ? `wakes ${name}` : `lets ${name} sleep when unused`];
  });
  if (p.conditional) parts.push("only if its conditions are met");
  return parts.join(", ");
}

/** Heading for a list that is grouped by day. */
export function dayLabel(iso: string): string {
  const d = new Date(iso);
  const today = new Date();
  const yesterday = new Date();
  yesterday.setDate(today.getDate() - 1);
  if (d.toDateString() === today.toDateString()) return "Today";
  if (d.toDateString() === yesterday.toDateString()) return "Yesterday";
  return d.toLocaleDateString([], { weekday: "long", month: "short", day: "numeric" });
}
