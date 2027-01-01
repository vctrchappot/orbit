"use client";

import * as React from "react";
import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

/* -------------------------------------------------------------------------- */
/* Buttons                                                                     */
/* -------------------------------------------------------------------------- */

export interface ButtonProps extends React.ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: "default" | "secondary" | "outline" | "ghost" | "destructive" | "danger-ghost";
  size?: "xs" | "sm" | "md" | "lg" | "icon" | "icon-sm";
  loading?: boolean;
}

export function buttonVariants({
  variant = "default",
  size = "md",
  className,
}: { variant?: ButtonProps["variant"]; size?: ButtonProps["size"]; className?: string } = {}) {
  return cn(
    "relative inline-flex select-none items-center justify-center gap-2 whitespace-nowrap rounded-lg font-medium transition-colors duration-150 outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background  disabled:pointer-events-none disabled:opacity-50 [&_svg]:shrink-0",
    variant === "default" &&
      "bg-primary text-primary-foreground hover:bg-primary/85",
    variant === "secondary" && "bg-secondary text-secondary-foreground hover:bg-border-strong/60",
    variant === "outline" &&
      "bg-secondary text-secondary-foreground hover:bg-border-strong/60",
    variant === "ghost" && "text-muted-foreground hover:bg-muted hover:text-foreground",
    variant === "destructive" &&
      "bg-destructive text-destructive-foreground hover:bg-destructive/90",
    variant === "danger-ghost" && "text-danger hover:bg-danger/10",
    size === "xs" && "h-7 px-2.5 text-xs max-sm:h-9",
    size === "sm" && "h-8 px-3 text-sm max-sm:h-10",
    size === "md" && "h-8 px-3 text-sm max-sm:h-10",
    size === "lg" && "h-10 px-4 text-sm",
    size === "icon" && "h-8 w-8 max-sm:h-10 max-sm:w-10",
    size === "icon-sm" && "h-8 w-8 max-sm:h-10 max-sm:w-10",
    className
  );
}

export const Button = React.forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { className, variant = "default", size = "md", type = "button", loading = false, disabled, children, ...props },
  ref
) {
  return (
    <button
      ref={ref}
      type={type}
      disabled={disabled || loading}
      aria-busy={loading || undefined}
      className={buttonVariants({ variant, size, className })}
      {...props}
    >
      {loading && (
        <span
          aria-hidden="true"
          className="h-3.5 w-3.5 animate-spin rounded-full border-2 border-current border-r-transparent"
        />
      )}
      {children}
    </button>
  );
});

/* -------------------------------------------------------------------------- */
/* Surfaces                                                                    */
/* -------------------------------------------------------------------------- */

/** A titled part of a page, set apart by space and a hairline instead of a box. */
export function Section({
  title,
  description,
  action,
  children,
  className,
}: {
  title: string;
  description?: React.ReactNode;
  action?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
}) {
  const id = React.useId();
  return (
    <section aria-labelledby={id} className={cn("min-w-0", className)}>
      <div className="flex min-h-8 flex-wrap items-center justify-between gap-x-4 gap-y-2 pb-2">
        <div className="min-w-0">
          <h2 id={id} className="text-base font-semibold text-foreground">
            {title}
          </h2>
          {description && <p className="text-sm text-muted-foreground">{description}</p>}
        </div>
        {action && <div className="flex max-w-full items-center gap-2">{action}</div>}
      </div>
      <div className="border-t border-border">{children}</div>
    </section>
  );
}

/** One line in a Section: what it is, a short explanation, and what can be done. */
export function Row({
  title,
  description,
  action,
  className,
}: {
  title: React.ReactNode;
  description?: React.ReactNode;
  action?: React.ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("flex items-center justify-between gap-4 border-b border-border py-3", className)}>
      <div className="min-w-0 flex-1">
        <div className="text-sm font-medium break-words text-foreground">{title}</div>
        {description && <div className="text-sm break-words text-muted-foreground">{description}</div>}
      </div>
      {action && <div className="flex shrink-0 flex-wrap items-center justify-end gap-2">{action}</div>}
    </div>
  );
}

/* -------------------------------------------------------------------------- */
/* Badges & status                                                             */
/* -------------------------------------------------------------------------- */

