"use client";

import React, { useEffect, useState } from "react";
import { Loader2, Power } from "lucide-react";
import { type Device, type WakeRequest } from "@compute-hub/api-client";
import { Button, cn } from "@compute-hub/ui";
import { useApp } from "@/components/app-provider";
import {
  WAKE_BLOCKER_TEXT,
  deviceIcon,
  formatElapsed,
  pendingWake,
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
