import type {
  AccessRule,
  DeviceSecurity,
  MyPermissions,
  Permission,
  SecurityChange,
  SecurityChangeSettings,
  SecurityOverview,
  SecurityPlan,
  SecurityPolicy,
  SSHKey,
} from "./security.js";

export * from "./security.js";
import type { DeviceEnergy, DevicePower, EnergyMeterInput, EnergyOverview, EnergyPeriod, EnergySettings, EnergySettingsInput, EnergyTariff, PowerKind } from "./energy.js";
export * from "./energy.js";
import type { ServiceAccount, ServiceAccountPayload, ServiceCredential, ServiceSettings } from "./service-accounts.js";
export * from "./service-accounts.js";

export type Role = "admin" | "operator" | "viewer";
export type DeviceStatus = "online" | "offline" | "sleeping" | "waking" | "unknown";
export type WolSupport = "supported" | "limited" | "unsupported" | "unknown";

export interface User {
  id: string;
  email: string;
  name: string;
  role: Role;
  created_at: string;
  updated_at: string;
  last_login_at?: string;
  /** Locked out by an administrator. */
  disabled?: boolean;
}

export interface AuthStatus {
  needs_setup: boolean;
  setup_token_enabled: boolean;
  authenticated: boolean;
  user: User | null;
  version: string;
}

export interface FileRootCapability {
  id: string;
  label: string;
  read_only: boolean;
}

/** What a device with --allow-ci grants to CI jobs. */
export interface CICapability {
  runtime: string;
  rootless: boolean;
  arch: "x64" | "arm64";
  cpus: number;
  memory_mb: number;
  max_jobs: number;
  running?: string[];
  problem?: string;
}

export interface CIJob {
  id: number;
  repo: string;
  run_id: number;
  name: string;
  workflow: string;
  branch: string;
  url: string;
  labels: string[];
  status: "queued" | "in_progress" | "completed";
  conclusion?: string;
  runner_name?: string;
  /** Why the job is still waiting. */
  note?: string;
  queued_at: string;
  updated_at: string;
}

export interface CIRunner {
  name: string;
  device_id: string;
  repo: string;
  labels: string[];
  cpus: number;
  memory_mb: number;
  status: "starting" | "running" | "done" | "failed";
  message?: string;
  created_at: string;
  finished_at?: string;
}

export interface CINode {
  device_id: string;
  name: string;
  online: boolean;
  primary: boolean;
  enabled: boolean;
  ci: CICapability;
  active_jobs: number;
}

export interface CIOverview {
  settings: { repos: string[]; has_token: boolean; enabled: boolean; suspend_minutes: number };
  error: string;
  /** Repositories that are not served right now, with the reason. */
  repo_errors: Record<string, string>;
  polled_at?: string;
  jobs: CIJob[];
  runners: CIRunner[];
  nodes: CINode[];
  sizes: { name: string; cpus: number; memory_mb: number; max_minutes: number }[];
}

export interface DeviceCapabilities {
  ci?: CICapability;
  actions: string[];
  power_actions_enabled: boolean;
  /** Mirrors the agent's local --allow-service-control opt-in (v0.3+). */
  terminal?: boolean;
  tunnels?: boolean;
  /** Whether a VNC server answers on the device; absent for older agents. */
  screen_ready?: boolean;
  file_stream?: boolean;
  service_control_enabled?: boolean;
  /** Owner-allowlisted directory roots exposed by the agent (v0.4+). */
  file_roots?: FileRootCapability[];
  file_write_enabled?: boolean;
  /** Whether the agent can describe the security of its device. */
  security?: boolean;
  /** Mirrors the local --allow-ssh-keys opt-in. */
  ssh_keys?: boolean;
  /** The device allows workloads (--allow-workloads). */
  workloads?: boolean;
  /** Its agent can pass UDP on to them. */
  workload_udp?: boolean;
  metrics: string[];
}

export type GpuVendor = "apple" | "nvidia" | "amd" | "intel" | "other";

/** One GPU adapter. Absent values were not measurable on that platform. */
export interface Gpu {
  name: string;
  vendor: GpuVendor | string;
  utilization_percent?: number;
  memory_used_bytes?: number;
  memory_total_bytes?: number;
  /** Unified memory (Apple Silicon): used is GPU-resident system RAM, no VRAM total. */
  memory_shared?: boolean;
  temperature_c?: number;
  power_watts?: number;
  /** One chip with the processor: the value covers both. */
  power_includes_cpu?: boolean;
  core_count?: number;
  source: "ioreg" | "nvidia-smi" | "sysfs" | "registry" | string;
}

export type ServiceId =
  | "app"
  | "docker"
  | "sshd"
  | "sunshine"
  | "ollama"
  | "plex"
  | "jellyfin"
  | "immich"
  | "homeassistant"
  | "syncthing"
  | "uptimekuma"
  | "grafana"
  | "portainer"
  | "postgres"
  | "redis"
  /** What the device's own system keeps running, see units. */
  | "system"
  | "process";

/** A program or system service the device's owner registered on the device. */
export interface AppState {
  id: string;
  name: string;
  kind: "app" | "unit";
  state: ServiceStatus;
  port?: number;
}

/** A service that the system of a device keeps running. Orbit only shows it. */
export interface SystemUnit {
  /** What the system calls it, such as nginx.service. */
  id: string;
  name: string;
  state: "running" | "stopped" | "failed";
  /** Installed by hand, reachable or failed. The rest belongs to the system. */
  main: boolean;
  /** Runs for the account of the agent. */
  user?: boolean;
  ports?: UnitPort[];
  memory_bytes?: number;
  since?: string;
}

export interface UnitPort {
  port: number;
  /** Only the device itself can reach it. */
  local?: boolean;
  /** Answers like a website, with this title. */
  web?: boolean;
  title?: string;
}

/** What identifies a unit in a watch of the service "system". */
export const unitTarget = (u: SystemUnit) => (u.user ? `user/${u.id}` : u.id);

export interface Watch {
  service: ServiceId;
  target: string;
  attempts: number;
}

export interface ProcessInfo {
  pid: number;
  name: string;
  own: boolean;
  memory_bytes?: number;
  cpu_percent?: number;
}

export type NotificationKind = "message" | "device" | "service" | "workflow" | "security" | "ci" | "server";

/** One message Orbit sent. */
export interface OrbitNotification {
  id: number;
  kind: NotificationKind;
  title: string;
  message: string;
  /** Path within Orbit. */
  url: string;
  created_at: string;
}

export interface NotificationPreferences {
  muted: NotificationKind[];
  /** HH:MM on the clock of the server; both empty for no quiet hours. */
  quiet_from: string;
  quiet_to: string;
}

/** A browser that receives push messages. */
export interface PushDevice {
  id: string;
  label: string;
  created_at: string;
  delivered_at?: string;
  last_error?: string;
}

export interface NotificationSettings {
  /** Empty when the server cannot send push messages. */
  public_key: string;
  preferences: NotificationPreferences;
  subscriptions: PushDevice[];
  recent: OrbitNotification[];
  kinds: NotificationKind[];
  server_timezone: string;
}

export interface Issue {
  severity: "error" | "warning" | "info";
  device_id?: string;
  title: string;
  detail: string;
}

/** When devices were online, from their heartbeats, and what is scheduled next. */
export interface OnlineSpan {
  from: string;
  to: string;
}

/** How much of a period a device was online, as far as its heartbeats tell. */
export interface Uptime {
  /** Counting starts here: later than the period if the device was added within it. */
  from: string;
  online_seconds: number;
  total_seconds: number;
}

/** A time in which a device did not report, and why as far as it is known. */
export interface Gap {
  from: string;
  /** null while it lasts. */
  to: string | null;
  /** restart, shutdown, crash, off, sleep, agent, connection or core; empty if nothing is known. */
  kind: string;
  /** orbit, command, power_button or update. */
  cause?: string;
  by?: string;
}

export interface Timeline {
  from: string;
  to: string;
  online: Record<string, OnlineSpan[]>;
  /** Missing for devices without an agent. */
  uptime: Record<string, Uptime>;
  /** Missing where uptime is. */
  gaps?: Record<string, Gap[]>;
  planned: PlannedRun[];
}

export interface PlannedRun {
  at: string;
  workflow_id: string;
  workflow_name: string;
  devices: { id: string; effect: "wake" | "sleep_when_idle" | "run" }[];
  /** The start also depends on another device being online. */
  conditional: boolean;
}

export type ServiceStatus = "running" | "stopped" | "not_installed" | "unknown";
export type ServiceControl = "start" | "stop" | "restart" | "unload_model";

export interface OllamaModel {
  name: string;
  size_bytes?: number;
  vram_bytes?: number;
  expires_at?: string;
}

export interface Container {
  id: string;
  name: string;
  image: string;
  state: string;
  status: string;
}

export interface ServiceInfo {
  id: ServiceId;
  name: string;
  status: ServiceStatus;
  version?: string;
  detail?: string;
  endpoint?: string;
  manager?: string;
  controls?: ServiceControl[];
  control_note?: string;
  models?: OllamaModel[];
  containers?: Container[];
  checked_at?: string;
  apps?: AppState[];
  units?: SystemUnit[];
}