export type Tone = "neutral" | "success" | "warning" | "danger" | "info" | "demo" | "accent";

export function Badge({
  className,
  tone = "neutral",
  ...props
}: React.HTMLAttributes<HTMLSpanElement> & { tone?: Tone }) {
  return (
    <span
      className={cn(
        "inline-flex h-5 shrink-0 items-center gap-1.5 rounded-md px-1.5 text-xs leading-none font-medium whitespace-nowrap",
        tone === "neutral" && "bg-muted text-muted-foreground",
        tone === "success" && "bg-success/10 text-success",
        tone === "warning" && "bg-warning/10 text-warning",
        tone === "danger" && "bg-danger/10 text-danger",
        tone === "info" && "bg-muted text-info",
        tone === "accent" && "bg-accent/10 text-accent",
        tone === "demo" && "bg-muted text-muted-foreground",
        className
      )}
      {...props}
    />
  );
}

export type DeviceStatusValue = "online" | "offline" | "sleeping" | "waking" | "unknown";

const STATUS_META: Record<DeviceStatusValue, { label: string; tone: Tone; dot: string }> = {
  online: { label: "Online", tone: "success", dot: "bg-success" },
  waking: { label: "Waking", tone: "warning", dot: "bg-warning" },
  sleeping: { label: "Sleeping", tone: "info", dot: "bg-info" },
  offline: { label: "Offline", tone: "neutral", dot: "bg-subtle-foreground" },
  unknown: { label: "Never seen", tone: "neutral", dot: "bg-border-strong" },
};

export function statusLabel(status: DeviceStatusValue): string {
  return STATUS_META[status].label;
}

export function StatusDot({ status, className }: { status: DeviceStatusValue; className?: string }) {
  const meta = STATUS_META[status];
  const pulsing = status === "waking";
  return (
    <span className={cn("relative inline-flex h-2 w-2 shrink-0", className)} aria-hidden="true">
      {pulsing && (
        <span
          className={cn(
            "absolute inline-flex h-full w-full rounded-full opacity-50 motion-safe:animate-ping",
            meta.dot
          )}
          style={{ animationDuration: "1.2s" }}
        />
      )}
      <span className={cn("relative inline-flex h-2 w-2 rounded-full", meta.dot)} />
    </span>
  );
}

export function StatusBadge({ status, className }: { status: DeviceStatusValue; className?: string }) {
  const meta = STATUS_META[status];
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center gap-1.5 text-xs whitespace-nowrap",
        meta.tone === "neutral" ? "text-muted-foreground" : "text-foreground",
        className
      )}
    >
      <StatusDot status={status} />
      {meta.label}
    </span>
  );
}

/* -------------------------------------------------------------------------- */
/* Data display                                                                */
/* -------------------------------------------------------------------------- */

/** Severity colour for a utilisation meter: accent, then warning, then danger. */
export function meterTone(percent: number | null | undefined): "accent" | "warning" | "danger" | "none" {
  if (percent == null || !Number.isFinite(percent)) return "none";
  if (percent >= 90) return "danger";
  if (percent >= 75) return "warning";
  return "accent";
}

/** `neutral` is for a share of something, where a lot is no reason to worry. */
export function Meter({ percent, className, label, neutral }: { percent?: number | null; className?: string; label?: string; neutral?: boolean }) {
  const clamped =
    percent != null && Number.isFinite(percent) ? Math.max(0, Math.min(100, percent)) : null;
  const tone = neutral && clamped != null ? "accent" : meterTone(clamped);
  return (
    <div
      role={clamped != null ? "meter" : undefined}
      aria-label={label}
      aria-valuemin={clamped != null ? 0 : undefined}
      aria-valuemax={clamped != null ? 100 : undefined}
      aria-valuenow={clamped != null ? Math.round(clamped) : undefined}
      className={cn(
        "h-1.5 w-full overflow-hidden rounded-full",
        tone === "none" && "bg-muted",
        tone === "accent" && "bg-accent/15",
        tone === "warning" && "bg-warning/15",
        tone === "danger" && "bg-danger/15",
        className
      )}
    >
      {clamped != null && (
        <div
          className={cn(
            "h-full rounded-full transition-[width] duration-500 ease-out",
            tone === "accent" && "bg-accent",
            tone === "warning" && "bg-warning",
            tone === "danger" && "bg-danger"
          )}
          style={{ width: `${neutral && clamped === 0 ? 0 : Math.max(clamped, 2)}%` }}
        />
      )}
    </div>
  );
}


