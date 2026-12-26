import {
  Activity,
  AppWindow,
  Boxes,
  BrainCircuit,
  ChartLine,
  Clapperboard,
  Container,
  Database,
  FolderSync,
  Gamepad2,
  House,
  Images,
  Layers,
  Terminal,
  type LucideIcon,
} from "lucide-react";
import type { Device, Gpu, ServiceId, ServiceInfo, ServiceStatus } from "@compute-hub/api-client";
import type { Tone } from "@compute-hub/ui";

export const SERVICE_META: Record<ServiceId, { label: string; icon: LucideIcon; blurb: string }> = {
  app: { label: "Applications", icon: AppWindow, blurb: "Programs found or registered on the device" },
  docker: { label: "Docker", icon: Boxes, blurb: "Container engine" },
  sshd: { label: "SSH server", icon: Terminal, blurb: "Remote shell over Tailscale" },
  sunshine: { label: "Sunshine", icon: Gamepad2, blurb: "Game-streaming host for Moonlight" },
  ollama: { label: "Ollama", icon: BrainCircuit, blurb: "Local LLM runtime" },
  plex: { label: "Plex", icon: Clapperboard, blurb: "Media server" },
  jellyfin: { label: "Jellyfin", icon: Clapperboard, blurb: "Media server" },
  immich: { label: "Immich", icon: Images, blurb: "Photo library" },
  homeassistant: { label: "Home Assistant", icon: House, blurb: "Smart home" },
  syncthing: { label: "Syncthing", icon: FolderSync, blurb: "File synchronisation" },
  uptimekuma: { label: "Uptime Kuma", icon: Activity, blurb: "Uptime monitoring" },
  grafana: { label: "Grafana", icon: ChartLine, blurb: "Dashboards" },
  portainer: { label: "Portainer", icon: Container, blurb: "Container management" },
  postgres: { label: "PostgreSQL", icon: Database, blurb: "Database" },
  redis: { label: "Redis", icon: Database, blurb: "In-memory database" },
  system: { label: "System services", icon: Layers, blurb: "What the system of this device keeps running" },
  process: { label: "Process", icon: Terminal, blurb: "" },
};

export const SERVICE_STATUS: Record<ServiceStatus, { label: string; tone: Tone }> = {
  running: { label: "Running", tone: "success" },
  stopped: { label: "Stopped", tone: "neutral" },
  not_installed: { label: "Not installed", tone: "neutral" },
  unknown: { label: "Unknown", tone: "warning" },
};

export function serviceMeta(id: string) {
  return SERVICE_META[id as ServiceId] ?? { label: id, icon: Boxes, blurb: "" };
}

/** Services worth showing: installed (or in an unknown state). */
export function installedServices(d: Device): ServiceInfo[] {
  const order = Object.keys(SERVICE_META);
  return (d.services ?? [])
    .filter((s) => s.status !== "not_installed")
    .sort((a, b) => order.indexOf(a.id) - order.indexOf(b.id));
}

/** Short name for a container target (12-char ID) used in labels. */
export function shortId(id: string): string {
  return id.slice(0, 12);
}

export function gpuVendorLabel(v: string): string {
  return ({ apple: "Apple", nvidia: "NVIDIA", amd: "AMD", intel: "Intel" } as Record<string, string>)[v] ?? "GPU";
}

/** The adapter most worth showing in summaries: highest utilization, else most VRAM. */
export function primaryGpu(d: Device): Gpu | null {
  const gpus = d.metrics?.gpus ?? [];
  if (gpus.length === 0) return null;
  return [...gpus].sort(
    (a, b) =>
      (b.utilization_percent ?? -1) - (a.utilization_percent ?? -1) ||
      (b.memory_total_bytes ?? 0) - (a.memory_total_bytes ?? 0)
  )[0];
}

export function gpuMemPercent(g: Gpu): number | null {
  if (g.memory_used_bytes == null || !g.memory_total_bytes) return null;
  return (g.memory_used_bytes / g.memory_total_bytes) * 100;
}

export const GPU_SOURCE_TEXT: Record<string, string> = {
  ioreg: "macOS IOAccelerator statistics",
  "nvidia-smi": "nvidia-smi",
  sysfs: "Linux amdgpu sysfs",
  registry: "Windows registry (name and VRAM only)",
};
