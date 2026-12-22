import {
  CircleAlert,
  KeyRound,
  LogIn,
  Pencil,
  Plug,
  Power,
  ShieldX,
  Unplug,
  Zap,
  type LucideIcon,
} from "lucide-react";
import type { AuditLog } from "@compute-hub/api-client";
import type { Tone } from "@compute-hub/ui";

const LABELS: Record<string, string> = {
  "auth.login": "Signed in",
  "auth.logout": "Signed out",
  "auth.login_failed": "Failed sign-in",
  "auth.setup_completed": "Admin account created",
  "agent.enrolled": "Agent enrolled",
  "agent.enroll_failed": "Enrollment rejected",
  "agent.connected": "Agent connected",
  "agent.disconnected": "Agent disconnected",
  "agent.revoked": "Agent credentials revoked",
  "enrollment_token.created": "Enrollment token created",
  "enrollment_token.revoked": "Enrollment token revoked",
  "device.created": "Device registered",
  "device.updated": "Device updated",
  "device.deleted": "Device deleted",
  "device.wake": "Wake-on-LAN sent",
  "device.wake_reconnected": "Woke and reconnected",
  "agent.auth_failed": "Agent authentication failed",
  "auth.setup_failed": "Setup attempt rejected",
  "authz.denied": "Permission denied",
  "device.action.service_start": "Service started",
  "device.action.service_stop": "Service stopped",
  "device.action.service_restart": "Service restarted",
  "device.action.model_unload": "Model unloaded",
  "device.action.update_agent": "Agent update requested",
  "session.ssh.created": "SSH session requested",
  "session.ssh.opened": "SSH session opened",
  "session.ssh.closed": "SSH session closed",
  "session.ssh.failed": "SSH session failed",
  "session.terminated": "Session terminated",
  "session.launch.vnc": "Screen Sharing launched",
  "session.launch.rdp": "Remote Desktop launched",
  "session.launch.moonlight": "Moonlight launched",
  "files.list": "Directory listed",
  "files.read": "File accessed",
  "files.upload": "File uploaded",
  "workflow.created": "Workflow created",
  "workflow.updated": "Workflow updated",
  "workflow.deleted": "Workflow deleted",
  "workflow.run": "Workflow triggered",
  "workflow.scheduled_run": "Scheduled workflow triggered",
  "job.cancelled": "Job cancelled",
  "api_token.created": "MCP / API token created",
  "api_token.revoked": "MCP / API token revoked",
  "authz.token_scope_denied": "API token scope denied",
  "device.probe": "Network reachability probed",
  "network.probe_all": "Fleet network probed",
};

/** Human label for an audit action; falls back to a readable form of the raw key. */
export function auditLabel(action: string): string {
  if (LABELS[action]) return LABELS[action];
  if (action.startsWith("device.action.")) {
    const name = action.slice("device.action.".length).replace(/_/g, " ");
    return `Action: ${name}`;
  }
  const s = action.replace(/[._]/g, " ");
  return s.charAt(0).toUpperCase() + s.slice(1);
}

export function auditIcon(a: AuditLog): LucideIcon {
  if (a.outcome !== "success") return a.outcome === "denied" ? ShieldX : CircleAlert;
  if (a.action.startsWith("auth.")) return LogIn;
  if (a.action === "agent.connected" || a.action === "agent.enrolled") return Plug;
  if (a.action.startsWith("agent.")) return Unplug;
  if (a.action.startsWith("enrollment_token")) return KeyRound;
  if (a.action.includes("wake")) return Power;
  if (a.action.startsWith("device.action")) return Zap;
  return Pencil;
}

export function outcomeTone(outcome: string): Tone {
  return outcome === "success" ? "success" : outcome === "denied" ? "warning" : "danger";
}

export function actorLabel(a: AuditLog): string {
  return a.actor_email || (a.actor_type === "agent" ? "Agent" : a.actor_type || "System");
}