export interface SparkPoint {
  t: string;
  v: number;
}

/**
 * Single-series trend line with a crosshair + tooltip on hover/touch.
 * One series, so no legend; the tile's label names it. Values stay in text inks.
 *
 * With `domain` the x-axis is real time, and any gap longer than `maxGapMs`
 * breaks the line, so periods without data (device offline) are never
 * drawn as if they had been measured.
 */
export function Sparkline({
  points,
  format,
  max,
  height = 44,
  className,
  label,
  domain,
  maxGapMs,
  formatTime,
  emptyLabel = "Collecting history…",
}: {
  points: SparkPoint[];
  format: (v: number) => string;
  max?: number;
  height?: number;
  className?: string;
  label: string;
  domain?: [number, number];
  maxGapMs?: number;
  formatTime?: (t: Date) => string;
  emptyLabel?: string;
}) {
  const [hover, setHover] = React.useState<number | null>(null);
  const ref = React.useRef<SVGSVGElement>(null);
  const width = 240;

  if (points.length < 2) {
    return (
      <div className={cn("flex items-center text-xs text-subtle-foreground", className)} style={{ height }}>
        {emptyLabel}
      </div>
    );
  }

  const times = points.map((p) => new Date(p.t).getTime());
  const [from, to] = domain ?? [times[0], times[times.length - 1]];
  const span = Math.max(1, to - from);
  const top = max ?? (Math.max(...points.map((p) => p.v)) * 1.1 || 1);
  const pad = 3;
  const xr = (i: number) => (domain ? Math.max(0, Math.min(1, (times[i] - from) / span)) : i / (points.length - 1));
  const x = (i: number) => xr(i) * width;
  const y = (v: number) => pad + (1 - Math.min(v, top) / top) * (height - pad * 2);

  // Split into contiguous segments at gaps.
  const segments: number[][] = [];
  points.forEach((_, i) => {
    if (i === 0 || (maxGapMs != null && times[i] - times[i - 1] > maxGapMs)) segments.push([i]);
    else segments[segments.length - 1].push(i);
  });
  const linePath = segments
    .map((seg) => seg.map((i, k) => `${k === 0 ? "M" : "L"}${x(i).toFixed(1)},${y(points[i].v).toFixed(1)}`).join(" "))
    .join(" ");
  const areaPath = segments
    .filter((seg) => seg.length > 1)
    .map((seg) => {
      const l = seg.map((i, k) => `${k === 0 ? "M" : "L"}${x(i).toFixed(1)},${y(points[i].v).toFixed(1)}`).join(" ");
      return `${l} L${x(seg[seg.length - 1]).toFixed(1)},${height} L${x(seg[0]).toFixed(1)},${height} Z`;
    })
    .join(" ");
  const singles = segments.filter((seg) => seg.length === 1).map((seg) => seg[0]);
  const last = points[points.length - 1];
  const active = hover != null ? points[hover] : null;
  const fmtT =
    formatTime ?? ((d: Date) => d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" }));

  const locate = (clientX: number) => {
    const el = ref.current;
    if (!el) return;
    const r = el.getBoundingClientRect();
    const ratio = Math.max(0, Math.min(1, (clientX - r.left) / r.width));
    let best = 0;
    let bestD = Infinity;
    for (let i = 0; i < points.length; i++) {
      const d = Math.abs(xr(i) - ratio);
      if (d < bestD) {
        bestD = d;
        best = i;
      }
    }
    setHover(best);
  };

  const markerIdx = hover ?? points.length - 1;
  return (
    <div className={cn("relative", className)}>
      <svg
        ref={ref}
        viewBox={`0 0 ${width} ${height}`}
        preserveAspectRatio="none"
        className="block w-full touch-none overflow-visible"
        style={{ height }}
        role="img"
        aria-label={`${label}: ${points.length} samples, latest ${format(last.v)}`}
        onPointerMove={(e) => locate(e.clientX)}
        onPointerDown={(e) => locate(e.clientX)}
        onPointerLeave={() => setHover(null)}
      >
        <path d={areaPath} className="fill-accent/10" />
        <path
          d={linePath}
          className="fill-none stroke-accent"
          strokeWidth={2}
          strokeLinejoin="round"
          strokeLinecap="round"
          vectorEffect="non-scaling-stroke"
        />
        {active && hover != null && (
          <line
            x1={x(hover)}
            x2={x(hover)}
            y1={0}
            y2={height}
            className="stroke-border-strong"
            strokeWidth={1}
            vectorEffect="non-scaling-stroke"
          />
        )}
      </svg>
      {/* Isolated samples (between gaps) get a dot so they stay visible. */}
      {singles.map((i) => (
        <span
          key={i}
          aria-hidden="true"
          className="pointer-events-none absolute h-1.5 w-1.5 -translate-x-1/2 -translate-y-1/2 rounded-full bg-accent"
          style={{ left: `${xr(i) * 100}%`, top: y(points[i].v) }}
        />
      ))}
      {/* End / hover marker drawn in HTML so it stays round under non-uniform scaling. */}
      <span
        aria-hidden="true"
        className="pointer-events-none absolute h-2 w-2 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-card bg-accent"
        style={{ left: `${xr(markerIdx) * 100}%`, top: y(points[markerIdx].v) }}
      />
      {active && hover != null && (
        <div
          className="pointer-events-none absolute -top-9 z-10 -translate-x-1/2 rounded-md border border-border bg-elevated px-2 py-1 text-xs whitespace-nowrap text-foreground shadow-[var(--shadow-pop)]"
          style={{ left: `${Math.min(88, Math.max(12, xr(hover) * 100))}%` }}
        >
          <span className="font-semibold tabular-nums">{format(active.v)}</span>
          <span className="ml-1.5 text-muted-foreground">{fmtT(new Date(active.t))}</span>
        </div>
      )}
    </div>
  );
}
export interface BarPoint {
  /** Full name of the period, shown on hover. */
  label: string;
  /** Short name below the bar. */
  tick: string;
  value: number;
  /** The part of `value` drawn in the second, lighter tone, on top. */
  soft?: number;
  /** Nothing is known about this period, which is not the same as zero. */
  missing?: boolean;
  /** A second line on hover. */
  note?: string;
}

/** The next round number at or above v, so that half of it reads well too. */
export function niceTop(v: number): number {
  if (!(v > 0)) return 1;
  const p = 10 ** Math.floor(Math.log10(v));
  return ([1, 2, 4, 5, 6, 8, 10].find((m) => v <= m * p * (1 + 1e-9)) ?? 10) * p;
}

/** One bar per period, from zero. Move over it or use the arrow keys for exact values. */
export function BarChart({
  points,
  format,
  label,
  height = 180,
  className,
}: {
  points: BarPoint[];
  format: (v: number) => string;
  label: string;
  height?: number;
  className?: string;
}) {
  const [active, setActive] = React.useState<number | null>(null);
  const plot = React.useRef<HTMLDivElement>(null);
  const top = niceTop(Math.max(0, ...points.map((p) => p.value)));
  const every = Math.max(1, Math.ceil(points.length / 6));
  const locate = (clientX: number) => {
    const r = plot.current?.getBoundingClientRect();
    if (r && r.width) setActive(Math.max(0, Math.min(points.length - 1, Math.floor(((clientX - r.left) / r.width) * points.length))));
  };
  const onKey = (e: React.KeyboardEvent) => {
    const from = active ?? points.length;
    const next = e.key === "ArrowLeft" ? from - 1 : e.key === "ArrowRight" ? from + 1 : e.key === "Home" ? 0 : e.key === "End" ? points.length - 1 : null;
    if (next === null) return;
    e.preventDefault();
    setActive(Math.max(0, Math.min(points.length - 1, next)));
  };
  const hit = active != null ? points[active] : null;
  const say = (p: BarPoint) => `${p.label}: ${p.missing ? "no values" : format(p.value)}${p.note ? `, ${p.note}` : ""}`;
  return (
    <div className={cn("grid grid-cols-[auto_minmax(0,1fr)] gap-x-2 text-xs text-muted-foreground tabular-nums", className)}>
      <div aria-hidden="true" className="relative text-right" style={{ height }}>
        {/* The widest label gives the column its width. */}
        <span className="invisible">{format(top)}</span>
        {[1, 0.5, 0].map((f) => (
          <span key={f} className="absolute right-0 -translate-y-1/2 whitespace-nowrap" style={{ top: `${(1 - f) * 100}%` }}>
            {f === 0 ? "0" : format(top * f)}
          </span>
        ))}
      </div>
      <div
        ref={plot}
        role="group"
        tabIndex={0}
        aria-label={`${label}. Use the arrow keys for single values.`}
        className="relative touch-pan-y rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-ring"
        style={{ height }}
        onPointerMove={(e) => locate(e.clientX)}
        onPointerDown={(e) => locate(e.clientX)}
        onPointerLeave={() => setActive(null)}
        onBlur={() => setActive(null)}
        onKeyDown={onKey}
      >
        {[0, 50, 100].map((t) => (
          <span key={t} aria-hidden="true" className={cn("absolute inset-x-0 h-px", t === 100 ? "bg-border-strong" : "bg-border")} style={{ top: `${t}%` }} />
        ))}
        <div aria-hidden="true" className="absolute inset-0 flex">
          {points.map((p, i) => {
            const soft = Math.min(p.soft ?? 0, p.value);
            const firm = p.value - soft;
            const share = (v: number) => `${(v / top) * 100}%`;
            return (
              <div key={i} className={cn("flex h-full min-w-0 flex-1 flex-col items-center justify-end gap-0.5 px-px", active === i && "bg-muted")}>
                {soft > 0 && <div className="min-h-0.5 w-full max-w-6 rounded-t bg-track-past" style={{ height: share(soft) }} />}
                {firm > 0 && <div className={cn("min-h-0.5 w-full max-w-6 bg-accent", soft <= 0 && "rounded-t")} style={{ height: share(firm) }} />}
              </div>
            );
          })}
        </div>
        {hit && active != null && (
          <div
            className="pointer-events-none absolute -top-2 z-10 w-max max-w-[14rem] -translate-y-full rounded-md border border-border bg-elevated px-2 py-1 text-foreground shadow-[var(--shadow-pop)]"
            style={(active + 0.5) / points.length < 0.5 ? { left: `${(active / points.length) * 100}%` } : { right: `${(1 - (active + 1) / points.length) * 100}%` }}
          >
            <span className="font-semibold">{hit.missing ? "No values" : format(hit.value)}</span>
            <span className="ml-1.5 text-muted-foreground">{hit.label}</span>
            {hit.note && <span className="block text-muted-foreground">{hit.note}</span>}
          </div>
        )}
        <span role="status" className="sr-only">
          {hit ? say(hit) : ""}
        </span>
      </div>
      <div aria-hidden="true" className="relative col-start-2 mt-1.5 h-[1.125rem]">
        {points.map((p, i) =>
          (points.length - 1 - i) % every === 0 ? (
            <span
              key={i}
              className={cn("absolute whitespace-nowrap", ((points.length - 1 - i) / every) % 2 === 1 && "max-sm:hidden", i === points.length - 1 && points.length > 12 ? "right-0" : "-translate-x-1/2")}
              style={i === points.length - 1 && points.length > 12 ? undefined : { left: `${((i + 0.5) / points.length) * 100}%` }}
            >
              {p.tick}
            </span>
          ) : null
        )}
      </div>
    </div>
  );
}


export function DataRow({
  label,
  children,
  mono = false,
}: {
  label: string;
  children: React.ReactNode;
  mono?: boolean;
}) {
  return (
    <div className="flex min-h-10 items-center justify-between gap-3 py-1.5 text-sm">
      <dt className="shrink-0 text-muted-foreground">{label}</dt>
      <dd
        className={cn(
          "flex min-w-0 items-center gap-1 text-right font-medium text-foreground",
          mono && "font-mono tabular-nums"
        )}
      >
        {children}
      </dd>
    </div>
  );
}

export function CopyButton({ value, label = "Copy", className }: { value: string; label?: string; className?: string }) {
  const [copied, setCopied] = React.useState(false);
  return (
    <button
      type="button"
      aria-label={copied ? "Copied" : `${label}: ${value}`}
      title={copied ? "Copied" : label}
      onClick={async (e) => {
        e.preventDefault();
        e.stopPropagation();
        try {
          await navigator.clipboard.writeText(value);
          setCopied(true);
          window.setTimeout(() => setCopied(false), 1400);
        } catch {
          /* clipboard unavailable (insecure context) */
        }
      }}
      className={cn(
        "relative inline-flex h-6 w-6 shrink-0 items-center after:absolute after:-inset-1.5 after:content-[''] justify-center rounded-md text-subtle-foreground transition-colors hover:bg-muted hover:text-foreground",
        className
      )}
    >
      {copied ? (
        <svg viewBox="0 0 16 16" className="h-3.5 w-3.5 text-success" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
          <path d="M3.5 8.5l3 3 6-7" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      ) : (
        <svg viewBox="0 0 16 16" className="h-3.5 w-3.5" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true">
          <rect x="5.5" y="5.5" width="8" height="8" rx="1.5" />
          <path d="M10.5 3.5v-.5A1.5 1.5 0 0 0 9 1.5H4A1.5 1.5 0 0 0 2.5 3v5A1.5 1.5 0 0 0 4 9.5h.5" />
        </svg>
      )}
    </button>
  );
}

export function Kbd({ className, ...props }: React.HTMLAttributes<HTMLElement>) {
  return (
    <kbd
      className={cn(
        "inline-flex h-5 min-w-5 items-center justify-center rounded border border-border bg-muted px-1 font-sans text-xs font-medium text-muted-foreground",
        className
      )}
      {...props}
    />
  );
}

export function Skeleton({ className }: { className?: string }) {
  return (
    <div
      aria-hidden="true"
      className={cn(
        "rounded-md bg-[linear-gradient(90deg,var(--muted)_0%,color-mix(in_srgb,var(--muted)_40%,var(--card))_50%,var(--muted)_100%)] bg-[length:200%_100%] motion-safe:animate-shimmer",
        className
      )}
    />
  );
}

/** What to say, and what to do, where a list has nothing to list. */
export function EmptyState({ title, description, action, className }: { title: string; description?: React.ReactNode; action?: React.ReactNode; className?: string }) {
  return (
    <div className={cn("max-w-md py-2", className)}>
      <h2 className="text-base font-semibold text-foreground">{title}</h2>
      {description && <p className="mt-1 text-sm text-muted-foreground">{description}</p>}
      {action && <div className="mt-4">{action}</div>}
    </div>
  );
}

export function SectionHeader({
  title,
  description,
  actions,
  eyebrow,
}: {
  title: React.ReactNode;
  description?: React.ReactNode;
  actions?: React.ReactNode;
  eyebrow?: React.ReactNode;
}) {
  return (
    <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
      <div className="min-w-0 space-y-1">
        {eyebrow && <div className="text-xs text-muted-foreground">{eyebrow}</div>}
        <h1 className="text-2xl font-semibold tracking-[-0.02em] text-balance text-foreground">{title}</h1>
        {description && <p className="max-w-2xl text-sm text-muted-foreground">{description}</p>}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  );
}

/* -------------------------------------------------------------------------- */
/* Forms                                                                       */
/* -------------------------------------------------------------------------- */

const fieldBase =
  "flex h-8 w-full rounded-lg border border-border bg-background px-2.5 text-sm text-foreground transition-[border-color,box-shadow] placeholder:text-subtle-foreground hover:border-border-strong focus-visible:border-accent focus-visible:ring-2 focus-visible:ring-accent/25 focus-visible:outline-none disabled:opacity-50 aria-invalid:border-danger max-sm:h-10 max-sm:text-[16px] [@media(pointer:coarse)]:text-[16px]";

export const Input = React.forwardRef<HTMLInputElement, React.InputHTMLAttributes<HTMLInputElement>>(
  function Input({ className, ...props }, ref) {
    return <input ref={ref} className={cn(fieldBase, "py-1.5", className)} {...props} />;
  }
);

export const Select = React.forwardRef<HTMLSelectElement, React.SelectHTMLAttributes<HTMLSelectElement>>(
  function Select({ className, children, ...props }, ref) {
    return (
      <div className="relative">
        <select ref={ref} data-ui="" className={cn(fieldBase, "appearance-none pr-8", className)} {...props}>
          {children}
        </select>
        <svg
          viewBox="0 0 16 16"
          aria-hidden="true"
          className="pointer-events-none absolute top-1/2 right-2.5 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
        >
          <path d="M4 6l4 4 4-4" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      </div>
    );
  }
);

export function Label({ className, ...props }: React.LabelHTMLAttributes<HTMLLabelElement>) {
  return <label className={cn("block text-xs font-medium text-foreground/90", className)} {...props} />;
}

export function Field({
  label,
  htmlFor,
  hint,
  children,
  className,
}: {
  label: string;
  htmlFor: string;
  hint?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("space-y-1.5", className)}>
      <Label htmlFor={htmlFor}>{label}</Label>
      {children}
      {hint && <p className="text-xs leading-relaxed text-muted-foreground">{hint}</p>}
    </div>
  );
}

