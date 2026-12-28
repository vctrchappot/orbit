"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import type { Device, KeptWorkload, Workload, WorkloadAccount } from "@compute-hub/api-client";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";

export interface DeviceApps {
  device: Device;
  account: WorkloadAccount;
  apps: Workload[];
  /** Removed ones whose data is still there. */
  kept: KeptWorkload[];
}

/** Devices that can run apps: Orbit uses systemd and Podman for them. */
export const canRunApps = (d: Device) => d.os === "linux" && d.agent_enrolled && !d.is_demo;

/** What Orbit runs, per device. `null` until everything was loaded once. */
export function useApps(only?: string) {
  const { devices, lastEvent } = useApp();
  const [data, setData] = useState<Record<string, Omit<DeviceApps, "device">>>({});
  const [failed, setFailed] = useState<Record<string, true>>({});
  const able = useMemo(() => devices.filter((d) => canRunApps(d) && (!only || d.id === only)), [devices, only]);
  const ids = able.map((d) => d.id).join(",");

  const load = useCallback(async (id: string) => {
    try {
      const { account, workloads, kept } = await api.listWorkloads(id);
      setData((prev) => ({ ...prev, [id]: { account, apps: workloads, kept } }));
      setFailed(({ [id]: _, ...rest }) => rest);
    } catch {
      setFailed((prev) => ({ ...prev, [id]: true }));
    }
  }, []);

  useEffect(() => {
    if (ids) ids.split(",").forEach((id) => void load(id));
  }, [ids, load]);
  useEffect(() => {
    if (lastEvent?.type !== "workloads.updated") return;
    const id = (lastEvent.payload as { device_id?: string }).device_id;
    if (id && ids.split(",").includes(id)) void load(id);
  }, [lastEvent, ids, load]);

  const loaded = able.every((d) => data[d.id] || failed[d.id]);
  return {
    able,
    list: loaded ? able.flatMap((device): DeviceApps[] => (data[device.id] ? [{ device, ...data[device.id] }] : [])) : null,
    failed: able.filter((d) => failed[d.id] && !data[d.id]),
    reload: load,
  };
}
