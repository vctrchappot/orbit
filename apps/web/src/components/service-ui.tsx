"use client";

import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { CirclePlay, CircleStop, Eraser, RotateCw } from "lucide-react";
import {
  ApiError,
  formatBytes,
  formatRelativeTime,
  type AppState,
  type Container,
  type Device,
  type ServiceActionParams,
  type ServiceActionType,
  type ServiceId,
  type ServiceInfo,
  type Watch,
} from "@compute-hub/api-client";
import { Badge, Button, Card, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { ConfirmModal } from "@/components/modal";
import { SERVICE_STATUS, installedServices, serviceMeta, shortId } from "@/lib/services";
import { absoluteTime } from "@/lib/device";

interface ConfirmRequest {
  type: ServiceActionType;
  params: ServiceActionParams;
  key: string;
  title: string;
  description: React.ReactNode;
  confirmLabel: string;
  label: string;
}

/**
 * Dispatches service actions for one device and follows each one until the
 * agent reports a verified result (via the live action.updated stream).
 */
export function useServiceActions(device: Device) {
  const { user, recentActions, toast } = useApp();
  const [pending, setPending] = useState<Record<string, { key: string; label: string }>>({});
  const [confirm, setConfirm] = useState<ConfirmRequest | null>(null);
  const [busy, setBusy] = useState(false);
  const pendingRef = useRef(pending);
  pendingRef.current = pending;

  const canOperate = user?.role === "admin" || user?.role === "operator";
  const online = device.status === "online" && !device.is_demo;

  useEffect(() => {
    const done = Object.keys(pendingRef.current).filter((id) => {
      const a = recentActions.find((x) => x.id === id);
      return a && a.status !== "dispatched" && a.status !== "queued";
    });
    if (done.length === 0) return;
    for (const id of done) {
      const a = recentActions.find((x) => x.id === id)!;
      const p = pendingRef.current[id];
      toast(`${p.label}: ${a.message}`, a.status === "succeeded" ? "success" : "error");
    }
    setPending((prev) => {
      const next = { ...prev };
      done.forEach((id) => delete next[id]);
      return next;
    });
  }, [recentActions, toast]);

  const dispatch = useCallback(
    async (type: ServiceActionType, params: ServiceActionParams, key: string, label: string, confirmed: boolean) => {
      setBusy(true);
      try {
        const res = await api.runServiceAction(device.id, type, params, confirmed);
        setPending((prev) => ({ ...prev, [res.action.id]: { key, label } }));
        toast(`${label}: sent to ${device.name}`, "info");
        setConfirm(null);
      } catch (err) {
        toast(err instanceof ApiError ? err.message : `${label} failed`, "error");
      } finally {
        setBusy(false);
      }
    },
    [device.id, device.name, toast]
  );

  const request = useCallback(
    (req: ConfirmRequest & { needsConfirm: boolean }) => {
      if (req.needsConfirm) setConfirm(req);
      else void dispatch(req.type, req.params, req.key, req.label, false);
    },
    [dispatch]
  );

  const isPending = useCallback((key: string) => Object.values(pending).some((p) => p.key === key), [pending]);

  const [watches, setWatches] = useState<Watch[]>([]);
  const loadWatches = useCallback(async () => {
    try {
      setWatches((await api.listWatches(device.id)).watches);
    } catch {
      setWatches([]);
    }
  }, [device.id]);
  // Stopping by hand ends "keep running", so re-read after actions too.
  useEffect(() => {
    void loadWatches();
  }, [loadWatches, recentActions]);

  const watched = (service: ServiceId, target = "") => watches.some((w) => w.service === service && w.target === target);
  const setWatch = async (service: ServiceId, target: string, on: boolean) => {
    try {
      await api.setWatch(device.id, service, target, on);
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Could not save", "error");
    }
    await loadWatches();
  };

  const modal = (
    <ConfirmModal
      open={confirm !== null}
      onClose={() => setConfirm(null)}
      onConfirm={() => confirm && dispatch(confirm.type, confirm.params, confirm.key, confirm.label, true)}
      busy={busy}
      title={confirm?.title ?? ""}
      description={confirm?.description ?? ""}
      confirmLabel={confirm?.confirmLabel ?? "Confirm"}
    />
  );

  return { request, isPending, canOperate, online, modal, watched, setWatch };
}

type Actions = ReturnType<typeof useServiceActions>;

function blockedReason(actions: Actions, device: Device): string | undefined {
  if (device.is_demo) return "Demo record";
  if (!actions.online) return "Device is offline";
  if (!actions.canOperate) return "Requires operator role";
  return undefined;
}

function ControlButton({
  icon,
  label,
  onClick,
  pending,
  blocked,
  danger,
  compact,
}: {
  icon: React.ReactNode;
  label: string;
  onClick: () => void;
  pending: boolean;
  blocked?: string;
  danger?: boolean;
  /** Icon only, for rows where the name needs the room. */
  compact?: boolean;
}) {
  return (
    <Button
      size="xs"
      variant={danger ? "danger-ghost" : "outline"}
      onClick={onClick}
      loading={pending}
      disabled={!!blocked || pending}
      title={blocked ?? label}
      aria-label={label}
    >
      {!pending && icon}
      {!compact && <span className="hidden sm:inline">{label.split(" ")[0]}</span>}
    </Button>
  );
}

function ContainerRow({ device, c, actions, controllable }: { device: Device; c: Container; actions: Actions; controllable: boolean }) {
  const running = c.state === "running";
  const blocked = blockedReason(actions, device);
  const key = (op: string) => `docker:${c.id}:${op}`;
  const params: ServiceActionParams = { service: "docker", target: c.id };
  return (
    <li className="flex items-center gap-3 py-2 text-xs">
      <span
        aria-hidden
        className={cn("h-1.5 w-1.5 shrink-0 rounded-full", running ? "bg-success" : c.state === "restarting" ? "bg-warning" : "bg-subtle-foreground/50")}
      />
      <div className="min-w-0 flex-1">
        <p className="line-clamp-2 font-medium break-words text-foreground" title={c.name}>{c.name}</p>
        <p className="truncate text-[11px] text-muted-foreground">
          <span className="font-mono">{c.image}</span> · {c.status}
        </p>
      </div>
      {controllable && <KeepRunning actions={actions} service="docker" target={c.id} name={c.name} />}
      {controllable && (
        <div className="flex shrink-0 items-center gap-1">
          {!running && (
            <ControlButton
              compact
              icon={<CirclePlay className="h-3.5 w-3.5" />}
              label={`Start ${c.name}`}
              pending={actions.isPending(key("start"))}
              blocked={blocked}
              onClick={() =>
                actions.request({
                  type: "service_start",
                  params,
                  key: key("start"),
                  label: `Start ${c.name}`,
                  needsConfirm: false,
                  title: "",
                  description: "",
                  confirmLabel: "",
                })
              }
            />
          )}
          {running && (
            <>
              <ControlButton
                compact
                icon={<RotateCw className="h-3.5 w-3.5" />}
                label={`Restart ${c.name}`}
                pending={actions.isPending(key("restart"))}
                blocked={blocked}
                onClick={() =>
                  actions.request({
                    type: "service_restart",
                    params,
                    key: key("restart"),
                    label: `Restart ${c.name}`,
                    needsConfirm: true,
                    title: `Restart ${c.name}?`,
                    description: (
                      <>
                        Container <span className="font-mono text-foreground">{shortId(c.id)}</span> on {device.name} will restart. Open
                        connections to it will drop.
                      </>
                    ),
                    confirmLabel: "Restart container",
                  })
                }
              />
              <ControlButton
                compact
                icon={<CircleStop className="h-3.5 w-3.5" />}
                label={`Stop ${c.name}`}
                danger
                pending={actions.isPending(key("stop"))}
                blocked={blocked}
                onClick={() =>
                  actions.request({
                    type: "service_stop",
                    params,
                    key: key("stop"),
                    label: `Stop ${c.name}`,
                    needsConfirm: true,
                    title: `Stop ${c.name}?`,
                    description: (
                      <>
                        Container <span className="font-mono text-foreground">{shortId(c.id)}</span> on {device.name} will stop until someone
                        starts it again.
                      </>
                    ),
                    confirmLabel: "Stop container",
                  })
                }
              />
            </>
          )}
        </div>
      )}
    </li>
  );
}

function KeepRunning({ actions, service, target, name }: { actions: Actions; service: ServiceId; target: string; name: string }) {
  return (
    <label className="flex shrink-0 cursor-pointer items-center gap-1.5 text-[11px] text-muted-foreground" title={`Restart ${name} when it stops`}>
      <input
        type="checkbox"
        checked={actions.watched(service, target)}
        disabled={!actions.canOperate}
        onChange={(e) => void actions.setWatch(service, target, e.target.checked)}
      />
      Keep running
    </label>
  );
}

function AppRow({ device, a, actions, controllable }: { device: Device; a: AppState; actions: Actions; controllable: boolean }) {
  const running = a.state === "running";
  const blocked = blockedReason(actions, device);
  const run = (op: "start" | "stop" | "restart") => {
    const label = `${op[0].toUpperCase()}${op.slice(1)} ${a.name}`;
    actions.request({
      type: `service_${op}` as ServiceActionType,
      params: { service: "app", target: a.id },
      key: `app:${a.id}:${op}`,
      label,
      needsConfirm: op !== "start",
      title: `${label}?`,
      description: `${a.name} on ${device.name} will ${op}. Unsaved work in it may be lost.`,
      confirmLabel: label,
    });
  };
  const button = (op: "start" | "stop" | "restart", icon: React.ReactNode) => (
    <ControlButton
      compact
      icon={icon}
      label={`${op[0].toUpperCase()}${op.slice(1)} ${a.name}`}
      danger={op === "stop"}
      pending={actions.isPending(`app:${a.id}:${op}`)}
      blocked={blocked}
      onClick={() => run(op)}
    />
  );
  return (
    <li className="flex items-center gap-3 py-2 text-xs">
      <span aria-hidden className={cn("h-1.5 w-1.5 shrink-0 rounded-full", running ? "bg-success" : "bg-subtle-foreground/50")} />
      <div className="min-w-0 flex-1">
        <p className="line-clamp-2 font-medium break-words text-foreground" title={a.name}>{a.name}</p>
        <p className="text-[11px] text-muted-foreground">
          {SERVICE_STATUS[a.state]?.label ?? a.state}
          {a.port ? ` · port ${a.port}` : ""}
          {a.kind === "unit" ? " · system service" : ""}
        </p>
      </div>
      {controllable && (
        <>
          <KeepRunning actions={actions} service="app" target={a.id} name={a.name} />
          <div className="flex shrink-0 items-center gap-1">
            {a.state === "stopped" && button("start", <CirclePlay className="h-3.5 w-3.5" />)}
            {running && button("restart", <RotateCw className="h-3.5 w-3.5" />)}
            {running && button("stop", <CircleStop className="h-3.5 w-3.5" />)}
          </div>
        </>
      )}
    </li>
  );
}

/** One service adapter's latest report, with the controls the agent allows. */
export function ServiceCard({ device, service, actions }: { device: Device; service: ServiceInfo; actions: Actions }) {
  const meta = serviceMeta(service.id);
  const Icon = meta.icon;
  const status = SERVICE_STATUS[service.status] ?? SERVICE_STATUS.unknown;
  const controls = service.controls ?? [];
  const blocked = blockedReason(actions, device);
  const stale = device.status !== "online";
  const [showAll, setShowAll] = useState(false);
  const containers = useMemo(
    () => [...(service.containers ?? [])].sort((a, b) => Number(b.state === "running") - Number(a.state === "running") || a.name.localeCompare(b.name)),
    [service.containers]
  );
  const visibleContainers = showAll ? containers : containers.slice(0, 5);

  const showNote = Boolean(service.control_note) && !controls.some((c) => c !== "unload_model");
  const hasFooter = service.id === "ollama" || Boolean(service.endpoint) || showNote || (stale && Boolean(service.checked_at));

  const lifecycle = (op: "start" | "stop" | "restart") => {
    const type = `service_${op}` as ServiceActionType;
    const label = `${op[0].toUpperCase()}${op.slice(1)} ${meta.label}`;
    actions.request({
      type,
      params: { service: service.id },
      key: `${service.id}:${op}`,
      label,
      needsConfirm: op !== "start",
      title: `${label} on ${device.name}?`,
      description:
        op === "stop"
          ? `${meta.label} will stop answering until it's started again. Anything using it will get errors.`
          : `${meta.label} will be briefly unavailable. Requests in progress will fail.`,
      confirmLabel: label,
    });
  };

  return (
    <Card className={cn("flex flex-col", stale && "opacity-80")}>
      <div className="flex items-start gap-3 p-4 pb-3">
        <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-border bg-muted/60 text-muted-foreground">
          <Icon className="h-4 w-4" />
        </span>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <h3 className="text-sm font-semibold text-foreground">{meta.label}</h3>
            {service.version && <span className="font-mono text-[11px] text-muted-foreground">{service.version}</span>}
          </div>
          <p className="mt-0.5 line-clamp-2 text-xs text-muted-foreground">{service.detail || meta.blurb}</p>
        </div>
        <Badge tone={status.tone} className="shrink-0">
          {status.label}
        </Badge>
      </div>

      {service.id === "ollama" && service.status === "running" && (service.models?.length ?? 0) > 0 && (
        <ul className="mx-4 mb-3 divide-y divide-border rounded-lg border border-border px-3">
          {service.models!.map((m) => {
            const key = `ollama:unload:${m.name}`;
            return (
              <li key={m.name} className="flex items-center gap-3 py-2 text-xs">
                <div className="min-w-0 flex-1">
                  <p className="truncate font-mono text-[11.5px] text-foreground">{m.name}</p>
                  <p className="text-[11px] text-muted-foreground">
                    {m.size_bytes ? formatBytes(m.size_bytes) : "—"}
                    {m.vram_bytes ? ` · ${formatBytes(m.vram_bytes)} in GPU memory` : ""}
                    {m.expires_at && !m.expires_at.startsWith("0001") ? ` · unloads ${formatRelativeTime(m.expires_at)}` : ""}
                  </p>
                </div>
                {controls.includes("unload_model") && (
                  <ControlButton
                    icon={<Eraser className="h-3.5 w-3.5" />}
                    label={`Unload ${m.name}`}
                    pending={actions.isPending(key)}
                    blocked={blocked}
                    onClick={() =>
                      actions.request({
                        type: "model_unload",
                        params: { service: "ollama", target: m.name },
                        key,
                        label: `Unload ${m.name}`,
                        needsConfirm: true,
                        title: `Unload ${m.name}?`,
                        description: "Frees its RAM/VRAM now. The model reloads automatically on its next request, which will be slower.",
                        confirmLabel: "Unload model",
                      })
                    }
                  />
                )}
              </li>
            );
          })}
        </ul>
      )}

      {service.id === "app" && (
        <ul className={cn("mx-4 divide-y divide-border rounded-lg border border-border px-3", hasFooter ? "mb-3" : "mb-4")}>
          {(service.apps ?? []).map((a) => (
            <AppRow key={a.id} device={device} a={a} actions={actions} controllable={controls.length > 0} />
          ))}
        </ul>
      )}

      {service.id === "docker" && service.status === "running" && (
        <div className="mx-4 mb-3">
          {containers.length === 0 ? (
            <p className="rounded-lg border border-dashed border-border px-3 py-3 text-center text-[11px] text-muted-foreground">No containers</p>
          ) : (
            <>
              <ul className="divide-y divide-border rounded-lg border border-border px-3">
                {visibleContainers.map((c) => (
                  <ContainerRow key={c.id} device={device} c={c} actions={actions} controllable={controls.length > 0} />
                ))}
              </ul>
              {containers.length > 5 && (
                <button
                  type="button"
                  onClick={() => setShowAll((v) => !v)}
                  className="mt-1.5 text-[11px] font-medium text-accent hover:underline"
                >
                  {showAll ? "Show fewer" : `Show all ${containers.length} containers`}
                </button>
              )}
            </>
          )}
        </div>
      )}

      {hasFooter && <div className="mt-auto flex min-h-11 flex-wrap items-center justify-between gap-2 border-t border-border px-4 py-2">
        <p className="min-w-0 flex-1 text-[11px] leading-snug text-subtle-foreground">
          {stale && service.checked_at ? (
            <span title={absoluteTime(service.checked_at)}>Last reported {formatRelativeTime(service.checked_at)} · </span>
          ) : null}
          {service.endpoint && <span className="font-mono">{service.endpoint}</span>}
          {showNote && <span className="mt-0.5 block">{service.control_note}</span>}
        </p>
        {service.id === "ollama" && (
          <div className="flex shrink-0 items-center gap-1">
            {controls.includes("start") && <KeepRunning actions={actions} service="ollama" target="" name="Ollama" />}
            {controls.includes("start") && service.status !== "running" && (
              <ControlButton
                icon={<CirclePlay className="h-3.5 w-3.5" />}
                label="Start Ollama"
                pending={actions.isPending("ollama:start")}
                blocked={blocked}
                onClick={() => lifecycle("start")}
              />
            )}
            {controls.includes("restart") && service.status === "running" && (
              <ControlButton
                icon={<RotateCw className="h-3.5 w-3.5" />}
                label="Restart Ollama"
                pending={actions.isPending("ollama:restart")}
                blocked={blocked}
                onClick={() => lifecycle("restart")}
              />
            )}
            {controls.includes("stop") && service.status === "running" && (
              <ControlButton
                icon={<CircleStop className="h-3.5 w-3.5" />}
                label="Stop Ollama"
                danger
                pending={actions.isPending("ollama:stop")}
                blocked={blocked}
                onClick={() => lifecycle("stop")}
              />
            )}
          </div>
        )}
      </div>}
    </Card>
  );
}

/** Grid of a device's installed services plus a line naming what wasn't found. */
export function DeviceServices({ device, columns = 2 }: { device: Device; columns?: 1 | 2 | 3 }) {
  const actions = useServiceActions(device);
  const services = device.services ?? [];
  const installed = installedServices(device);
  const missing = services.filter((s) => s.status === "not_installed").map((s) => serviceMeta(s.id).label);
  return (
    <div className="space-y-3">
      {installed.length > 0 && (
        <div
          className={cn(
            "grid grid-cols-1 gap-3",
            columns >= 2 && "md:grid-cols-2",
            columns === 3 && "xl:grid-cols-3"
          )}
        >
          {installed.map((s) => (
            <ServiceCard key={s.id} device={device} service={s} actions={actions} />
          ))}
        </div>
      )}
      {missing.length > 0 && <p className="px-1 text-[11px] text-subtle-foreground">Not detected: {missing.join(", ")}</p>}
      {actions.modal}
    </div>
  );
}
