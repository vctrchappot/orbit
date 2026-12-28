"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import { formatBytes, formatRelativeTime, type Device, type Gpu, type HistoryRange, type MetricHistoryResponse } from "@compute-hub/api-client";
import { Meter, Row, Section, SegmentedControl, Skeleton, Sparkline, cn, type SparkPoint } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { ROW_COLUMNS, diskPercent, memPercent } from "@/lib/device";
import { KIND_LABEL, formatWatts, whyUnknown } from "@/lib/energy";
import { primaryGpu } from "@/lib/services";
import { formatShare, uptimeText } from "@/lib/uptime";

export const RANGES: { value: HistoryRange; label: string }[] = [
  { value: "1h", label: "1h" },
  { value: "6h", label: "6h" },
  { value: "24h", label: "24h" },
  { value: "7d", label: "7d" },
];

export function timeFormatter(range: HistoryRange) {
  return (d: Date) =>
    range === "7d"
      ? d.toLocaleString([], { weekday: "short", hour: "2-digit", minute: "2-digit" })
      : d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}

/** One measured thing: what it is now on the left and right, how it got there in between. */
export function LoadRow({
  label,
  sub,
  value,
  peak,
  children,
}: {
  label: string;
  sub?: string;
  value: string;
  peak?: string;
  children?: React.ReactNode;
}) {
  return (
    <div className={cn("grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-2 border-b border-border py-3", ROW_COLUMNS)}>
      <div className="min-w-0">
        <h3 className="text-base font-semibold text-foreground">{label}</h3>
        {sub && (
          <p className="truncate text-sm text-muted-foreground" title={sub}>
            {sub}
          </p>
        )}
      </div>
      <div className="min-w-0 max-md:order-last max-md:col-span-2">{children}</div>
      <div className="text-right tabular-nums">
        <p className="text-base font-semibold text-foreground">{value}</p>
        {peak && <p className="text-sm text-muted-foreground">{peak}</p>}
      </div>
    </div>
  );
}

/** When the device was online in the chosen range. */
function OnlineBar({ data, live, range }: { data: MetricHistoryResponse; live: boolean; range: HistoryRange }) {
  const from = Date.parse(data.from);
  const span = Date.parse(data.to) - from;
  const x = (iso: string) => Math.max(0, Math.min(100, ((Date.parse(iso) - from) / span) * 100));
  const at = timeFormatter(range);
  return (
    <div className="relative h-6" aria-hidden="true">
      <span className="absolute top-1/2 h-0.5 w-full -translate-y-1/2 bg-border" />
      {data.online.map((s) => (
        <span
          key={s.from}
          title={`${at(new Date(s.from))} to ${at(new Date(s.to))}`}
          className={cn("absolute top-1/2 h-3.5 min-w-0.5 -translate-y-1/2 rounded-[3px]", live ? "bg-accent" : "bg-track-past")}
          style={{ left: `${x(s.from)}%`, width: `${x(s.to) - x(s.from)}%` }}
        />
      ))}
    </div>
  );
}

const pct = (v: number) => `${v.toFixed(0)}%`;