export type ServiceActionType = "service_start" | "service_stop" | "service_restart" | "model_unload";

export interface ServiceActionParams {
  service: ServiceId;
  target?: string;
}

export type HistoryRange = "1h" | "6h" | "24h" | "7d";

export interface MetricBucket {
  t: string;
  samples: number;
  cpu_avg?: number;
  cpu_max?: number;
  memory_used_avg?: number;
  memory_total?: number;
  gpu_avg?: number;
  gpu_max?: number;
  gpu_memory_used_avg?: number;
  gpu_temperature_max?: number;
  disk_used?: number;
  disk_total?: number;
  battery_avg?: number;
  power_avg?: number;
  power_min?: number;
  power_max?: number;
  power_kind?: PowerKind;
}

export interface MetricHistoryResponse {
  range: HistoryRange;
  bucket_seconds: number;
  from: string;
  to: string;
  retention_hours: number;
  points: MetricBucket[];
  online: OnlineSpan[];
  uptime: Uptime | null;
}

export interface DeviceMetrics {
  user_idle_seconds?: number;
  agent_version?: string;
  hostname?: string;
  os?: string;
  os_version?: string;
  arch?: string;
  uptime_seconds?: number;
  boot_time?: string;
  cpu_model?: string;
  cpu_cores?: number;
  cpu_usage_percent?: number;
  load_avg_1?: number;
  load_avg_5?: number;
  load_avg_15?: number;
  memory_total_bytes?: number;
  memory_used_bytes?: number;
  disk_total_bytes?: number;
  disk_used_bytes?: number;
  battery_percent?: number;
  battery_charging?: boolean;
  on_ac_power?: boolean;
  ip_addresses?: string[];
  interfaces?: NetInterface[];
  mac_addresses?: string[];
  gpus?: Gpu[];
  power?: DevicePower;
}

export interface Tunnel {
  id: string;
  device_id: string;
  device_name: string;
  port: number;
  address: string;
  client_ip: string;
  created_by: string;
  expires_at: string;
  active_connections: number;
}

export interface NetInterface {
  name: string;
  kind: "ethernet" | "wifi" | "tailscale" | "virtual" | "other";
  mac?: string;
  up: boolean;
  default_route?: boolean;
  ipv4?: { ip: string; prefix: number; broadcast?: string }[];
  private_mac?: boolean;
  wake?: "enabled" | "disabled";
}

export interface WakeCheck {
  id: string;
  status: "ok" | "warn" | "fail";
  title: string;
  detail: string;
}

export interface Device {
  group: string;
  tags: string[];
  detected_lan_ip?: string;
  detected_tailscale_ip?: string;
  id: string;
  name: string;
  slug: string;
  kind: "laptop" | "desktop" | "server" | "computer";
  hostname: string;
  os: string;
  os_version: string;
  arch: string;
  cpu_model: string;
  cpu_cores?: number;
  memory_bytes?: number;
  gpu_model: string;
  mac_address: string;
  broadcast_address: string;
  wol_port: number;
  wol_supported: WolSupport;
  wol_note: string;
  tailscale_ip: string;
  lan_ip: string;
  status: DeviceStatus;
  agent_enrolled: boolean;
  agent_version: string;
  agent_token_prefix: string;
  agent_enrolled_at?: string;
  agent_revoked_at?: string;
  capabilities: DeviceCapabilities;
  metrics?: DeviceMetrics;
  /** Latest service adapter report; empty for agents older than v0.3. */
  services: ServiceInfo[];
  services_updated_at?: string;
  notes: string;
  is_demo: boolean;
  last_seen_at?: string;
  last_metrics_at?: string;
  created_at: string;
  updated_at: string;
}

export interface MetricPoint {
  recorded_at: string;
  cpu_usage_percent?: number;
  memory_used_bytes?: number;
  memory_total_bytes?: number;
  disk_used_bytes?: number;
  disk_total_bytes?: number;
  battery_percent?: number;
  on_ac_power?: boolean;
  uptime_seconds?: number;
  load_avg_1?: number;
  gpu_usage_percent?: number;
  gpu_memory_used_bytes?: number;
  gpu_temperature_c?: number;
}

/** The locked account of a device that runs its containers. */
export interface WorkloadAccount {
  set_up: boolean;
  allowed: boolean;
  online: boolean;
  agent_version?: string;
  runtime?: string;
  /** Most memory that all workloads together may use. */
  memory_mb?: number;
  cpus?: number;
  /** The owner allows images that do not come with Orbit (--allow-own-images). */
  own_images: boolean;
  /** Why nothing can run. */
  problem?: string;
  /** What the agents of the device can do. Older ones lack some. */
  features: ("udp" | "updates" | "registries" | "lifecycle" | "copies")[];
  /** Processor in the words of image registries, such as amd64. */
  arch?: string;
  disk_free_mb?: number;
  /** How far the owner lets ports be opened (--workload-reach). */
  reach: WorkloadReach;
}

/** Who may use a way in: only the tailnet, also the device's own network, or everybody. */
export type WorkloadReach = "tailnet" | "home" | "public";

/** A device and whether an application fits there. The best one comes first. */
export interface WorkloadPlacement {
  device_id: string;
  device_name: string;
  fits: boolean;
  recommended: boolean;
  /** Why it does not fit. */
  reason?: string;
  arch?: string;
  memory_mb?: number;
  memory_free_mb: number;
  cpus?: number;
  /** How busy the whole device is. */
  cpu_percent?: number;
  disk_free_mb?: number;
}

/** An application that an administrator saved to install it again. Secrets are only names. */
export interface OwnTemplate {
  id: string;
  name: string;
  description: string;
  containers: WorkloadContainer[];
  access: WorkloadWay[];
  created_by: string;
  created_at: string;
  updated_at: string;
}

/** A copy on its way to another device, or how the last one ended. */
export interface WorkloadCopy {
  device_id: string;
  device_name: string;
  /** The application there, once it is installed. */
  workload_id?: string;
  bytes: number;
  total_bytes: number;
  done: boolean;
  error?: string;
  ended_at?: string;
}

/** A login that the device keeps. Its password never leaves the device. */
export interface WorkloadRegistry {
  host: string;
  username: string;
}

/** A removed workload whose data is still on the device. */
export interface KeptWorkload {
  id: string;
  name: string;
  template: string;
  memory_mb: number;
  kept_at: string;
}

/** What one container uses right now. What could not be measured is missing. */
export interface WorkloadUsage {
  container: string;
  /** 100 is one processor core. */
  cpu_percent?: number;
  memory_bytes: number;
  pids: number;
  /** How often it ended by itself since somebody started it. */
  restarts: number;
  /** Bytes a second in both directions, also between containers. */
  network_rate?: number;
}

export interface WorkloadUsagePoint {
  t: string;
  cpu_avg: number;
  cpu_max: number;
  memory_avg: number;
  memory_max: number;
  network_avg: number;
}

export interface WorkloadUsageHistory {
  range: HistoryRange;
  bucket_seconds: number;
  from: string;
  to: string;
  points: WorkloadUsagePoint[];
}

/** What a registry has for one container. */
export interface WorkloadNewest {
  container: string;
  tag?: string;
  current: string;
  newest?: string;
  available: boolean;
  download_mb?: number;
  error?: string;
}

/** "unknown" without a connection, "pending" until the device answered the newest change. */
export type WorkloadState =
  | "unknown"
  | "pending"
  | "downloading"
  | "starting"
  | "backing_up"
  | "restoring"
  | "updating"
  | "running"
  | "unhealthy"
  | "stopping"
  | "stopped"
  | "failed"
  | "removed";

export interface WorkloadAccess {
  name: string;
  port: number;
  /** Name of the device on the tailnet. */
  address?: string;
  open: boolean;
  /** Opens in a browser at https://address:port. */
  web: boolean;
  protocol: "tcp" | "udp";
  message?: string;
  /** What an administrator chose. */
  reach: WorkloadReach;
  /** The device really opened it beyond the tailnet. */
  open_outside?: boolean;
  outside_message?: string;
  /** Addresses of the device on its own network. */
  home_addresses?: string[];
}

export interface Workload {
  id: string;
  name: string;
  /** Empty for an application from images of one's own. */
  template: string;
  wanted: "running" | "stopped" | "removed";
  state: WorkloadState;
  message?: string;
  memory_mb: number;
  memory_bytes?: number;
  started_at?: string;
  created_at: string;
  access: WorkloadAccess[];
  containers: { name: string; image: string; tag?: string; memory_mb: number; cpus: number; pids: number; root?: boolean; restart: "always" | "on-failure" | "no" }[];
  /** False when no folder is kept, so that there is nothing to back up. */
  has_data: boolean;
  /** Hour of the daily backup in the device's own time. */
  backup_hour: number | null;
  last_backup?: string;
  /** Why the last attempt to make, restore or test a backup failed. */
  backup_problem?: string;
  /** Id of the backup that is being tested. */
  testing?: string;
  /** A backup is being read back while the app runs. */
  checking?: boolean;
  /** The device has not decided about a newer version yet. */
  updating?: boolean;
  /** When not ok, the version from before runs again with its data. */
  last_update?: { revision: number; ok: boolean; message?: string; at: string };
  usage?: WorkloadUsage[];
  /** Size of the kept folders, measured about once an hour. */
  data_bytes?: number;
  /** Earlier versions that one can return to, newest first. */
  previous?: { id: number; until: string; images: Record<string, { image: string; tag?: string }> }[];
  copy?: WorkloadCopy;
  /** Name of the service account that it belongs to. */
  service?: string;
}

