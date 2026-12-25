import { Cpu, Laptop, Monitor, Server, type LucideIcon } from "lucide-react";
import type { Device, WakeRequest, WolSupport } from "@compute-hub/api-client";
import type { Tone } from "@compute-hub/ui";

export function deviceIcon(kind: Device["kind"]): LucideIcon {
  switch (kind) {
    case "laptop":
      return Laptop;
    case "desktop":
      return Monitor;
    case "server":
      return Server;
    default:
      return Cpu;
  }
}

export function osLabel(os: string): string {
  switch (os.toLowerCase()) {
    case "darwin":
      return "macOS";
    case "windows":
      return "Windows";
    case "linux":
      return "Linux";
    default:
      return os || "Unknown OS";
  }
}

/** One-line platform summary, preferring the agent-reported version string. */
export function platformLine(d: Device): string {
  const os = d.os_version || osLabel(d.os);
  return [os, d.arch].filter(Boolean).join(" · ");
}

export const WOL_META: Record<WolSupport, { label: string; tone: Tone }> = {
  supported: { label: "Verified", tone: "success" },
  limited: { label: "Limited", tone: "warning" },
  unsupported: { label: "Unsupported", tone: "danger" },
  unknown: { label: "Unverified", tone: "neutral" },
};

export type WakeBlocker = "demo" | "no-mac" | "online" | "unsupported" | null;

export function wakeBlocker(d: Device): WakeBlocker {
  if (d.is_demo) return "demo";
  if (d.status === "online") return "online";
  if (!d.mac_address) return "no-mac";
  if (d.wol_supported === "unsupported") return "unsupported";
  return null;
}

export const WAKE_BLOCKER_TEXT: Record<Exclude<WakeBlocker, null>, string> = {
  demo: "Wake is disabled for demo devices",
  "no-mac": "Add the Ethernet MAC address in Edit to enable wake",
  online: "Device is already online",
  unsupported: "Wake-on-LAN is marked unsupported for this device",
};

/** The newest wake request for a device that is still awaiting the agent's return. */
export function pendingWake(deviceId: string, wakes: WakeRequest[]): WakeRequest | null {
  const latest = wakes
    .filter((w) => w.device_id === deviceId)
    .sort((a, b) => b.sent_at.localeCompare(a.sent_at))[0];
  if (!latest || latest.status !== "sent") return null;
  // Only treat recent dispatches as in-flight; older ones are history, not progress.
  return Date.now() - new Date(latest.sent_at).getTime() < 15 * 60_000 ? latest : null;
}

export function absoluteTime(iso?: string | null): string {
  if (!iso) return "Never";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleString([], { dateStyle: "medium", timeStyle: "medium" });
}

export function formatElapsed(fromIso: string, now = Date.now()): string {
  const s = Math.max(0, Math.round((now - new Date(fromIso).getTime()) / 1000));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  return `${m}m ${String(s % 60).padStart(2, "0")}s`;
}

export function memPercent(d: Device): number | null {
  const m = d.metrics;
  return m?.memory_used_bytes && m?.memory_total_bytes ? (m.memory_used_bytes / m.memory_total_bytes) * 100 : null;
}

export function diskPercent(d: Device): number | null {
  const m = d.metrics;
  return m?.disk_used_bytes && m?.disk_total_bytes ? (m.disk_used_bytes / m.disk_total_bytes) * 100 : null;
}

const STATUS_ORDER: Record<Device["status"], number> = { online: 0, waking: 1, sleeping: 2, offline: 3, unknown: 4 };

/** Real devices first, then by liveness, then name. */
export function sortDevices(list: Device[]): Device[] {
  return [...list].sort(
    (a, b) =>
      Number(a.is_demo) - Number(b.is_demo) ||
      STATUS_ORDER[a.status] - STATUS_ORDER[b.status] ||
      a.name.localeCompare(b.name)
  );
}

/** Manual values win; otherwise what the agent's network report shows. */
export function lanAddress(d: Device): string {
  return d.lan_ip || d.detected_lan_ip || "";
}

export function tailnetAddress(d: Device): string {
  return d.tailscale_ip || d.detected_tailscale_ip || "";
}

/** Name, middle and value or action: every device and load row shares these columns. */
export const ROW_COLUMNS = "md:grid md:grid-cols-[13rem_minmax(0,1fr)_7.5rem] md:items-center md:gap-x-6";

export type DeviceSection = "overview" | "energy" | "services" | "files" | "remote" | "security" | "activity" | "settings";

/** Address of a device's tab. "terminal" opens the Remote tab and asks for the password. */
export function deviceHref(id: string, section?: DeviceSection | "terminal"): string {
  return `/devices/${id}${section && section !== "overview" ? `#${section}` : ""}`;
}
