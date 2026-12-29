"use client";

import React, { useState } from "react";
import type { Device, WorkloadContainer, WorkloadPlacement } from "@compute-hub/api-client";
import { Badge, Button, FormError, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { errorText } from "@/lib/use-automations";

const gb = (mb: number) => `${Math.round((mb / 1024) * 10) / 10} GB`;

function facts(p: WorkloadPlacement): string {
  if (!p.fits) return p.reason ?? "It does not fit";
  return [
    `${gb(p.memory_free_mb)} of ${gb(p.memory_mb ?? 0)} memory free`,
    p.cpu_percent !== undefined && `processor ${Math.round(p.cpu_percent)} % busy`,
    p.disk_free_mb ? `${gb(p.disk_free_mb)} disk free` : false,
    p.arch,
  ]
    .filter(Boolean)
    .join(", ");
}

/** Asks all devices whether they suit the app, and lets the person choose. */
export function Placement({ device, demand, onChoose }: { device: Device; demand: () => { template?: string; memory_mb?: number; containers?: WorkloadContainer[] }; onChoose: (deviceId: string) => void }) {
  const [list, setList] = useState<WorkloadPlacement[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const compare = async () => {
    setBusy(true);
    setError("");
    try {
      const { placements } = await api.findWorkloadPlacement(demand());
      setList(placements);
    } catch (err) {
      setError(errorText(err, err instanceof Error ? err.message : "The devices could not be compared"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2 text-sm text-foreground">
        <span>
          It will run on <span className="font-medium">{device.name}</span>.
        </span>
        <Button variant="secondary" size="xs" loading={busy} onClick={() => void compare()}>
          {list ? "Compare again" : "Find the best device"}
        </Button>
      </div>
      <FormError>{error}</FormError>
      {list && (
        <ul className="border-t border-border" aria-label="Devices for this app">
          {list.map((p) => (
            <li key={p.device_id} className="flex items-center gap-3 border-b border-border py-2.5">
              <div className="min-w-0 flex-1">
                <p className={cn("flex flex-wrap items-center gap-2 text-sm font-medium", p.fits ? "text-foreground" : "text-muted-foreground")}>
                  {p.device_name} {p.recommended && <Badge tone="success">Best fit</Badge>}
                </p>
                <p className="text-sm break-words text-muted-foreground">{facts(p)}</p>
              </div>
              {p.device_id === device.id ? (
                <span className="shrink-0 text-sm text-muted-foreground">Chosen</span>
              ) : (
                p.fits && (
                  <Button size="xs" variant="secondary" aria-label={`Choose ${p.device_name}`} onClick={() => onChoose(p.device_id)}>
                    Choose
                  </Button>
                )
              )}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
