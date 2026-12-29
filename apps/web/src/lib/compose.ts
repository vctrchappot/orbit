import { parse } from "yaml";
import { emptyContainer, freeName, imageName, joinWords, looksSecret, newId, opening, slug, splitWords, openingName, STOP_SIGNALS, type AppDraft, type ContainerDraft } from "./own-app.ts";

export interface ComposeVariable {
  name: string;
  fallback: string;
  secret: boolean;
}

export interface ComposeResult {
  draft: AppDraft;
  /** What the file leaves open, such as ${DB_PASSWORD}. */
  variables: ComposeVariable[];
  /** Things that work differently here. */
  notes: string[];
  /** Things that this app needs and that Orbit does not do. */
  problems: string[];
}

type Dict = Record<string, unknown>;
const isDict = (v: unknown): v is Dict => typeof v === "object" && v !== null && !Array.isArray(v);
const text = (v: unknown): string => (v === null || v === undefined ? "" : String(v));
const list = (v: unknown): unknown[] => (Array.isArray(v) ? v : v === null || v === undefined ? [] : [v]);

const VARIABLE = /\$(?:\$|\{([A-Za-z_]\w*)(?:(:?[-?+])([^}]*))?\}|([A-Za-z_]\w*))/g;

/** As many as a container can have here. */
const MOST_PORTS = 20;

/** "7000" or "7000-7003" as single ports; nothing when it is neither or too many. */
function portRange(s: string): number[] {
  const m = /^(\d+)(?:-(\d+))?$/.exec(s.trim());
  if (!m) return [];
  const [first, last] = [Number(m[1]), Number(m[2] ?? m[1])];
  if (first < 1 || last > 65535 || last < first || last - first >= MOST_PORTS) return [];
  return Array.from({ length: last - first + 1 }, (_, i) => first + i);
}

/** "512m" or "1.5g" in MB. */
function megabytes(v: unknown): string {
  const m = /^([\d.]+)\s*([kmg]?)i?b?$/i.exec(text(v).trim());
  if (!m) return "";
  const factor = { "": 1 / 1048576, k: 1 / 1024, m: 1, g: 1024 }[m[2].toLowerCase()] ?? 1;
  return String(Math.max(32, Math.ceil(Number(m[1]) * factor)));
}

/** "1m30s", "90s" or "90" in seconds; nothing when it is neither. */
function seconds(v: unknown): number {
  const s = text(v).trim();
  if (/^\d+$/.test(s)) return Number(s);
  if (!/^([\d.]+(h|ms|us|m|s))+$/.test(s)) return 0;
  const factor: Record<string, number> = { h: 3600, m: 60, s: 1, ms: 0.001, us: 0.000001 };
  return Math.ceil([...s.matchAll(/([\d.]+)(h|ms|us|m|s)/g)].reduce((sum, [, n, unit]) => sum + Number(n) * factor[unit], 0));
}
const within = (n: number, low: number, high: number) => String(Math.min(high, Math.max(low, n)));

/**
 * Reads a Docker Compose file into the form. Nothing is sent anywhere, and
 * nothing is left out silently that could matter.
 */
