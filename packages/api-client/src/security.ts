import type { Role } from "./index.js";

/** What access rules can take away. */
export type Permission =
  | "ssh"
  | "terminal"
  | "files"
  | "files_write"
  | "remote_desktop"
  | "ports"
  | "power"
  | "services"
  | "manage"
  | "security";

/** Takes permissions from a role or one user, on one device or on all. */
export interface AccessRule {
  id: string;
  /** Empty for all devices. */
  device_id: string;
  /** Empty when the rule is for a role. */
  user_id: string;
  role: Role | "";
  denied: Permission[];
  created_by: string;
  created_at: string;
}

/** What the rules take from the signed-in user. */
export interface MyPermissions {
  denied: Permission[];
  denied_on: Record<string, Permission[]>;
}

// ---------- changes ----------

export type RootLogin = "no" | "prohibit-password" | "yes";

export interface FirewallRule {
  id: string;
  action: "allow" | "deny";
  protocol: "tcp" | "udp";
  port: number;
  port_end?: number;
  /** A network such as 192.168.1.0/24; empty for everywhere. */
  source?: string;
  interface?: string;
  label?: string;
}

export interface SSHSettings {
  password_auth?: boolean;
  root_login?: RootLogin;
  pubkey_auth?: boolean;
  ports?: number[];
  allow_users?: string[];
  max_auth_tries?: number;
  x11_forwarding?: boolean;
}

export interface FirewallSettings {
  enabled?: boolean;
  default_inbound?: "deny" | "allow";
  stealth?: boolean;
  rules?: FirewallRule[];
}

/** Typed settings only: there is no field for a command. */
export interface SecurityChangeSettings {
  ssh?: SSHSettings;
  firewall?: FirewallSettings;
}

export interface SecurityStep {
  setting: string;
  from: string;
  to: string;
  /** The step lowers the protection. */
  weakens?: boolean;
}

export type SecurityChangeStatus = "waiting" | "checking" | "applying" | "verifying" | "confirm" | "kept" | "undone" | "refused" | "failed";

export interface SecurityCheck {
  name: string;
  result: "ok" | "failed" | "skipped";
  detail?: string;
}

export interface SecurityChange {
  id: string;
  device_id: string;
  kind: "change" | "restore";
  mode: "helper" | "manual";
  status: SecurityChangeStatus;
  change: SecurityChangeSettings;
  backup_id?: string;
  steps: SecurityStep[];
  checks: SecurityCheck[];
  message?: string;
  requested_by: string;
  deadline?: string;
  created_at: string;
  updated_at: string;
}

/** How a change can reach a device and, if not on its own, why. */
export interface ChangeMode {
  mode: "helper" | "manual" | "none";
  reason?: string;
}

export interface SecurityPlan {
  mode: ChangeMode;
  steps: SecurityStep[];
  warnings: string[];
  refusal: { code: string; message: string } | null;
  /** False when only the server compared the values. */
  checked_on_device: boolean;
}

// ---------- reports ----------

export interface SSHConfig {
  password_auth: boolean;
  root_login: RootLogin | string;
  pubkey_auth: boolean;
  ports: number[] | null;
  allow_users: string[] | null;
  max_auth_tries: number;
  x11_forwarding: boolean;
  overrides?: string[];
}

export interface FirewallState {
  engine: "ufw" | "firewalld" | "macos" | "windows" | string;
  enabled?: boolean;
  default_inbound?: "deny" | "allow";
  stealth?: boolean;
  rules: FirewallRule[] | null;
  /** Rules Orbit did not make, as the firewall prints them. */
  foreign: string[] | null;
  /** False when only an administrator can see all rules. */
  complete: boolean;
  features: ("enable" | "default" | "stealth" | "rules" | string)[] | null;
  note?: string;
}

export interface HelperBackup {
  id: string;
  change_id: string;
  created_at: string;
  areas: string[];
  summary: string;
}

/** The optional privileged helper, as it describes itself. */
export interface HelperStatus {
  version: string;
  enabled: boolean;
  allow: string[];
  allow_weaken: boolean;
  key_id: string;
  pending?: { change_id: string; backup_id: string; deadline: string };
  backups: HelperBackup[] | null;
}

