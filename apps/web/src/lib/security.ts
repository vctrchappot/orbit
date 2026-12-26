import { formatRelativeTime } from "@compute-hub/api-client";
import type {
  FirewallRule,
  Permission,
  RootLogin,
  SecurityChangeSettings,
  SecurityChangeStatus,
  SecurityGrade,
  Severity,
  SSHKey,
  SecurityReport,
} from "@compute-hub/api-client";

/** Every address inside a Tailscale network. */
export const TAILNET = "100.64.0.0/10";

export const GRADE: Record<Exclude<SecurityGrade, "">, { label: string; tone: "success" | "warning" | "danger" }> = {
  good: { label: "Good", tone: "success" },
  fair: { label: "Could be better", tone: "warning" },
  at_risk: { label: "At risk", tone: "danger" },
};

export const SEVERITY: Record<Severity, { label: string; tone: "neutral" | "warning" | "danger"; points: number }> = {
  critical: { label: "Critical", tone: "danger", points: 40 },
  high: { label: "Important", tone: "danger", points: 20 },
  medium: { label: "Medium", tone: "warning", points: 10 },
  low: { label: "Minor", tone: "neutral", points: 4 },
  info: { label: "Note", tone: "neutral", points: 0 },
};

export const PERMISSIONS: Record<Permission, { label: string; text: string }> = {
  terminal: { label: "Terminal", text: "Open a terminal in Orbit" },
  ssh: { label: "SSH", text: "Open SSH sessions through Orbit" },
  files: { label: "Files", text: "See and download files" },
  files_write: { label: "Upload files", text: "Upload and replace files" },
  remote_desktop: { label: "Screen", text: "See and control the screen" },
  ports: { label: "Ports", text: "Open ports of the device" },
  power: { label: "Power", text: "Wake, lock, sleep, restart, shut down" },
  services: { label: "Programs", text: "Start and stop programs" },
  manage: { label: "Device settings", text: "Rename, update, delete, new tokens" },
  security: { label: "Security", text: "See and change security settings" },
};

export const PERMISSION_ORDER = Object.keys(PERMISSIONS) as Permission[];

export const CHANGE_STATUS: Record<SecurityChangeStatus, { label: string; tone: "neutral" | "success" | "warning" | "danger" | "accent" }> = {
  waiting: { label: "Waiting for you at the device", tone: "warning" },
  checking: { label: "Testing the ways in", tone: "accent" },
  applying: { label: "Applying", tone: "accent" },
  verifying: { label: "Checking the result", tone: "accent" },
  confirm: { label: "Waiting for your confirmation", tone: "warning" },
  kept: { label: "In effect", tone: "success" },
  undone: { label: "Undone", tone: "neutral" },
  refused: { label: "Not applied", tone: "neutral" },
  failed: { label: "Failed", tone: "danger" },
};

export function changeOpen(status: SecurityChangeStatus): boolean {
  return status === "waiting" || status === "checking" || status === "applying" || status === "verifying" || status === "confirm";
}

export const FIREWALL_NAME: Record<string, string> = { ufw: "ufw", firewalld: "firewalld", macos: "macOS firewall", windows: "Windows firewall" };
export const ROOT_LOGIN: Record<string, string> = { no: "Off", "forced-commands-only": "Only for fixed commands", "prohibit-password": "Only with a key", yes: "Also with a password" };
export const SCOPE: Record<string, { label: string; open: boolean }> = {
  loopback: { label: "This device only", open: false },
  tailnet: { label: "Tailscale only", open: false },
  lan: { label: "Home network", open: true },
  any: { label: "Every network", open: true },
  public: { label: "Internet", open: true },
};

