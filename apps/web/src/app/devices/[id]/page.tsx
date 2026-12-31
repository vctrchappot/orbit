"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { useParams, useRouter } from "next/navigation";
import { ArrowLeft, ChevronDown, Info, KeyRound, MonitorUp, Pencil, Plug, RefreshCw, SquareTerminal, Trash2, Unplug, Zap } from "lucide-react";
import {
  ApiError,
  formatBytes,
  formatRelativeTime,
  type ActionDefinition,
  type DeviceDetailResponse,
  type DeviceProbe,
} from "@compute-hub/api-client";
import {
  Badge,
  Button,
  CopyButton,
  DataRow,
  EmptyState,
  Row,
  Section,
  SegmentedControl,
  Skeleton,
  StatusBadge,
  Tabs,
  buttonVariants,
  cn,
} from "@compute-hub/ui";
import { api } from "@/lib/api";
import { updateFor, useAgentRelease } from "@/lib/updates";
import { useApp } from "@/components/app-provider";
import { DayAxis, DayTrack, useTimeline } from "@/components/day-track";
import { formatShare } from "@/lib/uptime";
import { DeviceInsights } from "@/components/device-insights";
import { DeviceLabels } from "@/components/device-labels";
import { DeviceFormModal, EnrollDeviceModal } from "@/components/device-modals";
import { WakeButton, WakeProgress } from "@/components/device-ui";
import { OsLogo } from "@/components/os-logo";
import { FileBrowser } from "@/components/file-browser";
import { MENU_ITEM, Menu } from "@/components/menu";
import { ConfirmModal } from "@/components/modal";
import { unlockWay } from "@/lib/unlock";
import { useRemoteConnect } from "@/components/remote-connect";
import { RemotePanel } from "@/components/remote-panel";
import { DeviceServices } from "@/components/service-ui";
import { DeviceEnergyPanel } from "@/components/energy/device-energy";
import { DeviceLoad } from "@/components/telemetry-ui";
import { DeviceSecurityPanel } from "@/components/security/device-security";
import { WakeReadiness } from "@/components/wake-readiness";
import { actorLabel, auditLabel } from "@/lib/audit";
import { ACTION_ICONS, actionStatusLabel, actionTone, describeAction, wakeStatusLabel, wakeTone } from "@/lib/jobs";
import { WOL_META, absoluteTime, lanAddress, osLabel, pendingWake, tailnetAddress, type DeviceSection } from "@/lib/device";
import { doingNow, plannedDetail, clock } from "@/lib/now";

type HistoryTab = "wake" | "actions" | "audit";

const SECTIONS: DeviceSection[] = ["overview", "energy", "services", "files", "remote", "security", "activity", "settings"];

function DetailSkeleton() {
  return (
    <div className="space-y-6" aria-busy="true" aria-label="Loading device">
      <div className="space-y-2">
        <Skeleton className="h-8 w-56" />
        <Skeleton className="h-5 w-80 max-w-full" />
      </div>
      <Skeleton className="h-10 w-full" />
      <Skeleton className="h-6 w-full" />
      {[0, 1, 2, 3].map((i) => (
        <Skeleton key={i} className="h-14 w-full" />
      ))}
    </div>
  );
}

/** Checks from the server whether the device answers, apart from its agent. */
function ConnectionCheck({ deviceId }: { deviceId: string }) {
  const { toast } = useApp();
  const [probe, setProbe] = useState<DeviceProbe | null>(null);
  const [busy, setBusy] = useState(false);
  const run = async () => {
    setBusy(true);
    try {
      setProbe((await api.probeDevice(deviceId)).probe);
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "The check failed", "error");
    } finally {
      setBusy(false);
    }
  };
  const hit = probe?.targets.find((t) => t.reachable);
  return (
    <span className="flex flex-wrap items-center justify-end gap-x-3 gap-y-1">
      {probe && (
        <span title={probe.summary} className={cn("font-normal", hit ? "text-foreground" : "text-warning")}>
          {hit
            ? `Answers${hit.latency_ms != null ? ` in ${hit.latency_ms.toFixed(1)} ms` : ""}`
            : probe.targets.length === 0
              ? "No address to check"
              : "Does not answer"}
        </span>
      )}
      <Button size="xs" variant="secondary" loading={busy} onClick={() => void run()}>
        {probe ? "Check again" : "Check now"}
      </Button>
    </span>
  );
}

