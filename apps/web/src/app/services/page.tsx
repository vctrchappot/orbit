"use client";

import React, { useMemo, useState } from "react";
import Link from "next/link";
import { formatRelativeTime, type Device, type ServiceId } from "@compute-hub/api-client";
import { EmptyState, Section, SectionHeader, SegmentedControl, buttonVariants } from "@compute-hub/ui";
import { useApp } from "@/components/app-provider";
import { Plus } from "lucide-react";
import { useApps } from "@/lib/use-apps";
import { AppRow } from "@/components/apps/app-ui";
import { KeptData } from "@/components/apps/kept-data";
import { ServiceItem, useServiceActions } from "@/components/service-ui";
import { deviceHref, sortDevices } from "@/lib/device";
import { SERVICE_META, installedServices } from "@/lib/services";

type Filter = "all" | ServiceId;

const LINK = "text-foreground underline decoration-border-strong underline-offset-4 hover:decoration-foreground";

/** Programs and system services count one by one, everything else as one service. */
function tally(devices: Device[]) {
  let running = 0;
  let total = 0;
  for (const d of devices) {
    for (const s of installedServices(d)) {
      const states: string[] =
        s.id === "app"
          ? (s.apps ?? []).filter((a) => a.state !== "not_installed").map((a) => a.state)
          : s.id === "system"
            ? (s.units ?? []).filter((u) => u.main).map((u) => u.state)
            : [s.status];
      total += states.length;
      if (d.status === "online") running += states.filter((x) => x === "running").length;
    }
  }
  return { running, total };
}

function DeviceServicesSection({ device: d, filter }: { device: Device; filter: Filter }) {
  const actions = useServiceActions(d);
  const online = d.status === "online";
  const services = installedServices(d).filter((s) => filter === "all" || s.id === filter);
  const note = !online
    ? `Offline. This is what it reported ${d.services_updated_at ? formatRelativeTime(d.services_updated_at) : "last"}.`
    : d.capabilities.service_control_enabled
      ? ""
      : "This device only reports them. Starting and stopping is not allowed on it.";
  return (
    <section aria-label={d.name}>
      <h2 className="text-base font-semibold break-words text-foreground">
        <Link href={deviceHref(d.id, "services")} className="rounded-md hover:underline">
          {d.name}
        </Link>
      </h2>
      {note && <p className="text-sm text-muted-foreground">{note}</p>}
      <ul className="mt-2 border-t border-border">
        {services.map((s) => (
          <ServiceItem key={s.id} device={d} service={s} actions={actions} />
        ))}
      </ul>
      {actions.modal}
    </section>
  );
}

/** What Orbit itself runs in containers. Everything below it, Orbit only found. */
function Apps() {
  const { user } = useApp();
  const { able, list, failed } = useApps();
  if (able.length === 0 || !list) return null;
  const withApps = list.filter((x) => x.apps.length > 0);
  const withKept = user?.role === "admin" ? list.filter((x) => x.kept.length > 0) : [];
  const running = withApps.flatMap((x) => x.apps).filter((a) => a.state === "running").length;
  const total = withApps.reduce((n, x) => n + x.apps.length, 0);
  const add = user?.role === "admin" && (
    <Link href="/services/new" className={buttonVariants({ variant: total > 0 ? "secondary" : "default" })}>
      <Plus className="h-3.5 w-3.5" /> Add an app
    </Link>
  );
  if (total === 0 && !add && failed.length === 0) return null;
  return (
    <Section title="Apps" description={total > 0 ? `${running} of ${total} running in containers that Orbit takes care of` : "Orbit can run any app in a container of its own, apart from the rest of the device."} action={add}>
      {failed.length > 0 && <p className="py-3 text-sm text-warning">Could not load the apps of {failed.map((d) => d.name).join(", ")}.</p>}
      {withApps.map((x) => (
        <div key={x.device.id}>
          {list.length > 1 && <h3 className="pt-4 text-sm text-muted-foreground">{x.device.name}</h3>}
          <ul>
            {x.apps.map((a) => (
              <AppRow key={a.id} device={x.device} app={a} />
            ))}
          </ul>
        </div>
      ))}
      {withKept.map((x) => (
        <KeptData key={x.device.id} entry={x} />
      ))}
    </Section>
  );
}

export default function ServicesPage() {
  const { devices } = useApp();
  const [filter, setFilter] = useState<Filter>("all");

  const real = useMemo(() => sortDevices(devices.filter((d) => !d.is_demo)), [devices]);
  const reporting = real.filter((d) => installedServices(d).length > 0);
  const silent = real.filter((d) => d.agent_enrolled && installedServices(d).length === 0);
  const kinds = (Object.keys(SERVICE_META) as ServiceId[]).filter((id) => reporting.some((d) => installedServices(d).some((s) => s.id === id)));
  // The chosen kind can disappear while the page is open.
  const active = filter === "all" || kinds.includes(filter) ? filter : "all";
  const visible = reporting.filter((d) => active === "all" || installedServices(d).some((s) => s.id === active));
  const { running, total } = tally(reporting);

  return (
    <div className="space-y-8">
      <SectionHeader title="Services" />

      <Apps />

      {reporting.length === 0 ? (
        <EmptyState
          title="No programs reported yet"
          description="Every device with an agent lists its apps, containers and servers here on its own."
          action={
            <Link href="/devices" className={buttonVariants({ variant: "secondary" })}>
              Go to devices
            </Link>
          }
        />
      ) : (
        <>
          <p className="text-sm text-muted-foreground">
            Found on {reporting.length === 1 ? "one device" : `${reporting.length} devices`}: {running} of {total} running
          </p>
          {kinds.length > 1 && (
            <SegmentedControl
              label="Filter by kind"
              value={active}
              onChange={setFilter}
              options={[{ value: "all" as Filter, label: "All" }, ...kinds.map((id) => ({ value: id as Filter, label: SERVICE_META[id].label }))]}
            />
          )}
          <div className="space-y-10">
            {visible.map((d) => (
              <DeviceServicesSection key={d.id} device={d} filter={active} />
            ))}
          </div>
        </>
      )}

      {silent.length > 0 && (
        <p className="text-sm text-muted-foreground">
          Nothing reported by{" "}
          {silent.map((d, i) => (
            <React.Fragment key={d.id}>
              {i > 0 && (i === silent.length - 1 ? " and " : ", ")}
              <Link href={deviceHref(d.id)} className={LINK}>
                {d.name}
              </Link>
            </React.Fragment>
          ))}
          .
        </p>
      )}
    </div>
  );
}
