"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { ArrowLeft } from "lucide-react";
import type { OwnTemplate, WorkloadTemplate } from "@compute-hub/api-client";
import { EmptyState, Field, SectionHeader, SegmentedControl, Select, Skeleton } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { emptyContainer, fromTemplate, type AppDraft } from "@/lib/own-app";
import { useApps, type DeviceApps } from "@/lib/use-apps";
import { useApp } from "@/components/app-provider";
import { AccountSetup, AllowOwnImages, accountReady } from "@/components/apps/account-setup";
import { AppForm } from "@/components/apps/app-form";
import { appHref } from "@/components/apps/app-ui";
import { ComposeForm } from "@/components/apps/compose-form";
import { OwnTemplates } from "@/components/apps/own-templates";
import { Registries } from "@/components/apps/registries";
import { TemplateForm } from "@/components/apps/template-form";

const free = (x: DeviceApps) => (x.account.memory_mb ?? 0) - x.apps.filter((a) => a.wanted === "running").reduce((n, a) => n + a.memory_mb, 0);

export default function NewAppPage() {
  const { user } = useApp();
  const router = useRouter();
  const { list } = useApps();
  const [chosen, setChosen] = useState("");
  const [way, setWay] = useState("image");
  const [templates, setTemplates] = useState<WorkloadTemplate[]>([]);
  const [own, setOwn] = useState<OwnTemplate[]>([]);
  /** From a Compose file or a saved template. */
  const [composed, setComposed] = useState<AppDraft | null>(null);
  const admin = user?.role === "admin";
  const blank = useMemo((): AppDraft => ({ name: "", containers: [emptyContainer()] }), []);

  useEffect(() => {
    api
      .listWorkloadTemplates()
      .then((r) => setTemplates(r.templates))
      .catch(() => undefined);
  }, []);

  const loadOwn = useCallback(() => {
    if (!admin) return;
    api
      .listOwnTemplates()
      .then((r) => setOwn(r.templates))
      .catch(() => undefined);
  }, [admin]);
  useEffect(loadOwn, [loadOwn]);

  // Until somebody chooses, the device with the most memory left.
  const [first, setFirst] = useState("");
  const best = list?.filter((x) => accountReady(x.account)).sort((a, b) => free(b) - free(a))[0]?.device.id ?? "";
  useEffect(() => {
    if (!first && best) setFirst(best); // it must not change while somebody fills in the form
  }, [first, best]);
  const entry = list?.find((x) => x.device.id === (chosen || first || best)) ?? list?.[0];
  const template = templates.find((t) => t.id === way);
  const freeMB = entry ? free(entry) : 0;
  const onDevice = list && list.length > 1 ? setChosen : undefined;
  const done = (id: string) => entry && router.push(appHref(entry.device.id, id));

  return (
    <div className="space-y-6">
      <div>
        <Link href="/services" className="-my-2 mb-1 inline-flex items-center gap-1 rounded-md py-2 text-sm text-muted-foreground hover:text-foreground">
          <ArrowLeft className="h-3.5 w-3.5" /> Services
        </Link>
        <SectionHeader title="Add an app" description="It runs in a container of its own, apart from everything else on the device." />
      </div>
      {user && !admin ? (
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
                options={[{ value: "image", label: "Image" }, { value: "compose", label: "Compose file" }, ...(own.length > 0 ? [{ value: "own", label: "My templates" }] : []), ...templates.map((t) => ({ value: t.id, label: t.name }))]}
              />
              {template ? (
                <TemplateForm key={template.id} device={entry.device} template={template} onDevice={onDevice} onSaved={done} />
              ) : !entry.account.own_images ? (
                <AllowOwnImages device={entry.device} />
              ) : way === "compose" && !composed ? (
                <ComposeForm onReady={setComposed} />
              ) : way === "own" && !composed ? (
                <OwnTemplates list={own} onChoose={(t) => setComposed(fromTemplate(t))} onChanged={loadOwn} />
              ) : (
                <AppForm key={way} device={entry.device} account={entry.account} freeMB={freeMB} onDevice={onDevice} start={composed ?? blank} fromFile={!!composed} onSaved={done} />
              )}
              {!template && entry.account.own_images && entry.account.features.includes("registries") && <Registries key={entry.device.id} device={entry.device} />}
            </>
          )}
        </>
      )}
    </div>
  );
}
