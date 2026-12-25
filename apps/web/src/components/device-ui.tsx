"use client";

import React, { useEffect, useState } from "react";
import { Loader2, Power } from "lucide-react";
import { type Device, type WakeRequest } from "@compute-hub/api-client";
import { Button, cn, Notice } from "@compute-hub/ui";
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
  const { wakeDevice, wakingIds, recentWakes, user, may } = useApp();
  const pending = pendingWake(device.id, recentWakes);
  const now = useTicker(Boolean(pending));
  const canOperate = (user?.role === "admin" || user?.role === "operator") && may("power", device.id);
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
        Waiting {formatElapsed(pending.sent_at, now)}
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
    <Notice role="status" title={`Waiting for ${device.name}.`}>
      Wake signal sent {formatElapsed(wake.sent_at, now)} ago. It counts as awake once its agent connects. Windows needs someone to sign in for that, and an encrypted disk may need its password first.
    </Notice>
  );
}
