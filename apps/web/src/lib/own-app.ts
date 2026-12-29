import type { OwnApplication, OwnTemplate, WorkloadContainer, WorkloadImage, WorkloadWay } from "@compute-hub/api-client";

/** What a person fills in before Orbit installs an app of their own choice. */
export interface AppDraft {
  name: string;
  containers: ContainerDraft[];
}

export interface Setting {
  id: string;
  env: string;
  /** "shared" takes the value of another secret of the app. */
  kind: "text" | "secret" | "shared";
  value: string;
  /** Secret that the device has already. An empty value keeps it. */
  saved?: string;
  /** For "shared": id of the setting that holds the secret. */
  from?: string;
}

export interface Folder {
  /** Name of the storage. Two containers with the same name share it. */
  name: string;
  path: string;
}

export interface Opening {
  name: string;
  container: string;
  port: string;
  web: boolean;
  udp: boolean;
}

export interface ContainerDraft {
  id: string;
  name: string;
  /** What the person typed, such as "grafana/grafana:12". */
  typed: string;
  /** Full name with digest, once the device has looked it up. */
  image: string;
  /** Version that was asked for, to look for updates later. */
  tag?: string;
  /** The image starts as root by itself. */
  root: boolean;
  /** The person lets it be root inside its container. */
  asRoot: boolean;
  user: string;
  memory: string;
  cpus: string;
  args: string;
  health: string;
  /** Seconds between two health checks, and how long the start may take. Empty is the default. */
  healthInterval: string;
  healthStart: string;
  /** Most processes and threads. */
  pids: string;
  restart: "always" | "on-failure" | "no";
  /** Seconds to end in good order. */
  stopSeconds: string;
  /** Empty is what the image names. */
  stopSignal: string;
  writable: boolean;
  settings: Setting[];
  folders: Folder[];
  openings: Opening[];
}

export const STOP_SIGNALS = ["SIGTERM", "SIGINT", "SIGQUIT", "SIGHUP", "SIGUSR1", "SIGUSR2"];

let counter = 0;
export const newId = () => `x${++counter}`;

/** Ports of databases and the like, which no browser can open. */
const NOT_WEB = new Set([22, 25, 53, 1433, 1883, 2222, 3306, 5432, 5672, 6379, 9042, 11211, 25565, 27017]);
/** Those of them that only other containers need. */
const INTERNAL = new Set([1433, 3306, 5432, 5672, 6379, 9042, 11211, 27017]);

export const looksSecret = (env: string) => /PASS|SECRET|TOKEN|CREDENTIAL|(^|_)KEY(_|$)|APIKEY/i.test(env) && !/_FILE$/i.test(env);

/** Characters that only a secret may have; a setting ends up in a file of systemd. */
export const needsSecret = (value: string) => /[%$"'\\`]/.test(value) || /[^\P{C}]/u.test(value) || value.length > 1000;

export const slug = (text: string, max = 40) =>
  text
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, "-")
    .slice(0, max)
    .replace(/^[-_]+|[-_]+$/g, "");

/** A name with letters and digits only that is not taken yet. */
export function freeName(wish: string, taken: Iterable<string>): string {
  const used = new Set(taken);
  const base = wish.toLowerCase().replace(/[^a-z0-9]/g, "").slice(0, 16) || "x";
  if (!used.has(base)) return base;
  for (let n = 2; ; n++) if (!used.has(base + n)) return base + n;
}

export const openingName = (container: string | number, web: boolean, udp: boolean) => (web ? "Web page" : udp ? `UDP port ${container}` : `Port ${container}`);

export function opening(container: number, udp = false): Opening {
  const web = !udp && !NOT_WEB.has(container);
  return { name: openingName(container, web, udp), container: String(container), port: String(container < 1024 ? 8000 + container : container), web, udp };
}

/** Programs that use one number for both protocols, such as many game servers, show no web page there. */
export function suggestOpenings(tcp: number[], udp: number[]): Opening[] {
  return [
    ...tcp.map((p) => (udp.includes(p) ? { ...opening(p), web: false, name: openingName(p, false, false) } : opening(p))),
    ...udp.map((p) => opening(p, true)),
  ];
}

export function emptyContainer(name = ""): ContainerDraft {
  return {
    id: newId(), name, typed: "", image: "", root: false, asRoot: false, user: "", memory: "512", cpus: "2", args: "", health: "", healthInterval: "", healthStart: "",
    pids: "512", restart: "always", stopSeconds: "30", stopSignal: "", writable: true, settings: [], folders: [], openings: [],
  };
}

