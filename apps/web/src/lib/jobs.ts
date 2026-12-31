import { CirclePlay, CircleStop, Download, Eraser, Lock, LockOpen, MonitorUp, Power, Radio, RefreshCw, RotateCcw, RotateCw, Zap, type LucideIcon } from "lucide-react";
import type { Device, DeviceAction, WakeRequest } from "@compute-hub/api-client";
import type { Tone } from "@compute-hub/ui";

export const ACTION_ICONS: Record<string, LucideIcon> = {
  ping_agent: Radio,
  refresh_metrics: RefreshCw,
  lock_screen: Lock,
  wake_screen: MonitorUp,
  unlock_screen: LockOpen,
  sleep: Zap,
  restart: RotateCcw,
  shutdown: Power,
  service_start: CirclePlay,
  service_stop: CircleStop,
  service_restart: RotateCw,
  model_unload: Eraser,
  update_agent: Download,
};

const ACTION_FALLBACK_LABEL: Record<string, string> = {
  ping_agent: "Ping agent",
  refresh_metrics: "Refresh metrics",
  update_agent: "Update agent",
  lock_screen: "Lock screen",
  wake_screen: "Wake screen",
  unlock_screen: "Unlock screen",
  sleep: "Sleep",
  restart: "Restart",
  shutdown: "Shut down",
  service_start: "Start service",
  service_stop: "Stop service",
  service_restart: "Restart service",
  model_unload: "Unload model",
};

const SERVICE_VERB: Record<string, string> = {
  service_start: "Start",
  service_stop: "Stop",
  service_restart: "Restart",
  model_unload: "Unload",
};

const SERVICE_NAME: Record<string, string> = { ollama: "Ollama", docker: "container" };

export function actionLabel(id: string, defs?: Array<{ id: string; label: string }>): string {
  return defs?.find((d) => d.id === id)?.label ?? ACTION_FALLBACK_LABEL[id] ?? id.replace(/_/g, " ");
}

/** Specific label for a recorded action, e.g. "Restart container open-webui" or "Unload llama3.2:3b". */
export function describeAction(a: DeviceAction, defs?: Array<{ id: string; label: string }>, device?: Device): string {
  const verb = SERVICE_VERB[a.action_type];
  if (!verb) return actionLabel(a.action_type, defs);
  const service = typeof a.params?.service === "string" ? a.params.service : "";
  const target = typeof a.params?.target === "string" ? a.params.target : "";
  if (a.action_type === "model_unload") return `Unload ${target || "model"}`;
  if (service === "docker") {
    const name = device?.services
      ?.find((s) => s.id === "docker")
      ?.containers?.find((c) => c.id.startsWith(target))?.name;
    return `${verb} container ${name ?? target.slice(0, 12)}`;
  }
  if (service === "app") {
    const app = device?.services?.find((s) => s.id === "app")?.apps?.find((x) => x.id === target);
    return `${verb} ${app?.name ?? target}`;
  }
  return `${verb} ${SERVICE_NAME[service] ?? service}`;
}

export function actionTone(status: DeviceAction["status"]): Tone {
  if (status === "succeeded") return "success";
  if (status === "queued" || status === "dispatched") return "info";
  if (status === "unsupported") return "neutral";
  return "danger";
}

export function actionStatusLabel(status: DeviceAction["status"]): string {
  return status === "timeout" ? "timed out" : status;
}

export function wakeTone(status: WakeRequest["status"]): Tone {
  if (status === "reconnected") return "success";
  if (status === "sent") return "warning";
  return "danger";
}

/** "sent" only means the magic packet left the control plane; it never implies the device woke. */
export function wakeStatusLabel(status: WakeRequest["status"]): string {
  if (status === "sent") return "awaiting agent";
  if (status === "reconnected") return "back online";
  return status.replace(/_/g, " ");
}
