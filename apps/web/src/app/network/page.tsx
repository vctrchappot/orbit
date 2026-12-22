"use client";

import React, { useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { Activity, Network, Radio, RefreshCw, ShieldCheck, Waypoints } from "lucide-react";
import { ApiError, type Device, type DeviceProbe } from "@compute-hub/api-client";
import {
  Badge,
  Button,
  Callout,
  Card,
  CopyButton,
  EmptyState,
  SectionHeader,
  StatGrid,
  StatTile,
  StatusBadge,
} from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { DeviceGlyph } from "@/components/device-ui";
import { WOL_META, sortDevices } from "@/lib/device";

function lanIp(d: Device): string {
  return d.lan_ip || d.metrics?.ip_addresses?.[0] || "";
}

function Mono({ value }: { value: string }) {
  if (!value) return <span className="text-subtle-foreground">—</span>;
  return (
    <span className="inline-flex items-center gap-1">
      <span className="font-mono text-[11.5px] tabular-nums">{value}</span>
      <CopyButton
        value={value}
        label={`Copy ${value}`}
        className="opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100"
      />
    </span>
  );
}

function ProbeBadge({ probe }: { probe?: DeviceProbe }) {
  if (!probe) return <span className="text-[11px] text-subtle-foreground">Not probed</span>;
  if (probe.targets.length === 0) return <Badge tone="neutral">No IP</Badge>;
  const hit = probe.targets.find((t) => t.reachable);
  if (probe.reachable && hit) {
    return (
      <Badge tone="success" title={probe.summary}>
        {hit.latency_ms != null ? `${hit.latency_ms.toFixed(1)} ms` : "Reachable"} · {hit.method}
      </Badge>
    );
  }
  return (
    <Badge tone="warning" title={probe.summary}>
      Unreachable
    </Badge>
  );
}

export default function NetworkPage() {
  const { devices, capabilities, user, lastEvent, toast } = useApp();
  const [probes, setProbes] = useState<Record<string, DeviceProbe>>({});
  const [probingId, setProbingId] = useState<string | null>(null);
  const [probingAll, setProbingAll] = useState(false);

  const list = useMemo(() => sortDevices(devices), [devices]);
  const realCount = useMemo(() => devices.filter((d) => !d.is_demo).length, [devices]);
  const canProbeAll = user?.role === "admin" || user?.role === "operator";
  const broadcast = `${capabilities?.wol_default_broadcast ?? "255.255.255.255"}:${capabilities?.wol_default_port ?? 9}`;

  useEffect(() => {
    if (lastEvent?.type === "device.probed") {
      const p = lastEvent.payload as DeviceProbe;
      setProbes((prev) => ({ ...prev, [p.device_id]: p }));
    }
  }, [lastEvent]);

  const probeOne = async (d: Device) => {
    setProbingId(d.id);
    try {
      const res = await api.probeDevice(d.id);
      setProbes((prev) => ({ ...prev, [d.id]: res.probe }));
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Probe failed", "error");
    } finally {
      setProbingId(null);
    }
  };

  const probeAll = async () => {
    setProbingAll(true);
    try {
      const res = await api.probeAllNetwork();
      const next: Record<string, DeviceProbe> = {};
      for (const p of res.probes) next[p.device_id] = p;
      setProbes((prev) => ({ ...prev, ...next }));
      toast(`Probed ${res.probes.length} ${res.probes.length === 1 ? "device" : "devices"}`, "success");
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Network probe failed", "error");
    } finally {
      setProbingAll(false);
    }
  };

  const onTailnet = devices.filter((d) => d.tailscale_ip).length;
  const wakeable = devices.filter(
    (d) => d.mac_address && (d.wol_supported === "supported" || d.wol_supported === "limited")
  ).length;
  const missingMac = devices.filter((d) => !d.mac_address && !d.is_demo).length;

  return (
    <div className="space-y-6">
      <SectionHeader
        title="Network"
        description="Tailnet addressing, LAN addresses, Wake-on-LAN readiness, and secondary reachability probes."
        actions={
          canProbeAll && realCount > 0 ? (
            <Button variant="outline" size="sm" loading={probingAll} onClick={probeAll}>
              <Activity className="h-3.5 w-3.5" /> Probe All
            </Button>
          ) : null
        }
      />

      <StatGrid className="grid-cols-3">
        <StatTile label="Tailnet" value={onTailnet} suffix={`/ ${devices.length}`} icon={<Waypoints />} />
        <StatTile label="Wakeable" value={wakeable} suffix={`/ ${devices.length}`} icon={<Radio />} hint="MAC + WoL known" />
        <StatTile label="No MAC" value={missingMac} icon={<Network />} tone={missingMac > 0 ? "warning" : "neutral"} hint="Agent detects it" />
      </StatGrid>

      <Callout tone="success" icon={<ShieldCheck />} title="Private by default">
        Reach the dashboard only through <span className="font-medium text-foreground">Tailscale Serve (HTTPS)</span> on the always-on VIVO laptop.
        Reachability probes check only private LAN/Tailscale IPs via TCP/ICMP and never overwrite real agent status. Magic packets go to{" "}
        <span className="font-mono text-foreground">{broadcast}</span>.
      </Callout>

      {list.length === 0 ? (
        <EmptyState icon={<Network />} title="No devices yet" description="Enrolled devices and their addresses appear here." />
      ) : (
        <>
          {/* Mobile */}
          <ul className="space-y-2 md:hidden">
            {list.map((d) => {
              const wol = WOL_META[d.wol_supported];
              return (
                <li key={d.id}>
                  <Card className="p-3.5">
                    <div className="flex items-center gap-3">
                      <DeviceGlyph device={d} size="sm" />
                      <Link href={`/devices/${d.id}`} className="min-w-0 flex-1 truncate text-sm font-medium text-foreground hover:underline">
                        {d.name}
                      </Link>
                      <StatusBadge status={d.status} />
                    </div>
                    <dl className="mt-3 grid grid-cols-2 gap-x-3 gap-y-2 text-[11px]">
                      <div>
                        <dt className="text-subtle-foreground">Tailscale</dt>
                        <dd className="font-mono text-foreground">{d.tailscale_ip || "—"}</dd>
                      </div>
                      <div>
                        <dt className="text-subtle-foreground">LAN</dt>
                        <dd className="font-mono text-foreground">{lanIp(d) || "—"}</dd>
                      </div>
                      <div>
                        <dt className="text-subtle-foreground">Wake-on-LAN</dt>
                        <dd>
                          <Badge tone={wol.tone}>{wol.label}</Badge>
                        </dd>
                      </div>
                      <div>
                        <dt className="text-subtle-foreground">Network Probe</dt>
                        <dd className="mt-0.5">
                          <ProbeBadge probe={probes[d.id]} />
                        </dd>
                      </div>
                    </dl>
                    {!d.is_demo && (
                      <div className="mt-3 flex justify-end border-t border-border pt-2.5">
                        <Button variant="outline" size="xs" loading={probingId === d.id} onClick={() => probeOne(d)}>
                          <RefreshCw className="h-3 w-3" /> Probe
                        </Button>
                      </div>
                    )}
                  </Card>
                </li>
              );
            })}
          </ul>

          {/* Desktop */}
          <Card className="hidden overflow-hidden md:block">
            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead className="border-b border-border bg-muted/50 text-[11px] tracking-wider text-muted-foreground uppercase">
                  <tr>
                    <th className="px-4 py-2.5 font-medium">Device</th>
                    <th className="px-4 py-2.5 font-medium">Agent</th>
                    <th className="px-4 py-2.5 font-medium">Tailscale IP</th>
                    <th className="px-4 py-2.5 font-medium">LAN IP</th>
                    <th className="px-4 py-2.5 font-medium">Wake-on-LAN</th>
                    <th className="px-4 py-2.5 font-medium">Reachability</th>
                    <th className="px-4 py-2.5 text-right font-medium">Probe</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-border">
                  {list.map((d) => {
                    const wol = WOL_META[d.wol_supported];
                    return (
                      <tr key={d.id} className="group transition-colors hover:bg-muted/40">
                        <td className="px-4 py-2.5">
                          <div className="flex items-center gap-2.5">
                            <DeviceGlyph device={d} size="sm" />
                            <Link href={`/devices/${d.id}`} className="font-medium text-foreground hover:underline">
                              {d.name}
                            </Link>
                            {d.is_demo && <Badge tone="demo">Demo</Badge>}
                          </div>
                        </td>
                        <td className="px-4 py-2.5">
                          <StatusBadge status={d.status} />
                        </td>
                        <td className="px-4 py-2.5 text-foreground">
                          <Mono value={d.tailscale_ip} />
                        </td>
                        <td className="px-4 py-2.5 text-muted-foreground">
                          <Mono value={lanIp(d)} />
                        </td>
                        <td className="px-4 py-2.5">
                          <Badge tone={wol.tone}>{wol.label}</Badge>
                        </td>
                        <td className="px-4 py-2.5">
                          <ProbeBadge probe={probes[d.id]} />
                        </td>
                        <td className="px-4 py-2.5 text-right">
                          {d.is_demo ? (
                            <span className="text-[11px] text-subtle-foreground">—</span>
                          ) : (
                            <Button
                              variant="ghost"
                              size="xs"
                              loading={probingId === d.id}
                              onClick={() => probeOne(d)}
                            >
                              <RefreshCw className="h-3 w-3" /> Probe
                            </Button>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </Card>
        </>
      )}
    </div>
  );
}
