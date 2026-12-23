import { AppWindow, Boxes, BrainCircuit, Gamepad2, Terminal, type LucideIcon } from "lucide-react";
import type { Device, Gpu, ServiceId, ServiceInfo, ServiceStatus } from "@compute-hub/api-client";
import type { Tone } from "@compute-hub/ui";

export const SERVICE_META: Record<ServiceId, { label: string; icon: LucideIcon; blurb: string }> = {
  ollama: { label: "Ollama", icon: BrainCircuit, blurb: "Local LLM runtime" },
  docker: { label: "Docker", icon: Boxes, blurb: "Container engine" },
  sshd: { label: "SSH server", icon: Terminal, blurb: "Remote shell over Tailscale" },
  sunshine: { label: "Sunshine", icon: Gamepad2, blurb: "Game-streaming host for Moonlight" },
  app: { label: "Applications", icon: AppWindow, blurb: "Programs and services registered on the device" },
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
  return (d.services ?? []).filter((s) => s.status !== "not_installed");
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
