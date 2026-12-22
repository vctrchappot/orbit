"use client";

import { useEffect, useState } from "react";
import type { AgentRelease, Device } from "@compute-hub/api-client";
import { api } from "@/lib/api";

/** True when version `a` is strictly newer than `b` (x.y.z). Unknown versions never compare. */
export function isNewerVersion(a?: string, b?: string): boolean {
  const re = /^\d+\.\d+\.\d+$/;
  if (!a || !b || !re.test(a) || !re.test(b)) return false;
  const x = a.split(".").map(Number);
  const y = b.split(".").map(Number);
  for (let i = 0; i < 3; i++) if (x[i] !== y[i]) return x[i] > y[i];
  return false;
}

/** Version this device could move to, or null. */
export function updateFor(device: Device, release: AgentRelease | null): string | null {
  if (!release?.available || !device.agent_enrolled || device.is_demo) return null;
  if (!release.platforms.includes(`${device.os}-${device.arch}`)) return null;
  return isNewerVersion(release.version, device.agent_version) ? release.version : null;
}

/** Whether the connected agent will accept the update right now. */
export function canSelfUpdate(device: Device): boolean {
  return device.status === "online" && Boolean(device.capabilities.actions?.includes("update_agent"));
}

export function useAgentRelease(): AgentRelease | null {
  const [release, setRelease] = useState<AgentRelease | null>(null);
  useEffect(() => {
    let active = true;
    api
      .getAgentReleases()
      .then((r) => active && setRelease(r))
      .catch(() => {
        /* an older control plane has no release endpoint */
      });
    return () => {
      active = false;
    };
  }, []);
  return release;
}
