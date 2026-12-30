"use client";

import React, { useState } from "react";
import Link from "next/link";
import { useParams, useRouter } from "next/navigation";
import { ArrowLeft, Settings2, Trash2 } from "lucide-react";
import { formatBytes, formatRelativeTime } from "@compute-hub/api-client";
import { Button, DataRow, EmptyState, Section, Skeleton, buttonVariants, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { deviceHref } from "@/lib/device";
import { useApps } from "@/lib/use-apps";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { OpenButton, PowerButton, StateDot, removing, stateLabel } from "@/components/apps/app-ui";
import { Backups } from "@/components/apps/backups";
import { LiveLog } from "@/components/apps/live-log";
import { AppUsage } from "@/components/apps/usage";
import { Versions } from "@/components/apps/versions";
import { Ways } from "@/components/apps/ways";
import { ConfirmModal } from "@/components/modal";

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
          {app.service && <DataRow label="Managed by">{app.service}, over the Service API</DataRow>}
          <Ways device={device} account={entry.account} app={app} admin={admin} />
          {app.data_bytes !== undefined && <DataRow label="Kept data">{formatBytes(app.data_bytes)}</DataRow>}
          {app.containers.map((c) => (
            <DataRow key={c.name} label={app.containers.length > 1 ? c.name : "Image"}>
              <div className="min-w-0">
                <span className="break-all" title={c.image}>
                  {c.image.split("@")[0]}
                  {c.tag && `:${c.tag}`}
                </span>
                {c.restart !== "always" && (
                  <span className="block font-normal text-muted-foreground">{c.restart === "no" ? "Stays off when it ends" : "Starts again only after an error"}</span>
                )}
                {c.root && <span className="block text-warning">Runs as root inside its container</span>}
              </div>
            </DataRow>
          ))}
        </dl>
      </Section>

      {!removing(app) && <AppUsage deviceId={device.id} app={app} />}

      {admin && <Versions device={device} account={entry.account} app={app} />}

      {operate && !removing(app) && app.has_data && <Backups device={device} account={entry.account} app={app} admin={admin} />}

      {operate && !removing(app) && <LiveLog deviceId={device.id} app={app} />}

      <ConfirmModal
        open={removeOpen}
        onClose={() => setRemoveOpen(false)}
        onConfirm={() => void remove()}
        busy={busy}
        title={`Remove ${app.name}?`}
        description={`The app stops and disappears from the device.${app.service ? ` ${app.service} manages it and may install it again.` : ""}`}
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