export interface WorkloadBackup {
  id: string;
  created_at: string;
  /** "before_restore" is what a restore replaced, "before_update" what an update goes back to, "copied" came from another device. */
  kind: "daily" | "manual" | "before_restore" | "before_update" | "copied";
  bytes: number;
  /** What ran then, by container. */
  images: Record<string, string>;
  tested_at?: string;
  test_problem?: string;
}

/** What a registry says about an image. Nothing was downloaded yet. */
export interface WorkloadImage {
  /** Full name with digest, as a container needs it. */
  image: string;
  user: string;
  /** It runs as root by itself, so the container needs another user or `root`. */
  root: boolean;
  /** Missing when a digest was asked for. */
  tag?: string;
  /** TCP ports. */
  ports: number[];
  udp_ports?: number[];
  volumes: string[];
  health?: string[];
  download_mb: number;
}

export interface WorkloadContainer {
  /** Other containers of the application reach it under this name. */
  name: string;
  image: string;
  /** The version that the person chose, to look for updates. */
  tag?: string;
  args?: string[];
  env?: Record<string, string>;
  secrets?: { env: string; name: string }[];
  /** Without one, the image's own user, which must not be root. */
  user?: number;
  /** Root inside the container, with a short list of rights. Not together with `user`. */
  root?: boolean;
  /** The program may change its own files. They are lost when it ends. */
  writable?: boolean;
  memory_mb?: number;
  cpus?: number;
  pids?: number;
  /** Time to end in good order before it is ended by force. */
  stop_seconds?: number;
  /** Without one, what the image names. */
  stop_signal?: string;
  /** When the program ends by itself. Default is always. */
  restart?: "always" | "on-failure" | "no";
  health?: { command?: string[]; interval_seconds?: number; start_seconds?: number };
  volumes?: { name: string; path: string }[];
  ports?: { container: number; protocol?: "tcp" | "udp" }[];
}

export interface WorkloadWay {
  name: string;
  container: string;
  container_port: number;
  /** Address on the tailnet. The next free one is used when it is taken. */
  port: number;
  /** For browsers; Tailscale adds HTTPS. */
  web?: boolean;
  protocol?: "tcp" | "udp";
}

export interface OwnApplication {
  password: string;
  name: string;
  /** They start in this order. */
  containers: WorkloadContainer[];
  access?: WorkloadWay[];
  /** By name. Orbit makes one up for an empty value and never shows it again. When changing, leave out what stays. */
  secrets?: Record<string, string>;
}

/** One question of a template: a number when max is set, otherwise text. */
export interface WorkloadOption {
  key: string;
  label: string;
  help?: string;
  required?: boolean;
  default?: string;
  pattern?: string;
  min?: number;
  max?: number;
}

export interface WorkloadTemplate {
  id: string;
  name: string;
  description: string;
  license?: { name: string; url: string };
  options: WorkloadOption[];
}

export interface EnrollmentToken {
  id: string;
  label: string;
  token_prefix: string;
  device_id?: string;
  created_by_user_id?: string;
  expires_at: string;
  used_at?: string;
  used_by_device_id?: string;
  revoked_at?: string;
  created_at: string;
}

export interface WakeRequest {
  id: string;
  device_id: string;
  requested_by_user_id?: string;
  requested_by_email: string;
  mac_address: string;
  broadcast_address: string;
  port: number;
  status: "sent" | "failed" | "reconnected" | "timed_out";
  error_message?: string;
  sent_at: string;
  reconnected_at?: string;
}

export interface DeviceAction {
  id: string;
  device_id: string;
  action_type: string;
  requested_by_user_id?: string;
  requested_by_email: string;
  params: Record<string, unknown>;
  status: "queued" | "dispatched" | "succeeded" | "failed" | "unsupported" | "timeout";
  message: string;
  duration_ms?: number;
  created_at: string;
  completed_at?: string;
}

export interface AuditLog {
  id: number;
  actor_user_id?: string;
  actor_email: string;
  actor_type: "user" | "agent" | "system" | "mcp";
  device_id?: string;
  action: string;
  resource_type: string;
  resource_id: string;
  outcome: "success" | "failure" | "denied";
  ip_address: string;
  user_agent: string;
  details: Record<string, unknown>;
  created_at: string;
}

export interface ActionDefinition {
  id: string;
  label: string;
  description: string;
  min_role: Role;
  requires_confirm: boolean;
  destructive: boolean;
  power_action: boolean;
  /** Needs the password again and a signed-in person; workflows cannot use it. */
  requires_password?: boolean;
  service_action?: boolean;
  control?: ServiceControl;
}

export interface ModuleStatus {
  id: string;
  name: string;
  status: "active" | "planned";
  target_phase: string;
  summary: string;
}

export interface CapabilitiesResponse {
  version: string;
  env: string;
  heartbeat_interval_s: number;
  heartbeat_timeout_s: number;
  wol_default_broadcast: string;
  wol_default_port: number;
  actions: ActionDefinition[];
  modules: ModuleStatus[];
  metrics_retention_h?: number;
  history_ranges?: HistoryRange[];
}

export interface DeviceDetailResponse {
  device: Device;
  metrics: MetricPoint[];
  wake_requests: WakeRequest[];
  actions: DeviceAction[];
  audit_logs: AuditLog[];
}

export type SessionKind = "ssh" | "rdp" | "vnc" | "moonlight";
export type SessionStatus = "pending" | "active" | "closed" | "terminated" | "failed";

export interface RemoteSession {
  id: string;
  device_id: string;
  user_id?: string;
  user_email: string;
  kind: SessionKind;
  target_host: string;
  target_port: number;
  ssh_username?: string;
  status: SessionStatus;
  error_message?: string;
  started_at: string;
  ended_at?: string;
  duration_seconds?: number;
}

export interface SessionsListResponse {
  sessions: RemoteSession[];
  active_ssh: number;
  server_key_set: boolean;
  idle_timeout_s: number;
  max_duration_s: number;
}

export interface RemoteDesktopLauncher {
  kind: SessionKind;
  label: string;
  available: boolean;
  status_note: string;
  uri?: string;
  command?: string;
  rdp_profile?: string;
}

export interface FileEntry {
  name: string;
  rel_path: string;
  is_dir: boolean;
  size: number;
  mod_time: string;
  mode: string;
}

export interface FileListResponse {
  device_id: string;
  roots: FileRootCapability[];
  file_write_enabled: boolean;
  root_id: string;
  rel_path: string;
  entries: FileEntry[];
  truncated: boolean;
}

export interface FileContentResponse {
  root_id: string;
  rel_path: string;
  name: string;
  size: number;
  sha256: string;
  is_text: boolean;
  text: string;
  truncated_preview: boolean;
}

export type WorkflowStepType =
  | "wake_device"
  | "wait_for_online"
  | "device_action"
  | "service_action"
  | "delay"
  | "notify"
  | "wait_for_service"
  | "sleep_when_idle";

/** Starts a workflow on its own. Times are the server's local time. */
export interface WorkflowTrigger {
  type: "daily" | "device_online" | "device_offline" | "service_stopped";
  time?: string;
  device_id?: string;
  service?: string;
  target?: string;
}

/** Narrows when a trigger may start the workflow. Days: 0 = Sunday. */
export interface WorkflowConditions {
  days?: number[];
  from?: string;
  to?: string;
  device_online?: string;
}

export interface WorkflowStep {
  type: WorkflowStepType;
  label?: string;
  device_id?: string;
  action_type?: string;
  service?: string;
  target?: string;
  timeout_seconds?: number;
  delay_seconds?: number;
  message?: string;
  idle_minutes?: number;
}

export interface Workflow {
  id: string;
  name: string;
  description: string;
  enabled: boolean;
  steps: WorkflowStep[];
  schedule_kind: "manual" | "interval";
  schedule_interval_minutes?: number;
  trigger?: WorkflowTrigger;
  conditions?: WorkflowConditions;
  next_run_at?: string;
  last_run_at?: string;
  requires_confirm: boolean;
  min_role: Role;
  created_by_user_id?: string;
  created_at: string;
  updated_at: string;
}

export interface WorkflowTemplate {
  id: string;
  category: string;
  name: string;
  description: string;
  badge: string;
  steps: WorkflowStep[];
  trigger?: WorkflowTrigger;
  conditions?: WorkflowConditions;
}

export interface JobStepState {
  index: number;
  type: string;
  label: string;
  device_id?: string;
  status: "pending" | "running" | "succeeded" | "failed" | "skipped";
  message?: string;
  started_at?: string;
  completed_at?: string;
}