export function readCompose(source: string, values: Record<string, string> = {}): ComposeResult {
  let file: unknown;
  try {
    file = parse(source, { merge: true });
  } catch (err) {
    throw new Error(`This is not valid YAML: ${err instanceof Error ? err.message.split("\n")[0] : "unknown error"}`);
  }
  if (!isDict(file) || !isDict(file.services) || Object.keys(file.services).length === 0) throw new Error("There are no services in this file");

  const variables = new Map<string, ComposeVariable>();
  const secretValues = new Set<string>();
  const notes = new Set<string>();
  const problems = new Set<string>();

  const variable = (name: string, fallback: string): string => {
    const known = variables.get(name);
    if (!known) variables.set(name, { name, fallback, secret: looksSecret(name) });
    else if (!known.fallback) known.fallback = fallback;
    const value = values[name] || fallback;
    if (looksSecret(name) && value) secretValues.add(value);
    return value;
  };
  const fill = (s: string): string =>
    s.replace(VARIABLE, (all, braced: string | undefined, op: string | undefined, rest: string | undefined, bare: string | undefined) => {
      if (all === "$$") return "$";
      return variable((braced ?? bare)!, op?.endsWith("-") ? (rest ?? "") : "");
    });
  const filled = (v: unknown): unknown => {
    if (typeof v === "string") return fill(v);
    if (Array.isArray(v)) return v.map(filled);
    if (isDict(v)) return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, filled(x)]));
    return v;
  };

  const services = Object.entries(file.services).filter((e): e is [string, Dict] => isDict(e[1]));
  const folderNames = new Map<string, string>();
  const secretOwner = new Map<string, string>();
  const waits = new Map<string, string[]>();
  const hosts = services.flatMap(([key, s]) => (s.container_name && slug(key) !== s.container_name ? [[text(s.container_name), slug(key)] as const] : []));

  const drafts = services.map(([key, raw]): ContainerDraft => {
    const s = filled(raw) as Dict;
    const c = emptyContainer(slug(key));
    const note = (t: string) => notes.add(`${key}: ${t}`);
    const problem = (t: string) => problems.add(`${key}: ${t}`);
    c.typed = text(s.image);
    if (!c.typed) problem("it is built from source code. Orbit needs a finished image.");
    waits.set(c.name, (isDict(s.depends_on) ? Object.keys(s.depends_on) : list(s.depends_on).map(text)).map((x) => slug(x)));

    // Settings
    const env: [string, string][] = isDict(s.environment)
      ? Object.entries(s.environment).map(([k, v]) => [k, v === null ? variable(k, "") : text(v)])
      : list(s.environment).map((line): [string, string] => {
          const [k, ...rest] = text(line).split("=");
          return [k, rest.length > 0 ? rest.join("=") : variable(k, "")];
        });
    for (const [name, original] of env) {
      let value = original;
      // Other services are reached under their name here, not their container_name.
      for (const [from, to] of hosts) value = value.replace(new RegExp(`(^|[^\\w-])${from.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}(?![\\w-])`, "g"), `$1${to}`);
      const secret = (looksSecret(name) && value !== "") || [...secretValues].some((x) => value.includes(x));
      const id = newId();
      const from = secret ? secretOwner.get(value) : undefined;
      if (secret && !from) secretOwner.set(value, id);
      c.settings.push(from ? { id, env: name, kind: "shared", value: "", from } : { id, env: name, kind: secret ? "secret" : "text", value });
    }
    if (s.env_file) note("the settings from its env_file are not in this file. Add them below.");

    // Folders
    for (const v of list(s.volumes)) {
      let from = "";
      let path = "";
      if (isDict(v)) {
        if (v.type === "tmpfs") continue;
        from = text(v.source);
        path = text(v.target);
      } else {
        const parts = text(v).split(":");
        [from, path] = parts.length > 1 ? parts : ["", parts[0]];
      }
      path = path.replace(/(.)\/+$/, "$1");
      if (!path) continue;
      if (/docker\.sock|podman\.sock/.test(from + path)) {
        problem("it wants to control all containers of the device. Orbit never allows that.");
        continue;
      }
      if (path === "/etc/localtime" || path === "/etc/timezone") continue;
      const bind = /^[./~]/.test(from) || (isDict(v) && v.type === "bind");
      if (bind && /\.[a-z0-9]{1,6}$/i.test(path)) {
        problem(`it needs your file ${from}, which Orbit cannot hand over yet.`);
        continue;
      }
      if (bind) note(`${path} starts empty in Orbit's own storage, not with what is in ${from}.`);
      const identity = from || `${key}:${path}`;
      const name = folderNames.get(identity) ?? freeName(from && !bind ? from : path.split("/").pop()!, folderNames.values());
      folderNames.set(identity, name);
      c.folders.push({ name, path });
    }

    // Ports
    for (const p of list(s.ports)) {
      const [outer, inner, protocol] = isDict(p)
        ? [text(p.published), text(p.target), text(p.protocol) || "tcp"]
        : (() => {
            const [address, proto = "tcp"] = text(p).split("/");
            const parts = address.replace(/^\[[^\]]*\]:/, "").split(":");
            return [parts.length > 1 ? parts[parts.length - 2] : "", parts[parts.length - 1], proto];
          })();
      if (protocol !== "tcp" && protocol !== "udp") {
        note(`port ${inner} uses ${protocol.toUpperCase()}, which Orbit cannot open.`);
        continue;
      }
      const inside = portRange(inner);
      const outside = portRange(outer);
      if (inside.length === 0) {
        note(`the ports ${inner} are left out. Add those that you need below, up to ${MOST_PORTS}.`);
        continue;
      }
      inside.forEach((port, i) => {
        const o = opening(port, protocol === "udp");
        if (outside.length === inside.length && outside[i] >= 1024) o.port = String(outside[i]);
        c.openings.push(o);
      });
    }
    // One number for both protocols is a protocol of its own, not a web page.
    for (const o of c.openings) {
      if (o.web && c.openings.some((x) => x.udp && x.container === o.container)) Object.assign(o, { web: false, name: openingName(o.container, false, false) });
    }
    if (c.openings.length > MOST_PORTS) {
      note(`it opens more than ${MOST_PORTS} ports. Only the first ones are taken over.`);
      c.openings.length = MOST_PORTS;
    }

    // How it runs
    c.args = joinWords(typeof s.command === "string" ? splitWords(s.command) : list(s.command).map(text));
    if (s.entrypoint !== undefined) problem("it replaces the program of the image (entrypoint), which Orbit does not do.");
    const user = text(s.user).split(":")[0];
    if (/^\d+$/.test(user) && user !== "0") c.user = user;
    else if (user && user !== "0" && user !== "root") note(`choose a number for its user "${user}" below, or leave it empty.`);
    else if (user) note("it asks to run as root. Orbit does not do that by itself; you can allow it below.");
    if (s.read_only === true) c.writable = false;
    const resources = isDict(s.deploy) && isDict(s.deploy.resources) && isDict(s.deploy.resources.limits) ? s.deploy.resources.limits : {};
    c.memory = megabytes(s.mem_limit ?? resources.memory) || c.memory;
    const cpus = Number(text(s.cpus ?? resources.cpus));
    if (cpus > 0) c.cpus = String(cpus);
    const pids = Number(text(s.pids_limit ?? resources.pids));
    if (pids > 0) c.pids = within(pids, 16, 32768);
    const restart = text(s.restart);
    if (restart === "no" || restart === "false") c.restart = "no";
    else if (restart.startsWith("on-failure")) c.restart = "on-failure";
    const grace = seconds(s.stop_grace_period);
    if (grace > 0) c.stopSeconds = within(grace, 1, 300);
    if (grace > 300) note("it may take longer to stop than Orbit waits (300 seconds).");
    if (s.stop_signal) {
      const signal = `SIG${text(s.stop_signal).toUpperCase().replace(/^SIG/, "")}`;
      if (STOP_SIGNALS.includes(signal)) c.stopSignal = signal;
      else note(`it is stopped with ${text(s.stop_signal)}, which Orbit does not use. Choose another signal below if it does not end well.`);
    }
    if (isDict(s.healthcheck) && s.healthcheck.test) {
      const test = s.healthcheck.test;
      const words = Array.isArray(test) ? test.map(text) : ["CMD-SHELL", text(test)];
      const command = words[0] === "CMD-SHELL" ? splitWords(words.slice(1).join(" ").replace(/\s*\|\|\s*exit 1\s*$/, "")) : words[0] === "CMD" ? words.slice(1) : [];
      if (command.length > 0 && command.every((w) => /^[A-Za-z0-9_./:=@,+-]{1,200}$/.test(w))) {
        c.health = command.join(" ");
        const [interval, start] = [seconds(s.healthcheck.interval), seconds(s.healthcheck.start_period)];
        if (interval > 0) c.healthInterval = within(interval, 5, 3600);
        // Without room to fail at the start, Orbit's own default is the safer one.
        if (start > 60) c.healthStart = within(start, 1, 3600);
      }
    }

    // What containers here never get
    if (s.privileged === true) problem("it wants full control of the device (privileged). Orbit never allows that.");
    if (/^(host|container:)/.test(text(s.network_mode)) || text(s.pid) === "host") problem("it wants the network or processes of the device itself. Orbit never allows that.");
    if (list(s.cap_add).length > 0) problem(`it asks for extra system rights (${list(s.cap_add).map(text).join(", ")}), which Orbit does not give.`);
    if (list(s.devices).length > 0) problem("it asks for hardware of the device, which Orbit does not hand over yet.");
    if (list(s.secrets).length > 0 || list(s.configs).length > 0) problem("it reads secrets or settings from files, which Orbit cannot hand over yet.");
    return c;
  });

  // What others wait for comes first; Orbit starts them in this order.
  const containers: ContainerDraft[] = [];
  const visit = (c: ContainerDraft, path: string[]) => {
    if (containers.includes(c) || path.includes(c.name)) return;
    for (const name of waits.get(c.name) ?? []) {
      const other = drafts.find((x) => x.name === name);
      if (other) visit(other, [...path, c.name]);
    }
    containers.push(c);
  };
  drafts.forEach((c) => visit(c, []));

  const main = containers.find((c) => c.openings.length > 0) ?? containers[containers.length - 1];
  const name = text(file.name) || imageName(main.typed) || main.name;
  return {
    draft: { name: name.charAt(0).toUpperCase() + name.slice(1), containers },
    variables: [...variables.values()],
    notes: [...notes],
    problems: [...problems],
  };
}

/** A password for a variable that the file leaves open. */
export function randomSecret(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(20));
  return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}
