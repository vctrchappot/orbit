"use client";

import React, { useEffect, useState } from "react";
import Link from "next/link";
import { Loader2, Power } from "lucide-react";
import { formatBytes, formatRelativeTime, formatUptime, type Device, type WakeRequest } from "@compute-hub/api-client";
import { Badge, Button, Card, Meter, StatusBadge, cn } from "@compute-hub/ui";
import { useApp } from "@/components/app-provider";
import { primaryGpu } from "@/lib/services";
import {
  WAKE_BLOCKER_TEXT,
  deviceIcon,
  formatElapsed,
  memPercent,
  pendingWake,
  platformLine,
  wakeBlocker,
} from "@/lib/device";

/** Re-render every second while something time-based is on screen. */
export function useTicker(active: boolean, ms = 1000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return;
    const id = window.setInterval(() => setNow(Date.now()), ms);
    return () => window.clearInterval(id);
  }, [active, ms]);
  return now;
}

export function DeviceGlyph({ device, size = "md" }: { device: Device; size?: "sm" | "md" | "lg" }) {
  const Icon = deviceIcon(device.kind);
  return (
    <span
      className={cn(
        "relative flex shrink-0 items-center justify-center rounded-lg border border-border bg-background text-foreground",
        size === "sm" && "h-8 w-8 rounded-lg [&_svg]:h-4 [&_svg]:w-4",
        size === "md" && "h-10 w-10 [&_svg]:h-[18px] [&_svg]:w-[18px]",
        size === "lg" && "h-12 w-12 [&_svg]:h-5 [&_svg]:w-5"
      )}
    >
      <Icon />
    </span>
  );
}

/** Wake control with honest in-flight state: "sent" until the agent actually reconnects. */
export function WakeButton({
  device,
  size = "sm",
  variant = "default",
  className,
  fullWidth = false,
  hideWhenBlocked = false,
}: {
  device: Device;
  size?: "xs" | "sm" | "md";
  variant?: "default" | "outline";
  className?: string;
  fullWidth?: boolean;
  /** Render nothing (instead of a disabled button) when wake isn't possible. */
  hideWhenBlocked?: boolean;
}) {
  const { wakeDevice, wakingIds, recentWakes, user } = useApp();
  const pending = pendingWake(device.id, recentWakes);
  const now = useTicker(Boolean(pending));
  const canOperate = user?.role === "admin" || user?.role === "operator";
  const blocker = wakeBlocker(device);
  const sending = wakingIds.has(device.id);

  if (!canOperate || blocker === "online") return null;
  if (hideWhenBlocked && blocker !== null && !pending) return null;

  if (pending && !sending) {
    return (
      <Button
        size={size}
        variant="outline"
        className={cn(fullWidth && "w-full", className)}
        onClick={(e) => {
          e.preventDefault();
          void wakeDevice(device);
        }}
        title="Magic packet sent. Waiting for the agent to reconnect. Click to resend."
      >
        <Loader2 className="h-3.5 w-3.5 animate-spin text-warning" />
        Waiting · {formatElapsed(pending.sent_at, now)}
      </Button>
    );
  }

  return (
    <Button
      size={size}
      variant={variant}
      loading={sending}
      disabled={blocker !== null}
      title={blocker ? WAKE_BLOCKER_TEXT[blocker] : "Send a Wake-on-LAN magic packet"}
      className={cn(fullWidth && "w-full", className)}
      onClick={(e) => {
        e.preventDefault();
        void wakeDevice(device);
      }}
    >
      {!sending && <Power className="h-3.5 w-3.5" />}
      {sending ? "Sending…" : "Wake"}
    </Button>
  );
}

export function WakeProgress({ device, wake }: { device: Device; wake: WakeRequest }) {
  const now = useTicker(true);
  return (
    <div className="flex items-center gap-3 rounded-xl border border-warning/25 bg-warning/[0.06] px-4 py-3 text-xs">
      <span className="relative flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-warning/15 text-warning">
        <Power className="h-4 w-4" />
        <span className="absolute inset-0 rounded-full border-2 border-warning/40 border-t-warning motion-safe:animate-spin" />
      </span>
      <div className="min-w-0 flex-1 leading-relaxed">
        <p className="font-medium text-foreground">
          Magic packet sent {formatElapsed(wake.sent_at, now)} ago. Waiting for {device.name} to reconnect
        </p>
        <p className="text-muted-foreground">
          Marked awake only when its agent connects again. Windows agents start at sign-in, and FileVault/BitLocker may need a local unlock.
        </p>
      </div>
    </div>
  );
}

