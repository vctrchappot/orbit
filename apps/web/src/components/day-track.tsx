"use client";

import { useEffect, useId, useMemo, useRef, useState } from "react";
import type { Device, Gap, PlannedRun, Timeline } from "@compute-hub/api-client";
import { cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { gapLength, gapText } from "@/lib/gaps";
import { clock } from "@/lib/now";
import { formatShare, uptimeText } from "@/lib/uptime";

const HOUR = 3_600_000;
const PAST = 18 * HOUR;
const FUTURE = 6 * HOUR;
/** A device reports every few seconds; anything longer than this is a real pause. */
const FRESH = 3 * 60_000;

/** Loads the timeline, and again whenever a device comes or goes. */
export function useTimeline(devices: Device[]) {
  const [data, setData] = useState<Timeline | null>(null);
  const [failed, setFailed] = useState(false);
  const [now, setNow] = useState(() => Date.now());
  const statuses = devices.map((d) => `${d.id}:${d.status}`).join();

  useEffect(() => {
    let alive = true;
    const load = () => {
      setNow(Date.now());
      api
        .getTimeline()
        .then((t) => {
          if (!alive) return;
          setData(t);
          setFailed(false);
        })
        .catch(() => alive && setFailed(true));
    };
    load();
    const timer = window.setInterval(load, 60_000);
    return () => {
      alive = false;
      window.clearInterval(timer);
    };
  }, [statuses]);

  return { data, failed, now };
}

/** Position on the track in percent. Now sits at three quarters. */
function at(time: number, now: number): number {
  return Math.max(0, Math.min(100, ((time - (now - PAST)) / (PAST + FUTURE)) * 100));
}
const NOW = at(0, 0);

/** The track, and the uptime in percent on its right. */
const TRACK_COLUMNS = "grid grid-cols-[minmax(0,1fr)_3rem] items-center gap-x-3";

/** Every sixth hour of the local day, except where "Now" is written. */
export function DayAxis({ now, className }: { now: number; className?: string }) {
  const ticks = useMemo(() => {
    const d = new Date(now - PAST);
    d.setMinutes(0, 0, 0);
    const out: { x: number; label: string }[] = [];
    for (; d.getTime() < now + FUTURE; d.setHours(d.getHours() + 1)) {
      const x = at(d.getTime(), now);
      if (d.getHours() % 6 === 0 && x > 3 && x < 97 && Math.abs(x - NOW) > 9) out.push({ x, label: clock(d.toISOString(), d) });
    }
    return out;
  }, [now]);
  return (
    <div aria-hidden="true" className={cn(TRACK_COLUMNS, "h-5 text-xs text-muted-foreground tabular-nums", className)}>
      <div className="relative h-5">
        {ticks.map((t) => (
          <span key={t.x} className="absolute -translate-x-1/2" style={{ left: `${t.x}%` }}>
            {t.label}
          </span>
        ))}
        <span className="absolute -translate-x-1/2 font-medium text-foreground" style={{ left: `${NOW}%` }}>
          Now
        </span>
      </div>
      <span className="self-start text-right">Uptime</span>
    </div>
  );
}

/** One time without reports. Pointing at it says why; a click or tap keeps that open. */
function GapMark({ gap, name, now }: { gap: Gap; name: string; now: number }) {
  const [open, setOpen] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  const id = useId();
  const from = at(Date.parse(gap.from), now);
  const to = gap.to ? at(Date.parse(gap.to), now) : NOW;
  const middle = (from + to) / 2;
  const { title, detail } = gapText(gap);
  const time = gap.to ? `${clock(gap.from)} to ${clock(gap.to)}, ${gapLength(gap, now)}` : `Since ${clock(gap.from)}, ${gapLength(gap, now)}`;

  useEffect(() => {
    if (!open) return;
    const away = (e: PointerEvent) => !root.current?.contains(e.target as Node) && setOpen(false);
    const key = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    document.addEventListener("pointerdown", away);
    document.addEventListener("keydown", key);
    return () => {
      document.removeEventListener("pointerdown", away);
      document.removeEventListener("keydown", key);
    };
  }, [open]);

  return (
    <div ref={root} className="group/gap">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={id}
        aria-label={`${name}: ${title}. ${time}`}
        onClick={() => setOpen((v) => !v)}
        className="peer absolute -top-2 -bottom-3 z-20 min-w-6 -translate-x-1/2 cursor-pointer rounded-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        style={{ left: `${middle}%`, width: `${to - from}%` }}
      >
        <span
          className={cn(
            "absolute bottom-0.5 left-1/2 h-1 w-1 -translate-x-1/2 rounded-full transition-transform group-hover/gap:scale-150",
            gap.kind === "crash" ? "bg-destructive" : "bg-muted-foreground"
          )}
        />
      </button>
      <div
        id={id}
        className={cn(
          "pointer-events-none absolute bottom-full z-40 mb-2 w-max max-w-[min(17rem,100%)] rounded-md border border-border-strong bg-card px-3 py-2 text-left shadow-lg",
          open ? "block" : "hidden group-hover/gap:block peer-focus-visible:block"
        )}
        style={{ left: `${middle}%`, transform: `translateX(-${middle}%)` }}
      >
        <p className="text-sm font-medium text-foreground">{title}</p>
        {detail && <p className="text-sm break-words text-muted-foreground">{detail}</p>}
        <p className="mt-1 text-xs text-muted-foreground tabular-nums">{time}</p>
      </div>
    </div>
  );
}

/** When one device was online in the last 18 hours, and what is planned for the next 6. */
export function DayTrack({
  device,
  data,
  now,
  className,
}: {
  device: Device;
  data: Timeline | null;
  now: number;
  className?: string;
}) {
  const online = device.status === "online";
  const spans = (data?.online[device.id] ?? []).map((s) => ({ from: Date.parse(s.from), to: Date.parse(s.to) }));
  const last = spans[spans.length - 1];
  if (online && last && now - last.to < FRESH) last.to = now;
  const planned = (data?.planned ?? []).filter(
    (p: PlannedRun) => p.devices.some((d) => d.id === device.id) && Date.parse(p.at) <= now + FUTURE
  );
  const uptime = data?.uptime?.[device.id];
  const label = data
    ? `${uptime ? `Uptime ${formatShare(uptime)} in the last 18 hours: ${uptimeText(uptime, Date.parse(data.from))}` : "No uptime for the last 18 hours"}${
        planned.length ? `. Planned: ${planned.map((p) => `${p.workflow_name} at ${clock(p.at)}`).join(", ")}` : ""
      }`
    : "Loading the last 18 hours";

  return (
    <div role="group" aria-label={label} className={cn(TRACK_COLUMNS, className)}>
      <div className="relative h-6">
        <span className="absolute top-1/2 left-0 h-0.5 -translate-y-1/2 bg-border" style={{ width: `${NOW}%` }} />
        {spans.map((s, i) => {
          const x = at(s.from, now);
          return (
            <span
              key={s.from}
              title={`${clock(new Date(s.from).toISOString())} to ${online && i === spans.length - 1 ? "now" : clock(new Date(s.to).toISOString())}`}
              className={cn(
                "absolute top-1/2 z-10 h-3.5 min-w-1 origin-left -translate-y-1/2 rounded-[3px] transition-[width] duration-500 motion-safe:animate-grow-in",
                online ? "bg-accent" : "bg-track-past"
              )}
              style={{ left: `${x}%`, width: `${at(s.to, now) - x}%` }}
            />
          );
        })}
        {(data?.gaps?.[device.id] ?? []).map((g) => (
          <GapMark key={g.from} gap={g} name={device.name} now={now} />
        ))}
        <span className="absolute -top-2 -bottom-2 w-px bg-border-strong" style={{ left: `${NOW}%` }} />
        {planned.map((p) => (
          <span
            key={p.workflow_id}
            title={`${p.workflow_name}, ${clock(p.at)}`}
            className="absolute top-1/2 z-10 h-3.5 w-3.5 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-muted-foreground bg-background"
            style={{ left: `${at(Date.parse(p.at), now)}%` }}
          />
        ))}
      </div>
      <span
        title={uptime && data ? `Last 18 hours: ${uptimeText(uptime, Date.parse(data.from))}` : undefined}
        className={cn("relative z-20 text-right text-sm tabular-nums", online ? "text-foreground" : "text-muted-foreground")}
      >
        {uptime ? formatShare(uptime) : data ? "—" : ""}
      </span>
    </div>
  );
}
