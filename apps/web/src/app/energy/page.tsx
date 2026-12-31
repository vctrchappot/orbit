"use client";

import React, { useMemo, useState } from "react";
import Link from "next/link";
import type { Device, EnergyDeviceRow, EnergyPeriod } from "@compute-hub/api-client";
import { Button, EmptyState, Meter, Notice, Section, SectionHeader, SegmentedControl, Skeleton, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { KIND_LABEL, PERIODS, RANGE_LABEL, formatCost, formatEnergy, formatWatts, timeZone, whyUnknown } from "@/lib/energy";
import { deviceHref } from "@/lib/device";
import { useApp } from "@/components/app-provider";
import { PriceSection } from "@/components/energy/price";
import { EnergyChart, EnergyStates, Figures, Outlook, useEnergy } from "@/components/energy/report";

function DeviceUse({ device: d, row, all }: { device: Device; row: EnergyDeviceRow; all: number }) {
  const counted = row.total.seconds > 0;
  const now = row.now ? `${formatWatts(row.now.watts)} now, ${KIND_LABEL[row.now.kind].toLowerCase()}` : d.status !== "online" ? "Offline" : counted ? "No value right now" : whyUnknown(d.metrics?.power);
  return (
    <li className="relative grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-6 gap-y-2 border-b border-border py-3 transition-colors hover:bg-card md:grid-cols-[17rem_minmax(0,1fr)_9rem]">
      <div className="min-w-0">
        <Link
          href={deviceHref(d.id, "energy")}
          className="block truncate text-base font-semibold text-foreground after:absolute after:inset-0 after:content-[''] focus-visible:outline-none focus-visible:after:rounded-md focus-visible:after:ring-2 focus-visible:after:ring-ring"
        >
          {d.name}
        </Link>
        <p className="text-sm text-muted-foreground tabular-nums">{now}{row.now?.uncertainty_percent ? ` · ±${row.now.uncertainty_percent}%` : ""}</p>
      </div>
      <div className="max-md:order-last max-md:col-span-2">
        {counted && <Meter neutral percent={all > 0 ? (row.total.wh / all) * 100 : 0} label={`${d.name}, share of all energy`} />}
      </div>
      <div className="text-right tabular-nums">
        <p className={cn("text-base font-semibold", counted ? "text-foreground" : "text-muted-foreground")}>{counted ? formatEnergy(row.total.wh) : "Not counted"}</p>
        <p className="text-sm text-muted-foreground">
          {counted
            ? [row.cost_chf != null ? formatCost(row.cost_chf) : "", row.estimated_wh > 0 ? "estimated" : ""].filter(Boolean).join(", ")
            : row.parts_wh > 0
              ? `parts: ${formatEnergy(row.parts_wh)}`
              : ""}
        </p>
      </div>
    </li>
  );
}

export default function EnergyPage() {
  const { devices, user } = useApp();
  const [saving, setSaving] = useState(false);
  const [problem, setProblem] = useState("");
  const [per, setPer] = useState<EnergyPeriod>("day");
  const { data, stale, error, load } = useEnergy((p) => api.getEnergy(p, timeZone()), per);
  const rows = useMemo(() => {
    const byId = new Map(devices.map((d) => [d.id, d]));
    return (data?.devices ?? [])
      .flatMap((row) => {
        const device = byId.get(row.device_id);
        return device ? [{ row, device }] : [];
      })
      .sort((a, b) => b.row.total.wh - a.row.total.wh || a.device.name.localeCompare(b.device.name));
  }, [data, devices]);

  const r = data?.report;
  const counted = r !== undefined && r.total.seconds > 0;
  const missing = rows.filter((x) => x.row.total.seconds === 0).length;
  return (
    <div className="space-y-10">
      <div className="space-y-6">
        <SectionHeader title="Energy" />
        {data && <Section title="Energy Tracking" description="Automatic estimates and read-only discovery of local meters for all current and future devices. Existing sensors and manual meters keep working when disabled."
          action={user?.role === "admin" ? <Button variant={data.tracking ? "secondary" : "default"} disabled={saving} onClick={async () => {
            setSaving(true);
            setProblem("");
            try {
              await api.setEnergyTracking(!data.tracking);
              await load();
            } catch {
              setProblem("Could not save Energy Tracking. Try again.");
            } finally {
              setSaving(false);
            }
          }}>{data.tracking ? "Disable" : "Enable"}</Button> : <span>{data.tracking ? "On" : "Off"}</span>}>
          {problem && <Notice tone="danger" title={problem} />}
        </Section>}
        {error && (
          <Notice tone="danger" title={data ? "These values are not up to date." : "No energy values."} action={<Button size="xs" variant="secondary" onClick={() => void load()}>Try again</Button>}>
            {error}
          </Notice>
        )}
        {!data && !error && (
          <div className="space-y-6" aria-busy="true" aria-label="Loading energy values">
            <Skeleton className="h-16 w-full" />
            <Skeleton className="h-48 w-full" />
          </div>
        )}
        {data && r && rows.length === 0 && (
          <EmptyState title="No devices yet" description="Add a device first. Its energy use then shows up here on its own." />
        )}
        {data && r && rows.length > 0 && (
          <Section title="All devices together" description={RANGE_LABEL[per]} action={<SegmentedControl label="Period" value={per} onChange={setPer} options={PERIODS} />}>
            {counted ? (
              <div className={cn("space-y-8 pt-4 transition-opacity", stale && "opacity-50")} aria-busy={stale}>
                <Figures
                  items={[
                    {
                      label: "Now",
                      value: data.now.devices > 0 ? formatWatts(data.now.watts) : "—",
                      note:
                        data.now.devices > 0
                          ? `${data.now.devices} of ${data.now.of_devices} devices${data.now.estimated_watts > 0 ? `, ${formatWatts(data.now.estimated_watts)} estimated` : ""}`
                          : "No device tells it right now",
                    },
                    {
                      label: "Energy",
                      value: formatEnergy(r.total.wh),
                      note: r.estimated_wh > 0 ? `${formatEnergy(r.estimated_wh)} estimated` : "Measured",
                    },
                    { label: "Cost", value: r.cost_chf != null ? formatCost(r.cost_chf) : "—", note: r.cost_chf != null ? "At your price" : "No price set" },
                  ]}
                />
                <Outlook report={r} watts={data.now.devices ? data.now.watts : undefined} uncertainty={data.now.uncertainty_percent} />
                <EnergyChart report={r} />
              </div>
            ) : (
              <EmptyState
                title="No device tells its whole draw yet"
                description={data.tracking ? "Waiting for two consecutive readings from an online device." : "Enable Energy Tracking or connect a meter on a device."}
              />
            )}
          </Section>
        )}
      </div>
      {data && r && rows.length > 0 && (
        <>
          <Section title="By device">
            <ul>
              {rows.map(({ row, device }) => (
                <DeviceUse key={device.id} device={device} row={row} all={r.total.wh} />
              ))}
            </ul>
            {missing > 0 && counted && (
              <p className="mt-3 text-sm text-muted-foreground">
                {missing === 1 ? "One device is" : `${missing} devices are`} missing from the total, so the real use is higher.
              </p>
            )}
          </Section>
          {counted && (
            <Section title="What it was used for">
              <EnergyStates report={r} />
            </Section>
          )}
          <PriceSection tariffs={r.tariffs} onSaved={() => void load()} />
        </>
      )}
    </div>
  );
}
