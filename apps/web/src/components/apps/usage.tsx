"use client";

import React, { useCallback, useEffect, useState } from "react";
import { formatBytes, type HistoryRange, type Workload, type WorkloadUsageHistory, type WorkloadUsagePoint } from "@compute-hub/api-client";
import { Section, SegmentedControl, Skeleton, Sparkline } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { LoadRow, RANGES, timeFormatter } from "@/components/telemetry-ui";

const cores = (percent: number) => (percent < 10 ? `${percent.toFixed(1)}%` : `${percent.toFixed(0)}%`);
const rate = (bytes: number) => `${formatBytes(bytes)}/s`;
const MB = 1024 * 1024;

function sum(values: (number | undefined)[]): number | undefined {
  const known = values.filter((v): v is number => v !== undefined);
  return known.length > 0 ? known.reduce((a, b) => a + b, 0) : undefined;
}

/** What an app uses now and used before, against what it may use. */
export function AppUsage({ deviceId, app }: { deviceId: string; app: Workload }) {
  const [range, setRange] = useState<HistoryRange>("1h");
  const [data, setData] = useState<WorkloadUsageHistory | null>(null);
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    try {
      setData(await api.getWorkloadUsage(deviceId, app.id, range));
      setError("");
    } catch {
      setError("History is unavailable right now.");
    }
  }, [deviceId, app.id, range]);
  useEffect(() => {
    setData(null);
    void load();
    const t = window.setInterval(() => document.visibilityState === "visible" && void load(), 60_000);
    return () => window.clearInterval(t);
  }, [load]);

  const now = app.usage ?? [];
  const points = data?.points ?? [];
  if (now.length === 0 && data && points.length === 0) return null;

  const cpu = sum(now.map((u) => u.cpu_percent));
  const memory = now.length > 0 ? sum(now.map((u) => u.memory_bytes)) : undefined;
  const network = sum(now.map((u) => u.network_rate));
  const cpuLimit = app.containers.reduce((n, c) => n + c.cpus, 0) * 100;
  const memoryLimit = app.memory_mb * MB;
  const top = (f: (p: WorkloadUsagePoint) => number) => (points.length > 0 ? Math.max(...points.map(f)) : 0);

  const chart = (label: string, f: (p: WorkloadUsagePoint) => number, format: (v: number) => string, max: number) =>
    !data ? (
      error ? null : (
        <Skeleton className="h-12" />
      )
    ) : (
      <Sparkline
        points={points.map((p) => ({ t: p.t, v: f(p) }))}
        format={format}
        max={max}
        height={48}
        label={`${label} over ${range}`}
        domain={[Date.parse(data.from), Date.parse(data.to)]}
        maxGapMs={Math.max(data.bucket_seconds * 2500, 150_000)}
        formatTime={timeFormatter(range)}
        emptyLabel={now.length > 0 ? "Collecting history…" : "Nothing measured in this range"}
      />
    );
  const peak = (text: string) => (points.length > 0 ? `peak ${text}` : undefined);
  const restarted = now.filter((u) => u.restarts > 0);

  return (
    <Section title="Usage" description={error || undefined} action={<SegmentedControl label="Time range" value={range} onChange={setRange} options={RANGES} />}>
      <LoadRow
        label="Processor"
        sub={`100% is one core, limit ${cpuLimit.toFixed(0)}%`}
        value={cpu !== undefined ? cores(cpu) : "—"}
        peak={peak(cores(top((p) => p.cpu_max)))}
      >
        {chart("Processor", (p) => p.cpu_avg, cores, Math.max(10, top((p) => p.cpu_avg) * 1.1))}
      </LoadRow>
      <LoadRow label="Memory" sub={`Limit ${formatBytes(memoryLimit)}`} value={memory !== undefined ? formatBytes(memory) : "—"} peak={peak(formatBytes(top((p) => p.memory_max)))}>
        {chart("Memory", (p) => p.memory_avg, formatBytes, memoryLimit)}
      </LoadRow>
      <LoadRow
        label="Network"
        sub="In and out together"
        value={network !== undefined ? rate(network) : "—"}
      >
        {chart("Network", (p) => p.network_avg, rate, Math.max(1024, top((p) => p.network_avg) * 1.1))}
      </LoadRow>
      {now.length > 1 && (
        <ul>
          {now.map((u) => (
            <li key={u.container} className="flex flex-wrap items-baseline justify-between gap-x-4 border-b border-border py-2.5 text-sm">
              <span className="text-foreground">{u.container}</span>
              <span className="text-muted-foreground tabular-nums">
                {u.cpu_percent !== undefined && `${cores(u.cpu_percent)}, `}
                {formatBytes(u.memory_bytes)} of {formatBytes((app.containers.find((c) => c.name === u.container)?.memory_mb ?? 0) * MB)}
              </span>
            </li>
          ))}
        </ul>
      )}
      {restarted.length > 0 && (
        <p className="max-w-prose pt-3 text-sm text-warning">
          Ended by itself and was started again: {restarted.map((u) => `${now.length > 1 ? `${u.container} ` : ""}${u.restarts === 1 ? "once" : `${u.restarts} times`}`).join(", ")}. The log may say why.
        </p>
      )}
    </Section>
  );
}
