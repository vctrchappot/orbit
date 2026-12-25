"use client";

import React from "react";
import type { Device } from "@compute-hub/api-client";

/** A list of devices to tick, with the reason where one cannot be chosen. */
export function DeviceChecks({
  legend,
  devices,
  value,
  onChange,
  blocked,
}: {
  legend: string;
  devices: Device[];
  value: string[];
  onChange: (ids: string[]) => void;
  blocked?: (d: Device) => string | null;
}) {
  return (
    <fieldset>
      <legend className="text-xs font-medium text-foreground/90">{legend}</legend>
      <ul className="mt-1.5 divide-y divide-border border-y border-border">
        {devices.map((d) => {
          const checked = value.includes(d.id);
          const why = checked ? null : (blocked?.(d) ?? null);
          return (
            <li key={d.id}>
              <label className="flex min-h-10 items-center justify-between gap-3 py-1.5 text-sm">
                <span className="min-w-0">
                  <span className={why ? "text-muted-foreground" : "text-foreground"}>{d.name}</span>
                  {why && <span className="block text-xs text-muted-foreground">{why}</span>}
                </span>
                <input
                  type="checkbox"
                  className="h-5 w-5 shrink-0"
                  checked={checked}
                  disabled={why !== null}
                  onChange={() => onChange(checked ? value.filter((v) => v !== d.id) : [...value, d.id])}
                />
              </label>
            </li>
          );
        })}
        {devices.length === 0 && <li className="py-2.5 text-sm text-muted-foreground">No devices yet.</li>}
      </ul>
    </fieldset>
  );
}
