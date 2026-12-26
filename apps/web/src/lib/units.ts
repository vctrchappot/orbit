import { formatBytes, formatRelativeTime, unitTarget, type ServiceInfo, type SystemUnit } from "@compute-hub/api-client";

const UNIT_STATE: Record<SystemUnit["state"], string> = { running: "Running", stopped: "Stopped", failed: "Failed" };

/**
 * The units to show: what a person cares about first, the rest apart. A watched
 * one that the device no longer names has stopped, and must stay reachable.
 */
export function splitUnits(service: ServiceInfo, watched: string[]): { main: SystemUnit[]; rest: SystemUnit[] } {
  const units = service.units ?? [];
  const known = new Set(units.map(unitTarget));
  const gone = watched
    .filter((t) => !known.has(t))
    .map((t): SystemUnit => {
      const id = t.replace(/^user\//, "");
      return { id, name: id.replace(/\.service$/, ""), state: "stopped", main: true, user: t !== id };
    });
  const first = (u: SystemUnit) => u.main || watched.includes(unitTarget(u));
  return { main: [...units.filter(first), ...gone], rest: units.filter((u) => !first(u)) };
}

/** Where to open the website of a unit, "" without one that others can reach. */
export function unitAddress(u: SystemUnit, host: string): string {
  const page = u.state === "running" ? u.ports?.find((p) => p.web && !p.local) : undefined;
  return page && host ? `http://${host}:${page.port}` : "";
}

/** "Port 8090, 496 MB, since 3 days ago" */
export function unitDetail(u: SystemUnit): string {
  const ports = u.ports ?? [];
  const where = ports.length > 0 ? `port${ports.length > 1 ? "s" : ""} ${ports.map((p) => p.port).join(", ")}${ports.every((p) => p.local) ? " on the device itself" : ""}` : "";
  return [UNIT_STATE[u.state], u.since ? `started ${formatRelativeTime(u.since)}` : "", where, u.memory_bytes ? formatBytes(u.memory_bytes) : ""].filter(Boolean).join(", ");
}