function Address({ value, label }: { value: string; label: string }) {
  if (!value) return <span className="font-sans text-subtle-foreground">Unknown</span>;
  return (
    <>
      <span className="truncate">{value}</span>
      <CopyButton value={value} label={`Copy ${label}`} />
    </>
  );
}

export default function DeviceDetailPage() {
  const params = useParams<{ id: string }>();
  const router = useRouter();
  const { user, capabilities, lastEvent, refreshData, toast, recentWakes, devices, may } = useApp();

  const [detail, setDetail] = useState<DeviceDetailResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [editOpen, setEditOpen] = useState(false);
  const [enrollOpen, setEnrollOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [revokeOpen, setRevokeOpen] = useState(false);
  const [pendingAction, setPendingAction] = useState<ActionDefinition | null>(null);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [tab, setTab] = useState<HistoryTab>("audit");
  const [section, setSection] = useState<DeviceSection>("overview");
  const release = useAgentRelease();

  const remote = useRemoteConnect(detail?.device);
  const connect = remote.connect;

  // The open tab lives in the URL hash, so reloads and shared links keep it.
  useEffect(() => {
    const read = () => {
      const h = window.location.hash.slice(1);
      if (h === "terminal") {
        connect("terminal");
        window.history.replaceState(null, "", "#remote");
        setSection("remote");
        return;
      }
      setSection(SECTIONS.find((x) => x === h) ?? "overview");
    };
    read();
    window.addEventListener("hashchange", read);
    return () => window.removeEventListener("hashchange", read);
  }, [connect]);

  const openSection = (next: DeviceSection) => {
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

  const timeline = useTimeline(useMemo(() => devices.filter((x) => x.id === params.id), [devices, params.id]));

  if (loading) return <DetailSkeleton />;

  if (error || !detail) {
    return (
      <div className="space-y-4">
        <Link href="/devices" className="inline-flex items-center gap-1.5 text-xs text-muted-foreground hover:text-foreground">
          <ArrowLeft className="h-3.5 w-3.5" /> Devices
        </Link>
        <EmptyState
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
  const wake = pendingWake(d.id, [...detail.wake_requests, ...recentWakes]);
  const lan = lanAddress(d);
  const tailnet = tailnetAddress(d);
  const genericActions = (capabilities?.actions ?? []).filter((def) => !def.service_action);
  const newVersion = updateFor(d, release);
  const updateDef = genericActions.find((def) => def.id === "update_agent");
  const updating = detail.actions.some((a) => a.action_type === "update_agent" && a.status === "dispatched");
  const lastUpdate = detail.actions.find((a) => a.action_type === "update_agent");

  const sectionOptions: { value: DeviceSection; label: string; count?: number }[] = [
    { value: "overview", label: "Overview" },
    ...(d.agent_enrolled && !d.is_demo ? [{ value: "energy" as const, label: "Energy" }] : []),
    ...(d.agent_enrolled ? [{ value: "services" as const, label: "Services", count: d.services.filter((x) => x.status !== "not_installed").length || undefined }] : []),
    ...(d.agent_enrolled && may("files", d.id) ? [{ value: "files" as const, label: "Files" }] : []),
    ...(d.agent_enrolled ? [{ value: "remote" as const, label: "Remote" }] : []),
    ...(d.agent_enrolled && canOperate && may("security", d.id) ? [{ value: "security" as const, label: "Security" }] : []),
    { value: "activity", label: "Activity" },
    ...(canOperate && may("manage", d.id) ? [{ value: "settings" as const, label: "Settings" }] : []),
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
    if (def.id !== "ping_agent" && def.id !== "refresh_metrics" && !may(def.id === "update_agent" ? "manage" : def.id === "unlock_screen" ? "remote_desktop" : "power", d.id)) return "Refused by an access rule";
    if (def.id === "update_agent") {
      if (updating) return "Update in progress";
      if (!d.capabilities.actions?.includes(def.id)) return "Self-update not enabled on agent";
      return newVersion ? null : "No newer release";
    }
    if (def.id === "unlock_screen") return unlockWay(d) ? null : "Needs screen sharing, see Remote";
    if (def.id !== "ping_agent" && !d.capabilities.actions?.includes(def.id)) {
      return def.power_action && !d.capabilities.power_actions_enabled ? "Power actions not enabled on agent" : "Not supported on this device";
    }
    return null;
  };

  const terminal = isAdmin && online && d.capabilities.terminal && may("terminal", d.id);
  const menuActions = genericActions.filter((def) => def.id !== "update_agent" && def.id !== "wake_screen");
  const wakeScreen = genericActions.find((def) => def.id === "wake_screen");
  const planned = (timeline.data?.planned ?? []).filter((p) => p.devices.some((x) => x.id === d.id));
  const facts = [d.os_version || osLabel(d.os), d.cpu_model, d.gpu_model !== d.cpu_model ? d.gpu_model : "", d.memory_bytes ? `${formatBytes(d.memory_bytes)} memory` : ""];

  return (
    <div className="space-y-6">
      <header className="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
        <div className="min-w-0">
          <Link href="/devices" className="-my-2 mb-1 inline-flex items-center gap-1 rounded-md py-2 text-sm text-muted-foreground hover:text-foreground">
            <ArrowLeft className="h-3.5 w-3.5" /> Devices
          </Link>
          <h1 className="flex items-start gap-2.5 text-2xl font-semibold tracking-[-0.02em] text-foreground">
            <OsLogo device={d} className="mt-1.5 h-5 w-5" />
            <span className="min-w-0 break-words">{d.name}</span>
          </h1>
          <p className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-foreground">
            <StatusBadge status={d.status} className="text-sm" />
            {doingNow(d) !== "Online" && <span>{doingNow(d)}</span>}
            {timeline.data?.uptime?.[d.id] && (
              <span className="text-muted-foreground">{formatShare(timeline.data.uptime[d.id])} uptime in 18 hours</span>
            )}
            {d.is_demo && <Badge tone="demo">Demo record</Badge>}
          </p>
          <p className="mt-0.5 text-sm text-muted-foreground">{facts.filter(Boolean).join(", ")}</p>
        </div>
        <div className="flex shrink-0 flex-wrap items-center gap-2 sm:pt-6">
          {terminal && (
            <Button onClick={() => connect("terminal")} className="max-sm:h-10">
              <SquareTerminal className="h-3.5 w-3.5" /> Terminal
            </Button>
          )}
          {isAdmin && !d.agent_enrolled && (
            <Button onClick={() => setEnrollOpen(true)} className="max-sm:h-10">
              <KeyRound className="h-3.5 w-3.5" /> Set up agent
            </Button>
          )}
          <WakeButton device={d} hideWhenBlocked className="max-sm:h-10" />
          {wakeScreen && actionBlocker(wakeScreen) === null && (
            <Button variant="secondary" loading={busyKey === wakeScreen.id} onClick={() => void executeAction(wakeScreen, false)} className="max-sm:h-10">
              <MonitorUp className="h-3.5 w-3.5" /> Wake screen
            </Button>
          )}
          {d.agent_enrolled && menuActions.length > 0 && (
            <Menu
              trigger={
                <>
                  Actions <ChevronDown className="h-3.5 w-3.5" />
                </>
              }
              triggerClassName={buttonVariants({ variant: "secondary", className: "max-sm:h-10" })}
              className="w-64 max-sm:right-auto max-sm:left-0"
            >
              {menuActions.map((def) => {
                const blocker = actionBlocker(def);
                const Icon = ACTION_ICONS[def.id] ?? Zap;
                return (
                  <button
                    key={def.id}
                    type="button"
                    disabled={blocker !== null || busyKey !== null}
                    onClick={() => (def.requires_password ? connect("unlock") : def.requires_confirm ? setPendingAction(def) : void executeAction(def, false))}
                    className={MENU_ITEM}
                  >
                    <Icon />
                    <span className="min-w-0">
                      <span className={cn("block", !blocker && def.destructive && "text-danger")}>{def.label}</span>
                      {blocker && <span className="block text-xs text-subtle-foreground">{blocker}</span>}
                    </span>
                  </button>
                );
              })}
            </Menu>
          )}
        </div>
      </header>

      {wake && !online && <WakeProgress device={d} wake={wake} />}

      <Tabs label="Device" idPrefix="device" value={activeSection} onChange={openSection} options={sectionOptions} />

      <div id="device-panel" role="tabpanel" aria-labelledby={`device-tab-${activeSection}`} className="space-y-10 pt-2">
        {activeSection === "overview" &&
          (!d.agent_enrolled && !m ? (
            <EmptyState
              title="Nothing to show yet"
              description={
                d.is_demo
                  ? "This is a demo record. Set up the agent on the real device to replace it."
                  : "Set up the agent on this device to see its load, services and files."
              }
              action={isAdmin ? <Button onClick={() => setEnrollOpen(true)}>Set up agent</Button> : undefined}
            />
          ) : (
            <>
              {!d.is_demo && (
                <section aria-label="Last 18 hours">
                  <DayAxis now={timeline.now} className="mb-3" />
                  <DayTrack device={d} data={timeline.data} now={timeline.now} />
                  {planned.length > 0 && (
                    <p className="mt-4 text-sm text-muted-foreground">
                      {planned.slice(0, 3).map((p) => {
                        const detail = plannedDetail(p, new Map([[d.id, "it"]]));
                        return (
                          <span key={p.workflow_id} className="block">
                            <span className="text-foreground tabular-nums">{clock(p.at)}</span> {p.workflow_name}
                            {detail && ` ${detail}`}
                          </span>
                        );
                      })}
                    </p>
                  )}
                </section>
              )}
              {!online && <WakeReadiness device={d} />}
              <DeviceLoad device={d} refreshKey={d.last_metrics_at} />
              <div className="grid grid-cols-1 items-start gap-x-12 gap-y-10 md:grid-cols-2">
                <Section title="Addresses">
                  <dl className="divide-y divide-border">
                    <DataRow label="Name" mono>
                      <Address value={d.hostname} label="host name" />
                    </DataRow>
                    <DataRow label="Tailscale" mono>
                      <Address value={tailnet} label="Tailscale address" />
                    </DataRow>
                    <DataRow label="Home network" mono>
                      <Address value={lan} label="home network address" />
                    </DataRow>
                    {!d.is_demo && (
                      <DataRow label="Reachable from the server">
                        <ConnectionCheck deviceId={d.id} />
                      </DataRow>
                    )}
                  </dl>
                </Section>
                <Section title="Agent">
                  <dl className="divide-y divide-border">
                    <DataRow label="Version">{d.agent_version || "Unknown"}</DataRow>
                    {(newVersion || updating) && updateDef && (
                      <DataRow label="Update">
                        {updating ? (
                          "Installing…"
                        ) : actionBlocker(updateDef) === null ? (
                          <Button size="xs" variant="secondary" onClick={() => setPendingAction(updateDef)}>
                            Update to {newVersion}
                          </Button>
                        ) : (
                          <span className="font-normal text-muted-foreground">
                            {newVersion}, {actionBlocker(updateDef)}
                          </span>
                        )}
                      </DataRow>
                    )}
                    {lastUpdate && (lastUpdate.status === "failed" || lastUpdate.status === "timeout") && newVersion && (
                      <DataRow label="Last attempt">
                        <span className="break-words text-danger">{lastUpdate.message}</span>
                      </DataRow>
                    )}
                    <DataRow label="System">
                      {osLabel(d.os)}
                      {d.arch ? `, ${d.arch}` : ""}
                    </DataRow>
                    <DataRow label="Last heartbeat">
                      <span title={absoluteTime(d.last_seen_at)}>{d.last_seen_at ? formatRelativeTime(d.last_seen_at) : "Never"}</span>
                    </DataRow>
                  </dl>
                </Section>
              </div>
            </>
          ))}

        {activeSection === "energy" && <DeviceEnergyPanel key={d.id} device={d} />}

        {activeSection === "services" && (
          <>
            <Section
              title="Apps and services"
              description={d.capabilities.service_control_enabled ? undefined : "This device only reports them. Starting and stopping is not allowed on it."}
            >
              {d.services.length > 0 ? (
                <DeviceServices device={d} />
              ) : (
                <p className="py-3 text-sm text-muted-foreground">This agent does not report services yet. Update it to see them here.</p>
              )}
              {d.services.length > 0 && !d.services.some((x) => x.id === "app") && (
                <p className="mt-3 text-sm text-muted-foreground">
                  Missing a program? Register it on the device:{" "}
                  <code className="font-mono break-all text-foreground">compute-hub-agent app add --name &quot;T3 Code&quot; --path …</code>
                </p>
              )}
            </Section>
            <DeviceInsights device={d} />
          </>
        )}

        {activeSection === "files" && <FileBrowser device={d} />}

        {activeSection === "remote" && <RemotePanel device={d} connect={connect} />}

        {activeSection === "security" && <DeviceSecurityPanel key={d.id} device={d} />}

        {activeSection === "activity" && (
          <Section
            title="What happened"
            action={
              <SegmentedControl
                label="Kind of event"
                value={tab}
                onChange={setTab}
                options={[
                  { value: "audit", label: "Everything" },
                  { value: "actions", label: "Actions", count: detail.actions.length },
                  { value: "wake", label: "Wakes", count: detail.wake_requests.length },
                ]}
              />
            }
          >
            {tab === "audit" &&
              detail.audit_logs.map((a) => (
                <Row
                  key={a.id}
                  title={auditLabel(a.action)}
                  description={
                    <>
                      <time dateTime={a.created_at} title={absoluteTime(a.created_at)}>
                        {formatRelativeTime(a.created_at)}
                      </time>
                      , {actorLabel(a)}
                    </>
                  }
                  action={a.outcome !== "success" && <Badge tone={a.outcome === "denied" ? "warning" : "danger"}>{a.outcome === "denied" ? "Denied" : "Failed"}</Badge>}
                />
              ))}
            {tab === "actions" &&
              detail.actions.map((a) => (
                <Row
                  key={a.id}
                  title={describeAction(a, capabilities?.actions, d)}
                  description={
                    <>
                      <time dateTime={a.created_at} title={absoluteTime(a.created_at)}>
                        {formatRelativeTime(a.created_at)}
                      </time>
                      , {a.message || a.requested_by_email}
                    </>
                  }
                  action={<Badge tone={actionTone(a.status)}>{actionStatusLabel(a.status)}</Badge>}
                />
              ))}
            {tab === "wake" &&
              detail.wake_requests.map((w) => (
                <Row
                  key={w.id}
                  title={
                    <time dateTime={w.sent_at} title={absoluteTime(w.sent_at)}>
                      {formatRelativeTime(w.sent_at)}
                    </time>
                  }
                  description={
                    <>
                      {w.requested_by_email}
                      {w.reconnected_at && `, back online ${formatRelativeTime(w.reconnected_at)}`}
                      {w.error_message && `, ${w.error_message}`}
                    </>
                  }
                  action={<Badge tone={wakeTone(w.status)}>{wakeStatusLabel(w.status)}</Badge>}
                />
              ))}
            {(tab === "audit" ? detail.audit_logs : tab === "actions" ? detail.actions : detail.wake_requests).length === 0 && (
              <p className="py-4 text-sm text-muted-foreground">Nothing yet.</p>
            )}
          </Section>
        )}

        {activeSection === "settings" && (
          <>
            <Section
              title="Device"
              action={
                <Button variant="secondary" onClick={() => setEditOpen(true)}>
                  <Pencil className="h-3.5 w-3.5" /> Edit
                </Button>
              }
            >
              <dl className="divide-y divide-border">
                <DataRow label="Name">{d.name}</DataRow>
                <DataRow label="Kind">
                  <span className="capitalize">{d.kind}</span>
                </DataRow>
                <DataRow label="Wake address" mono>
                  <Address value={d.mac_address} label="MAC address" />
                </DataRow>
                <DataRow label="Sent to" mono>
                  {d.broadcast_address || "Automatic"}, port {d.wol_port || 9}
                </DataRow>
                <DataRow label="Wake support">{WOL_META[d.wol_supported].label}</DataRow>
              </dl>
            </Section>
            <WakeReadiness device={d} />
            <DeviceLabels key={d.id} device={d} onSaved={() => load()} />
            {isAdmin && (
              <Section title="Access">
                <Row
                  title={d.agent_enrolled ? "Set up the agent again" : "Set up the agent"}
                  description={
                    d.agent_enrolled
                      ? `Creates a new token. The current one starts with ${d.agent_token_prefix}, from ${d.agent_enrolled_at ? formatRelativeTime(d.agent_enrolled_at) : "an unknown date"}.`
                      : "Creates a token and shows the command to run on the device."
                  }
                  action={
                    <Button variant="secondary" onClick={() => setEnrollOpen(true)}>
                      <KeyRound className="h-3.5 w-3.5" /> Create token
                    </Button>
                  }
                />
                {d.agent_enrolled && (
                  <Row
                    title="Disconnect the agent"
                    description="Its token stops working at once. The device and its history stay."
                    action={
                      <Button variant="danger-ghost" onClick={() => setRevokeOpen(true)}>
                        <Unplug className="h-3.5 w-3.5" /> Disconnect
                      </Button>
                    }
                  />
                )}
                <Row
                  title="Delete this device"
                  description="Removes it with all measurements, wakes and actions."
                  action={
                    <Button variant="danger-ghost" onClick={() => setDeleteOpen(true)}>
                      <Trash2 className="h-3.5 w-3.5" /> Delete
                    </Button>
                  }
                />
              </Section>
            )}
          </>
        )}
      </div>

      {remote.element}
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
        title={`Disconnect ${d.name}?`}
        description={"The agent is cut off at once and its token stops working. Connecting it again needs a new token."}
        confirmLabel="Disconnect"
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
