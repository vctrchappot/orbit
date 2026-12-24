"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { useParams, useRouter } from "next/navigation";
import {
  ArrowLeft,
  BatteryCharging,
  BatteryMedium,
  CircuitBoard,
  Cpu,
  HardDrive,
  Info,
  KeyRound,
  Lock,
  MemoryStick,
  Pencil,
  Plug,
  Power,
  Radio,
  RefreshCw,
  RotateCcw,
  Trash2,
  Unplug,
  Zap,
} from "lucide-react";
import {
  ApiError,
  formatBytes,
  formatRelativeTime,
  formatUptime,
  type ActionDefinition,
  type DeviceDetailResponse,
} from "@compute-hub/api-client";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  CopyButton,
  DataRow,
  EmptyState,
  Meter,
  SegmentedControl,
  Skeleton,
  Sparkline,
  StatusBadge,
  Tabs,
  cn,
  type SparkPoint,
} from "@compute-hub/ui";
import { api } from "@/lib/api";
import { updateFor, useAgentRelease } from "@/lib/updates";
import { useApp } from "@/components/app-provider";
import { ConfirmModal } from "@/components/modal";
import { DeviceFormModal, EnrollDeviceModal } from "@/components/device-modals";
import { DeviceGlyph, WakeButton, WakeProgress } from "@/components/device-ui";
import { DeviceServices } from "@/components/service-ui";
import { GpuCard, MetricHistoryCard } from "@/components/telemetry-ui";
import { primaryGpu } from "@/lib/services";
import { actorLabel, auditLabel, outcomeTone } from "@/lib/audit";
import { ACTION_ICONS, actionStatusLabel, describeAction, actionTone, wakeStatusLabel, wakeTone } from "@/lib/jobs";
import { WOL_META, absoluteTime, diskPercent, lanAddress, memPercent, osLabel, pendingWake, platformLine, tailnetAddress } from "@/lib/device";
import { RemotePanel } from "@/components/remote-panel";
import { WakeReadiness } from "@/components/wake-readiness";
import { DeviceInsights } from "@/components/device-insights";
import { DeviceLabels } from "@/components/device-labels";


type HistoryTab = "wake" | "actions" | "audit";

const SECTIONS = ["overview", "services", "remote", "actions", "activity", "settings"] as const;
type Section = (typeof SECTIONS)[number];

function DetailSkeleton() {
  return (
    <div className="space-y-6" aria-busy="true" aria-label="Loading device">
      <div className="flex items-center gap-4">
        <Skeleton className="h-12 w-12 rounded-xl" />
        <div className="space-y-2">
          <Skeleton className="h-5 w-56" />
          <Skeleton className="h-3.5 w-40" />
        </div>
      </div>
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
        {[0, 1, 2, 3].map((i) => (
          <Skeleton key={i} className="h-32 rounded-xl" />
        ))}
      </div>
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
        <Skeleton className="h-64 rounded-xl lg:col-span-2" />
        <Skeleton className="h-64 rounded-xl" />
      </div>
    </div>
  );
}

function MetricTile({
  label,
  icon,
  value,
  sub,
  children,
}: {
  label: string;
  icon: React.ReactNode;
  value: React.ReactNode;
  sub?: React.ReactNode;
  children?: React.ReactNode;
}) {
  return (
    <Card className="flex flex-col gap-3 p-4">
      <div className="flex items-center justify-between text-xs text-muted-foreground">
        <span>{label}</span>
        <span className="text-subtle-foreground [&_svg]:h-3.5 [&_svg]:w-3.5">{icon}</span>
      </div>
      <div>
        <p className="text-2xl leading-none font-semibold tracking-tight tabular-nums text-foreground">{value}</p>
        {sub && <p className="mt-1.5 truncate text-[11px] text-muted-foreground">{sub}</p>}
      </div>
      {children && <div className="mt-auto">{children}</div>}
    </Card>
  );
}

