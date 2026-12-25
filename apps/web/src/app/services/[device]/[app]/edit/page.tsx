"use client";

import React, { useEffect, useState } from "react";
import Link from "next/link";
import { useParams, useRouter } from "next/navigation";
import { ArrowLeft } from "lucide-react";
import { EmptyState, SectionHeader, Skeleton } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { fromInstalled, type AppDraft } from "@/lib/own-app";
import { useApps } from "@/lib/use-apps";
import { errorText } from "@/lib/use-automations";
import { accountReady, AccountSetup } from "@/components/apps/account-setup";
import { AppForm } from "@/components/apps/app-form";
import { appHref } from "@/components/apps/app-ui";

export default function EditAppPage() {
  const { device: deviceId, app: id } = useParams<{ device: string; app: string }>();
  const router = useRouter();
  const { list } = useApps(deviceId);
  const [start, setStart] = useState<AppDraft | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    api
      .getWorkload(deviceId, id)
      .then((r) => setStart(fromInstalled(r.workload.name, r.containers, r.access)))
      .catch((err) => setError(errorText(err, "The settings could not be loaded")));
  }, [deviceId, id]);

  const entry = list?.[0];
  const others = entry ? entry.apps.filter((a) => a.wanted === "running" && a.id !== id).reduce((n, a) => n + a.memory_mb, 0) : 0;
  return (
    <div className="space-y-6">
      <div>
        <Link href={appHref(deviceId, id)} className="-my-2 mb-1 inline-flex items-center gap-1 rounded-md py-2 text-sm text-muted-foreground hover:text-foreground">
          <ArrowLeft className="h-3.5 w-3.5" /> {start?.name ?? "App"}
        </Link>
        <SectionHeader title="Change settings" />
      </div>
      {error ? (
        <EmptyState title={error} />
      ) : !start || !entry ? (
        <Skeleton className="h-40 w-full" />
      ) : !accountReady(entry.account) ? (
        <AccountSetup device={entry.device} account={entry.account} />
      ) : (
        <AppForm device={entry.device} account={entry.account} freeMB={(entry.account.memory_mb ?? 0) - others} start={start} fromFile change={id} onSaved={() => router.push(appHref(deviceId, id))} />
      )}
    </div>
  );
}
