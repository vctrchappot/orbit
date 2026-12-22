"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import { CircuitBoard as GpuIcon, Cpu, MemoryStick, Thermometer, Zap } from "lucide-react";
import { formatBytes, type Device, type Gpu, type HistoryRange, type MetricHistoryResponse } from "@compute-hub/api-client";
import { Badge, Card, CardBody, CardHeader, Meter, SegmentedControl, Skeleton, Sparkline, type SparkPoint } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { GPU_SOURCE_TEXT, gpuMemPercent, gpuVendorLabel } from "@/lib/services";

const RANGES: { value: HistoryRange; label: string }[] = [
  { value: "1h", label: "1h" },
  { value: "6h", label: "6h" },
  { value: "24h", label: "24h" },
  { value: "7d", label: "7d" },
];

function timeFormatter(range: HistoryRange) {
  return (d: Date) =>
    range === "7d"
      ? d.toLocaleString([], { weekday: "short", hour: "2-digit", minute: "2-digit" })
      : d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}

function Trend({
  label,
  icon,
  points,
  peak,
  format,
  max,
  domain,
  gapMs,
  range,
}: {
  label: string;
  icon: React.ReactNode;
  points: SparkPoint[];
  peak: number | null;
  format: (v: number) => string;
  max?: number;
  domain: [number, number];
  gapMs: number;
  range: HistoryRange;
}) {
  const latest = points.length ? points[points.length - 1].v : null;
  return (
    <div className="min-w-0 space-y-2">
      <div className="flex items-baseline justify-between gap-2 text-xs">
        <span className="flex items-center gap-1.5 text-muted-foreground [&_svg]:h-3.5 [&_svg]:w-3.5">
          {icon}
          {label}
        </span>
        <span className="truncate tabular-nums text-subtle-foreground">
          {latest != null && <span className="font-medium text-foreground">{format(latest)}</span>}
          {peak != null && <span> · peak {format(peak)}</span>}
        </span>
      </div>
      <Sparkline
        points={points}
        format={format}
        max={max}
        height={64}
        label={`${label} over ${range}`}
        domain={domain}
        maxGapMs={gapMs}
        formatTime={timeFormatter(range)}
        emptyLabel={`No ${label.toLowerCase()} samples in this range`}
      />
    </div>
  );
}

/** Downsampled CPU / memory / GPU history with a range picker. Gaps = no data. */
export function MetricHistoryCard({ device, refreshKey }: { device: Device; refreshKey?: unknown }) {
  const [range, setRange] = useState<HistoryRange>("1h");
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
      temp: pick((p) => p.gpu_temperature_max),
      tempPeak: maxOf((p) => p.gpu_temperature_max),
      domain: [new Date(data.from).getTime(), new Date(data.to).getTime()] as [number, number],
      // A bucket boundary may fall between heartbeats; only call it a gap past ~2.5 buckets.
      gapMs: Math.max(data.bucket_seconds * 2500, 90_000),
      samples: pts.reduce((n, p) => n + p.samples, 0),
      firstAt: pts.length ? new Date(pts[0].t) : null,
    };
  }, [data]);

  const hasGpu = (device.metrics?.gpus?.length ?? 0) > 0 || (series?.gpu.length ?? 0) > 0;
  const hasTemp = (series?.temp.length ?? 0) > 0;

  return (
    <Card>
      <CardHeader
        title="Trends"
        description={
          data && series
            ? [
                `${series.samples} samples`,
                `averaged per ${data.bucket_seconds >= 60 ? `${Math.round(data.bucket_seconds / 60)} min` : `${data.bucket_seconds}s`}`,
                series.firstAt && series.firstAt.getTime() - series.domain[0] > data.bucket_seconds * 2000
                  ? `data since ${timeFormatter(range)(series.firstAt)}`
                  : null,
                `kept ${Math.round(data.retention_hours / 24)} days`,
              ]
                .filter(Boolean)
                .join(" · ")
            : "Averaged history from agent heartbeats"
        }
        action={<SegmentedControl label="History range" value={range} onChange={setRange} options={RANGES} />}
      />
      <CardBody>
        {error ? (
          <p className="py-6 text-center text-xs text-muted-foreground">{error}</p>
        ) : !series ? (
          <div className="grid grid-cols-1 gap-5 md:grid-cols-2">
            <Skeleton className="h-20" />
            <Skeleton className="h-20" />
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-x-6 gap-y-5 md:grid-cols-2">
            <Trend label="CPU" icon={<Cpu />} points={series.cpu} peak={series.cpuPeak} format={(v) => `${v.toFixed(0)}%`} max={100} domain={series.domain} gapMs={series.gapMs} range={range} />
            <Trend label="Memory" icon={<MemoryStick />} points={series.mem} peak={series.memPeak} format={(v) => `${v.toFixed(0)}%`} max={100} domain={series.domain} gapMs={series.gapMs} range={range} />
            {hasGpu && (
              <Trend label="GPU" icon={<GpuIcon />} points={series.gpu} peak={series.gpuPeak} format={(v) => `${v.toFixed(0)}%`} max={100} domain={series.domain} gapMs={series.gapMs} range={range} />
            )}
            {hasTemp && (
              <Trend label="GPU temperature" icon={<Thermometer />} points={series.temp} peak={series.tempPeak} format={(v) => `${v.toFixed(0)}°C`} max={Math.max(100, (series.tempPeak ?? 0) + 5)} domain={series.domain} gapMs={series.gapMs} range={range} />
            )}
          </div>
        )}
      </CardBody>
    </Card>
  );
}

