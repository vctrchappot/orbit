"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import { CircleCheck, Clock, Loader2 } from "lucide-react";
import { api } from "@/lib/api";

/** Watches one enrollment token, so the user sees the device arrive without leaving the dialog. */
export function EnrollProgress({ tokenId, expiresAt, onOpenDevice }: { tokenId: string; expiresAt: string; onOpenDevice: () => void }) {
  const [deviceId, setDeviceId] = useState<string | null>(null);
  const [now, setNow] = useState(() => Date.now());
  const left = Math.max(0, Math.round((Date.parse(expiresAt) - now) / 1000));
  const expired = left === 0;

  useEffect(() => {
    if (deviceId || expired) return;
    const tick = window.setInterval(() => setNow(Date.now()), 1000);
    const poll = window.setInterval(() => {
      void api
        .listEnrollmentTokens()
        .then((r) => {
          const used = r.tokens.find((t) => t.id === tokenId)?.used_by_device_id;
          if (used) setDeviceId(used);
        })
        .catch(() => undefined);
    }, 3000);
    return () => {
      window.clearInterval(tick);
      window.clearInterval(poll);
    };
  }, [tokenId, deviceId, expired]);

  if (deviceId) {
    return (
      <div role="status" className="flex items-center gap-2.5 rounded-lg border border-success/30 bg-success/10 px-3 py-2.5 text-[13px] text-foreground">
        <CircleCheck className="h-4 w-4 shrink-0 text-success" />
        <span className="flex-1">Device enrolled.</span>
        <Link href={`/devices/${deviceId}`} onClick={onOpenDevice} className="text-xs font-medium text-accent hover:underline">
          Open device
        </Link>
      </div>
    );
  }
  return (
    <div role="status" className="flex items-center gap-2.5 rounded-lg border border-border bg-muted/40 px-3 py-2.5 text-[13px] text-muted-foreground">
      {expired ? <Clock className="h-4 w-4 shrink-0 text-warning" /> : <Loader2 className="h-4 w-4 shrink-0 motion-safe:animate-spin" />}
      <span className="flex-1">{expired ? "The token has expired. Close this and create a new one." : "Waiting for the device…"}</span>
      {!expired && (
        <span className="font-mono text-xs tabular-nums" aria-hidden="true">
          {Math.floor(left / 60)}:{String(left % 60).padStart(2, "0")}
        </span>
      )}
    </div>
  );
}
