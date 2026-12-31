"use client";

import React, { useCallback, useEffect, useState } from "react";
import type { EnergyPeriod, EnergyReport } from "@compute-hub/api-client";
import { BarChart, Meter } from "@compute-hub/ui";
import { project30Days, today, KIND_LABEL, STATE_LABEL, STATE_ORDER, bucketValue, energyAxis, energyBars, formatCost, formatEnergy, formatHours, formatWatts } from "@/lib/energy";
import { errorText } from "@/lib/use-automations";

/** Loads a report for the chosen period and again every minute while someone looks at it. */
export function useEnergy<T>(fetcher: (per: EnergyPeriod) => Promise<T>, per: EnergyPeriod) {
  const [answer, setAnswer] = useState<{ per: EnergyPeriod; data: T } | null>(null);
  const [error, setError] = useState("");
  const latest = React.useRef({ fetcher, per });
  latest.current = { fetcher, per };
  const load = useCallback(async () => {
    const asked = latest.current.per;
    try {
      const data = await latest.current.fetcher(asked);
      if (asked !== latest.current.per) return; // a slower answer to an earlier choice
      setAnswer({ per: asked, data });
      setError("");
    } catch (err) {
      setError(errorText(err, "The energy values could not be loaded"));
    }
  }, []);
  useEffect(() => {
    void load();
    const t = window.setInterval(() => document.visibilityState === "visible" && void load(), 60_000);
    return () => window.clearInterval(t);
  }, [load, per]);
  return { data: answer?.data ?? null, stale: answer !== null && answer.per !== per, error, load };
}

/** Figures side by side: a small name above each value. */
export function Figures({ items }: { items: { label: string; value: React.ReactNode; note?: React.ReactNode }[] }) {
  return (
    <dl className="grid grid-cols-2 gap-x-6 gap-y-4 sm:grid-cols-[repeat(auto-fit,minmax(8rem,1fr))]">
      {items.map((i) => (
        <div key={i.label} className="min-w-0">
          <dt className="text-sm text-muted-foreground">{i.label}</dt>
          <dd className="text-xl font-semibold text-foreground tabular-nums">{i.value}</dd>
          {i.note && <dd className="text-sm text-muted-foreground">{i.note}</dd>}
        </div>
      ))}
    </dl>
  );
}

const TH = "py-2 pr-4 text-left font-normal text-muted-foreground last:pr-0";
const TD = "border-t border-border py-2 pr-4 whitespace-nowrap text-foreground tabular-nums last:pr-0";
const RIGHT = " text-right";