/** The last part of an image name without its version: "ghcr.io/a/notes:1" is "notes". */
export const imageName = (typed: string) => typed.trim().split("@")[0].split("/").pop()!.split(":")[0];

export const allFolders = (d: AppDraft) => d.containers.flatMap((c) => c.folders.map((f) => f.name));

/**
 * Fills in what the image says about itself, without touching what is there.
 * A Compose file says by itself which ports to open, so nothing is suggested then.
 */
export function withImage(draft: AppDraft, id: string, info: WorkloadImage, suggestPorts = true): AppDraft {
  const names = allFolders(draft);
  return {
    ...draft,
    containers: draft.containers.map((c) => {
      if (c.id !== id) return c;
      const folders = [...c.folders];
      for (const path of info.volumes) {
        if (folders.some((f) => f.path === path || path.startsWith(`${f.path}/`))) continue;
        const name = freeName(path.split("/").pop() || "data", [...names, ...folders.map((f) => f.name)]);
        folders.push({ name, path });
      }
      const openings = !suggestPorts || c.openings.length > 0 || c.image ? c.openings : suggestOpenings(info.ports.filter((p) => !INTERNAL.has(p)).slice(0, 4), (info.udp_ports ?? []).slice(0, 4));
      return {
        ...c,
        image: info.image,
        tag: info.tag,
        root: info.root,
        user: c.user || (info.root && !c.asRoot ? "1000" : ""),
        health: c.health || (info.health ?? []).join(" "),
        folders,
        openings,
      };
    }),
  };
}

/** Splits a command line like a shell does, but runs nothing. */
export function splitWords(line: string): string[] {
  const words: string[] = [];
  let word = "";
  let quote = "";
  let started = false;
  for (let i = 0; i < line.length; i++) {
    const c = line[i];
    if (quote) {
      if (c === quote) quote = "";
      else if (c === "\\" && quote === '"' && i + 1 < line.length) word += line[++i];
      else word += c;
    } else if (c === '"' || c === "'") {
      quote = c;
      started = true;
    } else if (c === "\\" && i + 1 < line.length) {
      word += line[++i];
      started = true;
    } else if (/\s/.test(c)) {
      if (started || word) words.push(word);
      word = "";
      started = false;
    } else word += c;
  }
  if (started || word) words.push(word);
  return words;
}

