"use client";

import React, { useMemo, useState } from "react";
import Link from "next/link";
import { AppWindow, Boxes, Info, Server, Terminal } from "lucide-react";
import { formatRelativeTime, type Device, type ServiceId } from "@compute-hub/api-client";
import { Badge, Callout, Card, EmptyState, SectionHeader, SegmentedControl, StatGrid, StatTile, StatusBadge } from "@compute-hub/ui";
import { useApp } from "@/components/app-provider";
import { DeviceGlyph } from "@/components/device-ui";
import { ServiceCard, useServiceActions } from "@/components/service-ui";
import { platformLine, sortDevices } from "@/lib/device";
import { SERVICE_META } from "@/lib/services";

type Filter = "all" | ServiceId;

function DeviceSection({ device, filter }: { device: Device; filter: Filter }) {
  const actions = useServiceActions(device);
  const services = device.services.filter(
    (s) => s.status !== "not_installed" && (filter === "all" || s.id === filter)
  );
  if (services.length === 0) return null;
  return (
    <section aria-label={device.name} className="space-y-3">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <DeviceGlyph device={device} size="sm" />
        <Link href={`/devices/${device.id}`} className="text-sm font-semibold text-foreground hover:underline">
          {device.name}
        </Link>
        <StatusBadge status={device.status} />
        <span className="text-[11px] text-subtle-foreground">{platformLine(device)}</span>
        <span className="ml-auto">
          <Badge tone={device.capabilities.service_control_enabled ? "warning" : "neutral"}>
            {device.capabilities.service_control_enabled ? "Control enabled" : "Read-only"}
          </Badge>
        </span>
      </div>
      {device.status !== "online" && device.services_updated_at && (
        <p className="text-[11px] text-muted-foreground">
          Offline. Showing the last report from {formatRelativeTime(device.services_updated_at)}; controls are unavailable until the agent reconnects.
        </p>
      )}
      <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
        {services.map((s) => (
          <ServiceCard key={s.id} device={device} service={s} actions={actions} />
        ))}
      </div>
      {actions.modal}
    </section>
  );
}

export default function ServicesPage() {
  const { devices } = useApp();
  const [filter, setFilter] = useState<Filter>("all");

  const reporting = useMemo(() => sortDevices(devices.filter((d) => !d.is_demo && d.services.length > 0)), [devices]);
  const silent = useMemo(() => devices.filter((d) => !d.is_demo && d.agent_enrolled && d.services.length === 0), [devices]);

  const all = reporting.flatMap((d) => d.services);
  const count = (id: ServiceId) => all.filter((s) => s.id === id && s.status !== "not_installed").length;
  const installed = all.filter((s) => s.id !== "app" && s.status !== "not_installed");
  const apps = all.flatMap((s) => s.apps ?? []).filter((a) => a.state !== "not_installed");
  const containersRunning = all
    .filter((s) => s.id === "docker")
    .reduce((n, s) => n + (s.containers?.filter((c) => c.state === "running").length ?? 0), 0);
  const sshUp = all.filter((s) => s.id === "sshd" && s.status === "running").length;
  const anyControl = reporting.some((d) => d.capabilities.service_control_enabled);

  const visible = reporting.filter((d) =>
    d.services.some((s) => s.status !== "not_installed" && (filter === "all" || s.id === filter))
  );

  return (
    <div className="space-y-6">
      <SectionHeader
        title="Services"
        description="Apps, containers and servers across your devices, as each agent reports them."
      />

      <StatGrid className="grid-cols-2 lg:grid-cols-4">
        <StatTile label="Services running" value={installed.filter((s) => s.status === "running").length} suffix={`/ ${installed.length}`} icon={<Server />} />
        <StatTile label="Apps running" value={apps.filter((a) => a.state === "running").length} suffix={`/ ${apps.length}`} icon={<AppWindow />} />
        <StatTile label="Containers up" value={containersRunning} icon={<Boxes />} hint={`${count("docker")} Docker host${count("docker") === 1 ? "" : "s"}`} />
        <StatTile label="SSH reachable" value={sshUp} suffix={`/ ${count("sshd")}`} icon={<Terminal />} />
      </StatGrid>

      {!anyControl && reporting.length > 0 && (
        <Callout tone="info" icon={<Info />} title="Read-only everywhere">
          No agent allows service control yet. On a device you want to manage, run{" "}
          <code className="rounded bg-muted px-1 py-0.5 font-mono text-[11px] text-foreground">compute-hub-agent configure --allow-service-control=true</code>{" "}
          and restart the agent. SSH, Sunshine and self-hosted servers always stay read-only.
        </Callout>
      )}

      {reporting.length > 0 && (
        <SegmentedControl
          label="Filter by service"
          value={filter}
          onChange={setFilter}
          options={[
            { value: "all", label: "All" },
            ...(Object.keys(SERVICE_META) as ServiceId[])
              .filter((id) => count(id) > 0 || id === filter)
              .map((id) => ({ value: id, label: SERVICE_META[id].label, count: count(id) })),
          ]}
        />
      )}

      {reporting.length === 0 ? (
        <EmptyState
          icon={<Server />}
          title="No services reported yet"
          description="Agents report apps, Docker, SSH, media servers, databases and more automatically. Enroll or update an agent to see them here."
          action={
            <Link href="/devices" className="text-xs font-medium text-accent hover:underline">
              Go to devices
            </Link>
          }
        />
      ) : visible.length === 0 ? (
        <EmptyState compact icon={<Server />} title="Not installed anywhere" description="No reporting device has this service installed." />
      ) : (
        <div className="space-y-8">
          {visible.map((d) => (
            <DeviceSection key={d.id} device={d} filter={filter} />
          ))}
        </div>
      )}

      {silent.length > 0 && (
        <Card className="p-4">
          <p className="text-xs text-muted-foreground">
            <span className="font-medium text-foreground">Not reporting services:</span>{" "}
            {silent.map((d, i) => (
              <React.Fragment key={d.id}>
                {i > 0 && ", "}
                <Link href={`/devices/${d.id}`} className="hover:underline">
                  {d.name}
                </Link>
                {d.agent_version ? ` (v${d.agent_version})` : ""}
              </React.Fragment>
            ))}
            . Update these agents to v0.3.
          </p>
        </Card>
      )}
    </div>
  );
}