export interface SegmentOption<T extends string> {
  value: T;
  label: React.ReactNode;
  count?: number;
  icon?: React.ReactNode;
}

/** Keeps the selected option of a row that scrolls sideways in sight, without moving the page. */
function useSelectedInView(refs: React.RefObject<Array<HTMLButtonElement | null>>, index: number) {
  React.useEffect(() => {
    const el = refs.current[index];
    const row = el?.parentElement;
    if (!el || !row || row.scrollWidth <= row.clientWidth) return;
    const left = el.offsetLeft - row.offsetLeft;
    if (left < row.scrollLeft || left + el.offsetWidth > row.scrollLeft + row.clientWidth) {
      row.scrollLeft = left - (row.clientWidth - el.offsetWidth) / 2;
    }
  }, [refs, index]);
}

/** Accessible single-select segmented control (radiogroup with arrow-key support). */
export function SegmentedControl<T extends string>({
  value,
  onChange,
  options,
  label,
  className,
  size = "sm",
}: {
  value: T;
  onChange: (v: T) => void;
  options: SegmentOption<T>[];
  label: string;
  className?: string;
  size?: "sm" | "md";
}) {
  const refs = React.useRef<Array<HTMLButtonElement | null>>([]);
  useSelectedInView(refs, options.findIndex((o) => o.value === value));
  const onKey = (e: React.KeyboardEvent, i: number) => {
    let next = -1;
    if (e.key === "ArrowRight" || e.key === "ArrowDown") next = (i + 1) % options.length;
    if (e.key === "ArrowLeft" || e.key === "ArrowUp") next = (i - 1 + options.length) % options.length;
    if (next >= 0) {
      e.preventDefault();
      onChange(options[next].value);
      refs.current[next]?.focus();
    }
  };
  return (
    <div
      role="radiogroup"
      aria-label={label}
      className={cn(
        "inline-flex max-w-full items-center gap-0.5 overflow-x-auto rounded-lg border border-border bg-muted/60 p-0.5 [scrollbar-width:none]",
        className
      )}
    >
      {options.map((o, i) => {
        const selected = o.value === value;
        return (
          <button
            key={o.value}
            ref={(el) => {
              refs.current[i] = el;
            }}
            type="button"
            role="radio"
            aria-checked={selected}
            tabIndex={selected ? 0 : -1}
            onClick={() => onChange(o.value)}
            onKeyDown={(e) => onKey(e, i)}
            className={cn(
              "inline-flex shrink-0 items-center gap-1.5 rounded-md font-medium whitespace-nowrap transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring",
              size === "sm" ? "h-7 px-2.5 text-xs max-sm:h-9" : "h-8 px-3 text-sm max-sm:h-10",
              selected
                ? "bg-card text-foreground shadow-[0_1px_2px_rgb(0_0_0/0.08)] dark:bg-elevated dark:shadow-[0_0_0_1px_rgb(255_255_255/0.06)]"
                : "text-muted-foreground hover:text-foreground"
            )}
          >
            {o.icon}
            {o.label}
            {o.count != null && (
              <span
                className={cn(
                  "tabular-nums text-xs",
                  selected ? "text-muted-foreground" : "text-subtle-foreground"
                )}
              >
                {o.count}
              </span>
            )}
          </button>
        );
      })}
    </div>
  );
}