export const joinWords = (words: string[]) => words.map((w) => (w === "" || /[\s"']/.test(w) ? `"${w.replace(/(["\\])/g, "\\$1")}"` : w)).join(" ");

const number = (text: string, what: string, low: number, high: number): number => {
  const n = Number(text.trim().replace(",", "."));
  if (!text.trim() || !Number.isFinite(n) || n < low || n > high) throw new Error(`${what} must be a number from ${low} to ${high}`);
  return n;
};
const whole = (text: string, what: string, low: number, high: number): number => Math.round(number(text, what, low, high));

/** Turns the form into a request, or throws an Error that says what is missing. */
export function toRequest(draft: AppDraft, password: string): OwnApplication {
  const settings = draft.containers.flatMap((c) => c.settings);
  const secrets: Record<string, string> = {};
  const names = new Map<string, string>();
  const taken = new Set(settings.flatMap((s) => (s.saved ? [s.saved] : [])));
  const isSecret = (s: Setting) => s.kind === "secret" || (s.kind === "text" && needsSecret(s.value));
  for (const s of settings) {
    if (!s.env.trim() || !isSecret(s)) continue;
    const name = s.saved ?? freeName(s.env, taken);
    taken.add(name);
    names.set(s.id, name);
    if (!s.saved || s.value) secrets[name] = s.value;
  }
  const access: WorkloadWay[] = [];
  const containers = draft.containers.map((c): WorkloadContainer => {
    const label = c.name || c.typed || "The container";
    if (!c.image) throw new Error(`${label}: the image was not found yet`);
    const env: Record<string, string> = {};
    const refs: { env: string; name: string }[] = [];
    for (const s of c.settings) {
      const key = s.env.trim();
      if (!key) continue;
      const name = names.get(s.kind === "shared" ? (s.from ?? "") : s.id);
      if (name) refs.push({ env: key, name });
      else if (s.kind === "shared") throw new Error(`${label}: choose which secret ${key} shares`);
      else env[key] = s.value;
    }
    const ports = new Map<string, { container: number; protocol?: "udp" }>();
    for (const o of c.openings) {
      const port = whole(o.container, `${label}: the port in the container`, 1, 65535);
      const protocol = o.udp ? ({ protocol: "udp" } as const) : {};
      ports.set(`${port}/${o.udp}`, { container: port, ...protocol });
      access.push({
        name: o.name.trim() || openingName(port, false, o.udp), container: c.name, container_port: port,
        port: whole(o.port, `${label}: the port on the device`, 1024, 65535), web: o.web && !o.udp, ...protocol,
      });
    }
    const health = splitWords(c.health);
    return {
      name: c.name,
      image: c.image,
      ...(c.tag ? { tag: c.tag } : {}),
      args: splitWords(c.args),
      env,
      secrets: refs,
      ...(c.asRoot ? { root: true } : {}),
      user: !c.asRoot && c.user.trim() ? whole(c.user, `${label}: the user`, 1, 65535) : 0,
      writable: c.writable,
      memory_mb: whole(c.memory, `${label}: the memory`, 32, 1 << 20),
      cpus: number(c.cpus, `${label}: the processor cores`, 0.1, 64),
      pids: whole(c.pids, `${label}: the number of processes`, 16, 32768),
      stop_seconds: whole(c.stopSeconds, `${label}: the time to stop`, 1, 300),
      ...(c.stopSignal ? { stop_signal: c.stopSignal } : {}),
      ...(c.restart !== "always" ? { restart: c.restart } : {}),
      ...(health.length > 0
        ? {
            health: {
              command: health,
              ...(c.healthInterval.trim() ? { interval_seconds: whole(c.healthInterval, `${label}: the time between health checks`, 5, 3600) } : {}),
              ...(c.healthStart.trim() ? { start_seconds: whole(c.healthStart, `${label}: the time to start`, 1, 3600) } : {}),
            },
          }
        : {}),
      volumes: c.folders.filter((f) => f.path.trim()).map((f) => ({ name: f.name, path: f.path.trim().replace(/(.)\/+$/, "$1") })),
      ports: [...ports.values()],
    };
  });
  return { password, name: draft.name.trim(), containers, access, secrets };
}

/** The form for something that is installed already. */
export function fromInstalled(name: string, containers: WorkloadContainer[], access: WorkloadWay[]): AppDraft {
  const owner = new Map<string, string>();
  return {
    name,
    containers: containers.map((c) => ({
      id: newId(),
      name: c.name,
      typed: c.image,
      image: c.image,
      tag: c.tag,
      root: false,
      asRoot: c.root ?? false,
      user: c.user ? String(c.user) : "",
      memory: String(c.memory_mb ?? 512),
      cpus: String(c.cpus ?? 2),
      args: joinWords(c.args ?? []),
      health: joinWords(c.health?.command ?? []),
      healthInterval: c.health?.command?.length && c.health.interval_seconds ? String(c.health.interval_seconds) : "",
      healthStart: c.health?.command?.length && c.health.start_seconds ? String(c.health.start_seconds) : "",
      pids: String(c.pids ?? 512),
      restart: c.restart || "always",
      stopSeconds: String(c.stop_seconds ?? 30),
      stopSignal: c.stop_signal ?? "",
      writable: c.writable ?? false,
      settings: [
        ...Object.entries(c.env ?? {}).map(([env, value]): Setting => ({ id: newId(), env, kind: "text", value })),
        ...(c.secrets ?? []).map((s): Setting => {
          const id = newId();
          const from = owner.get(s.name);
          if (from) return { id, env: s.env, kind: "shared", value: "", from };
          owner.set(s.name, id);
          return { id, env: s.env, kind: "secret", value: "", saved: s.name };
        }),
      ],
      folders: (c.volumes ?? []).map((v) => ({ ...v })),
      openings: access
        .filter((a) => a.container === c.name)
        .map((a) => ({ name: a.name, container: String(a.container_port), port: String(a.port), web: a.web ?? false, udp: a.protocol === "udp" })),
    })),
  };
}

/** A name that every device can look up again: with its version, or else exactly this build. */
export const imageToFind = (c: WorkloadContainer) => (c.tag ? `${c.image.split("@")[0]}:${c.tag}` : c.image);

/** The form for a saved template. Its images are looked up for the device, its secrets need new values. */
export function fromTemplate(t: Pick<OwnTemplate, "name" | "containers" | "access">): AppDraft {
  const draft = fromInstalled(t.name, t.containers, t.access);
  return {
    ...draft,
    containers: draft.containers.map((c, i) => ({ ...c, typed: imageToFind(t.containers[i]), image: "", settings: c.settings.map(({ saved: _, ...s }) => s) })),
  };
}

/** What a template keeps of the form: everything but the values of its secrets. */
export function toTemplate(draft: AppDraft): Pick<OwnTemplate, "containers" | "access"> {
  const { containers, access } = toRequest(draft, "");
  return { containers, access: access ?? [] };
}