export default function DeviceDetailPage() {
  const params = useParams<{ id: string }>();
  const router = useRouter();
  const { user, capabilities, lastEvent, refreshData, toast, recentWakes } = useApp();

  const [detail, setDetail] = useState<DeviceDetailResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [editOpen, setEditOpen] = useState(false);
  const [enrollOpen, setEnrollOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [revokeOpen, setRevokeOpen] = useState(false);
  const [pendingAction, setPendingAction] = useState<ActionDefinition | null>(null);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [tab, setTab] = useState<HistoryTab>("wake");
  const [section, setSection] = useState<Section>("overview");
  const release = useAgentRelease();

  // The open tab lives in the URL hash, so reloads and shared links keep it.
  useEffect(() => {
    const read = () => {
      const h = window.location.hash.slice(1) as Section;
      setSection(SECTIONS.includes(h) ? h : "overview");
    };
    read();
    window.addEventListener("hashchange", read);
    return () => window.removeEventListener("hashchange", read);
  }, []);

  const openSection = (next: Section) => {
    setSection(next);
    window.history.replaceState(null, "", next === "overview" ? window.location.pathname : `#${next}`);
  };

  const load = useCallback(async () => {
    try {
      const res = await api.getDevice(params.id);
      setDetail(res);
      setError("");
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Failed to load device");
    } finally {
      setLoading(false);
    }
  }, [params.id]);

  useEffect(() => {
    load();
  }, [load]);

  // Refresh when a live event concerns this device.
  useEffect(() => {
    if (!lastEvent || !params.id) return;
    const p = lastEvent.payload as { id?: string; device_id?: string };
    if (p?.id === params.id || p?.device_id === params.id) {
      load();
    }
  }, [lastEvent, params.id, load]);

  const history = useMemo(() => {
    const pts = [...(detail?.metrics ?? [])].reverse();
    const cpu: SparkPoint[] = pts.filter((p) => p.cpu_usage_percent != null).map((p) => ({ t: p.recorded_at, v: p.cpu_usage_percent as number }));
    const mem: SparkPoint[] = pts
      .filter((p) => p.memory_used_bytes != null && p.memory_total_bytes)
      .map((p) => ({ t: p.recorded_at, v: ((p.memory_used_bytes as number) / (p.memory_total_bytes as number)) * 100 }));
    const gpu: SparkPoint[] = pts.filter((p) => p.gpu_usage_percent != null).map((p) => ({ t: p.recorded_at, v: p.gpu_usage_percent as number }));
    return { cpu, mem, gpu };
  }, [detail?.metrics]);

  if (loading) return <DetailSkeleton />;

  if (error || !detail) {
    return (
      <div className="space-y-4">
        <Link href="/devices" className="inline-flex items-center gap-1.5 text-xs text-muted-foreground hover:text-foreground">
          <ArrowLeft className="h-3.5 w-3.5" /> Devices
        </Link>
        <EmptyState
          icon={<Info />}
          title={error || "Device not found"}
          description="It may have been deleted, or the control plane is unreachable."
          action={
            <Button variant="outline" size="sm" onClick={() => load()}>
              <RefreshCw className="h-3.5 w-3.5" /> Retry
            </Button>
          }
        />
      </div>
    );
  }

  const d = detail.device;
  const m = d.metrics;
  const online = d.status === "online";
  const isAdmin = user?.role === "admin";
  const canOperate = isAdmin || user?.role === "operator";
  const memPct = memPercent(d);
  const diskPct = diskPercent(d);
  const wake = pendingWake(d.id, [...detail.wake_requests, ...recentWakes]);
  const wol = WOL_META[d.wol_supported];
  const stale = !online && Boolean(m);
  const lan = lanAddress(d);
  const tailnet = tailnetAddress(d);
  const gpu = primaryGpu(d);
  const genericActions = (capabilities?.actions ?? []).filter((def) => !def.service_action);
  const newVersion = updateFor(d, release);
  const updateDef = genericActions.find((def) => def.id === "update_agent");
  const updating = detail.actions.some((a) => a.action_type === "update_agent" && a.status === "dispatched");
  const lastUpdate = detail.actions.find((a) => a.action_type === "update_agent");

  const sectionOptions: { value: Section; label: string; count?: number }[] = [
    { value: "overview", label: "Overview" },
    ...(d.agent_enrolled ? [{ value: "services" as const, label: "Services", count: d.services.filter((x) => x.status !== "not_installed").length || undefined }] : []),
    ...(d.agent_enrolled ? [{ value: "remote" as const, label: "Remote" }] : []),
    { value: "actions", label: "Actions" },
    { value: "activity", label: "Activity" },
    ...(canOperate ? [{ value: "settings" as const, label: "Settings" }] : []),
  ];
  const activeSection = sectionOptions.some((o) => o.value === section) ? section : "overview";

  const executeAction = async (def: ActionDefinition, confirm: boolean) => {
    setBusyKey(def.id);
    try {
      const res = await api.runAction(d.id, def.id, confirm);
      toast(res.action.status === "succeeded" ? `${def.label}: ${res.action.message}` : `${def.label} sent to agent`, "success");
      setPendingAction(null);
      await load();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : `${def.label} failed`, "error");
    } finally {
      setBusyKey(null);
    }
  };

  const revokeAgent = async () => {
    setBusyKey("revoke");
    try {
      await api.revokeAgent(d.id);
      toast("Agent credentials revoked and disconnected", "success");
      setRevokeOpen(false);
      await load();
      await refreshData();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Revoke failed", "error");
    } finally {
      setBusyKey(null);
    }
  };

  const deleteDevice = async () => {
    setBusyKey("delete");
    try {
      await api.deleteDevice(d.id);
      toast(`${d.name} deleted`, "success");
      await refreshData();
      router.push("/devices");
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Delete failed", "error");
    } finally {
      setBusyKey(null);
    }
  };

  /** Why an action can't run right now, or null when it can. */
  const actionBlocker = (def: ActionDefinition): string | null => {
    if (d.is_demo) return "Demo device";
    if (!d.agent_enrolled) return "No agent enrolled";
    if (!online) return "Agent offline";
    const roleOk = def.min_role === "viewer" || (def.min_role === "operator" && canOperate) || (def.min_role === "admin" && isAdmin);
    if (!roleOk) return `Requires ${def.min_role}`;
    if (def.id === "update_agent") {
      if (updating) return "Update in progress";
      if (!d.capabilities.actions?.includes(def.id)) return "Self-update not enabled on agent";
      return newVersion ? null : "No newer release";
    }
    if (def.id !== "ping_agent" && !d.capabilities.actions?.includes(def.id)) {
      return def.power_action && !d.capabilities.power_actions_enabled ? "Power actions not enabled on agent" : "Not supported on this device";
    }
    return null;
  };

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
        <div className="flex min-w-0 items-start gap-4">
          <DeviceGlyph device={d} size="lg" />
          <div className="min-w-0 space-y-1.5">
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="text-[22px] leading-tight font-semibold tracking-tight text-foreground">{d.name}</h1>
              <StatusBadge status={d.status} />
              {d.is_demo && <Badge tone="demo">Demo data</Badge>}
            </div>
            <p className="text-[13px] text-muted-foreground">
              {platformLine(d)}
              {d.cpu_model ? ` · ${d.cpu_model}` : ""}
              {d.gpu_model ? ` · ${d.gpu_model}` : ""}
            </p>
            <p className="text-xs text-subtle-foreground">
              {online
                ? `Connected · heartbeat ${formatRelativeTime(d.last_seen_at)}`
                : d.last_seen_at
                  ? `Last seen ${formatRelativeTime(d.last_seen_at)}`
                  : d.agent_enrolled
                    ? "Agent enrolled but has never connected"
                    : "No agent enrolled"}
            </p>
          </div>
        </div>
        <div className="flex shrink-0 flex-wrap items-center gap-2">
          {isAdmin && (
            <Button variant={d.agent_enrolled ? "outline" : "default"} size="sm" onClick={() => setEnrollOpen(true)}>
              <KeyRound className="h-3.5 w-3.5" />
              {d.agent_enrolled ? "Re-enroll" : "Enroll agent"}
            </Button>
          )}
          <WakeButton device={d} size="sm" />
        </div>
      </div>

      {wake && !online && <WakeProgress device={d} wake={wake} />}

      {d.wol_note && (
        <Callout tone="info" icon={<Info />} title={`Wake-on-LAN · ${wol.label}`}>
          {d.wol_note}
        </Callout>
      )}

      <Tabs
        label="Device sections"
        idPrefix="device"
        value={activeSection}
        onChange={openSection}
        options={sectionOptions}
      />

      <div id="device-panel" role="tabpanel" aria-labelledby={`device-tab-${activeSection}`} className="space-y-6">
        {activeSection === "overview" && (
          <>
      {/* Telemetry */}
      {!d.agent_enrolled && !m ? (
        <EmptyState
          compact
          icon={<Plug />}
          title="No live telemetry yet"
          description={
            d.is_demo
              ? "This is a demo record. Enroll the real machine's agent to bind it here and start streaming metrics."
              : "Enroll an agent on this machine to stream CPU, memory, disk and power metrics."
          }
          action={isAdmin ? <Button size="sm" onClick={() => setEnrollOpen(true)}>Enroll agent</Button> : undefined}
        />
      ) : (
        <section aria-labelledby="telemetry-heading" className="space-y-3">
          <div className="flex items-center justify-between">
            <h2 id="telemetry-heading" className="text-sm font-semibold tracking-tight text-foreground">Telemetry</h2>
            <span className="text-[11px] text-subtle-foreground">
              {stale ? `Last reported ${formatRelativeTime(d.last_metrics_at ?? d.last_seen_at)}. Values may be outdated` : "Last ~15 minutes · live"}
            </span>
          </div>
          <div className={cn("grid grid-cols-1 gap-3 sm:grid-cols-2", gpu ? "lg:grid-cols-3 xl:grid-cols-5" : "lg:grid-cols-4", stale && "opacity-60")}>
            <MetricTile
              label="CPU"
              icon={<Cpu />}
              value={m?.cpu_usage_percent != null ? `${m.cpu_usage_percent.toFixed(1)}%` : "—"}
              sub={
                m?.load_avg_1 != null
                  ? `Load ${m.load_avg_1.toFixed(2)} · ${m.load_avg_5?.toFixed(2) ?? "—"} · ${m.load_avg_15?.toFixed(2) ?? "—"}`
                  : `${d.cpu_cores ?? m?.cpu_cores ?? "—"} cores`
              }
            >
              <Sparkline points={history.cpu} max={100} label="CPU usage" format={(v) => `${v.toFixed(1)}%`} />
            </MetricTile>
            <MetricTile
              label="Memory"
              icon={<MemoryStick />}
              value={m?.memory_used_bytes ? formatBytes(m.memory_used_bytes) : "—"}
              sub={m?.memory_total_bytes ? `of ${formatBytes(m.memory_total_bytes)} · ${memPct?.toFixed(0)}%` : d.memory_bytes ? `${formatBytes(d.memory_bytes)} installed` : undefined}
            >
              <Sparkline points={history.mem} max={100} label="Memory usage" format={(v) => `${v.toFixed(0)}%`} />
            </MetricTile>
            {gpu && (
              <MetricTile
                label="GPU"
                icon={<CircuitBoard />}
                value={gpu.utilization_percent != null ? `${gpu.utilization_percent.toFixed(0)}%` : "n/a"}
                sub={
                  [
                    (m?.gpus?.length ?? 0) > 1 ? `Busiest of ${m?.gpus?.length}` : gpu.name,
                    gpu.temperature_c != null ? `${gpu.temperature_c.toFixed(0)}°C` : null,
                    gpu.memory_used_bytes != null
                      ? `${formatBytes(gpu.memory_used_bytes)}${gpu.memory_total_bytes ? ` / ${formatBytes(gpu.memory_total_bytes)}` : ""}`
                      : null,
                  ]
                    .filter(Boolean)
                    .join(" · ")
                }
              >
                {gpu.utilization_percent != null ? (
                  <Sparkline points={history.gpu} max={100} label="GPU usage" format={(v) => `${v.toFixed(0)}%`} />
                ) : (
                  <p className="text-[11px] text-subtle-foreground">Live load isn&apos;t exposed for this adapter</p>
                )}
              </MetricTile>
            )}
            <MetricTile
              label="Disk"
              icon={<HardDrive />}
              value={m?.disk_used_bytes ? formatBytes(m.disk_used_bytes) : "—"}
              sub={m?.disk_total_bytes ? `of ${formatBytes(m.disk_total_bytes)} · ${formatBytes(m.disk_total_bytes - (m.disk_used_bytes ?? 0))} free` : undefined}
            >
              <Meter percent={diskPct} label="Disk usage" className="h-2" />
            </MetricTile>
            <MetricTile
              label={m?.battery_percent != null ? "Battery" : "Uptime"}
              icon={m?.battery_charging ? <BatteryCharging /> : <BatteryMedium />}
              value={m?.battery_percent != null ? `${Math.round(m.battery_percent)}%` : formatUptime(m?.uptime_seconds)}
              sub={
                m?.battery_percent != null
                  ? `${m.on_ac_power ? "On AC power" : "On battery"}${m.battery_charging ? " · charging" : ""} · up ${formatUptime(m?.uptime_seconds)}`
                  : m?.boot_time
                    ? `Booted ${formatRelativeTime(m.boot_time)}`
                    : m?.on_ac_power != null
                      ? "Mains powered"
                      : undefined
              }
            />
          </div>
        </section>
      )}

      {(d.agent_enrolled || m) && <MetricHistoryCard device={d} refreshKey={d.last_metrics_at} />}

      <div className="grid grid-cols-1 items-start gap-4 md:grid-cols-2">
        <div className="space-y-4">
          <GpuCard device={d} />
          <Card>
            <CardHeader title="Agent" />
            <dl className="divide-y divide-border px-4 pt-1 pb-2 sm:px-5">
              <DataRow label="Status">
                {d.agent_enrolled ? (
                  <span className="inline-flex items-center gap-1.5">
                    {online ? <Plug className="h-3.5 w-3.5 text-success" /> : <Unplug className="h-3.5 w-3.5 text-subtle-foreground" />}
                    {online ? "Connected" : "Disconnected"}
                  </span>
                ) : (
                  <span className="text-subtle-foreground">Not enrolled</span>
                )}
              </DataRow>
              <DataRow label="Version" mono>{d.agent_version ? `v${d.agent_version}` : "—"}</DataRow>
              {(newVersion || updating) && updateDef && (
                <DataRow label="Update">
                  {updating ? (
                    <Badge tone="info">Installing…</Badge>
                  ) : actionBlocker(updateDef) === null ? (
                    <Button size="xs" variant="outline" onClick={() => setPendingAction(updateDef)}>
                      Update to v{newVersion}
                    </Button>
                  ) : (
                    <span className="text-muted-foreground">
                      v{newVersion} · {actionBlocker(updateDef)}
                    </span>
                  )}
                </DataRow>
              )}
              {lastUpdate && (lastUpdate.status === "failed" || lastUpdate.status === "timeout") && newVersion && (
                <DataRow label="Last attempt">
                  <span className="text-danger">{lastUpdate.message}</span>
                </DataRow>
              )}
              <DataRow label="Platform">{osLabel(d.os)}{d.arch ? ` · ${d.arch}` : ""}</DataRow>
              <DataRow label="Credential" mono>{d.agent_enrolled ? `${d.agent_token_prefix}…` : "—"}</DataRow>
              <DataRow label="Enrolled">
                <span title={absoluteTime(d.agent_enrolled_at)}>{d.agent_enrolled_at ? formatRelativeTime(d.agent_enrolled_at) : "—"}</span>
              </DataRow>
            </dl>
          </Card>

        </div>
        <div className="space-y-4">
          <Card>
            <CardHeader title="Network" />
            <dl className="divide-y divide-border px-4 pt-1 pb-2 sm:px-5">
              <DataRow label="Hostname" mono>
                <span className="truncate">{d.hostname || "—"}</span>
                {d.hostname && <CopyButton value={d.hostname} label="Copy hostname" />}
              </DataRow>
              <DataRow label="Tailscale IP" mono>
                {tailnet || <span className="text-subtle-foreground">—</span>}
                {tailnet && <CopyButton value={tailnet} label="Copy Tailscale IP" />}
              </DataRow>
              <DataRow label="LAN IP" mono>
                {lan || <span className="text-subtle-foreground">—</span>}
                {lan && <CopyButton value={lan} label="Copy LAN IP" />}
              </DataRow>
              <DataRow label="Wake MAC" mono>
                {d.mac_address || <span className="font-sans text-subtle-foreground">Not set</span>}
                {d.mac_address && <CopyButton value={d.mac_address} label="Copy MAC address" />}
              </DataRow>
              <DataRow label="Broadcast" mono>
                {d.broadcast_address || "Automatic"} · port {d.wol_port || 9}
              </DataRow>
              <DataRow label="Wake support">
                <Badge tone={wol.tone}>{wol.label}</Badge>
              </DataRow>
            </dl>
          </Card>
          <WakeReadiness device={d} />
        </div>

      </div>
          </>
        )}

        {activeSection === "remote" && <RemotePanel device={d} />}

        {activeSection === "services" && (
          <>
          {/* Services */}
          {d.agent_enrolled && (
            <section aria-labelledby="services-heading" className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h2 id="services-heading" className="text-[13px] font-medium text-foreground">
                  Detected services
                </h2>
                {d.services.length > 0 && (
                  <Badge tone={d.capabilities.service_control_enabled ? "warning" : "neutral"}>
                    Control {d.capabilities.service_control_enabled ? "enabled" : "read-only"}
                  </Badge>
                )}
              </div>
              {d.services.length > 0 && !d.services.some((x) => x.id === "app") && (
                <p className="text-xs text-muted-foreground">
                  To start and watch a program Orbit does not recognise, register it on the device:{" "}
                  <code className="rounded bg-muted px-1 py-0.5 break-all">compute-hub-agent app add --name &quot;T3 Code&quot; --path …</code>
                </p>
              )}
              {d.services.length > 0 ? (
                <DeviceServices device={d} />
              ) : (
                <Callout tone="neutral" icon={<Info />}>
                  This agent ({d.agent_version ? `v${d.agent_version}` : "unknown version"}) doesn&apos;t report services yet. Update it to see
                  its apps, containers and servers here.
                </Callout>
              )}
            </section>
          )}
          {d.agent_enrolled && <DeviceInsights device={d} />}

          </>
        )}

        {activeSection === "actions" && (
          <>
          {/* Actions */}
          <Card>
            <CardHeader
              title="Actions"
              description="Predefined and allowlisted on both the control plane and the agent. No shell access."
              action={
                d.agent_enrolled ? (
                  <Badge tone={d.capabilities.power_actions_enabled ? "warning" : "neutral"}>
                    Power {d.capabilities.power_actions_enabled ? "enabled" : "off"}
                  </Badge>
                ) : undefined
              }
            />
            <div className="grid grid-cols-1 gap-2 p-4 pt-3 sm:grid-cols-2 sm:px-5 sm:pb-5 lg:grid-cols-3">
              {genericActions.map((def) => {
                const blocker = actionBlocker(def);
                const Icon = ACTION_ICONS[def.id] ?? Zap;
                const busy = busyKey === def.id;
                return (
                  <button
                    key={def.id}
                    type="button"
                    disabled={blocker !== null || busy}
                    onClick={() => (def.requires_confirm ? setPendingAction(def) : executeAction(def, false))}
                    title={blocker ?? def.description}
                    className={cn(
                      "group flex min-h-16 items-center gap-3 rounded-lg border bg-card px-3 py-2.5 text-left transition-[background-color,border-color] outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed",
                      blocker
                        ? "border-dashed border-border"
                        : def.destructive
                          ? "border-border hover:border-danger/40 hover:bg-danger/[0.04]"
                          : "border-border hover:border-border-strong hover:bg-muted/50"
                    )}
                  >
                    <span
                      className={cn(
                        "flex h-8 w-8 shrink-0 items-center justify-center rounded-lg",
                        blocker ? "bg-muted/60 text-subtle-foreground" : def.destructive ? "bg-danger/10 text-danger" : "bg-muted text-foreground"
                      )}
                    >
                      {busy ? <span className="h-3.5 w-3.5 animate-spin rounded-full border-2 border-current border-r-transparent" /> : <Icon className="h-4 w-4" />}
                    </span>
                    <span className="min-w-0">
                      <span className={cn("block text-[13px] font-medium", blocker ? "text-muted-foreground" : "text-foreground")}>
                        {def.label}
                      </span>
                      <span className="block truncate text-[11px] text-subtle-foreground">
                        {blocker ?? (def.requires_confirm ? `Asks for confirmation${def.min_role === "admin" ? " · admin" : ""}` : "Runs immediately")}
                      </span>
                    </span>
                  </button>
                );
              })}
            </div>
          </Card>

          </>
        )}

        {activeSection === "activity" && (
          <>
          {/* History */}
          <Card>
            <CardHeader
              title="Activity log"
              action={
                <SegmentedControl
                  label="History type"
                  value={tab}
                  onChange={setTab}
                  options={[
                    { value: "wake", label: "Wake", count: detail.wake_requests.length },
                    { value: "actions", label: "Actions", count: detail.actions.length },
                    { value: "audit", label: "Audit", count: detail.audit_logs.length },
                  ]}
                />
              }
            />
            <ol className="px-2 pt-2 pb-2 text-xs">
              {tab === "wake" &&
                (detail.wake_requests.length === 0 ? (
                  <li className="py-10 text-center text-muted-foreground">No wake requests sent yet.</li>
                ) : (
                  detail.wake_requests.map((w) => (
                    <li key={w.id} className="flex items-center justify-between gap-3 rounded-lg px-2.5 py-2.5">
                      <div className="min-w-0">
                        <p className="font-mono text-[11.5px] text-foreground">
                          {w.mac_address} → {w.broadcast_address}:{w.port}
                        </p>
                        <p className="truncate text-[11px] text-muted-foreground">
                          {w.requested_by_email} · <time dateTime={w.sent_at} title={absoluteTime(w.sent_at)}>{formatRelativeTime(w.sent_at)}</time>
                          {w.reconnected_at && ` · back online ${formatRelativeTime(w.reconnected_at)}`}
                          {w.error_message && ` · ${w.error_message}`}
                        </p>
                      </div>
                      <Badge tone={wakeTone(w.status)}>
                        {wakeStatusLabel(w.status)}
                      </Badge>
                    </li>
                  ))
                ))}
              {tab === "actions" &&
                (detail.actions.length === 0 ? (
                  <li className="py-10 text-center text-muted-foreground">No actions run yet.</li>
                ) : (
                  detail.actions.map((a) => (
                    <li key={a.id} className="flex items-center justify-between gap-3 rounded-lg px-2.5 py-2.5">
                      <div className="min-w-0">
                        <p className="font-medium text-foreground">
                          {describeAction(a, capabilities?.actions, d)}
                        </p>
                        <p className="truncate text-[11px] text-muted-foreground">
                          {a.message || a.requested_by_email} · <time dateTime={a.created_at} title={absoluteTime(a.created_at)}>{formatRelativeTime(a.created_at)}</time>
                          {a.duration_ms != null && ` · ${a.duration_ms} ms`}
                        </p>
                      </div>
                      <Badge tone={actionTone(a.status)}>
                        {actionStatusLabel(a.status)}
                      </Badge>
                    </li>
                  ))
                ))}
              {tab === "audit" &&
                (detail.audit_logs.length === 0 ? (
                  <li className="py-10 text-center text-muted-foreground">No audit events for this device.</li>
                ) : (
                  detail.audit_logs.map((a) => (
                    <li key={a.id} className="flex items-center justify-between gap-3 rounded-lg px-2.5 py-2.5">
                      <div className="min-w-0">
                        <p className="font-medium text-foreground">{auditLabel(a.action)}</p>
                        <p className="truncate text-[11px] text-muted-foreground">
                          {actorLabel(a)} · <time dateTime={a.created_at} title={absoluteTime(a.created_at)}>{formatRelativeTime(a.created_at)}</time>
                        </p>
                      </div>
                      <Badge tone={outcomeTone(a.outcome)}>{a.outcome}</Badge>
                    </li>
                  ))
                ))}
            </ol>
          </Card>
          </>
        )}

        {activeSection === "settings" && (
          <>
          <Card>
            <CardHeader
              title="Device record"
              description="Name, hardware details and Wake-on-LAN addressing."
              action={
                <Button variant="outline" size="sm" onClick={() => setEditOpen(true)}>
                  <Pencil className="h-3.5 w-3.5" /> Edit
                </Button>
              }
            />
            <dl className="divide-y divide-border px-4 py-1 sm:px-5">
              <DataRow label="Name">{d.name}</DataRow>
              <DataRow label="Kind">{d.kind}</DataRow>
              <DataRow label="Wake MAC" mono>{d.mac_address || "—"}</DataRow>
            </dl>
          </Card>
          <DeviceLabels key={d.id} device={d} onSaved={() => load()} />
          {isAdmin && (
            <Card className="border-danger/20">
              <CardHeader title="Danger zone" description="These take effect immediately." />
              <ul className="divide-y divide-border px-4 pb-1 sm:px-5">
                {d.agent_enrolled && (
                  <li className="flex flex-wrap items-center justify-between gap-3 py-3">
                    <div className="min-w-0 flex-1 basis-56">
                      <p className="text-[13px] font-medium text-foreground">Revoke agent credentials</p>
                      <p className="text-xs text-muted-foreground">Disconnects the agent. The device and its history stay.</p>
                    </div>
                    <Button variant="outline" size="sm" onClick={() => setRevokeOpen(true)}>
                      <Unplug className="h-3.5 w-3.5" /> Revoke
                    </Button>
                  </li>
                )}
                <li className="flex flex-wrap items-center justify-between gap-3 py-3">
                  <div className="min-w-0 flex-1 basis-56">
                    <p className="text-[13px] font-medium text-foreground">Delete device</p>
                    <p className="text-xs text-muted-foreground">Removes it with all metrics, wake history and actions.</p>
                  </div>
                  <Button variant="outline" size="sm" className="text-danger hover:border-danger/40 hover:bg-danger/10" onClick={() => setDeleteOpen(true)}>
                    <Trash2 className="h-3.5 w-3.5" /> Delete
                  </Button>
                </li>
              </ul>
            </Card>
          )}
          </>
        )}
      </div>

      <DeviceFormModal open={editOpen} onClose={() => setEditOpen(false)} device={d} onSaved={() => load()} />
      <EnrollDeviceModal open={enrollOpen} onClose={() => setEnrollOpen(false)} targetDevice={d} />

      <ConfirmModal
        open={Boolean(pendingAction)}
        onClose={() => setPendingAction(null)}
        onConfirm={() => pendingAction && executeAction(pendingAction, true)}
        title={`${pendingAction?.label ?? "Run action"} ${d.name}?`}
        description={pendingAction?.description ?? "This can interrupt active work on the device."}
        confirmLabel={pendingAction?.label ?? "Confirm"}
        busy={busyKey === pendingAction?.id}
      />
      <ConfirmModal
        open={revokeOpen}
        onClose={() => setRevokeOpen(false)}
        onConfirm={revokeAgent}
        title="Revoke agent credentials?"
        description={`${d.name} is disconnected immediately and its token stops working. Reconnecting needs a new enrollment token.`}
        confirmLabel="Revoke credentials"
        busy={busyKey === "revoke"}
      />
      <ConfirmModal
        open={deleteOpen}
        onClose={() => setDeleteOpen(false)}
        onConfirm={deleteDevice}
        title={`Delete ${d.name}?`}
        description="Removes the device with its metrics, wake history and action log. This cannot be undone."
        confirmLabel="Delete device"
        busy={busyKey === "delete"}
      />
    </div>
  );
}
