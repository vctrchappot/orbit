"use client";

import React, { useState } from "react";
import Link from "next/link";
import type { Device, DeviceEnergy, EnergyPeriod, PowerPart } from "@compute-hub/api-client";
import { Button, EmptyState, Notice, Row, Section, SegmentedControl, Skeleton, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { KIND_LABEL, METER_LABEL, PERIODS, RANGE_LABEL, formatCost, formatEnergy, formatHours, formatWatts, timeZone, whyUnknown } from "@/lib/energy";
import { useApp } from "@/components/app-provider";
import { SourceModal } from "./source-modal";
import { EnergyChart, EnergyStates, Figures, Outlook, useEnergy } from "./report";

const LINK = "text-foreground underline decoration-border-strong underline-offset-4 hover:decoration-foreground";

function partName(p: PowerPart): string {
  if (p.component === "chip") return "Processor and graphics on one chip";
  return p.component === "cpu" ? "Processor" : "Graphics";
}

/** Says how the value comes about, and what it leaves out. */
function sourceText(device: Device, e: DeviceEnergy): string {
  const power = device.metrics?.power;
  if (!e.now && device.status !== "online") return "Offline. The history includes only intervals covered by readings.";
  if (e.now?.kind === "wall" && !e.meter_kind) return `Automatically matched by load changes · ${e.now.source}.`;
  if (e.meter_kind && e.now?.kind === "wall") return `${METER_LABEL[e.meter_kind]} at the socket. It counts everything plugged in there, also while the device is off.`;
  switch (power?.kind) {
    case "system":
      return e.now?.source === "battery" && e.now.uncertainty_percent === 20
        ? "Battery discharge adjusted for an assumed 90% charger efficiency. This is the equivalent mains draw."
        : power.source === "battery"
        ? "From the battery while it is discharging. On mains there is no value."
        : "A sensor behind the power supply. What the charger itself loses is not included.";
    case "estimate":
      if (power.source === "components") return "Measured components plus an estimate for the remaining hardware and power supply losses.";
      if (power.source === "hardware") return "Estimated from hardware and load. Component power readings are unavailable.";
      return `Calculated from the processor load between the two values you gave. ${whyUnknown(power)}`;
    case "parts":
      return `${whyUnknown(power)} Only its parts are known, so it does not count towards the total of all devices.`;
    default:
      return whyUnknown(power);
  }
}

export function DeviceEnergyPanel({ device: d }: { device: Device }) {
  const { may } = useApp();
  const [per, setPer] = useState<EnergyPeriod>("day");
  const [editing, setEditing] = useState(false);
  const { data, stale, error, load } = useEnergy((p) => api.getDeviceEnergy(d.id, p, timeZone()), per);

  if (!data) {
    return error ? (
      <Notice tone="danger" title="No energy values." action={<Button size="xs" variant="secondary" onClick={() => void load()}>Try again</Button>}>
        {error}
      </Notice>
    ) : (
      <div className="space-y-6" aria-busy="true" aria-label="Loading energy values">
        <Skeleton className="h-16 w-full" />
        <Skeleton className="h-48 w-full" />
      </div>
    );
  }

  const r = data.report;
  const use = r.basis === "total" ? r.total : r.parts;
  const power = d.status === "online" ? d.metrics?.power : undefined;
  const some = use.seconds > 0;
  const canEdit = data.settings !== undefined && may("manage", d.id);
  const estimated = r.estimated_wh > 0 && r.basis === "total";
  const covered = Math.min(1, use.seconds / Math.max(1, (new Date(r.to).getTime() - new Date(r.from).getTime()) / 1000));
  const setUp = (
    <Button variant="secondary" onClick={() => setEditing(true)}>
      {data.settings?.meter || data.settings?.idle_watts ? "Change" : "Add a smart plug or estimate"}
    </Button>
  );

  return (
    <>
      {data.meter_error && (
        <Notice tone="warning" title="The smart plug does not answer.">
          {data.meter_error}. Until it does, Orbit uses what the device itself reports.
        </Notice>
      )}
      <Section
        title="Energy"
        description={RANGE_LABEL[per]}
        action={<SegmentedControl label="Period" value={per} onChange={setPer} options={PERIODS} />}
      >
        {some ? (
          <div className={cn("space-y-8 pt-4 transition-opacity", stale && "opacity-50")} aria-busy={stale}>
            <Figures
              items={[
                { label: "Now", value: data.now ? formatWatts(data.now.watts) : "—", note: data.now ? KIND_LABEL[data.now.kind] : "No value right now" },
                {
                  label: "Energy",
                  value: formatEnergy(use.wh),
                  note: r.basis === "parts" ? "Processor and graphics only" : estimated ? (r.estimated_wh >= use.wh * 0.999 ? "Estimated" : `${formatEnergy(r.estimated_wh)} estimated`) : "Measured",
                },
                ...(r.basis === "total"
                  ? [
                      r.cost_chf != null
                        ? { label: "Cost", value: formatCost(r.cost_chf), note: "At your price" }
                        : { label: "Cost", value: "—", note: <Link href="/energy#price" className={LINK}>Set a price</Link> },
                    ]
                  : []),
                { label: "Average", value: use.avg_watts != null ? formatWatts(use.avg_watts) : "—" },
                { label: "Lowest", value: use.min_watts != null ? formatWatts(use.min_watts) : "—" },
                { label: "Highest", value: use.max_watts != null ? formatWatts(use.max_watts) : "—" },
              ]}
            />
            {r.basis === "total" && <Outlook report={r} watts={data.now?.kind === "parts" ? undefined : data.now?.watts} uncertainty={data.now?.uncertainty_percent} />}
            <EnergyChart report={r} />
            <p className="text-sm text-muted-foreground">
              There are values for {formatHours(use.seconds)}
              {covered < 0.95 ? `, ${Math.max(1, Math.round(covered * 100))}% of this time. The rest is unknown and not counted.` : "."}
              {r.basis === "total" && r.parts.seconds > 0 && ` For another ${formatHours(r.parts.seconds)} only the processor and graphics are known; they are not included.`}
            </p>
          </div>
        ) : (
          <EmptyState
            title="No values in this time"
            description={d.status !== "online" ? "Values appear once the device is online." : data.now || power?.kind ? "The first ones follow within a minute." : "Below you see why, and what helps."}
          />
        )}
      </Section>

      {some && (
        <Section title="What it was used for" description={r.basis === "parts" ? "Processor and graphics only" : undefined}>
          <EnergyStates report={r} />
          <p className="mt-3 text-sm text-muted-foreground">
            Idle means less than 10% load on processor and graphics. A job is a CI run or a workflow on this device.
            {!r.states.off && !data.meter_kind && " What it draws while off or asleep only a smart plug can tell."}
          </p>
        </Section>
      )}

      <Section title="Where the values come from">
        <Row
          title={data.now ? KIND_LABEL[data.now.kind] : power?.kind ? KIND_LABEL[power.kind] : d.status === "online" ? "Not available" : "The device is offline"}
          description={sourceText(d, data)}
          action={canEdit && <span className="max-sm:hidden">{setUp}</span>}
        />
        {data.now && <Row title={`${data.now.source || KIND_LABEL[data.now.kind]} · ${formatWatts(data.now.watts)}`} description={data.now.uncertainty_percent ? `Indicative uncertainty ±${data.now.uncertainty_percent}%` : undefined} />}
        {power?.inputs && <>
          <Row title="Available inputs" description={power.inputs.join(", ") || "No hardware details"} />
          <Row title="No current reading" description={[
            data.now?.kind !== "wall" && "matched socket or UPS",
            !power.inputs.includes("system sensor") && "system power",
            ...["CPU package", "GPU sensor", "CPU clock", "CPU TDP", "display state", "brightness"].filter((input) => !power.inputs?.includes(input))
          ].filter(Boolean).join(", ") || "All sources available"} />
        </>}
        {power?.parts?.map((p, i) => (
          <Row
            key={`${p.component}-${i}`}
            title={partName(p)}
            description={p.name || undefined}
            action={<span className="text-sm font-medium text-foreground tabular-nums">{formatWatts(p.watts)}</span>}
          />
        ))}
        {power?.cpu_locked && (
          <p className="border-b border-border py-3 text-sm text-muted-foreground">
            The processor measures its draw, but Linux shows it only to the administrator. Orbit does not change that.
          </p>
        )}
        {canEdit && <div className="pt-3 sm:hidden">{setUp}</div>}
      </Section>

      {editing && data.settings && (
        <SourceModal
          device={d}
          settings={data.settings}
          onClose={() => setEditing(false)}
          onSaved={() => {
            setEditing(false);
            void load();
          }}
        />
      )}
    </>
  );
}