export function describeRule(r: FirewallRule): string {
  const port = r.port_end && r.port_end > r.port ? `${r.port}–${r.port_end}` : String(r.port);
  const from = r.source === TAILNET ? "from Tailscale" : r.source ? `from ${r.source}` : r.interface ? "" : "from everywhere";
  return [r.action === "allow" ? "Let in" : "Block", r.protocol.toUpperCase(), port, from, r.interface ? `on ${r.interface}` : ""].filter(Boolean).join(" ");
}

// ---------- the form ----------

type OnOff = "" | "on" | "off";

/** The form as typed. An empty value says nothing about a setting. */
export interface SettingsDraft {
  password: OnOff;
  pubkey: OnOff;
  root: "" | RootLogin;
  ports: string;
  users: string;
  tries: string;
  x11: OnOff;
  firewall: OnOff;
  inbound: "" | "deny" | "allow";
  stealth: OnOff;
  rules: FirewallRule[] | null;
}

export const EMPTY_DRAFT: SettingsDraft = {
  password: "",
  pubkey: "",
  root: "",
  ports: "",
  users: "",
  tries: "",
  x11: "",
  firewall: "",
  inbound: "",
  stealth: "",
  rules: null,
};

const onOff = (v?: boolean): OnOff => (v === undefined ? "" : v ? "on" : "off");

export function settingsDraft(s: SecurityChangeSettings): SettingsDraft {
  return {
    password: onOff(s.ssh?.password_auth),
    pubkey: onOff(s.ssh?.pubkey_auth),
    root: s.ssh?.root_login ?? "",
    ports: (s.ssh?.ports ?? []).join(", "),
    users: (s.ssh?.allow_users ?? []).join(", "),
    tries: s.ssh?.max_auth_tries ? String(s.ssh.max_auth_tries) : "",
    x11: onOff(s.ssh?.x11_forwarding),
    firewall: onOff(s.firewall?.enabled),
    inbound: s.firewall?.default_inbound ?? "",
    stealth: onOff(s.firewall?.stealth),
    rules: s.firewall?.rules ?? null,
  };
}

/** How a device is set up now, in the form. */
export function reportDraft(r: SecurityReport): SettingsDraft {
  const c = r.ssh?.config;
  const f = r.firewall;
  return settingsDraft({
    ssh: c && {
      password_auth: c.password_auth,
      pubkey_auth: c.pubkey_auth,
      root_login: c.root_login as RootLogin,
      ports: c.ports ?? [],
      allow_users: c.allow_users ?? [],
      max_auth_tries: c.max_auth_tries,
      x11_forwarding: c.x11_forwarding,
    },
    firewall: f && { enabled: f.enabled, default_inbound: f.default_inbound, stealth: f.stealth, rules: f.rules ?? [] },
  });
}

const words = (v: string) => v.split(/[\s,]+/).filter(Boolean);

/** What the form changes compared with where it started, or why it cannot be used. */
export function draftChange(base: SettingsDraft, draft: SettingsDraft): { change: SecurityChangeSettings; error: string } {
  const ssh: NonNullable<SecurityChangeSettings["ssh"]> = {};
  const firewall: NonNullable<SecurityChangeSettings["firewall"]> = {};
  const fail = (error: string) => ({ change: {}, error });
  const differs = (key: keyof SettingsDraft) => JSON.stringify(base[key]) !== JSON.stringify(draft[key]);

  if (differs("password") && draft.password) ssh.password_auth = draft.password === "on";
  if (differs("pubkey") && draft.pubkey) ssh.pubkey_auth = draft.pubkey === "on";
  if (differs("root") && draft.root) ssh.root_login = draft.root;
  if (differs("x11") && draft.x11) ssh.x11_forwarding = draft.x11 === "on";
  if (words(base.ports).join() !== words(draft.ports).join()) {
    const ports = words(draft.ports);
    if (ports.length === 0) return fail("SSH needs at least one port.");
    if (ports.length > 4) return fail("SSH can listen on at most four ports.");
    if (ports.some((p) => !/^\d+$/.test(p) || Number(p) < 1 || Number(p) > 65535)) return fail("A port is a number from 1 to 65535.");
    ssh.ports = ports.map(Number);
  }
  if (words(base.users).join() !== words(draft.users).join()) ssh.allow_users = words(draft.users);
  if (differs("tries")) {
    const n = Number(draft.tries);
    if (!Number.isInteger(n) || n < 1 || n > 20) return fail("The number of attempts must be between 1 and 20.");
    ssh.max_auth_tries = n;
  }
  if (draft.password === "off" && draft.pubkey === "off") return fail("Password and key login cannot both be off.");

  if (differs("firewall") && draft.firewall) firewall.enabled = draft.firewall === "on";
  if (differs("inbound") && draft.inbound) firewall.default_inbound = draft.inbound;
  if (differs("stealth") && draft.stealth) firewall.stealth = draft.stealth === "on";
  if (differs("rules") && draft.rules) firewall.rules = draft.rules;

  const change: SecurityChangeSettings = {};
  if (Object.keys(ssh).length > 0) change.ssh = ssh;
  if (Object.keys(firewall).length > 0) change.firewall = firewall;
  return { change, error: "" };
}

