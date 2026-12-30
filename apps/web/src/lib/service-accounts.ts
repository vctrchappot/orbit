import type { ServiceBlueprint, ServiceBlueprintSpec, ServiceQuota } from "@compute-hub/api-client";

export const SCOPE_TEXT: Record<string, string> = {
  "nodes:read": "See its devices",
  "blueprints:read": "See its blueprints",
  "blueprints:propose": "Propose what it wants to run",
  "workloads:read": "See its apps",
  "workloads:deploy": "Install, change and update apps",
  "workloads:operate": "Start, stop and restart",
  "workloads:delete": "Remove apps and delete their data",
  "secrets:write": "Replace secrets",
  "metrics:read": "See what apps use",
  "logs:read": "Read logs",
  "events:read": "See what happened to its apps",
  "backups:read": "See backups",
  "backups:write": "Make and test backups",
  "backups:restore": "Replace data with a backup",
  "backups:delete": "Delete backups",
  "registries:manage": "Save logins for private registries",
};

export const QUOTA_FIELDS: { key: keyof ServiceQuota; label: string; step?: number }[] = [
  { key: "workloads", label: "Apps" },
  { key: "memory_mb", label: "Memory (MB)" },
  { key: "cpus", label: "Processor cores", step: 0.1 },
  { key: "pids", label: "Processes" },
  { key: "ports", label: "Ways in" },
  { key: "data_mb", label: "Data (MB)" },
  { key: "backups", label: "Backups on request, per app" },
];

export const splitList = (text: string) => text.split(/[\s,]+/).filter(Boolean);

/** A network of one address is that address. */
export const plainAddress = (network: string) => network.replace(network.includes(":") ? /\/128$/ : /\/32$/, "");

type Container = ServiceBlueprintSpec["containers"][number];

/** What an administrator has to know about a container before approving it, without leaving anything out. */
export function containerFacts(c: Container, spec: ServiceBlueprintSpec): [string, string][] {
  const facts: [string, string][] = [["Image", c.tag ? `${c.image} (${c.tag})` : c.image]];
  const add = (label: string, value?: string) => value && facts.push([label, value]);
  add("Runs as", c.root ? "root inside the container" : c.user ? `user ${c.user}` : "the image's own user, never root");
  add("Limits", `${c.resources.memory_mb} MB of memory, ${c.resources.cpus} ${c.resources.cpus === 1 ? "core" : "cores"}, ${c.resources.pids} processes`);
  add("Arguments", c.args?.join("\n"));
  add("Settings", Object.entries(c.env ?? {}).map(([k, v]) => `${k}=${v}`).join("\n"));
  add("Secrets", c.secrets?.map((s) => s.env).join(", "));
  add("Keeps data in", c.volumes?.map((v) => v.path).join(", "));
  add("May change its own files", c.writable ? "yes, until it ends" : "");
  add("Health check", c.health?.command.join(" "));
  add("When it ends", c.restart === "no" ? "stays off" : c.restart === "on-failure" ? "starts again after an error" : "");
  add("Stops with", c.stop_signal);
  add(
    "Each app may choose",
    (spec.parameters ?? [])
      .filter((p) => p.container === c.name)
      .map((p) => `${p.env}: ${p.type === "integer" ? `${p.min} to ${p.max}` : `text that matches ${p.pattern}`}`)
      .join("\n")
  );
  add(
    "Ways in, tailnet only",
    (spec.endpoints ?? [])
      .filter((e) => e.container === c.name)
      .map((e) => `${e.name}: ${e.protocol.toUpperCase()} ${e.port}${e.web ? ", web page" : ""}`)
      .join("\n")
  );
  return facts;
}

/** What waits for a decision comes first, then the newest. */
export function sortBlueprints(list: ServiceBlueprint[]): ServiceBlueprint[] {
  return [...list].sort((a, b) => Number(b.status === "pending") - Number(a.status === "pending") || b.created_at.localeCompare(a.created_at));
}
