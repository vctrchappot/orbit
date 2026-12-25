"use client";

import React, { useMemo, useState } from "react";
import Link from "next/link";
import { formatRelativeTime, type Device, type ServiceId } from "@compute-hub/api-client";
import { EmptyState, SectionHeader, SegmentedControl, buttonVariants } from "@compute-hub/ui";
import { useApp } from "@/components/app-provider";
import { ServiceItem, useServiceActions } from "@/components/service-ui";
import { deviceHref, sortDevices } from "@/lib/device";
import { SERVICE_META, installedServices } from "@/lib/services";

type Filter = "all" | ServiceId;

const LINK = "text-foreground underline decoration-border-strong underline-offset-4 hover:decoration-foreground";

/** Programs count one by one, everything else as one service. */
function tally(devices: Device[]) {
  let running = 0;
  let total = 0;
  for (const d of devices) {
    for (const s of installedServices(d)) {
      const states = s.id === "app" ? (s.apps ?? []).filter((a) => a.state !== "not_installed").map((a) => a.state) : [s.status];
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
      <SectionHeader
        title="Services"
        description={total > 0 ? `${running} of ${total} running on ${reporting.length === 1 ? "one device" : `${reporting.length} devices`}` : undefined}
      />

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