export interface OpenPort {
  port: number;
  address: string;
  scope: "loopback" | "tailnet" | "lan" | "any" | "public" | string;
  process?: string;
}

export interface TailscaleState {
  installed: boolean;
  state?: string;
  version?: string;
  name?: string;
  key_expiry?: string;
  peers: { name: string; os: string; online: boolean; path?: string }[] | null;
  served: string[] | null;
  funnel: string[] | null;
  ssh?: boolean;
  health: string[] | null;
}

export interface SecurityReport {
  collected_at: string;
  os: string;
  user: string;
  ssh?: { installed: boolean; running: boolean; config?: SSHConfig };
  keys: { type: string; bits?: number; fingerprint: string; comment: string; options?: string; managed: boolean }[] | null;
  firewall?: FirewallState;
  ports: OpenPort[] | null;
  public_ip: boolean;
  tailscale?: TailscaleState;
  updates?: { total: number; security?: number; items: string[] | null; reboot: boolean; automatic?: boolean; checked_at?: string };
  logins?: { failed: number; sources: { address: string; user: string; count: number }[] | null };
  sessions: { user: string; line: string; from?: string }[] | null;
  accounts: { name: string; admin: boolean }[] | null;
  privileged?: { total: number; other: string[] | null };
  protection: { disk_encryption?: boolean; secure_boot?: boolean; system_integrity?: boolean; program_check?: boolean };
  helper: { installed: boolean; error?: string; status?: HelperStatus };
  /** Parts that could not be read, with the reason. */
  unknown: Record<string, string> | null;
  /** Ports of apps that an administrator opened beyond the tailnet. Missing from older agents. */
  opened?: { port: number; protocol: "tcp" | "udp"; reach: "home" | "public"; name: string }[];
}

export type Severity = "critical" | "high" | "medium" | "low" | "info";
export type SecurityGrade = "good" | "fair" | "at_risk" | "";

export interface SecurityFinding {
  id: string;
  area: "ssh" | "firewall" | "network" | "system" | "keys";
  severity: Severity;
  title: string;
  detail: string;
  advice: string;
  /** A change Orbit can make, where one exists. */
  fix?: SecurityChangeSettings;
}

export interface SecuritySummary {
  device_id: string;
  supported: boolean;
  checked_at?: string;
  score: number;
  /** Empty without a report. */
  grade: SecurityGrade;
  counts: Partial<Record<Severity, number>>;
  unchecked: number;
  policy_id?: string;
  drift: number;
  helper: "none" | "off" | "on" | "error";
  ssh_keys: boolean;
  change_id?: string;
  change_status?: SecurityChangeStatus;
  top: string[];
}

export interface SecurityOverview {
  devices: SecuritySummary[];
  /** Short form of the key that signs changes; the helper shows the same. */
  key_id: string;
  helper_available: boolean;
  helper_version: string;
}

export interface DeviceSecurity {
  supported: boolean;
  ssh_keys: boolean;
  key_id: string;
  /** Whether this server has a signed helper program for devices. */
  helper_available: boolean;
  report: SecurityReport | null;
  rating?: { score: number; grade: SecurityGrade; findings: SecurityFinding[]; unchecked: string[] };
  policy?: SecurityPolicy | null;
  drift?: SecurityStep[];
  drift_fix?: SecurityChangeSettings;
  modes?: { ssh: ChangeMode; firewall: ChangeMode };
  changes: SecurityChange[];
}

export interface SecurityPolicy {
  id: string;
  name: string;
  description: string;
  built_in: boolean;
  settings: SecurityChangeSettings;
  created_at: string;
  updated_at: string;
  device_ids: string[] | null;
}

// ---------- SSH keys ----------

/** A public key that Orbit puts on devices. Private keys never reach the server. */
export interface SSHKey {
  id: string;
  label: string;
  public_key: string;
  fingerprint: string;
  type: string;
  /** Networks the key works from; empty for everywhere. */
  from: string[] | null;
  expires_at?: string;
  revoked_at?: string;
  replaced_by?: string;
  created_by: string;
  created_at: string;
  devices: { device_id: string; state: "pending" | "active" | "removing" | "removed"; message?: string; synced_at?: string }[] | null;
}
