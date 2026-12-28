"use client";

import React, { useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { ArrowLeft } from "lucide-react";
import type { WorkloadTemplate } from "@compute-hub/api-client";
import { EmptyState, Field, SectionHeader, SegmentedControl, Select, Skeleton } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { emptyContainer, type AppDraft } from "@/lib/own-app";
import { useApps } from "@/lib/use-apps";
import { useApp } from "@/components/app-provider";
import { AccountSetup, AllowOwnImages, accountReady } from "@/components/apps/account-setup";
import { AppForm } from "@/components/apps/app-form";
import { appHref } from "@/components/apps/app-ui";
import { ComposeForm } from "@/components/apps/compose-form";
import { Registries } from "@/components/apps/registries";
import { TemplateForm } from "@/components/apps/template-form";

export default function NewAppPage() {
  const { user } = useApp();
  const router = useRouter();
  const { list } = useApps();
  const [chosen, setChosen] = useState("");
  const [way, setWay] = useState("image");
  const [templates, setTemplates] = useState<WorkloadTemplate[]>([]);
  const [composed, setComposed] = useState<AppDraft | null>(null);
  const blank = useMemo((): AppDraft => ({ name: "", containers: [emptyContainer()] }), []);

  useEffect(() => {
    api
      .listWorkloadTemplates()
      .then((r) => setTemplates(r.templates))
      .catch(() => undefined);
  }, []);

  const entry = list?.find((x) => x.device.id === chosen) ?? list?.find((x) => accountReady(x.account)) ?? list?.[0];
  const template = templates.find((t) => t.id === way);
  const freeMB = entry ? (entry.account.memory_mb ?? 0) - entry.apps.filter((a) => a.wanted === "running").reduce((n, a) => n + a.memory_mb, 0) : 0;
  const done = (id: string) => entry && router.push(appHref(entry.device.id, id));

  return (
    <div className="space-y-6">
      <div>
        <Link href="/services" className="-my-2 mb-1 inline-flex items-center gap-1 rounded-md py-2 text-sm text-muted-foreground hover:text-foreground">
          <ArrowLeft className="h-3.5 w-3.5" /> Services
        </Link>
        <SectionHeader title="Add an app" description="It runs in a container of its own, apart from everything else on the device." />
      </div>
      {user && user.role !== "admin" ? (
        <EmptyState title="Only administrators can add apps" />
      ) : list === null ? (
        <Skeleton className="h-40 w-full" />
      ) : !entry ? (
        <EmptyState title="No device can run apps yet" description="Apps need a Linux device with an agent, Podman 5 and Tailscale." />
      ) : (
        <>
          {list.length > 1 && (
            <Field label="Device" htmlFor="app-device" className="max-w-sm">
              <Select id="app-device" value={entry.device.id} onChange={(e) => setChosen(e.target.value)}>
                {list.map((x) => (
                  <option key={x.device.id} value={x.device.id}>
                    {x.device.name}
                  </option>
                ))}
              </Select>
            </Field>
          )}
          {!accountReady(entry.account) ? (
            <AccountSetup key={entry.device.id} device={entry.device} account={entry.account} />
          ) : (
            <>
              <SegmentedControl
                label="Where the app comes from"
                value={way}
                onChange={(v) => {
                  setWay(v);
                  setComposed(null);
                }}
                options={[{ value: "image", label: "Image" }, { value: "compose", label: "Compose file" }, ...templates.map((t) => ({ value: t.id, label: t.name }))]}
              />
              {template ? (
                <TemplateForm key={template.id + entry.device.id} device={entry.device} template={template} onSaved={done} />
              ) : !entry.account.own_images ? (
                <AllowOwnImages device={entry.device} />
              ) : way === "compose" && !composed ? (
                <ComposeForm onReady={setComposed} />
              ) : (
                <AppForm key={way + entry.device.id} device={entry.device} account={entry.account} freeMB={freeMB} start={composed ?? blank} fromFile={!!composed} onSaved={done} />
              )}
              {!template && entry.account.own_images && entry.account.features.includes("registries") && <Registries key={entry.device.id} device={entry.device} />}
            </>
          )}
        </>
      )}
    </div>
  );
}