/** Text that keeps the width of its bold form, so that selecting it does not push its neighbours. */
export function SteadyLabel({ children }: { children: string }) {
  return (
    <span data-label={children} className="inline-flex flex-col after:invisible after:h-0 after:overflow-hidden after:font-medium after:content-[attr(data-label)/'']">
      {children}
    </span>
  );
}

export interface TabOption<T extends string> {
  value: T;
  label: string;
  count?: number;
}

/** Underline tab bar (arrow-key navigable). The caller renders the matching panel. */
export function Tabs<T extends string>({
  value,
  onChange,
  options,
  label,
  idPrefix,
  className,
}: {
  value: T;
  onChange: (v: T) => void;
  options: TabOption<T>[];
  label: string;
  idPrefix: string;
  className?: string;
}) {
  const refs = React.useRef<Array<HTMLButtonElement | null>>([]);
  useSelectedInView(refs, options.findIndex((o) => o.value === value));
  const onKey = (e: React.KeyboardEvent, i: number) => {
    let next = -1;
    if (e.key === "ArrowRight") next = (i + 1) % options.length;
    if (e.key === "ArrowLeft") next = (i - 1 + options.length) % options.length;
    if (next >= 0) {
      e.preventDefault();
      onChange(options[next].value);
      refs.current[next]?.focus();
    }
  };
  return (
    <div
      role="tablist"
      aria-label={label}
      className={cn("flex gap-1 overflow-x-auto border-b border-border [scrollbar-width:none]", className)}
    >
      {options.map((o, i) => {
        const selected = o.value === value;
        return (
          <button
            key={o.value}
            ref={(el) => {
              refs.current[i] = el;
            }}
            type="button"
            role="tab"
            id={`${idPrefix}-tab-${o.value}`}
            aria-selected={selected}
            aria-controls={`${idPrefix}-panel`}
            tabIndex={selected ? 0 : -1}
            onClick={() => onChange(o.value)}
            onKeyDown={(e) => onKey(e, i)}
            className={cn(
              "-mb-px flex h-10 shrink-0 items-center gap-1.5 border-b-2 px-3 text-sm whitespace-nowrap transition-colors outline-none focus-visible:bg-muted",
              selected
                ? "border-foreground font-medium text-foreground"
                : "border-transparent text-muted-foreground hover:text-foreground"
            )}
          >
            <SteadyLabel>{o.label}</SteadyLabel>
            {o.count != null && (
              <span className="rounded-full bg-muted px-1.5 text-xs leading-4 tabular-nums text-muted-foreground">{o.count}</span>
            )}
          </button>
        );
      })}
    </div>
  );
}

/** One thing the reader should know or do, marked amber or red. */
export function Notice({
  tone = "warning",
  title,
  children,
  action,
  className,
  ...props
}: {
  tone?: "neutral" | "warning" | "danger";
  title?: React.ReactNode;
  children?: React.ReactNode;
  action?: React.ReactNode;
} & Omit<React.HTMLAttributes<HTMLDivElement>, "title">) {
  return (
    <div className={cn("flex items-start gap-3", className)} {...props}>
      <span
        aria-hidden="true"
        className={cn("mt-1.5 h-2 w-2 shrink-0 rounded-[2px]", tone === "warning" && "bg-warning", tone === "danger" && "bg-danger", tone === "neutral" && "bg-accent")}
      />
      <div className="min-w-0 flex-1 text-sm break-words text-muted-foreground">
        {title && <span className="font-medium text-foreground">{title} </span>}
        {children}
      </div>
      {action && <div className="-my-1.5 shrink-0">{action}</div>}
    </div>
  );
}

/** Why a form could not be sent. */
export function FormError({ children }: { children?: React.ReactNode }) {
  if (!children) return null;
  return (
    <p role="alert" className="text-sm text-danger">
      {children}
    </p>
  );
}
