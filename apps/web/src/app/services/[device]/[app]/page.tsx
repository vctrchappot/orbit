"use client";

import React, { useCallback, useEffect, useRef, useState } from "react";
import Link from "next/link";
import { useParams, useRouter } from "next/navigation";
import { ArrowLeft, RefreshCw, Settings2, Trash2 } from "lucide-react";
import { formatBytes, formatRelativeTime, type Workload } from "@compute-hub/api-client";
import { Button, CopyButton, DataRow, EmptyState, Section, SegmentedControl, Skeleton, buttonVariants, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { deviceHref } from "@/lib/device";
import { useApps } from "@/lib/use-apps";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { OpenButton, PowerButton, StateDot, address, removing, stateLabel } from "@/components/apps/app-ui";
import { Backups } from "@/components/apps/backups";
import { AppUsage } from "@/components/apps/usage";
import { Versions } from "@/components/apps/versions";
import { ConfirmModal } from "@/components/modal";
import { LOG_BOX } from "@/components/runner-log";

/** The last lines of one container. Read again every few seconds while the page is visible. */
function Log({ deviceId, app }: { deviceId: string; app: Workload }) {
  const [container, setContainer] = useState(app.containers[app.containers.length - 1].name);
  const [lines, setLines] = useState<string[] | null>(null);
  const [error, setError] = useState("");
  const box = useRef<HTMLPreElement>(null);
  const follow = useRef(true);
  const known = app.containers.some((c) => c.name === container) ? container : app.containers[0].name;

  const load = useCallback(async () => {
    try {
      setLines((await api.getWorkloadLogs(deviceId, app.id, known)).lines);
      setError("");
    } catch (err) {
      setError(errorText(err, "The log could not be read"));
    }
  }, [deviceId, app.id, known]);

  useEffect(() => {
    let timer = 0;
    let ended = false;
    const round = async () => {
      if (!document.hidden) await load();
      if (!ended) timer = window.setTimeout(() => void round(), 5000);
    };
    void round();
    return () => {
      ended = true;
      window.clearTimeout(timer);
    };
  }, [load, app.state]);
  useEffect(() => {
    if (follow.current && box.current) box.current.scrollTop = box.current.scrollHeight;
  }, [lines]);

  return (
    <Section
      title="Log"
      action={
        <Button variant="ghost" onClick={() => void load()}>
          <RefreshCw className="h-3.5 w-3.5" /> Refresh
        </Button>
      }
    >
      <div className="space-y-3 pt-4">
        {app.containers.length > 1 && (
          <SegmentedControl
            label="Container"
            value={known}
            onChange={(v) => {
              setLines(null);
              setContainer(v);
            }}
            options={app.containers.map((c) => ({ value: c.name, label: c.name }))}
          />
        )}
        <pre
          ref={box}
          aria-label={`Log of ${known}`}
          tabIndex={0}
          onScroll={(e) => {
            const el = e.currentTarget;
            follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
          }}
          className={cn(LOG_BOX, "max-h-[28rem] break-all whitespace-pre-wrap")}
        >
          {error || (lines === null ? "Loading…" : lines.length === 0 ? "Nothing yet." : lines.join("\n"))}
        </pre>
      </div>
    </Section>
  );
}

export default function AppPage() {
  const { device: deviceId, app: id } = useParams<{ device: string; app: string }>();
  const router = useRouter();
  const { user, may, toast } = useApp();
  const { list } = useApps(deviceId);
  const [removeOpen, setRemoveOpen] = useState(false);
  const [deleteData, setDeleteData] = useState(false);
  const [busy, setBusy] = useState(false);

  const back = (
    <Link href="/services" className="-my-2 mb-1 inline-flex items-center gap-1 rounded-md py-2 text-sm text-muted-foreground hover:text-foreground">
      <ArrowLeft className="h-3.5 w-3.5" /> Services
    </Link>
  );
  if (!list) return <Skeleton className="h-64 w-full" />;
  const entry = list[0];
  const app = entry?.apps.find((a) => a.id === id);
  if (!entry || !app) {
    return (
      <div className="space-y-4">
        {back}
        <EmptyState title="This app is gone" description="It was removed, or its device is." />
      </div>
    );
  }
  const { device } = entry;
  const admin = user?.role === "admin" && may("manage", device.id) && !removing(app);
  const operate = (user?.role === "admin" || user?.role === "operator") && may("services", device.id);

  const remove = async () => {
    setBusy(true);
    try {
      await api.removeWorkload(device.id, app.id, deleteData);
      toast(`${app.name} is being removed`, "success");
      router.push("/services");
    } catch (err) {
      toast(errorText(err, "It could not be removed"), "error");
      setBusy(false);
    }
  };

  return (
    <div className="space-y-8">
      <header className="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
        <div className="min-w-0">
          {back}
          <h1 className="text-2xl font-semibold tracking-[-0.02em] break-words text-foreground">{app.name}</h1>
          <p className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-sm text-foreground" role="status">
            <StateDot app={app} /> {stateLabel(app)}
            {app.state === "running" && app.started_at && <span className="text-muted-foreground">started {formatRelativeTime(app.started_at).toLowerCase()}</span>}
            <span className="text-muted-foreground">
              on{" "}
              <Link href={deviceHref(device.id)} className="underline decoration-border-strong underline-offset-4 hover:decoration-foreground">
                {device.name}
              </Link>
            </span>
          </p>
          {app.message && <p className={cn("mt-2 max-w-prose text-sm", app.state === "failed" ? "text-danger" : "text-muted-foreground")}>{app.message}</p>}
        </div>
        <div className="flex shrink-0 flex-wrap items-center gap-2 sm:pt-6">
          <OpenButton app={app} />
          <PowerButton device={device} app={app} />
          {admin && !app.template && (
            <Link href={`/services/${device.id}/${app.id}/edit`} className={buttonVariants({ variant: "secondary", size: "sm" })}>
              <Settings2 className="h-3.5 w-3.5" /> Change
            </Link>
          )}
          {admin && (
            <Button variant="danger-ghost" onClick={() => setRemoveOpen(true)}>
              <Trash2 className="h-3.5 w-3.5" /> Remove
            </Button>
          )}
        </div>
      </header>

      <Section title="Details">
        <dl>
          {app.access.map((a) => {
            const value = address(a);
            return (
              <DataRow key={`${a.port}/${a.protocol}`} label={a.protocol === "udp" && !/udp/i.test(a.name) ? `${a.name} (UDP)` : a.name}>
                <div className="min-w-0">
                  <span className="flex min-w-0 items-center justify-end gap-1">
                    <span className="min-w-0 break-all">{value}</span>
                    <CopyButton value={value} label={`Copy address of ${a.name}`} />
                  </span>
                  {!a.open && a.message && app.wanted === "running" && <span className="block text-warning">{a.message}</span>}
                </div>
              </DataRow>
            );
          })}
          {app.data_bytes !== undefined && <DataRow label="Kept data">{formatBytes(app.data_bytes)}</DataRow>}
          {app.containers.map((c) => (
            <DataRow key={c.name} label={app.containers.length > 1 ? c.name : "Image"}>
              <div className="min-w-0">
                <span className="break-all" title={c.image}>
                  {c.image.split("@")[0]}
                  {c.tag && `:${c.tag}`}
                </span>
                {c.root && <span className="block text-warning">Runs as root inside its container</span>}
              </div>
            </DataRow>
          ))}
        </dl>
      </Section>

      {!removing(app) && <AppUsage deviceId={device.id} app={app} />}

      {admin && <Versions device={device} account={entry.account} app={app} />}

      {operate && !removing(app) && app.has_data && <Backups device={device} app={app} admin={admin} />}

      {operate && !removing(app) && <Log deviceId={device.id} app={app} />}

      <ConfirmModal
        open={removeOpen}
        onClose={() => setRemoveOpen(false)}
        onConfirm={() => void remove()}
        busy={busy}
        title={`Remove ${app.name}?`}
        description="The app stops and disappears from the device."
        confirmLabel={deleteData ? "Remove with its data" : "Remove"}
      >
        <label className="flex cursor-pointer items-start gap-2.5 text-sm text-foreground">
          <input type="checkbox" checked={deleteData} onChange={(e) => setDeleteData(e.target.checked)} className="mt-0.5" />
          <span>
            Also delete its data and backups for good
            <span className="block text-muted-foreground">Otherwise both stay on the device and take up space. You find them under Services and can bring the app back with them.</span>
          </span>
        </label>
      </ConfirmModal>
    </div>
  );
}