export function isEmptyChange(c: SecurityChangeSettings): boolean {
  return !c.ssh && !c.firewall;
}

/** The settings of a profile in words. */
export function describeSettings(s: SecurityChangeSettings): string[] {
  const out: string[] = [];
  const d = settingsDraft(s);
  if (d.password) out.push(`Password login ${d.password}`);
  if (d.pubkey) out.push(`Key login ${d.pubkey}`);
  if (d.root) out.push(`Root login ${ROOT_LOGIN[d.root].toLowerCase()}`);
  if (d.ports) out.push(`SSH port ${d.ports}`);
  if (s.ssh?.allow_users) out.push(d.users ? `Only ${d.users} may sign in` : "Everybody may sign in");
  if (d.tries) out.push(`${d.tries} attempts per connection`);
  if (d.x11) out.push(`X11 forwarding ${d.x11}`);
  if (d.firewall) out.push(`Firewall ${d.firewall}`);
  if (d.inbound) out.push(d.inbound === "deny" ? "Other connections blocked" : "Other connections let in");
  if (d.stealth) out.push(`Stealth mode ${d.stealth}`);
  if (s.firewall?.rules) out.push(...s.firewall.rules.map(describeRule));
  return out;
}

/** A network such as 192.168.1.0/24. The server checks it exactly. */
export function looksLikeNetwork(v: string): boolean {
  return /^(\d{1,3}(\.\d{1,3}){3}\/\d{1,2}|[0-9a-f:]+\/\d{1,3})$/i.test(v);
}

export type KeyState = "active" | "expiring" | "expired" | "replaced" | "revoked";

const SOON = 14 * 24 * 3600 * 1000;

export function keyState(k: SSHKey, now = Date.now()): KeyState {
  if (k.revoked_at) return "revoked";
  if (k.replaced_by) return "replaced";
  if (!k.expires_at) return "active";
  const left = Date.parse(k.expires_at) - now;
  return left <= 0 ? "expired" : left < SOON ? "expiring" : "active";
}

/** "4:07", for a deadline. */
export function countdown(deadline: string, now: number): string {
  const s = Math.max(0, Math.round((Date.parse(deadline) - now) / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

/** "3 Jan 2027": no reader has to guess which number is the month. */
export function dateText(iso: string): string {
  return new Date(iso).toLocaleDateString("en-GB", { day: "numeric", month: "short", year: "numeric" });
}

/** A relative time inside a sentence: "just now", "5m ago". */
export function ago(iso: string): string {
  return formatRelativeTime(iso).replace(/^J/, "j");
}

/** A message from a device as a sentence. */
export function sentence(v: string): string {
  const t = v.trim();
  return t.charAt(0).toUpperCase() + t.slice(1) + (/[.!?]$/.test(t) ? "" : ".");
}