function GpuRow({ g }: { g: Gpu }) {
  const memPct = gpuMemPercent(g);
  const facts = [
    g.core_count ? `${g.core_count} GPU cores` : null,
    g.temperature_c != null ? `${g.temperature_c.toFixed(0)}°C` : null,
    g.power_watts != null ? `${g.power_watts.toFixed(0)} W` : null,
  ].filter(Boolean);
  return (
    <li className="space-y-2.5 py-3 first:pt-0 last:pb-0">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <p className="truncate text-[13px] font-medium text-foreground">{g.name}</p>
          <p className="text-[11px] text-muted-foreground">
            {gpuVendorLabel(g.vendor)}
            {facts.length > 0 && ` · ${facts.join(" · ")}`}
          </p>
        </div>
        {g.utilization_percent != null ? (
          <span className="shrink-0 text-sm font-semibold tabular-nums text-foreground">{g.utilization_percent.toFixed(0)}%</span>
        ) : (
          <Badge tone="neutral" className="shrink-0" title="This platform doesn't expose live load for this adapter without extra drivers">
            Load n/a
          </Badge>
        )}
      </div>
      {g.utilization_percent != null && <Meter percent={g.utilization_percent} label={`${g.name} load`} />}
      <dl className="flex flex-wrap justify-between gap-x-4 gap-y-1 text-[11px]">
        <div className="flex gap-1.5">
          <dt className="text-subtle-foreground">{g.memory_shared ? "Unified memory in use" : "VRAM"}</dt>
          <dd className="tabular-nums text-foreground">
            {g.memory_used_bytes != null ? formatBytes(g.memory_used_bytes) : "—"}
            {g.memory_total_bytes ? ` / ${formatBytes(g.memory_total_bytes)}` : ""}
            {memPct != null ? ` · ${memPct.toFixed(0)}%` : ""}
          </dd>
        </div>
        <div className="text-subtle-foreground">via {GPU_SOURCE_TEXT[g.source] ?? g.source}</div>
      </dl>
    </li>
  );
}

export function GpuCard({ device }: { device: Device }) {
  const gpus = device.metrics?.gpus ?? [];
  if (gpus.length === 0) return null;
  return (
    <Card>
      <CardHeader title={gpus.length > 1 ? `GPUs (${gpus.length})` : "GPU"} icon={<GpuIcon />} action={gpus.some((g) => g.power_watts != null) ? <Zap className="h-3.5 w-3.5 text-subtle-foreground" /> : undefined} />
      <CardBody>
        <ul className="divide-y divide-border">
          {gpus.map((g, i) => (
            <GpuRow key={`${g.name}-${i}`} g={g} />
          ))}
        </ul>
      </CardBody>
    </Card>
  );
}
