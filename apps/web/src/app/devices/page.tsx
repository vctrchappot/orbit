"use client";

import React, { useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { Activity, ChevronDown, KeyRound, Laptop, Plus, Search, X } from "lucide-react";
import { ApiError, type Device, type DeviceProbe, type Uptime } from "@compute-hub/api-client";
import { Button, CopyButton, EmptyState, Input, Meter, SectionHeader, SegmentedControl, buttonVariants, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { DeviceFormModal, EnrollDeviceModal } from "@/components/device-modals";
import { AgentUpdatesBanner } from "@/components/agent-updates";
import { MENU_ITEM, Menu } from "@/components/menu";
import { useTimeline } from "@/components/day-track";
import { WakeButton } from "@/components/device-ui";
import { OsLogo } from "@/components/os-logo";
import { deviceHref, lanAddress, memPercent, osLabel, sortDevices, tailnetAddress } from "@/lib/device";
import { doingNow } from "@/lib/now";
import { formatShare } from "@/lib/uptime";

type Filter = "all" | "online" | "offline" | "enrolled" | "demo";

const FILTER_LABEL: Record<Filter, string> = { all: "All", online: "Online", offline: "Offline", enrolled: "With agent", demo: "Demo" };

function Load({ label, percent }: { label: string; percent?: number | null }) {
  return (
    <div className="flex items-center gap-2 text-sm">
      <span className="w-14 text-muted-foreground">{label}</span>
      <Meter percent={percent} label={label} className="flex-1" />
      <span className="w-9 text-right text-foreground tabular-nums">{percent != null ? `${percent.toFixed(0)}%` : "—"}</span>
    </div>
  );
}

function Reach({ probe }: { probe: DeviceProbe }) {
  const hit = probe.targets.find((t) => t.reachable);
  return (
    <span title={probe.summary} className={hit ? "text-foreground" : "text-warning"}>
      {hit
        ? `Answers${hit.latency_ms != null ? ` in ${hit.latency_ms.toFixed(1)} ms` : ""}`
        : probe.targets.length === 0
          ? "No address to check"
          : "Does not answer"}
    </span>
  );
}

function DeviceRow({ device: d, probe, uptime }: { device: Device; probe?: DeviceProbe; uptime?: Uptime }) {
  const online = d.status === "online";
  const addresses = [tailnetAddress(d), lanAddress(d)].filter(Boolean);
  return (
    <li className="relative grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-3 border-b border-border py-3.5 transition-colors hover:bg-card md:grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)_minmax(0,1fr)_6rem] md:gap-x-8">
      <div className="min-w-0">
        <Link
          href={deviceHref(d.id)}
          title={[d.name, d.os_version || osLabel(d.os)].filter(Boolean).join(", ")}
          className={cn(
            "flex items-center gap-2 text-base font-semibold after:absolute after:inset-0 after:content-[''] focus-visible:outline-none focus-visible:after:rounded-md focus-visible:after:ring-2 focus-visible:after:ring-ring",
            online ? "text-foreground" : "text-muted-foreground"
          )}
        >
          <OsLogo device={d} />
          <span className="truncate">{d.name}</span>
        </Link>
        <p className="flex items-center gap-2 text-sm text-foreground">
          <span aria-hidden="true" className={cn("h-2 w-2 shrink-0 rounded-full", online ? "bg-success" : "bg-border-strong")} />
          <span className="sr-only">{online ? "Online" : "Offline"}.</span>
          <span className="truncate">{d.is_demo ? "Demo record" : doingNow(d)}</span>
        </p>
        {uptime && <p className="text-sm text-muted-foreground">{formatShare(uptime)} uptime in 18 hours</p>}
        <p className="truncate text-sm text-muted-foreground">{[d.os_version || osLabel(d.os), d.cpu_model].filter(Boolean).join(", ")}</p>
      </div>
      <div className={cn("space-y-1 max-md:order-last max-md:col-span-2", !online && "max-md:hidden")}>
        {online && (
          <>
            <Load label="CPU" percent={d.metrics?.cpu_usage_percent} />
            <Load label="Memory" percent={memPercent(d)} />
          </>
        )}
      </div>
      <div className="hidden min-w-0 text-sm text-muted-foreground md:block">
        {addresses.map((a) => (
          <p key={a} className="flex items-center gap-1 font-mono">
            <span className="truncate">{a}</span>
            <CopyButton value={a} label="Copy address" className="relative z-10" />
          </p>
        ))}
        {addresses.length === 0 && <p>No address known</p>}
        {probe ? <Reach probe={probe} /> : !online && !d.is_demo && d.wol_supported === "unsupported" && <p>Cannot be woken</p>}
      </div>
      <div className="relative z-10 justify-self-end">
        {online ? (
          <Link href={deviceHref(d.id)} className={buttonVariants({ variant: "secondary", className: "max-md:h-10" })}>
            Open<span className="sr-only"> {d.name}</span>
          </Link>
        ) : (
          <WakeButton device={d} variant="outline" hideWhenBlocked className="max-md:h-10" />
        )}
      </div>
    </li>
  );
}

export default function DevicesPage() {
  const { devices, user, toast } = useApp();
  const { data: timeline } = useTimeline(devices);
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<Filter>("all");
  const [enrollOpen, setEnrollOpen] = useState(false);
  const [addOpen, setAddOpen] = useState(false);
  const [label, setLabel] = useState("");
  const [probes, setProbes] = useState<Record<string, DeviceProbe>>({});
  const [probing, setProbing] = useState(false);

  const canEdit = user?.role === "admin" || user?.role === "operator";
  const isAdmin = user?.role === "admin";

  const probeAll = async () => {
    setProbing(true);
    try {
      const res = await api.probeAllNetwork();
      setProbes(Object.fromEntries(res.probes.map((p) => [p.device_id, p])));
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "The check failed", "error");
    } finally {
      setProbing(false);
    }
  };

  // Deep link from the command palette: /devices?enroll=1
  useEffect(() => {
    if (isAdmin && new URLSearchParams(window.location.search).get("enroll") === "1") {
      setEnrollOpen(true);
      window.history.replaceState(null, "", "/devices");
    }
  }, [isAdmin]);

  const counts = useMemo(
    () => ({
      all: devices.length,
      online: devices.filter((d) => d.status === "online").length,
      offline: devices.filter((d) => d.status !== "online").length,
      enrolled: devices.filter((d) => d.agent_enrolled).length,
      demo: devices.filter((d) => d.is_demo).length,
    }),
    [devices]
  );

  const labels = useMemo(() => [...new Set(devices.flatMap((d) => [d.group, ...(d.tags ?? [])]).filter(Boolean))].sort(), [devices]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return sortDevices(devices).filter((d) => {
      if (filter === "online" && d.status !== "online") return false;
      if (filter === "offline" && d.status === "online") return false;
      if (filter === "enrolled" && !d.agent_enrolled) return false;
      if (filter === "demo" && !d.is_demo) return false;
      if (label && d.group !== label && !d.tags?.includes(label)) return false;
      if (!q) return true;
      return [d.name, d.hostname, d.cpu_model, d.gpu_model, d.os, d.os_version, d.mac_address, tailnetAddress(d), lanAddress(d), d.group, ...(d.tags ?? [])]
        .join(" ")
        .toLowerCase()
        .includes(q);
    });
  }, [devices, query, filter, label]);

  const filterOptions = (["all", "online", "offline", "enrolled", "demo"] as Filter[])
    .filter((f) => f !== "demo" || counts.demo > 0)
    .map((f) => ({ value: f, label: FILTER_LABEL[f], count: counts[f] }));

  return (
    <div className="space-y-6">
      <SectionHeader
        title="Devices"
        actions={
          <>
            {canEdit && (
              <Menu
                trigger={
                  <>
                    {probing ? "Checking…" : "More"}
                    <ChevronDown className="h-3.5 w-3.5" />
                  </>
                }
                triggerClassName={buttonVariants({ variant: "secondary" })}
                className="max-sm:right-auto max-sm:left-0"
              >
                {devices.some((d) => !d.is_demo) && (
                  <button type="button" className={MENU_ITEM} disabled={probing} onClick={() => void probeAll()}>
                    <Activity />
                    Check connections
                  </button>
                )}
                <button type="button" className={MENU_ITEM} onClick={() => setAddOpen(true)}>
                  <Plus />
                  Add without agent
                </button>
              </Menu>
            )}
            {isAdmin && (
              <Button onClick={() => setEnrollOpen(true)}>
                <KeyRound className="h-3.5 w-3.5" />
                Add device
              </Button>
            )}
          </>
        }
      />

      <AgentUpdatesBanner />

      <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
        <div className="relative w-full md:max-w-xs">
          <Search className="pointer-events-none absolute top-1/2 left-3 h-4 w-4 -translate-y-1/2 text-subtle-foreground" />
          <Input
            type="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search name, hardware, IP, MAC…"
            aria-label="Search devices"
            className="pr-8 pl-9 [&::-webkit-search-cancel-button]:hidden"
          />
          {query && (
            <button
              type="button"
              onClick={() => setQuery("")}
              aria-label="Clear search"
              className="absolute top-1/2 right-2 -translate-y-1/2 rounded p-0.5 text-subtle-foreground hover:text-foreground"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          )}
        </div>
        <SegmentedControl label="Filter devices" value={filter} onChange={setFilter} options={filterOptions} className="min-w-0" />
      </div>

      {labels.length > 0 && (
        <div role="group" aria-label="Filter by group or tag" className="-mt-2 flex gap-1.5 overflow-x-auto">
          {labels.map((l) => (
            <button
              key={l}
              type="button"
              aria-pressed={label === l}
              onClick={() => setLabel(label === l ? "" : l)}
              className={`h-7 shrink-0 rounded-full border px-3 text-xs ${label === l ? "border-foreground bg-foreground text-background" : "border-border text-muted-foreground hover:text-foreground"}`}
            >
              {l}
            </button>
          ))}
        </div>
      )}

      {filtered.length === 0 ? (
        <EmptyState
          title={devices.length === 0 ? "No devices yet" : "No matching devices"}
          description={
            devices.length === 0
              ? "Add a device with its agent to see it live, or without one just to wake it."
              : "Try a different search or filter."
          }
          action={
            devices.length > 0 ? (
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  setQuery("");
                  setFilter("all");
                  setLabel("");
                }}
              >
                Clear filters
              </Button>
            ) : isAdmin ? (
              <Button onClick={() => setEnrollOpen(true)}>Add device</Button>
            ) : undefined
          }
        />
      ) : (
        <ul className="border-t border-border">
          {filtered.map((d) => (
            <DeviceRow key={d.id} device={d} probe={probes[d.id]} uptime={timeline?.uptime?.[d.id]} />
          ))}
        </ul>
      )}

      <EnrollDeviceModal open={enrollOpen} onClose={() => setEnrollOpen(false)} />
      <DeviceFormModal open={addOpen} onClose={() => setAddOpen(false)} />
    </div>
  );
}
