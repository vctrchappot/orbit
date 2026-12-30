/** Other systems that run apps here through the Service API (contracts/service-api/v1.yaml). */

export interface ServiceQuota {
  workloads: number;
  memory_mb: number;
  cpus: number;
  pids: number;
  ports: number;
  data_mb: number;
  /** Made on request, for each app. */
  backups: number;
}

export interface ServiceCredential {
  id: string;
  service_account_id: string;
  label: string;
  token_prefix: string;
  expires_at: string;
  last_used_at?: string;
  revoked_at?: string;
  created_by: string;
  created_at: string;
}

export interface ServiceAccount {
  id: string;
  name: string;
  disabled: boolean;
  scopes: string[];
  /** Addresses that it may call from: this server or the tailnet. */
  networks: string[];
  devices: string[];
  quota: ServiceQuota;
  created_at: string;
  updated_at: string;
  /** Administrator who vouches for it. Empty when nobody does, so that it can do nothing. */
  sponsor: string;
  usage: Omit<ServiceQuota, "backups">;
  credentials: ServiceCredential[];
}

export interface ServiceBlueprintSpec {
  name: string;
  version: string;
  description?: string;
  containers: {
    name: string;
    image: string;
    tag?: string;
    args?: string[];
    env?: Record<string, string>;
    secrets?: { env: string; name: string }[];
    user: number;
    root: boolean;
    writable: boolean;
    resources: { memory_mb: number; cpus: number; pids: number };
    health?: { command: string[]; interval_seconds: number; start_seconds: number };
    volumes?: { name: string; path: string }[];
    ports?: { port: number; protocol: "tcp" | "udp" }[];
    stop_seconds: number;
    stop_signal?: string;
    restart: "always" | "on-failure" | "no";
  }[];
  endpoints?: { name: string; container: string; container_port: number; port: number; protocol: "tcp" | "udp"; web: boolean }[];
  parameters?: { key: string; label?: string; container: string; env: string; type: "string" | "integer"; pattern?: string; min?: number; max?: number; default?: string; required: boolean }[];
}

/** What a service wants to run. It never changes; an administrator decides about it. */
export interface ServiceBlueprint {
  id: string;
  service_account_id: string;
  status: "pending" | "approved" | "rejected" | "revoked";
  note?: string;
  decided_by?: string;
  decided_at?: string;
  created_at: string;
  /** Containers that want to run as root inside, which has to be allowed separately. */
  root_containers: string[];
  spec: ServiceBlueprintSpec;
}

export interface ServiceSettings {
  enabled: boolean;
  /** Path of the API on this server. */
  base_path: string;
  api_version: string;
  available_scopes: string[];
  accounts: ServiceAccount[];
  blueprints: ServiceBlueprint[];
}

export interface ServiceAccountPayload {
  name: string;
  scopes: string[];
  networks: string[];
  devices: string[];
  quota: ServiceQuota;
  /** The password of the signed-in administrator. */
  password: string;
}
