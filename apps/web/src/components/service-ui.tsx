"use client";

import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { CirclePlay, CircleStop, Eraser, ExternalLink, RotateCw } from "lucide-react";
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
  type SystemUnit,
  type Watch,
  unitTarget,
} from "@compute-hub/api-client";
import { Badge, Button, buttonVariants, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { ConfirmModal } from "@/components/modal";
import { SERVICE_STATUS, installedServices, serviceMeta, shortId } from "@/lib/services";
import { splitUnits, unitAddress, unitDetail } from "@/lib/units";
import { absoluteTime, tailnetAddress } from "@/lib/device";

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
  const { user, recentActions, toast, may } = useApp();
  const [pending, setPending] = useState<Record<string, { key: string; label: string }>>({});
  const [confirm, setConfirm] = useState<ConfirmRequest | null>(null);
  const [busy, setBusy] = useState(false);
  const pendingRef = useRef(pending);
  pendingRef.current = pending;

  const permitted = may("services", device.id);
  const canOperate = (user?.role === "admin" || user?.role === "operator") && permitted;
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

  return { request, isPending, canOperate, permitted, online, modal, watches, watched, setWatch };
}

type Actions = ReturnType<typeof useServiceActions>;

function blockedReason(actions: Actions, device: Device): string | undefined {
  if (device.is_demo) return "Demo record";
  if (!actions.online) return "Device is offline";
  if (!actions.permitted) return "Refused by an access rule";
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
        <p className="line-clamp-2 text-sm font-medium break-words text-foreground" title={c.name}>{c.name}</p>
        <p className="truncate text-xs text-muted-foreground">
          <span className="font-mono">{c.image}</span>, {c.status}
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
    <label className="flex shrink-0 cursor-pointer items-center gap-1.5 text-xs text-muted-foreground" title={`Restart ${name} when it stops`}>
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
        <p className="line-clamp-2 text-sm font-medium break-words text-foreground" title={a.name}>{a.name}</p>
        <p className="text-xs text-muted-foreground">
          {SERVICE_STATUS[a.state]?.label ?? a.state}
          {a.port ? `, port ${a.port}` : ""}
          {a.kind === "unit" ? ", system service" : ""}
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

function UnitRow({ device, u, actions }: { device: Device; u: SystemUnit; actions: Actions }) {
  const address = unitAddress(u, tailnetAddress(device));
  const title = u.ports?.find((p) => p.title)?.title;
  const target = unitTarget(u);
  return (
    <li className="flex items-center gap-3 py-2 text-xs">
      <span
        aria-hidden
        className={cn("h-1.5 w-1.5 shrink-0 rounded-full", u.state === "running" ? "bg-success" : u.state === "failed" ? "bg-danger" : "bg-subtle-foreground/50")}
      />
      <div className="min-w-0 flex-1">
        <p className="line-clamp-2 text-sm font-medium break-words text-foreground" title={u.id}>{title || u.name}</p>
        <p className={cn("text-xs break-words", u.state === "failed" ? "text-danger" : "text-muted-foreground")}>{unitDetail(u)}</p>
      </div>
      <label className="flex shrink-0 cursor-pointer items-center gap-1.5 text-xs text-muted-foreground" title={`Tell me when ${u.name} stops`}>
        <input
          type="checkbox"
          checked={actions.watched("system", target)}
          disabled={!actions.canOperate}
          onChange={(e) => void actions.setWatch("system", target, e.target.checked)}
        />
        Notify me
      </label>
      {address && (
        <a href={address} target="_blank" rel="noopener noreferrer" aria-label={`Open ${title || u.name}`} className={buttonVariants({ variant: "outline", size: "xs" })}>
          <ExternalLink className="h-3.5 w-3.5" />
          <span className="hidden sm:inline">Open</span>
        </a>
      )}
    </li>
  );
}

function SystemUnits({ device, service, actions, className }: { device: Device; service: ServiceInfo; actions: Actions; className: string }) {
  const [showAll, setShowAll] = useState(false);
  const { main, rest } = splitUnits(service, actions.watches.filter((w) => w.service === "system").map((w) => w.target));
  return (
    <>
      {(main.length > 0 || showAll) && (
        <ul className={className}>
          {[...main, ...(showAll ? rest : [])].map((u) => (
            <UnitRow key={unitTarget(u)} device={device} u={u} actions={actions} />
          ))}
        </ul>
      )}
      {rest.length > 0 && (
        <button type="button" onClick={() => setShowAll((v) => !v)} className="mb-3 ml-7 text-sm font-medium text-accent hover:underline">
          {showAll ? "Show fewer" : `Show ${rest.length} more that belong to the system`}
        </button>
      )}
    </>
  );
}

/** One service adapter's latest report, with the controls the agent allows. */
export function ServiceItem({ device, service, actions }: { device: Device; service: ServiceInfo; actions: Actions }) {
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

  const lifecycleButton = (op: "start" | "stop" | "restart", icon: React.ReactNode) => (
    <ControlButton
      icon={icon}
      label={`${op[0].toUpperCase()}${op.slice(1)} ${meta.label}`}
      danger={op === "stop"}
      pending={actions.isPending(`${service.id}:${op}`)}
      blocked={blocked}
      onClick={() => lifecycle(op)}
    />
  );
  const detail = service.detail || meta.blurb;
  const running = service.status === "running";
  const items = "border-t border-border pl-7 divide-y divide-border";

  return (
    <li className={cn("border-b border-border", stale && "opacity-80")}>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 py-3">
        <Icon aria-hidden="true" className="h-4 w-4 shrink-0 self-start text-muted-foreground mt-0.5 -mr-1" />
        <div className="min-w-0 flex-1 basis-40">
          <h3 className="flex flex-wrap items-center gap-x-2 text-sm font-medium text-foreground">
            {meta.label}
            {service.id !== "app" && service.id !== "system" && <Badge tone={status.tone}>{status.label}</Badge>}
            {service.version && <span className="font-mono text-xs font-normal text-muted-foreground">{service.version}</span>}
          </h3>
          <p className="text-sm break-words text-muted-foreground">
            {detail}
            {service.endpoint && !detail.includes(service.endpoint) && <span className="ml-2 font-mono text-xs">{service.endpoint}</span>}
          </p>
          {showNote && <p className="text-sm text-subtle-foreground">{service.control_note}</p>}
          {stale && service.checked_at && (
            <p className="text-sm text-subtle-foreground" title={absoluteTime(service.checked_at)}>
              Last reported {formatRelativeTime(service.checked_at)}
            </p>
          )}
        </div>
        {service.id === "ollama" && controls.length > 0 && (
          <div className="flex shrink-0 items-center gap-2">
            {controls.includes("start") && <KeepRunning actions={actions} service="ollama" target="" name="Ollama" />}
            {controls.includes("start") && !running && lifecycleButton("start", <CirclePlay className="h-3.5 w-3.5" />)}
            {controls.includes("restart") && running && lifecycleButton("restart", <RotateCw className="h-3.5 w-3.5" />)}
            {controls.includes("stop") && running && lifecycleButton("stop", <CircleStop className="h-3.5 w-3.5" />)}
          </div>
        )}
      </div>

      {service.id === "ollama" && running && (service.models?.length ?? 0) > 0 && (
        <ul className={items}>
          {service.models!.map((m) => {
            const key = `ollama:unload:${m.name}`;
            return (
              <li key={m.name} className="flex items-center gap-3 py-2">
                <div className="min-w-0 flex-1">
                  <p className="truncate font-mono text-xs text-foreground">{m.name}</p>
                  <p className="text-xs text-muted-foreground">
                    {[
                      m.size_bytes ? formatBytes(m.size_bytes) : "",
                      m.vram_bytes ? `${formatBytes(m.vram_bytes)} in GPU memory` : "",
                      m.expires_at && !m.expires_at.startsWith("0001") ? `unloads ${formatRelativeTime(m.expires_at)}` : "",
                    ]
                      .filter(Boolean)
                      .join(", ")}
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
        <ul className={items}>
          {(service.apps ?? []).map((a) => (
            <AppRow key={a.id} device={device} a={a} actions={actions} controllable={controls.length > 0} />
          ))}
        </ul>
      )}

      {service.id === "system" && <SystemUnits device={device} service={service} actions={actions} className={items} />}

      {service.id === "docker" && running && containers.length > 0 && (
        <>
          <ul className={items}>
            {visibleContainers.map((c) => (
              <ContainerRow key={c.id} device={device} c={c} actions={actions} controllable={controls.length > 0} />
            ))}
          </ul>
          {containers.length > 5 && (
            <button type="button" onClick={() => setShowAll((v) => !v)} className="mb-3 ml-7 text-sm font-medium text-accent hover:underline">
              {showAll ? "Show fewer" : `Show all ${containers.length} containers`}
            </button>
          )}
        </>
      )}
    </li>
  );
}

/** A device's installed services plus a line naming what wasn't found. */
export function DeviceServices({ device }: { device: Device }) {
  const actions = useServiceActions(device);
  const services = device.services ?? [];
  const missing = services.filter((s) => s.status === "not_installed").map((s) => serviceMeta(s.id).label);
  return (
    <>
      <ul>
        {installedServices(device).map((s) => (
          <ServiceItem key={s.id} device={device} service={s} actions={actions} />
        ))}
      </ul>
      {missing.length > 0 && <p className="pt-3 text-sm text-subtle-foreground">Not detected: {missing.join(", ")}</p>}
      {actions.modal}
    </>
  );
}
