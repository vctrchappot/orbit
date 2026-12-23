"use client";

import React, { useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { ChevronRight, KeyRound, Laptop, LayoutGrid, List, Plus, Search, X } from "lucide-react";
import { formatBytes, formatRelativeTime } from "@compute-hub/api-client";
import { Badge, Button, Card, EmptyState, Input, Meter, SectionHeader, SegmentedControl, StatusBadge } from "@compute-hub/ui";
import { useApp } from "@/components/app-provider";
import { DeviceFormModal, EnrollDeviceModal } from "@/components/device-modals";
import { AgentUpdatesBanner } from "@/components/agent-updates";
import { DeviceCard, DeviceGlyph, WakeButton } from "@/components/device-ui";
import { WOL_META, lanAddress, memPercent, platformLine, sortDevices, tailnetAddress } from "@/lib/device";

type Filter = "all" | "online" | "offline" | "enrolled" | "demo";
type View = "cards" | "list";

const VIEW_KEY = "orbit-devices-view";

export default function DevicesPage() {
  const { devices, user } = useApp();
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<Filter>("all");
  const [enrollOpen, setEnrollOpen] = useState(false);
  const [addOpen, setAddOpen] = useState(false);
  const [label, setLabel] = useState("");
  const [view, setView] = useState<View>("cards");

  // Read after mount: the server render has no access to the browser's storage.
  useEffect(() => {
    if (window.localStorage.getItem(VIEW_KEY) === "list") setView("list");
  }, []);

  const chooseView = (next: View) => {
    setView(next);
    window.localStorage.setItem(VIEW_KEY, next);
  };

  const canEdit = user?.role === "admin" || user?.role === "operator";
  const isAdmin = user?.role === "admin";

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
    .map((f) => ({ value: f, label: f.charAt(0).toUpperCase() + f.slice(1), count: counts[f] }));

  return (
    <div className="space-y-6">
      <SectionHeader
        title="Devices"
        description="Your managed computers, their agents, and Wake-on-LAN details."
        actions={
          <>
            {canEdit && (
              <Button variant="outline" onClick={() => setAddOpen(true)}>
                <Plus className="h-3.5 w-3.5" />
                Register
              </Button>
            )}
            {isAdmin && (
              <Button onClick={() => setEnrollOpen(true)}>
                <KeyRound className="h-3.5 w-3.5" />
                Enroll agent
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
        <div className="flex items-center justify-between gap-2 md:justify-end">
          <SegmentedControl label="Filter devices" value={filter} onChange={setFilter} options={filterOptions} className="min-w-0" />
          <SegmentedControl
            label="Layout"
            value={view}
            onChange={chooseView}
            options={[
              { value: "cards", label: <><LayoutGrid className="h-3.5 w-3.5" aria-hidden="true" /><span className="sr-only">Cards</span></> },
              { value: "list", label: <><List className="h-3.5 w-3.5" aria-hidden="true" /><span className="sr-only">List</span></> },
            ]}
          />
        </div>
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
          icon={<Laptop />}
          title={devices.length === 0 ? "No devices yet" : "No matching devices"}
          description={
            devices.length === 0
              ? "Enroll an agent to add a device with live status, or register one manually for Wake-on-LAN only."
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
              <Button onClick={() => setEnrollOpen(true)}>Enroll agent</Button>
            ) : undefined
          }
        />
      ) : view === "cards" ? (
        <ul className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-3">
          {filtered.map((d) => (
            <li key={d.id} className="flex min-w-0 [&>*]:flex-1">
              <DeviceCard device={d} />
            </li>
          ))}
        </ul>
      ) : (
        <>
          {/* Phone & tablet: compact rows */}
          <ul className="space-y-2 md:hidden">
            {filtered.map((d) => (
              <li key={d.id}>
                <Card className="relative flex items-center gap-3 p-3.5 transition-colors active:bg-muted/50">
                  <DeviceGlyph device={d} />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5">
                      <Link
                        href={`/devices/${d.id}`}
                        className="truncate text-sm font-medium text-foreground after:absolute after:inset-0 after:content-['']"
                      >
                        {d.name}
                      </Link>
                      {d.is_demo && <Badge tone="demo">Demo</Badge>}
                    </div>
                    <p className="truncate text-xs text-muted-foreground">
                      {d.status === "online" && d.metrics?.cpu_usage_percent != null
                        ? `CPU ${d.metrics.cpu_usage_percent.toFixed(0)}% · ${platformLine(d)}`
                        : platformLine(d)}
                    </p>
                    <div className="mt-2 flex items-center gap-2">
                      <StatusBadge status={d.status} />
                      {d.status !== "online" && d.last_seen_at && (
                        <span className="text-[11px] text-subtle-foreground">{formatRelativeTime(d.last_seen_at)}</span>
                      )}
                    </div>
                  </div>
                  <div className="relative z-10 flex items-center gap-1">
                    <WakeButton device={d} size="xs" variant="outline" hideWhenBlocked />
                    <ChevronRight className="h-4 w-4 text-subtle-foreground" />
                  </div>
                </Card>
              </li>
            ))}
          </ul>

          {/* Desktop: dense table */}
          <Card className="hidden overflow-hidden md:block">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-border bg-muted/50 text-[11px] tracking-wider text-muted-foreground uppercase">
                <tr>
                  <th scope="col" className="px-4 py-2.5 font-medium">Device</th>
                  <th scope="col" className="px-4 py-2.5 font-medium">Status</th>
                  <th scope="col" className="hidden px-4 py-2.5 font-medium lg:table-cell">Load</th>
                  <th scope="col" className="hidden px-4 py-2.5 font-medium lg:table-cell">Network</th>
                  <th scope="col" className="px-4 py-2.5 font-medium">Wake</th>
                  <th scope="col" className="px-4 py-2.5 text-right font-medium">
                    <span className="sr-only">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border">
                {filtered.map((d) => {
                  const m = d.metrics;
                  const online = d.status === "online";
                  const wol = WOL_META[d.wol_supported];
                  return (
                    <tr key={d.id} className="group relative transition-colors hover:bg-muted/40">
                      <td className="px-4 py-3">
                        <div className="flex items-center gap-3">
                          <DeviceGlyph device={d} size="sm" />
                          <div className="min-w-0">
                            <div className="flex items-center gap-1.5">
                              <Link
                                href={`/devices/${d.id}`}
                                className="truncate font-medium text-foreground after:absolute after:inset-0 after:content-[''] focus-visible:outline-none focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset"
                              >
                                {d.name}
                              </Link>
                              {d.is_demo && <Badge tone="demo">Demo</Badge>}
                            </div>
                            <p className="max-w-[28ch] truncate text-[11px] text-muted-foreground">
                              {platformLine(d)}
                              {d.cpu_model ? ` · ${d.cpu_model}` : ""}
                            </p>
                          </div>
                        </div>
                      </td>
                      <td className="px-4 py-3">
                        <div className="space-y-1">
                          <StatusBadge status={d.status} />
                          {!online && (
                            <p className="text-[11px] text-subtle-foreground">
                              {d.last_seen_at ? `Seen ${formatRelativeTime(d.last_seen_at)}` : d.agent_enrolled ? "Never connected" : "No agent"}
                            </p>
                          )}
                        </div>
                      </td>
                      <td className="hidden w-44 px-4 py-3 lg:table-cell">
                        {online && m ? (
                          <div className="space-y-1.5">
                            <div className="flex items-center gap-2">
                              <span className="w-8 text-[11px] text-muted-foreground">CPU</span>
                              <Meter percent={m.cpu_usage_percent} label={`${d.name} CPU`} className="flex-1" />
                              <span className="w-8 text-right text-[11px] tabular-nums">{m.cpu_usage_percent?.toFixed(0) ?? "—"}%</span>
                            </div>
                            <div className="flex items-center gap-2">
                              <span className="w-8 text-[11px] text-muted-foreground">RAM</span>
                              <Meter percent={memPercent(d)} label={`${d.name} memory`} className="flex-1" />
                              <span className="w-8 text-right text-[11px] tabular-nums">{memPercent(d)?.toFixed(0) ?? "—"}%</span>
                            </div>
                          </div>
                        ) : (
                          <span className="text-[11px] text-subtle-foreground">
                            {d.memory_bytes ? `${formatBytes(d.memory_bytes)} RAM` : "—"}
                          </span>
                        )}
                      </td>
                      <td className="hidden px-4 py-3 font-mono text-[11px] text-muted-foreground lg:table-cell">
                        <div className="text-foreground">{lanAddress(d) || tailnetAddress(d) || "—"}</div>
                        <div className="text-subtle-foreground">{d.mac_address || "no MAC"}</div>
                      </td>
                      <td className="px-4 py-3">
                        <Badge tone={wol.tone}>{wol.label}</Badge>
                      </td>
                      <td className="px-4 py-3 text-right">
                        <span className="relative z-10 inline-flex">
                          <WakeButton device={d} size="xs" variant="outline" hideWhenBlocked />
                        </span>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </Card>
        </>
      )}

      <EnrollDeviceModal open={enrollOpen} onClose={() => setEnrollOpen(false)} />
      <DeviceFormModal open={addOpen} onClose={() => setAddOpen(false)} />
    </div>
  );
}