export function DeviceCard({ device: d }: { device: Device }) {
  const m = d.metrics;
  const online = d.status === "online";
  const memPct = memPercent(d);
  const gpu = primaryGpu(d);
  const compact = gpu?.utilization_percent != null;
  return (
    <Card className="group relative flex min-w-0 flex-col transition-colors hover:border-border-strong">
      <div className="flex items-start gap-3 p-4 pb-3">
        <DeviceGlyph device={d} />
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <Link
              href={`/devices/${d.id}`}
              className="truncate text-sm font-semibold tracking-tight text-foreground after:absolute after:inset-0 after:rounded-xl after:content-[''] focus-visible:outline-none focus-visible:after:ring-2 focus-visible:after:ring-ring"
            >
              {d.name}
            </Link>
          </div>
          <p className="mt-0.5 truncate text-xs text-muted-foreground">
            {[d.cpu_model, d.gpu_model].filter(Boolean).join(" · ") || platformLine(d)}
          </p>
        </div>
        <StatusBadge status={d.status} />
      </div>

      {online && m ? (
        <div className={cn("grid gap-x-4 gap-y-3 px-4 pb-4", gpu?.utilization_percent != null ? "grid-cols-3" : "grid-cols-2")}>
          <div className="space-y-1.5">
            <div className="flex items-baseline justify-between text-[11px]">
              <span className="text-muted-foreground">CPU</span>
              <span className="font-medium tabular-nums text-foreground">
                {m.cpu_usage_percent != null ? `${m.cpu_usage_percent.toFixed(0)}%` : "—"}
              </span>
            </div>
            <Meter percent={m.cpu_usage_percent} label="CPU usage" />
          </div>
          <div className="space-y-1.5">
            <div className="flex items-baseline justify-between text-[11px]">
              <span className="text-muted-foreground">Memory</span>
              <span className="font-medium tabular-nums text-foreground">
                {m.memory_used_bytes && m.memory_total_bytes
                  ? compact && memPct != null
                    ? `${memPct.toFixed(0)}%`
                    : `${formatBytes(m.memory_used_bytes)} / ${formatBytes(m.memory_total_bytes)}`
                  : "—"}
              </span>
            </div>
            <Meter percent={memPct} label="Memory usage" />
          </div>
          {gpu?.utilization_percent != null && (
            <div className="space-y-1.5">
              <div className="flex items-baseline justify-between text-[11px]">
                <span className="text-muted-foreground">GPU</span>
                <span className="font-medium tabular-nums text-foreground">{gpu.utilization_percent.toFixed(0)}%</span>
              </div>
              <Meter percent={gpu.utilization_percent} label="GPU usage" />
            </div>
          )}
        </div>
      ) : (
        <div className="mx-4 mb-4 flex items-center justify-between gap-2 rounded-lg border border-dashed border-border px-3 py-2.5 text-[11px] text-muted-foreground">
          <span className="flex min-w-0 items-center gap-2 truncate">
            {d.is_demo && <Badge tone="demo">Demo</Badge>}
            {d.is_demo
              ? "Sample record · no live data"
              : !d.agent_enrolled
                ? "No agent enrolled yet"
                : `Offline · last seen ${formatRelativeTime(d.last_seen_at)}`}
          </span>
          {d.memory_bytes ? <span className="shrink-0 tabular-nums">{formatBytes(d.memory_bytes)} RAM</span> : null}
        </div>
      )}

      <div className="mt-auto flex min-h-11 items-center justify-between gap-2 border-t border-border px-4 py-2 text-[11px] text-muted-foreground">
        <span className="truncate tabular-nums">
          {online
            ? `Up ${formatUptime(m?.uptime_seconds)}${m?.battery_percent != null ? ` · ${Math.round(m.battery_percent)}% battery` : ""}`
            : platformLine(d)}
        </span>
        <span className="relative z-10">
          <WakeButton device={d} size="xs" variant="outline" hideWhenBlocked />
        </span>
      </div>
    </Card>
  );
}
