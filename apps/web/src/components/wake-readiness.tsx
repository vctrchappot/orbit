"use client";

import { useEffect, useState } from "react";
import { CircleAlert, CircleCheck, CircleX } from "lucide-react";
import { Card, CardHeader } from "@compute-hub/ui";
import type { Device, WakeCheck } from "@compute-hub/api-client";
import { api } from "@/lib/api";

const ICONS = {
  ok: <CircleCheck className="mt-0.5 h-3.5 w-3.5 shrink-0 text-success" aria-label="OK" />,
  warn: <CircleAlert className="mt-0.5 h-3.5 w-3.5 shrink-0 text-warning" aria-label="Check" />,
  fail: <CircleX className="mt-0.5 h-3.5 w-3.5 shrink-0 text-danger" aria-label="Problem" />,
};

/** What Orbit can observe about waking this device, worst findings first. */
export function WakeReadiness({ device }: { device: Device }) {
  const [checks, setChecks] = useState<WakeCheck[]>([]);

  useEffect(() => {
    let live = true;
    api
      .wakeDiagnostics(device.id)
      .then((r) => live && setChecks(r.checks))
      .catch(() => live && setChecks([]));
    return () => {
      live = false;
    };
  }, [device.id, device.status, device.mac_address, device.broadcast_address]);

  if (device.is_demo || checks.length === 0) return null;
  const rank = { fail: 0, warn: 1, ok: 2 };

  return (
    <Card>
      <CardHeader title="Wake readiness" />
      <ul className="divide-y divide-border px-4 pt-1 pb-2 sm:px-5">
        {[...checks]
          .sort((a, b) => rank[a.status] - rank[b.status])
          .map((c) => (
            <li key={c.id} className="flex gap-2.5 py-2.5">
              {ICONS[c.status]}
              <div className="min-w-0 space-y-0.5">
                <p className="text-[13px] text-foreground">{c.title}</p>
                {c.detail && <p className="text-xs break-words text-muted-foreground">{c.detail}</p>}
              </div>
            </li>
          ))}
      </ul>
    </Card>
  );
}