export function EnergyChart({ report: r }: { report: EnergyReport }) {
  const bars = energyBars(r);
  const axis = energyAxis(Math.max(...bars.map((b) => b.value)));
  const soft = bars.some((b) => (b.soft ?? 0) > 0);
  const firm = bars.some((b) => b.value > (b.soft ?? 0));
  const cost = r.cost_chf != null && r.basis === "total";
  return (
    <div>
      {(soft || r.basis === "parts") && (
        <p className="mb-6 flex flex-wrap gap-x-4 gap-y-1 text-sm text-muted-foreground">
          {firm && (
            <span className="inline-flex items-center gap-1.5">
              <span aria-hidden className="h-2.5 w-2.5 rounded-[2px] bg-accent" /> {r.basis === "parts" ? "Processor and graphics only" : "Measured"}
            </span>
          )}
          {soft && (
            <span className="inline-flex items-center gap-1.5">
              <span aria-hidden className="h-2.5 w-2.5 rounded-[2px] bg-track-past" /> Estimated
            </span>
          )}
        </p>
      )}
      <BarChart points={bars} format={axis} label="Energy per period" className="pt-2" />
      <details className="group mt-3 text-sm">
        <summary className="w-fit cursor-pointer rounded-sm text-muted-foreground hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none">
          Show as a table
        </summary>
        <div className="mt-2 max-h-80 overflow-auto">
          <table className="w-full">
            <thead>
              <tr>
                <th className={TH}>Period</th>
                <th className={TH}>Source and uncertainty</th>
                {r.basis === "total" && <th className={TH + RIGHT}>Device hours covered</th>}
                <th className={TH + RIGHT}>Energy</th>
                {soft && <th className={TH + RIGHT}>Estimated</th>}
                {cost && <th className={TH + RIGHT}>Cost</th>}
              </tr>
            </thead>
            <tbody>
              {r.buckets
                .map((b, i) => (
                  <tr key={b.start}>
                    <td className={TD + " first-letter:uppercase"}>{bars[i].label}</td>
                    <td className={TD}>{b.sources?.map((k) => KIND_LABEL[k]).join(", ") || "—"}{b.uncertainty_percent ? ` · ±${b.uncertainty_percent}%` : ""}</td>
                    {r.basis === "total" && <td className={TD + RIGHT}>{b.seconds > 0 ? formatHours(b.seconds) : "—"}</td>}
                    <td className={TD + RIGHT}>{bars[i].missing ? <span className="text-muted-foreground">No values</span> : formatEnergy(bucketValue(r, b))}</td>
                    {soft && <td className={TD + RIGHT}>{b.estimated_wh > 0 ? formatEnergy(b.estimated_wh) : "—"}</td>}
                    {cost && <td className={TD + RIGHT}>{b.cost_chf != null && !bars[i].missing ? formatCost(b.cost_chf) : "—"}</td>}
                  </tr>
                ))
                .reverse()}
            </tbody>
          </table>
        </div>
      </details>
    </div>
  );
}

/** What the energy went into: idling, load, jobs, standby. */
export function EnergyStates({ report: r }: { report: EnergyReport }) {
  const all = STATE_ORDER.flatMap((s) => (r.states[s] ? [{ state: s, use: r.states[s] }] : []));
  const sum = all.reduce((n, x) => n + x.use.wh, 0);
  return (
    <ul>
      {all.map(({ state, use }) => (
        <li key={state} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-6 gap-y-2 border-b border-border py-3 sm:grid-cols-[11rem_minmax(0,1fr)_9rem]">
          <div className="min-w-0">
            <p className="text-sm font-medium text-foreground">{STATE_LABEL[state]}</p>
            <p className="text-sm text-muted-foreground tabular-nums">
              {use.avg_watts != null && `${formatWatts(use.avg_watts)} on average`}
            </p>
          </div>
          <div className="max-sm:order-last max-sm:col-span-2">
            <Meter neutral percent={sum > 0 ? (use.wh / sum) * 100 : 0} label={`${STATE_LABEL[state]}, share of the energy`} />
          </div>
          <div className="text-right text-sm tabular-nums">
            <p className="font-medium text-foreground">{formatEnergy(use.wh)}</p>
            <p className="text-muted-foreground">in {formatHours(use.seconds)}</p>
          </div>
        </li>
      ))}
    </ul>
  );
}

export function Outlook({ report, watts, uncertainty }: { report: EnergyReport; watts?: number; uncertainty?: number }) {
  const current = report.buckets.at(-1);
  const projected = watts == null ? undefined : project30Days(watts, report.tariffs, today(new Date(report.to)));
  const period = report.per === "day" ? "Today" : report.per === "month" ? "This month" : undefined;
  const amount = (wh: number, cost?: number) => `${(wh / 1000).toFixed(3)} kWh${cost != null ? " · " + formatCost(cost) : ""}`;
  return (
    <div className="space-y-2 border-t border-border pt-4 text-sm text-muted-foreground tabular-nums">
      {period && current && <p>{period} · {current.seconds ? amount(current.wh, current.cost_chf) : "No coverage"}</p>}
      {projected && <p>At current draw for 30 days · {amount(projected.wh, projected.cost)}{uncertainty ? ` · roughly ±${uncertainty}% now` : ""}</p>}
      {report.total.uncertainty_percent && <p>Largest reported uncertainty in this period · ±{report.total.uncertainty_percent}%. These are rough allowances for the source. Gaps and future load changes are excluded.</p>}
    </div>
  );
}