export interface Job {
  id: string;
  kind: "workflow" | "action" | "wake";
  workflow_id?: string;
  workflow_name?: string;
  device_id?: string;
  title: string;
  triggered_by: "manual" | "schedule";
  requested_by_user_id?: string;
  requested_by_email: string;
  status: "queued" | "running" | "succeeded" | "failed" | "cancelled";
  current_step: number;
  total_steps: number;
  steps: JobStepState[];
  error_message?: string;
  created_at: string;
  started_at?: string;
  completed_at?: string;
}

export interface JobLog {
  id: number;
  job_id: string;
  step_index: number;
  level: "info" | "warn" | "error";
  message: string;
  created_at: string;
}

export interface APIToken {
  id: string;
  name: string;
  token_prefix: string;
  user_id: string;
  role: Role;
  scopes: string[];
  expires_at?: string;
  last_used_at?: string;
  revoked_at?: string;
  created_at: string;
}

export interface ProbeTargetResult {
  kind: "tailscale" | "lan";
  address: string;
  reachable: boolean;
  method?: string;
  latency_ms?: number;
  detail: string;
}

export interface DeviceProbe {
  device_id: string;
  reachable: boolean;
  summary: string;
  targets: ProbeTargetResult[];
  checked_at: string;
}

export interface LiveEvent<T = unknown> {
  type:
    | "device.updated"
    | "device.deleted"
    | "wake.updated"
    | "action.updated"
    | "audit.created"
    | "session.updated"
    | "workflow.updated"
    | "workloads.updated"
    | "services.updated"
    | "workflow.deleted"
    | "job.updated"
    | "job.log"
    | "notification.created"
    | "ci.updated"
    | "ci.log"
    | "device.probed"
    | "security.updated"
    | "security.change";
  timestamp: string;
  payload: T;
}

/** The signed agent release the control plane currently offers. */
export interface AgentRelease {
  available: boolean;
  version: string;
  /** "os-arch" pairs, e.g. "darwin-arm64". */
  platforms: string[];
}

export class ApiError extends Error {
  constructor(
    public readonly status: number,
    public readonly code: string,
    message: string
  ) {
    super(message);
    this.name = "ApiError";
  }
}

export interface CreateDevicePayload {
  name: string;
  kind?: "laptop" | "desktop" | "server" | "computer";
  hostname?: string;
  os?: string;
  cpu_model?: string;
  memory_bytes?: number;
  gpu_model?: string;
  mac_address?: string;
  broadcast_address?: string;
  wol_port?: number;
  wol_supported?: WolSupport;
  wol_note?: string;
  tailscale_ip?: string;
  lan_ip?: string;
  notes?: string;
}

export function formatBytes(bytes?: number | null): string {
  if (bytes == null || !Number.isFinite(bytes) || bytes < 0) return "—";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let i = 0;
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024;
    i++;
  }
  return `${value >= 10 || i === 0 ? value.toFixed(0) : value.toFixed(1)} ${units[i]}`;
}

export function formatUptime(seconds?: number | null): string {
  if (seconds == null || !Number.isFinite(seconds) || seconds < 0) return "—";
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  const mins = Math.floor((seconds % 3600) / 60);
  if (days > 0) return `${days}d ${hours}h`;
  if (hours > 0) return `${hours}h ${mins}m`;
  return `${mins}m`;
}

export function formatRelativeTime(iso?: string | null): string {
  if (!iso) return "Never";
  const ms = Date.now() - new Date(iso).getTime();
  if (!Number.isFinite(ms)) return "—";
  // Expiry times lie ahead; small negative offsets are just clock skew.
  const ahead = ms < -60_000;
  const s = Math.floor(Math.abs(ms) / 1000);
  if (!ahead && (ms < 0 || s < 5)) return "Just now";
  const [n, unit] =
    s < 60 ? [s, "s"] : s < 3600 ? [(ahead ? Math.round : Math.floor)(s / 60), "m"] : s < 86400 ? [(ahead ? Math.round : Math.floor)(s / 3600), "h"] : [(ahead ? Math.round : Math.floor)(s / 86400), "d"];
  return ahead ? `in ${n}${unit}` : `${n}${unit} ago`;
}

export interface UpdateStatus {
  state: "" | "requested" | "verifying" | "installing" | "restarting" | "succeeded" | "rolled_back" | "failed";
  from_version: string;
  to_version: string;
  message: string;
  updated_at: string;
}

export interface AgentUpdateRow {
  device_id: string;
  name: string;
  platform: string;
  version: string;
  online: boolean;
  outdated: boolean;
  can_update: boolean;
  reason?: string;
  target_version?: string;
  state?: "queued" | "updating" | "succeeded" | "failed";
  message?: string;
}

export interface UpdateOverview {
  server: {
    version: string;
    installable: boolean;
    reason: string;
    status: UpdateStatus;
    busy: boolean;
    downloaded: { version: string; created_at: string }[];
    source: { repo: string; has_token: boolean };
    auto_install: boolean;
  };
  agents: { release_version: string; devices: AgentUpdateRow[] };
}

export interface AvailableRelease {
  version: string;
  notes: string;
  published_at: string;
}

export class ComputeHubClient {
  private readonly baseUrl: string;

  constructor(baseUrl = "") {
    this.baseUrl = baseUrl.replace(/\/$/, "");
  }

  private async request<T>(path: string, init: RequestInit = {}): Promise<T> {
    const headers = new Headers(init.headers);
    if (init.body && !headers.has("Content-Type")) {
      headers.set("Content-Type", "application/json");
    }
    const res = await fetch(`${this.baseUrl}${path}`, {
      ...init,
      headers,
      credentials: "include",
      cache: "no-store",
    });

    if (res.status === 204) {
      return undefined as T;
    }

    const text = await res.text();
    const data = text ? JSON.parse(text) : {};
    if (!res.ok) {
      const code = data?.error?.code ?? "request_failed";
      const message = data?.error?.message ?? `Request failed (${res.status})`;
      throw new ApiError(res.status, code, message);
    }
    return data as T;
  }

  // Auth
  getAuthStatus() {
    return this.request<AuthStatus>("/api/v1/auth/status");
  }

  setupAdmin(payload: { setup_token: string; email: string; name: string; password: string }) {
    return this.request<{ user: User }>("/api/v1/auth/setup", {
      method: "POST",
      body: JSON.stringify(payload),
    });
  }

  login(email: string, password: string) {
    return this.request<{ user: User }>("/api/v1/auth/login", {
      method: "POST",
      body: JSON.stringify({ email, password }),
    });
  }

  logout() {
    return this.request<void>("/api/v1/auth/logout", { method: "POST" });
  }

  getCapabilities() {
    return this.request<CapabilitiesResponse>("/api/v1/capabilities");
  }

  // Devices
  listDevices() {
    return this.request<{ devices: Device[] }>("/api/v1/devices");
  }

  getDevice(id: string) {
    return this.request<DeviceDetailResponse>(`/api/v1/devices/${encodeURIComponent(id)}`);
  }

  createDevice(payload: CreateDevicePayload) {
    return this.request<{ device: Device }>("/api/v1/devices", {
      method: "POST",
      body: JSON.stringify(payload),
    });
  }

