"use client";

import React, { useState } from "react";
import Link from "next/link";
import { ExternalLink, Play, Square } from "lucide-react";
import type { Device, Workload, WorkloadAccess, WorkloadState } from "@compute-hub/api-client";
import { Button, CopyButton, buttonVariants, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { ConfirmModal } from "@/components/modal";

const STATES: Record<WorkloadState, { label: string; dot: string; busy?: boolean }> = {
  unknown: { label: "Unknown", dot: "bg-subtle-foreground/50" },
  pending: { label: "Waiting for the device", dot: "bg-success", busy: true },
  downloading: { label: "Downloading", dot: "bg-success", busy: true },
  starting: { label: "Starting", dot: "bg-success", busy: true },
  backing_up: { label: "Off while its data is copied", dot: "bg-success", busy: true },
  restoring: { label: "Restoring a backup", dot: "bg-success", busy: true },
  updating: { label: "Installing a newer version", dot: "bg-success", busy: true },
  running: { label: "Running", dot: "bg-success" },
  unhealthy: { label: "Not answering", dot: "bg-warning" },
  stopping: { label: "Stopping", dot: "bg-subtle-foreground/50", busy: true },
  stopped: { label: "Stopped", dot: "bg-subtle-foreground/50" },
  failed: { label: "Failed", dot: "bg-danger" },
  removed: { label: "Removed", dot: "bg-subtle-foreground/50" },
};

export const appHref = (deviceId: string, id: string) => `/services/${deviceId}/${id}`;
export const removing = (w: Workload) => w.wanted === "removed";
/** It ended by itself, and its restart policy leaves it off. */
export const finished = (w: Workload) => w.state === "stopped" && w.wanted === "running";
export const stateLabel = (w: Workload) => (removing(w) ? "Being removed" : finished(w) ? "Ended by itself" : STATES[w.state].label);

export function StateDot({ app, className }: { app: Workload; className?: string }) {
  const { dot, busy } = STATES[app.state];
  return <span aria-hidden className={cn("inline-block h-2 w-2 shrink-0 rounded-full", dot, busy && "motion-safe:animate-pulse", className)} />;
}

export const webAddress = (a: WorkloadAccess) => (a.web && a.address ? `https://${a.address}:${a.port}` : "");
/** What to enter in a browser or another program. */
export const address = (a: WorkloadAccess) => webAddress(a) || (a.address ? `${a.address}:${a.port}` : `Port ${a.port}`);
/** The first way in that a browser can open right now. */
export const openAddress = (app: Workload) => (app.state === "running" || app.state === "unhealthy" ? app.access.filter((a) => a.open).map(webAddress).find(Boolean) : undefined);

export function OpenButton({ app, size = "sm", className }: { app: Workload; size?: "xs" | "sm"; className?: string }) {
  const href = openAddress(app);
  if (!href) return null;
  return (
    <a href={href} target="_blank" rel="noreferrer" aria-label={`Open ${app.name}`} className={buttonVariants({ variant: size === "xs" ? "secondary" : "default", size, className })}>
      <ExternalLink className="h-3.5 w-3.5" /> Open
    </a>
  );
}

/** Start or stop, whichever makes sense now. */
export function PowerButton({ device, app, size = "sm", className }: { device: Device; app: Workload; size?: "xs" | "sm"; className?: string }) {
  const { user, may, toast } = useApp();
  const [busy, setBusy] = useState(false);
  const [asking, setAsking] = useState(false);
  if (removing(app) || !(user?.role === "admin" || user?.role === "operator") || !may("services", device.id)) return null;
  const set = async (wanted: "running" | "stopped") => {
    setBusy(true);
    try {
      await api.setWorkloadState(device.id, app.id, wanted);
      setAsking(false);
    } catch (err) {
      toast(errorText(err, wanted === "running" ? "It could not be started" : "It could not be stopped"), "error");
    } finally {
      setBusy(false);
    }
  };
  // What has failed is wanted to run; starting it again is what helps.
  const start = app.wanted === "stopped" || app.state === "failed" || finished(app);
  return (
    <>
      <Button size={size} variant="secondary" loading={busy} aria-label={`${start ? "Start" : "Stop"} ${app.name}`} onClick={() => (start ? void set("running") : setAsking(true))} className={className}>
        {!busy && (start ? <Play className="h-3.5 w-3.5" /> : <Square className="h-3.5 w-3.5" />)}
        {start ? (app.state === "failed" && app.wanted === "running" ? "Try again" : "Start") : "Stop"}
      </Button>
      <ConfirmModal
        open={asking}
        onClose={() => setAsking(false)}
        onConfirm={() => void set("stopped")}
        busy={busy}
        title={`Stop ${app.name}?`}
        description="Nobody can use it until you start it again. Its data stays."
        confirmLabel="Stop"
        destructive={false}
      />
    </>
  );
}

export function AppRow({ device, app }: { device: Device; app: Workload }) {
  return (
    <li className="flex items-center gap-3 border-b border-border py-3">
      <StateDot app={app} />
      <div className="min-w-0 flex-1">
        <Link href={appHref(device.id, app.id)} className="text-sm font-medium break-words text-foreground hover:underline">
          {app.name}
        </Link>
        <p className={cn("line-clamp-2 text-sm break-words", app.state === "failed" ? "text-danger" : "text-muted-foreground")}>
          {stateLabel(app)}
          {app.message && app.state !== "unknown" ? `. ${app.message}` : ""}
        </p>
      </div>
      <div className="flex shrink-0 items-center gap-2">
        <OpenButton app={app} size="xs" />
        <PowerButton device={device} app={app} size="xs" className={openAddress(app) ? "max-sm:hidden" : undefined} />
      </div>
    </li>
  );
}

export function Command({ value }: { value: string }) {
  return (
    <div className="flex items-start gap-2 rounded-lg border border-border bg-muted p-3">
      <code className="min-w-0 flex-1 font-mono text-xs leading-relaxed break-all text-foreground">{value}</code>
      <CopyButton value={value} label="Copy command" />
    </div>
  );
}