/** What the device reports now, with its history over a chosen range. Gaps = no data. */
export function DeviceLoad({ device, refreshKey }: { device: Device; refreshKey?: unknown }) {
  const [range, setRange] = useState<HistoryRange>(device.status === "online" ? "1h" : "24h");
  const [data, setData] = useState<MetricHistoryResponse | null>(null);
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    try {
      setData(await api.getMetricHistory(device.id, range));
      setError("");
    } catch {
      setError("History is unavailable right now.");
    }
  }, [device.id, range]);

  useEffect(() => {
    setData(null);
    void load();
  }, [load]);

  // Refresh at most once a minute while the page is open, plus on device updates.
  useEffect(() => {
    const t = window.setInterval(() => document.visibilityState === "visible" && void load(), 60_000);
    return () => window.clearInterval(t);
  }, [load]);
  useEffect(() => {
    if (refreshKey !== undefined && range === "1h") void load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refreshKey]);

  const series = useMemo(() => {
    if (!data) return null;
    const pts = data.points;
    const pick = (f: (p: (typeof pts)[number]) => number | undefined) =>
      pts.flatMap((p) => {
        const v = f(p);
        return v == null ? [] : [{ t: p.t, v }];
      });
    const maxOf = (f: (p: (typeof pts)[number]) => number | undefined) => {
      const vs = pts.map(f).filter((v): v is number => v != null);
      return vs.length ? Math.max(...vs) : null;
    };
    const memPct = (p: (typeof pts)[number]) =>
      p.memory_used_avg != null && p.memory_total ? (p.memory_used_avg / p.memory_total) * 100 : undefined;
    return {
      cpu: pick((p) => p.cpu_avg),
      cpuPeak: maxOf((p) => p.cpu_max),
      mem: pick(memPct),
      memPeak: maxOf(memPct),
      gpu: pick((p) => p.gpu_avg),
      gpuPeak: maxOf((p) => p.gpu_max),
      battery: pick((p) => p.battery_avg),
      power: pick((p) => p.power_avg),
      powerPeak: maxOf((p) => p.power_max),
      domain: [new Date(data.from).getTime(), new Date(data.to).getTime()] as [number, number],
      // A bucket boundary may fall between heartbeats; only call it a gap past ~2.5 buckets.
      gapMs: Math.max(data.bucket_seconds * 2500, 90_000),
    };
  }, [data]);

  const m = device.metrics;
  const live = device.status === "online";
  const memPct = memPercent(device);
  const diskPct = diskPercent(device);
  const gpus = m?.gpus ?? [];
  const gpu = primaryGpu(device);
  const chart = (label: string, points: SparkPoint[] | undefined, format = pct, max: number | undefined = 100) =>
    !series ? (
      error ? null : <Skeleton className="h-12" />
    ) : (
      <Sparkline
        points={points ?? []}
        format={format}
        max={max}
        height={48}
        label={`${label} over ${range}`}
        domain={series.domain}
        maxGapMs={series.gapMs}
        formatTime={timeFormatter(range)}
        emptyLabel={live ? "Collecting history…" : "Nothing measured in this range"}
      />
    );
  const peak = (v: number | null | undefined) => (v != null ? `peak ${pct(v)}` : undefined);

  // One sentence beats rows of dashes when a device was off all along.
  const empty = m?.cpu_usage_percent == null && memPct == null && diskPct == null && series !== null && !series.cpu.length && !series.mem.length;

  return (
    <Section
      title="Load"
      description={
        error || (!live && m ? `Last reported ${formatRelativeTime(device.last_metrics_at ?? device.last_seen_at)}` : undefined)
      }
      action={<SegmentedControl label="Time range" value={range} onChange={setRange} options={RANGES} />}
    >
      {data?.uptime && (
        <LoadRow label="Uptime" sub={uptimeText(data.uptime, Date.parse(data.from))} value={formatShare(data.uptime)}>
          <OnlineBar data={data} live={live} range={range} />
        </LoadRow>
      )}
      {empty ? (
        <p className="py-3 text-sm text-muted-foreground">Nothing measured in this range.</p>
      ) : (
        <>
          <LoadRow
            label="CPU"
            sub={[
              (device.cpu_cores ?? m?.cpu_cores) ? `${device.cpu_cores ?? m?.cpu_cores} cores` : "",
              m?.load_avg_1 != null ? `load ${m.load_avg_1.toFixed(1)}` : "",
            ]
              .filter(Boolean)
              .join(", ")}
            value={m?.cpu_usage_percent != null ? pct(m.cpu_usage_percent) : "—"}
            peak={peak(series?.cpuPeak)}
          >
            {chart("CPU", series?.cpu)}
          </LoadRow>
          <LoadRow
            label="Memory"
            sub={m?.memory_used_bytes && m.memory_total_bytes ? `${formatBytes(m.memory_used_bytes)} of ${formatBytes(m.memory_total_bytes)}` : undefined}
            value={memPct != null ? pct(memPct) : "—"}
            peak={peak(series?.memPeak)}
          >
            {chart("Memory", series?.mem)}
          </LoadRow>
          {gpu && (
            <LoadRow
              label="GPU"
              sub={gpus.length > 1 ? `Busiest of ${gpus.length}` : gpuFacts(gpu)}
              value={gpu.utilization_percent != null ? pct(gpu.utilization_percent) : "—"}
              peak={peak(series?.gpuPeak)}
            >
              {gpu.utilization_percent != null ? (
                chart("GPU", series?.gpu)
              ) : (
                <p className="text-sm text-muted-foreground">This adapter does not report its load.</p>
              )}
            </LoadRow>
          )}
          {gpus.length > 1 &&
            gpus.map((g, i) => (
              <Row
                key={`${g.name}-${i}`}
                title={g.name}
                description={gpuFacts(g)}
                action={<span className="text-sm tabular-nums text-foreground">{g.utilization_percent != null ? pct(g.utilization_percent) : "No load reported"}</span>}
              />
            ))}
          {(m?.power || Boolean(series?.power.length)) && (
            <LoadRow
              label="Power"
              sub={m?.power?.kind ? KIND_LABEL[m.power.kind] : "Not available"}
              value={m?.power?.watts != null ? formatWatts(m.power.watts) : "—"}
              peak={series?.powerPeak != null ? `peak ${formatWatts(series.powerPeak)}` : undefined}
            >
              {series?.power.length || m?.power?.watts != null ? (
                chart("Power", series?.power, formatWatts, Math.max(1, (series?.powerPeak ?? 0) * 1.1))
              ) : (
                <p className="text-sm text-muted-foreground">{whyUnknown(m?.power)}</p>
              )}
            </LoadRow>
          )}
          <LoadRow
            label="Disk"
            sub={m?.disk_total_bytes ? `${formatBytes(m.disk_total_bytes - (m.disk_used_bytes ?? 0))} free of ${formatBytes(m.disk_total_bytes)}` : undefined}
            value={diskPct != null ? pct(diskPct) : "—"}
          >
            <Meter percent={diskPct} label="Disk usage" />
          </LoadRow>
          {m?.battery_percent != null && (
            <LoadRow
              label="Battery"
              sub={m.battery_charging ? "Charging" : m.on_ac_power ? "Plugged in" : "On battery"}
              value={pct(m.battery_percent)}
            >
              {chart("Battery", series?.battery)}
            </LoadRow>
          )}
        </>
      )}
    </Section>
  );
}

function gpuFacts(g: Gpu): string {
  return [
    g.memory_used_bytes != null
      ? `${formatBytes(g.memory_used_bytes)}${g.memory_total_bytes ? ` of ${formatBytes(g.memory_total_bytes)}` : " in use"}`
      : "",
    g.temperature_c != null ? `${g.temperature_c.toFixed(0)}°C` : "",
    g.power_watts != null ? `${g.power_watts.toFixed(0)} W` : "",
  ]
    .filter(Boolean)
    .join(", ");
}