  updateDevice(id: string, payload: Partial<CreateDevicePayload>) {
    return this.request<{ device: Device }>(`/api/v1/devices/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(payload),
    });
  }

  deleteDevice(id: string) {
    return this.request<void>(`/api/v1/devices/${encodeURIComponent(id)}`, {
      method: "DELETE",
      body: JSON.stringify({ confirm: true }),
    });
  }

  /** Re-checks the password and returns a one-time ticket for a terminal or screen. */
  remoteTicket(id: string, password: string, kind: "terminal" | "vnc") {
    return this.request<{ ticket: string }>(`/api/v1/devices/${encodeURIComponent(id)}/remote-access`, {
      method: "POST",
      body: JSON.stringify({ password, kind }),
    });
  }

  // Fleet care
  setDeviceLabels(id: string, group: string, tags: string[]) {
    return this.request<{ device: Device }>(`/api/v1/devices/${encodeURIComponent(id)}/labels`, {
      method: "PUT",
      body: JSON.stringify({ group, tags }),
    });
  }

  listWatches(id: string) {
    return this.request<{ watches: Watch[] }>(`/api/v1/devices/${encodeURIComponent(id)}/watches`);
  }

  setWatch(id: string, service: ServiceId, target: string, enabled: boolean) {
    return this.request<void>(`/api/v1/devices/${encodeURIComponent(id)}/watches`, {
      method: "PUT",
      body: JSON.stringify({ service, target, enabled }),
    });
  }

  /** Whether the screen is locked; null or missing when the device cannot tell. */
  screenLock(id: string) {
    return this.request<{ locked?: boolean | null; error?: string }>(`/api/v1/devices/${encodeURIComponent(id)}/screen-lock`);
  }

  listProcesses(id: string) {
    return this.request<{ processes?: ProcessInfo[]; error?: string }>(`/api/v1/devices/${encodeURIComponent(id)}/processes`);
  }

  getAgentLogs(id: string) {
    return this.request<{ lines?: string[]; error?: string }>(`/api/v1/devices/${encodeURIComponent(id)}/agent-logs`);
  }

  getTimeline() {
    return this.request<Timeline>("/api/v1/timeline");
  }

  getDiagnostics() {
    return this.request<{ issues: Issue[] }>("/api/v1/diagnostics");
  }

  // Notifications (browser session only)
  getNotifications() {
    return this.request<NotificationSettings>("/api/v1/notifications");
  }

  setNotificationPreferences(preferences: NotificationPreferences) {
    return this.request<{ preferences: NotificationPreferences }>("/api/v1/notifications/preferences", {
      method: "PUT",
      body: JSON.stringify(preferences),
    });
  }

  subscribePush(subscription: PushSubscriptionJSON, label: string) {
    return this.request<{ id: string }>("/api/v1/notifications/subscriptions", {
      method: "POST",
      body: JSON.stringify({ ...subscription, label }),
    });
  }

  unsubscribePush(id: string) {
    return this.request<void>(`/api/v1/notifications/subscriptions/${encodeURIComponent(id)}`, { method: "DELETE" });
  }

  testPush(id: string) {
    return this.request<void>(`/api/v1/notifications/subscriptions/${encodeURIComponent(id)}/test`, { method: "POST" });
  }

  // Fleet updates (admin, browser session only)
  getCI() {
    return this.request<CIOverview>("/api/v1/ci");
  }

  getCILog(runner: string) {
    return this.request<{ runner: CIRunner; lines: string[] }>(`/api/v1/ci/runners/${encodeURIComponent(runner)}/log`);
  }

  cancelCIRunner(runner: string) {
    return this.request<void>(`/api/v1/ci/runners/${encodeURIComponent(runner)}/cancel`, { method: "POST", body: "{}" });
  }

  setCISettings(payload: { repos: string[]; token: string; enabled: boolean; suspend_minutes: number; password: string }) {
    return this.request<void>("/api/v1/ci/settings", { method: "PUT", body: JSON.stringify(payload) });
  }

  setCINode(deviceId: string, enabled: boolean, primary: boolean | null) {
    return this.request<void>(`/api/v1/ci/nodes/${encodeURIComponent(deviceId)}`, { method: "PUT", body: JSON.stringify({ enabled, primary }) });
  }

  setUpdatePolicy(autoInstall: boolean, password: string) {
    return this.request<{ auto_install: boolean }>("/api/v1/system/updates/policy", { method: "PUT", body: JSON.stringify({ auto_install: autoInstall, password }) });
  }

  getUpdates() {
    return this.request<UpdateOverview>("/api/v1/system/updates");
  }

  checkUpdates() {
    return this.request<{ releases: AvailableRelease[] }>("/api/v1/system/updates/check", { method: "POST" });
  }

  setUpdateSource(repo: string, token: string, password: string) {
    return this.request<{ repo: string; has_token: boolean }>("/api/v1/system/updates/source", {
      method: "PUT",
      body: JSON.stringify({ repo, token, password }),
    });
  }

  downloadUpdate(version: string) {
    return this.request<unknown>("/api/v1/system/updates/download", { method: "POST", body: JSON.stringify({ version }) });
  }

  /** Uploads a signed release. XHR, so large bundles can show progress. */
  uploadUpdate(descriptor: File, bundle: File, onProgress?: (fraction: number) => void) {
    const form = new FormData();
    // The server needs the signature before the bundle arrives.
    form.append("release", descriptor);
    form.append("bundle", bundle);
    return new Promise<void>((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      xhr.open("POST", `${this.baseUrl}/api/v1/system/updates/upload`);
      xhr.withCredentials = true;
      xhr.upload.onprogress = (e) => e.lengthComputable && onProgress?.(e.loaded / e.total);
      xhr.onerror = () => reject(new ApiError(0, "network_error", "Upload failed"));
      xhr.onload = () => {
        if (xhr.status >= 200 && xhr.status < 300) return resolve();
        let code = "upload_failed";
        let message = `Upload failed (${xhr.status})`;
        try {
          const body = JSON.parse(xhr.responseText) as { error?: { code?: string; message?: string } };
          code = body.error?.code ?? code;
          message = body.error?.message ?? message;
        } catch {
          // Not a JSON answer.
        }
        reject(new ApiError(xhr.status, code, message));
      };
      xhr.send(form);
    });
  }

  /** A copy of the server database. Admin browser session only, password required. */
  async downloadBackup(password: string): Promise<Blob> {
    const res = await fetch(`${this.baseUrl}/api/v1/system/backup`, {
      method: "POST",
      credentials: "include",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ password }),
    });
    if (!res.ok) {
      const body = (await res.json().catch(() => ({}))) as { error?: { message?: string } };
      throw new Error(body.error?.message ?? `Backup failed (${res.status})`);
    }
    return res.blob();
  }

  installUpdate(version: string, password: string, updateAgents: boolean) {
    return this.request<{ status: UpdateStatus }>("/api/v1/system/updates/install", {
      method: "POST",
      body: JSON.stringify({ version, password, confirm: true, update_agents: updateAgents }),
    });
  }

  queueAgentUpdates(deviceIds: string[]) {
    return this.request<{ queued: string[] }>("/api/v1/system/updates/agents", {
      method: "POST",
      body: JSON.stringify({ device_ids: deviceIds, confirm: true }),
    });
  }

  cancelAgentUpdate(deviceId: string) {
    return this.request<void>(`/api/v1/system/updates/agents/${encodeURIComponent(deviceId)}`, { method: "DELETE" });
  }

  listTunnels() {
    return this.request<{ tunnels: Tunnel[] }>("/api/v1/tunnels");
  }

  createTunnel(deviceId: string, port: number, ttlMinutes: number) {
    return this.request<{ tunnel: Tunnel }>(`/api/v1/devices/${encodeURIComponent(deviceId)}/tunnels`, {
      method: "POST",
      body: JSON.stringify({ port, ttl_minutes: ttlMinutes }),
    });
  }

  closeTunnel(id: string) {
    return this.request<void>(`/api/v1/tunnels/${encodeURIComponent(id)}`, { method: "DELETE" });
  }

  wakeDiagnostics(id: string) {
    return this.request<{ checks: WakeCheck[] }>(`/api/v1/devices/${encodeURIComponent(id)}/wake-diagnostics`);
  }

  wakeDevice(id: string) {
    return this.request<{ wake_request: WakeRequest; message: string }>(
      `/api/v1/devices/${encodeURIComponent(id)}/wake`,
      { method: "POST", body: JSON.stringify({}) }
    );
  }

  runAction(id: string, actionType: string, confirm = false) {
    return this.request<{ action: DeviceAction }>(
      `/api/v1/devices/${encodeURIComponent(id)}/actions`,
      { method: "POST", body: JSON.stringify({ action_type: actionType, confirm }) }
    );
  }

  /** Opens the locked desktop. The password is the one of the Orbit account. */
  unlockScreen(id: string, password: string) {
    return this.request<{ action: DeviceAction }>(
      `/api/v1/devices/${encodeURIComponent(id)}/actions`,
      { method: "POST", body: JSON.stringify({ action_type: "unlock_screen", password }) }
    );
  }

  runServiceAction(id: string, actionType: ServiceActionType, params: ServiceActionParams, confirm = false) {
    return this.request<{ action: DeviceAction }>(
      `/api/v1/devices/${encodeURIComponent(id)}/actions`,
      { method: "POST", body: JSON.stringify({ action_type: actionType, confirm, params }) }
    );
  }

  getMetricHistory(id: string, range: HistoryRange = "1h") {
    return this.request<MetricHistoryResponse>(
      `/api/v1/devices/${encodeURIComponent(id)}/metrics?range=${encodeURIComponent(range)}`
    );
  }

  revokeAgent(id: string) {
    return this.request<{ device: Device }>(
      `/api/v1/devices/${encodeURIComponent(id)}/revoke-agent`,
      { method: "POST", body: JSON.stringify({ confirm: true }) }
    );
  }

  // Agent releases
  getAgentReleases() {
    return this.request<AgentRelease>("/api/v1/agent-releases");
  }

  // Enrollment tokens
  listEnrollmentTokens() {
    return this.request<{ tokens: EnrollmentToken[] }>("/api/v1/enrollment-tokens");
  }

  createEnrollmentToken(payload: { label: string; device_id?: string; expires_in_minutes?: number }) {
    return this.request<{ enrollment_token: EnrollmentToken; token: string }>(
      "/api/v1/enrollment-tokens",
      { method: "POST", body: JSON.stringify(payload) }
    );
  }

  revokeEnrollmentToken(id: string) {
    return this.request<void>(`/api/v1/enrollment-tokens/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  }

  // Workloads
  listWorkloadTemplates() {
    return this.request<{ templates: WorkloadTemplate[] }>("/api/v1/workload-templates");
  }

  listWorkloads(deviceId: string) {
    return this.request<{ account: WorkloadAccount; workloads: Workload[]; kept: KeptWorkload[] }>(this.workloadsPath(deviceId));
  }

  /** The token and the command for the setup on the device. Both are shown once. */
  startWorkloadSetup(deviceId: string) {
    return this.request<{ token: string; expires_at: string; command: string }>(`${this.workloadsPath(deviceId)}/setup`, {
      method: "POST",
    });
  }

  revokeWorkloadAccount(deviceId: string) {
    return this.request<void>(`${this.workloadsPath(deviceId)}/revoke`, {
      method: "POST",
      body: JSON.stringify({ confirm: true }),
    });
  }

  installWorkload(
    deviceId: string,
    payload: { template: string; name?: string; options: Record<string, string>; accept_license?: boolean }
  ) {
    return this.request<{ workload: Workload }>(this.workloadsPath(deviceId), {
      method: "POST",
      body: JSON.stringify(payload),
    });
  }

  lookUpWorkloadImage(deviceId: string, image: string) {
    return this.request<{ image: WorkloadImage }>(`${this.workloadsPath(deviceId)}/image`, {
      method: "POST",
      body: JSON.stringify({ image }),
    });
  }

  installOwnApplication(deviceId: string, payload: OwnApplication) {
    return this.request<{ workload: Workload }>(`${this.workloadsPath(deviceId)}/own`, {
      method: "POST",
      body: JSON.stringify(payload),
    });
  }

  /** Settings of an application. Secrets are only names. */
  getWorkload(deviceId: string, id: string) {
    return this.request<{ workload: Workload; containers: WorkloadContainer[]; access: WorkloadWay[] }>(this.workloadsPath(deviceId, id));
  }

  changeOwnApplication(deviceId: string, id: string, payload: OwnApplication) {
    return this.request<{ workload: Workload }>(this.workloadsPath(deviceId, id), {
      method: "PUT",
      body: JSON.stringify(payload),
    });
  }

  setWorkloadState(deviceId: string, id: string, wanted: "running" | "stopped") {
    return this.request<{ workload: Workload }>(`${this.workloadsPath(deviceId, id)}/state`, {
      method: "PUT",
      body: JSON.stringify({ wanted, confirm: true }),
    });
  }

  removeWorkload(deviceId: string, id: string, deleteData: boolean) {
    return this.request<{ workload: Workload }>(this.workloadsPath(deviceId, id), {
      method: "DELETE",
      body: JSON.stringify({ confirm: true, delete_data: deleteData }),
    });
  }

  /**
   * The last lines. With the cursor of the answer before, only newer ones; the answer then waits up to 12 seconds
   * for them. Older agents return no cursor.
   */
  getWorkloadLogs(deviceId: string, id: string, container?: string, after?: string, signal?: AbortSignal) {
    const query = new URLSearchParams({ ...(container ? { container } : {}), ...(after ? { after } : {}) }).toString();
    return this.request<{ lines: string[]; cursor?: string }>(`${this.workloadsPath(deviceId, id)}/logs${query && `?${query}`}`, { signal });
  }

  /** Opening needs the password. The answer says whether the device did it. */
  setWorkloadReach(deviceId: string, id: string, payload: { port: number; protocol: "tcp" | "udp"; reach: WorkloadReach; password?: string }) {
    return this.request<{ workload: Workload }>(`${this.workloadsPath(deviceId, id)}/reach`, { method: "PUT", body: JSON.stringify({ ...payload, confirm: true }) });
  }

  /** Installs the application on another device with the data of a backup. The original stays as it is. */
  copyWorkload(deviceId: string, id: string, backup: string, payload: { device_id: string; name?: string; password: string }) {
    return this.request<{ copy: WorkloadCopy }>(`${this.workloadsPath(deviceId, id)}/backups/${encodeURIComponent(backup)}/copy`, {
      method: "POST",
      body: JSON.stringify(payload),
    });
  }

  /** Which devices suit an application. Nothing is installed. */
  findWorkloadPlacement(payload: { template?: string; memory_mb?: number; containers?: WorkloadContainer[] }) {
    return this.request<{ placements: WorkloadPlacement[] }>("/api/v1/workload-placements", { method: "POST", body: JSON.stringify(payload) });
  }

  listOwnTemplates() {
    return this.request<{ templates: OwnTemplate[] }>("/api/v1/workload-templates/own");
  }

  /** Creates a template, or replaces the one with the id. */
  saveOwnTemplate(payload: { name: string; description?: string; containers: WorkloadContainer[]; access?: WorkloadWay[] }, id?: string) {
    return this.request<{ template: OwnTemplate }>(`/api/v1/workload-templates/own${id ? `/${encodeURIComponent(id)}` : ""}`, {
      method: id ? "PUT" : "POST",
      body: JSON.stringify(payload),
    });
  }

  deleteOwnTemplate(id: string) {
    return this.request<void>(`/api/v1/workload-templates/own/${encodeURIComponent(id)}`, { method: "DELETE", body: JSON.stringify({ confirm: true }) });
  }

  listWorkloadBackups(deviceId: string, id: string) {
    return this.request<{ backups: WorkloadBackup[] }>(`${this.workloadsPath(deviceId, id)}/backups`);
  }

  /** The app is off while its data is read. Resolves as soon as it has started. */
  backUpWorkload(deviceId: string, id: string) {
    return this.request<void>(`${this.workloadsPath(deviceId, id)}/backups`, { method: "POST", body: JSON.stringify({ confirm: true }) });
  }

  planWorkloadBackup(deviceId: string, id: string, hour: number | null) {
    return this.request<{ workload: Workload }>(`${this.workloadsPath(deviceId, id)}/backups`, { method: "PUT", body: JSON.stringify({ hour }) });
  }

  testWorkloadBackup(deviceId: string, id: string, backup: string) {
    return this.request<void>(`${this.workloadsPath(deviceId, id)}/backups/${encodeURIComponent(backup)}/test`, { method: "POST" });
  }

  restoreWorkloadBackup(deviceId: string, id: string, backup: string) {
    return this.request<void>(`${this.workloadsPath(deviceId, id)}/backups/${encodeURIComponent(backup)}/restore`, {
      method: "POST",
      body: JSON.stringify({ confirm: true }),
    });
  }

  deleteWorkloadBackup(deviceId: string, id: string, backup: string) {
    return this.request<void>(`${this.workloadsPath(deviceId, id)}/backups/${encodeURIComponent(backup)}`, {
      method: "DELETE",
      body: JSON.stringify({ confirm: true }),
    });
  }

  /** Only looks; nothing changes. */
  findWorkloadUpdate(deviceId: string, id: string) {
    return this.request<{ containers: WorkloadNewest[] }>(`${this.workloadsPath(deviceId, id)}/update`);
  }

  /** The device goes back by itself when the new version is not healthy. `versions` are tags by container. */
  updateWorkload(deviceId: string, id: string, password: string, versions?: Record<string, string>) {
    return this.request<{ workload: Workload }>(`${this.workloadsPath(deviceId, id)}/update`, {
      method: "POST",
      body: JSON.stringify({ password, confirm: true, versions }),
    });
  }

  /** Returns to an earlier version. The data stays as it is. */
  returnToWorkloadVersion(deviceId: string, id: string, password: string, back: number) {
    return this.request<{ workload: Workload }>(`${this.workloadsPath(deviceId, id)}/update`, { method: "POST", body: JSON.stringify({ password, confirm: true, back }) });
  }

  getWorkloadUsage(deviceId: string, id: string, range: HistoryRange = "1h") {
    return this.request<WorkloadUsageHistory>(`${this.workloadsPath(deviceId, id)}/usage?range=${range}`);
  }

  /** Installs a removed workload again with the data that stayed. */
  bringBackWorkload(deviceId: string, id: string, password: string) {
    return this.request<{ workload: Workload }>(this.keptPath(deviceId, id), { method: "POST", body: JSON.stringify({ password }) });
  }

  deleteKeptWorkload(deviceId: string, id: string) {
    return this.request<void>(this.keptPath(deviceId, id), { method: "DELETE", body: JSON.stringify({ confirm: true }) });
  }

  listWorkloadRegistries(deviceId: string) {
    return this.request<{ registries: WorkloadRegistry[] }>(this.registriesPath(deviceId));
  }

  /** The device tries the login before it keeps it. `password` is that of the administrator. */
  saveWorkloadRegistry(deviceId: string, payload: { password: string; host: string; username: string; secret: string }) {
    return this.request<void>(this.registriesPath(deviceId), { method: "POST", body: JSON.stringify(payload) });
  }

  deleteWorkloadRegistry(deviceId: string, host: string) {
    return this.request<void>(`${this.registriesPath(deviceId)}/${encodeURIComponent(host)}`, { method: "DELETE", body: JSON.stringify({ confirm: true }) });
  }

  private registriesPath(deviceId: string) {
    return `/api/v1/devices/${encodeURIComponent(deviceId)}/workload-registries`;
  }

  private keptPath(deviceId: string, id: string) {
    return `/api/v1/devices/${encodeURIComponent(deviceId)}/kept-workloads/${encodeURIComponent(id)}`;
  }

  private workloadsPath(deviceId: string, id?: string) {
    const base = `/api/v1/devices/${encodeURIComponent(deviceId)}/workloads`;
    return id ? `${base}/${encodeURIComponent(id)}` : base;
  }

  // Audit & history
  listAuditLogs(params?: { device_id?: string; action?: string; limit?: number }) {
    const qs = new URLSearchParams();
    if (params?.device_id) qs.set("device_id", params.device_id);
    if (params?.action) qs.set("action", params.action);
    if (params?.limit) qs.set("limit", String(params.limit));
    const suffix = qs.toString() ? `?${qs.toString()}` : "";
    return this.request<{ audit_logs: AuditLog[] }>(`/api/v1/audit-logs${suffix}`);
  }

  listWakeRequests(limit = 30) {
    return this.request<{ wake_requests: WakeRequest[] }>(`/api/v1/wake-requests?limit=${limit}`);
  }

  listActions(limit = 30) {
    return this.request<{ actions: DeviceAction[] }>(`/api/v1/actions?limit=${limit}`);
  }

  // Interactive Sessions & Remote Desktop (v0.4)
  listSessions(params?: { device_id?: string; limit?: number }) {
    const qs = new URLSearchParams();
    if (params?.device_id) qs.set("device_id", params.device_id);
    if (params?.limit) qs.set("limit", String(params.limit));
    const suffix = qs.toString() ? `?${qs.toString()}` : "";
    return this.request<SessionsListResponse>(`/api/v1/sessions${suffix}`);
  }

  createSession(
    deviceId: string,
    payload: {
      kind: SessionKind;
      target_host?: string;
      target_port?: number;
      ssh_username?: string;
      private_key_pem?: string;
      passphrase?: string;
      /** Needed for the server's own key, which only administrators can use. */
      password?: string;
      /** The fingerprint to trust after the device's host key changed. */
      accept_host_key?: string;
      cols?: number;
      rows?: number;
    }
  ) {
    return this.request<{ session: RemoteSession; ws_path?: string }>(
      `/api/v1/devices/${encodeURIComponent(deviceId)}/sessions`,
      { method: "POST", body: JSON.stringify(payload) }
    );
  }

  terminateSession(sessionId: string) {
    return this.request<{ session: RemoteSession }>(
      `/api/v1/sessions/${encodeURIComponent(sessionId)}/terminate`,
      { method: "POST", body: JSON.stringify({}) }
    );
  }

  getRemoteDesktopLaunchers(deviceId: string) {
    return this.request<{ device_id: string; launchers: RemoteDesktopLauncher[] }>(
      `/api/v1/devices/${encodeURIComponent(deviceId)}/remote-desktop`
    );
  }

  // Scoped File Browser (v0.4)
  listDeviceFiles(deviceId: string, rootId?: string, relPath = "") {
    const qs = new URLSearchParams();
    if (rootId) qs.set("root", rootId);
    if (relPath) qs.set("path", relPath);
    const suffix = qs.toString() ? `?${qs.toString()}` : "";
    return this.request<FileListResponse>(
      `/api/v1/devices/${encodeURIComponent(deviceId)}/files${suffix}`
    );
  }

  readDeviceFile(deviceId: string, rootId: string, relPath: string) {
    const qs = new URLSearchParams({ root: rootId, path: relPath });
    return this.request<FileContentResponse>(
      `/api/v1/devices/${encodeURIComponent(deviceId)}/files/content?${qs.toString()}`
    );
  }

  /** Streams a file of any size from the device (agents 0.7 and newer). */
  deviceFileStreamUrl(deviceId: string, rootId: string, relPath: string): string {
    const qs = new URLSearchParams({ root: rootId, path: relPath });
    return `${this.baseUrl}/api/v1/devices/${encodeURIComponent(deviceId)}/files/download?${qs.toString()}`;
  }

  /** Streams a file to the device and reports progress from 0 to 1. */
  uploadDeviceFileStream(deviceId: string, rootId: string, relPath: string, file: Blob, overwrite: boolean, onProgress: (fraction: number) => void) {
    const qs = new URLSearchParams({ root: rootId, path: relPath, overwrite: String(overwrite) });
    const url = `${this.baseUrl}/api/v1/devices/${encodeURIComponent(deviceId)}/files/stream?${qs.toString()}`;
    return new Promise<void>((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      xhr.open("PUT", url);
      xhr.withCredentials = true;
      xhr.upload.onprogress = (e) => e.lengthComputable && onProgress(e.loaded / e.total);
      xhr.onload = () => {
        if (xhr.status >= 200 && xhr.status < 300) return resolve();
        let message = "Upload failed";
        try {
          message = (JSON.parse(xhr.responseText) as { error?: { message?: string } }).error?.message ?? message;
        } catch {
          // keep the generic message
        }
        reject(new Error(message));
      };
      xhr.onerror = () => reject(new Error("The connection was lost during the upload"));
      xhr.send(file);
    });
  }

  deviceFileDownloadUrl(deviceId: string, rootId: string, relPath: string): string {
    const qs = new URLSearchParams({ root: rootId, path: relPath, download: "1" });
    return `${this.baseUrl}/api/v1/devices/${encodeURIComponent(deviceId)}/files/content?${qs.toString()}`;
  }

  uploadDeviceFile(
    deviceId: string,
    payload: {
      root_id: string;
      rel_path: string;
      data_base64: string;
      expected_sha256?: string;
      overwrite?: boolean;
    }
  ) {
    return this.request<{ root_id: string; rel_path: string; name: string; size: number; sha256: string }>(
      `/api/v1/devices/${encodeURIComponent(deviceId)}/files/upload`,
      { method: "POST", body: JSON.stringify(payload) }
    );
  }

  // Workflows & Persistent Jobs (v0.5)
  listWorkflows() {
    return this.request<{ workflows: Workflow[]; templates: WorkflowTemplate[]; webhook_set: boolean; server_timezone: string }>(
      "/api/v1/workflows"
    );
  }

  createWorkflow(payload: {
    name: string;
    description?: string;
    enabled?: boolean;
    steps: WorkflowStep[];
    schedule_kind?: "manual" | "interval";
    schedule_interval_minutes?: number;
    trigger?: WorkflowTrigger;
    conditions?: WorkflowConditions;
    /** Required to arm an automation that puts a device to sleep. */
    confirm?: boolean;
  }) {
    return this.request<{ workflow: Workflow }>("/api/v1/workflows", {
      method: "POST",
      body: JSON.stringify(payload),
    });
  }

  updateWorkflow(
    id: string,
    payload: {
      name?: string;
      description?: string;
      enabled?: boolean;
      steps?: WorkflowStep[];
      schedule_kind?: "manual" | "interval";
      schedule_interval_minutes?: number;
      /** null removes it, leaving it out keeps it. */
      trigger?: WorkflowTrigger | null;
      conditions?: WorkflowConditions | null;
      confirm?: boolean;
    }
  ) {
    return this.request<{ workflow: Workflow }>(`/api/v1/workflows/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(payload),
    });
  }

  deleteWorkflow(id: string) {
    return this.request<void>(`/api/v1/workflows/${encodeURIComponent(id)}`, {
      method: "DELETE",
      body: JSON.stringify({ confirm: true }),
    });
  }

  runWorkflow(id: string, confirm = false) {
    return this.request<{ job: Job }>(`/api/v1/workflows/${encodeURIComponent(id)}/run`, {
      method: "POST",
      body: JSON.stringify({ confirm }),
    });
  }

  listJobs(params?: { workflow_id?: string; limit?: number }) {
    const qs = new URLSearchParams();
    if (params?.workflow_id) qs.set("workflow_id", params.workflow_id);
    if (params?.limit) qs.set("limit", String(params.limit));
    const suffix = qs.toString() ? `?${qs.toString()}` : "";
    return this.request<{ jobs: Job[] }>(`/api/v1/jobs${suffix}`);
  }

  getJob(id: string) {
    return this.request<{ job: Job; logs: JobLog[] }>(`/api/v1/jobs/${encodeURIComponent(id)}`);
  }

  cancelJob(id: string) {
    return this.request<{ job: Job }>(`/api/v1/jobs/${encodeURIComponent(id)}/cancel`, {
      method: "POST",
      body: JSON.stringify({}),
    });
  }

  // Scoped API / MCP Tokens (v0.6)
  /** Service accounts, their credentials and blueprints. For administrators. */
  serviceSettings() {
    return this.request<ServiceSettings>("/api/v1/service-accounts");
  }

  /** The password is needed to turn it on. */
  enableServiceApi(enabled: boolean, password?: string) {
    return this.request<void>("/api/v1/service-accounts/enabled", { method: "PUT", body: JSON.stringify({ enabled, password }) });
  }

  /** Whoever saves an account vouches for it. Saving enables it again. */
  saveServiceAccount(payload: ServiceAccountPayload, id?: string) {
    return this.request<{ account: Pick<ServiceAccount, "id" | "name"> }>(`/api/v1/service-accounts${id ? `/${encodeURIComponent(id)}` : ""}`, {
      method: id ? "PUT" : "POST",
      body: JSON.stringify(payload),
    });
  }

  disableServiceAccount(id: string) {
    return this.request<void>(`/api/v1/service-accounts/${encodeURIComponent(id)}/disable`, { method: "POST" });
  }

  /** Its apps stay and belong to the people who use Orbit. */
  deleteServiceAccount(id: string) {
    return this.request<void>(`/api/v1/service-accounts/${encodeURIComponent(id)}`, { method: "DELETE", body: JSON.stringify({ confirm: true }) });
  }

  createServiceCredential(id: string, payload: { label: string; expires_in_days: number; password: string }) {
    return this.request<{ credential: ServiceCredential; token: string }>(`/api/v1/service-accounts/${encodeURIComponent(id)}/credentials`, {
      method: "POST",
      body: JSON.stringify(payload),
    });
  }

  revokeServiceCredential(id: string, credential: string) {
    return this.request<void>(`/api/v1/service-accounts/${encodeURIComponent(id)}/credentials/${encodeURIComponent(credential)}`, { method: "DELETE" });
  }

  /** Approving needs the password, and root inside a container has to be allowed on top. */
  decideServiceBlueprint(id: string, payload: { decision: "approved" | "rejected" | "revoked"; note?: string; allow_root?: boolean; password?: string }) {
    return this.request<void>(`/api/v1/service-blueprints/${encodeURIComponent(id)}/decision`, { method: "POST", body: JSON.stringify(payload) });
  }

  listApiTokens() {
    return this.request<{ tokens: APIToken[]; available_scopes: string[] }>("/api/v1/api-tokens");
  }

  createApiToken(payload: {
    name: string;
    role?: Role;
    scopes: string[];
    expires_in_days?: number;
    /** The password of the signed-in administrator. */
    password: string;
  }) {
    return this.request<{ api_token: APIToken; token: string }>("/api/v1/api-tokens", {
      method: "POST",
      body: JSON.stringify(payload),
    });
  }

  revokeApiToken(id: string) {
    return this.request<void>(`/api/v1/api-tokens/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  }

  // Energy. Days begin at midnight in `tz`.
  getEnergy(per: EnergyPeriod, tz: string) {
    return this.request<EnergyOverview>(`/api/v1/energy?per=${per}&tz=${encodeURIComponent(tz)}`);
  }

  getDeviceEnergy(deviceId: string, per: EnergyPeriod, tz: string) {
    return this.request<DeviceEnergy>(`/api/v1/devices/${encodeURIComponent(deviceId)}/energy?per=${per}&tz=${encodeURIComponent(tz)}`);
  }

  setEnergyTracking(enabled: boolean) {
    return this.send<{ enabled: boolean }>("PUT", "/api/v1/energy/tracking", { enabled });
  }

  setEnergyTariffs(tariffs: EnergyTariff[]) {
    return this.send<{ tariffs: EnergyTariff[] }>("PUT", "/api/v1/energy/tariffs", { tariffs });
  }

  setDeviceEnergy(deviceId: string, settings: EnergySettingsInput) {
    return this.send<{ settings: EnergySettings }>("PUT", `/api/v1/devices/${encodeURIComponent(deviceId)}/energy`, settings);
  }

  /** Asks the meter once, without saving anything. */
  testMeter(deviceId: string, meter: EnergyMeterInput) {
    return this.send<{ watts: number }>("POST", `/api/v1/devices/${encodeURIComponent(deviceId)}/energy/test`, meter);
  }

  // Security & access management
  private send<T>(method: string, path: string, body?: unknown) {
    return this.request<T>(path, { method, ...(body === undefined ? {} : { body: JSON.stringify(body) }) });
  }

  getSecurity() {
    return this.request<SecurityOverview>("/api/v1/security");
  }

  getDeviceSecurity(deviceId: string) {
    return this.request<DeviceSecurity>(`/api/v1/devices/${encodeURIComponent(deviceId)}/security`);
  }

  /** Lets the device look at itself now, and answers with the new state. */
  scanDevice(deviceId: string) {
    return this.send<DeviceSecurity>("POST", `/api/v1/devices/${encodeURIComponent(deviceId)}/security/scan`);
  }

  /** What a change would do. Writes nothing anywhere. */
  planSecurityChange(deviceId: string, change: SecurityChangeSettings) {
    return this.send<SecurityPlan>("POST", `/api/v1/devices/${encodeURIComponent(deviceId)}/security/plan`, { change });
  }

  startSecurityChange(
    deviceId: string,
    payload: { change?: SecurityChangeSettings; backup_id?: string; mode?: "manual"; password: string }
  ) {
    return this.send<{ change: SecurityChange }>("POST", `/api/v1/devices/${encodeURIComponent(deviceId)}/security/changes`, {
      ...payload,
      confirm: true,
    });
  }

  turnHelperOff(deviceId: string) {
    return this.send<void>("POST", `/api/v1/devices/${encodeURIComponent(deviceId)}/security/helper/off`, { confirm: true });
  }

  listSecurityChanges() {
    return this.request<{ changes: SecurityChange[] }>("/api/v1/security/changes");
  }

  decideSecurityChange(id: string, decision: "keep" | "undo") {
    return this.send<{ change: SecurityChange }>("POST", `/api/v1/security/changes/${encodeURIComponent(id)}/${decision}`);
  }

  listSecurityPolicies() {
    return this.request<{ policies: SecurityPolicy[] }>("/api/v1/security/policies");
  }

  saveSecurityPolicy(id: string | null, payload: { name: string; description: string; settings: SecurityChangeSettings }) {
    return id
      ? this.send<{ id: string }>("PUT", `/api/v1/security/policies/${encodeURIComponent(id)}`, payload)
      : this.send<{ id: string }>("POST", "/api/v1/security/policies", payload);
  }

  deleteSecurityPolicy(id: string) {
    return this.send<void>("DELETE", `/api/v1/security/policies/${encodeURIComponent(id)}`);
  }

  assignSecurityPolicy(id: string, deviceIds: string[]) {
    return this.send<void>("PUT", `/api/v1/security/policies/${encodeURIComponent(id)}/devices`, { device_ids: deviceIds });
  }

  listSSHKeys() {
    return this.request<{ keys: SSHKey[]; default_from: string[] }>("/api/v1/security/keys");
  }

  createSSHKey(payload: { label: string; public_key: string; from?: string[]; expires_at?: string; device_ids: string[]; password: string }) {
    return this.send<{ key: SSHKey }>("POST", "/api/v1/security/keys", payload);
  }

  updateSSHKey(
    id: string,
    payload: {
      label?: string;
      from?: string[];
      /** null removes the end date. */
      expires_at?: string | null;
      device_ids?: string[];
      password?: string;
      accept_lockout?: boolean;
    }
  ) {
    return this.send<{ key: SSHKey }>("PATCH", `/api/v1/security/keys/${encodeURIComponent(id)}`, payload);
  }

  rotateSSHKey(id: string, payload: { public_key: string; expires_at?: string; password: string }) {
    return this.send<{ key: SSHKey }>("POST", `/api/v1/security/keys/${encodeURIComponent(id)}/rotate`, payload);
  }

  revokeSSHKey(id: string, acceptLockout = false) {
    return this.send<{ key: SSHKey }>("POST", `/api/v1/security/keys/${encodeURIComponent(id)}/revoke`, {
      confirm: true,
      accept_lockout: acceptLockout,
    });
  }

  deleteSSHKey(id: string) {
    return this.send<void>("DELETE", `/api/v1/security/keys/${encodeURIComponent(id)}`);
  }

  getMyPermissions() {
    return this.request<MyPermissions>("/api/v1/security/permissions");
  }

  listAccessRules() {
    return this.request<{ rules: AccessRule[]; permissions: Permission[] }>("/api/v1/security/access");
  }

  createAccessRule(payload: { device_id?: string; user_id?: string; role?: Role; denied: Permission[] }) {
    return this.send<{ rule: AccessRule }>("POST", "/api/v1/security/access", payload);
  }

  deleteAccessRule(id: string) {
    return this.send<void>("DELETE", `/api/v1/security/access/${encodeURIComponent(id)}`);
  }

  // People with an account
  listUsers() {
    return this.request<{ users: User[] }>("/api/v1/users");
  }

  createUser(payload: { email: string; name?: string; role: Role; password: string; current_password: string }) {
    return this.send<{ user: User }>("POST", "/api/v1/users", payload);
  }

  updateUser(id: string, payload: { role?: Role; disabled?: boolean; password?: string; current_password: string }) {
    return this.send<{ user: User }>("PATCH", `/api/v1/users/${encodeURIComponent(id)}`, payload);
  }

  deleteUser(id: string) {
    return this.send<void>("DELETE", `/api/v1/users/${encodeURIComponent(id)}?confirm=true`);
  }

  changePassword(currentPassword: string, password: string) {
    return this.send<void>("POST", "/api/v1/auth/password", { current_password: currentPassword, password });
  }

  // Secondary Network Reachability Probes
  probeDevice(id: string) {
    return this.request<{ probe: DeviceProbe }>(
      `/api/v1/devices/${encodeURIComponent(id)}/probe`,
      { method: "POST", body: JSON.stringify({}) }
    );
  }

  probeAllNetwork() {
    return this.request<{ probes: DeviceProbe[] }>("/api/v1/network/probe-all", {
      method: "POST",
      body: JSON.stringify({}),
    });
  }
}

export function buildWsUrl(path: string, explicitBase?: string): string {
  if (explicitBase) {
    const u = new URL(path, explicitBase);
    u.protocol = u.protocol === "https:" || u.protocol === "wss:" ? "wss:" : "ws:";
    return u.toString();
  }
  const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
  return `${proto}//${window.location.host}${path}`;
}

export function buildEventsWsUrl(explicitBase?: string): string {
  return buildWsUrl("/api/v1/ws/events", explicitBase);
}
