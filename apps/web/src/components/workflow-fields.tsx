"use client";

import React, { useState } from "react";
import type { Device, WorkflowConditions, WorkflowStep, WorkflowTrigger } from "@compute-hub/api-client";
import { Button, Input, Label } from "@compute-hub/ui";
import { Modal } from "@/components/modal";

export const selectClass = "flex h-9 w-full min-w-0 rounded-lg border border-border bg-background px-2.5 text-sm text-foreground";

const appsOf = (d?: Device) => d?.services.find((s) => s.id === "app")?.apps ?? [];
const containersOf = (d?: Device) => d?.services.find((s) => s.id === "docker")?.containers ?? [];

/** Picks a service and, where it needs one, the app, container or model. */
export function ServiceFields({
  device,
  value,
  needsModel,
  onChange,
}: {
  device?: Device;
  value: { service?: string; target?: string };
  needsModel?: boolean;
  onChange: (patch: { service: string; target?: string }) => void;
}) {
  const service = value.service || "ollama";
  const options =
    service === "app"
      ? appsOf(device).map((a) => ({ id: a.id, name: a.name }))
      : service === "docker"
        ? containersOf(device).map((c) => ({ id: c.id, name: c.name }))
        : null;
  return (
    <>
      <select
        aria-label="Service"
        value={service}
        onChange={(e) => onChange({ service: e.target.value, target: undefined })}
        className={selectClass}
      >
        <option value="app">Registered app</option>
        <option value="docker">Docker container</option>
        <option value="ollama">Ollama</option>
      </select>
      {options && (
        <select
          aria-label={service === "app" ? "App" : "Container"}
          required
          value={value.target ?? ""}
          onChange={(e) => onChange({ service, target: e.target.value })}
          className={selectClass}
        >
          <option value="">{options.length ? "Select…" : `No ${service === "app" ? "apps" : "containers"} reported`}</option>
          {value.target && !options.some((o) => o.id === value.target) && (
            <option value={value.target}>{value.target} (not reported now)</option>
          )}
          {options.map((o) => (
            <option key={o.id} value={o.id}>
              {o.name}
            </option>
          ))}
        </select>
      )}
      {needsModel && (
        <Input
          required
          value={value.target ?? ""}
          onChange={(e) => onChange({ service, target: e.target.value })}
          placeholder="Model tag (e.g. llama3.2:3b)"
        />
      )}
    </>
  );
}

export type RunMode = "manual" | "interval" | WorkflowTrigger["type"];

export interface Automation {
  mode: RunMode;
  intervalMin: number;
  trigger: WorkflowTrigger;
  conditions: WorkflowConditions;
}

export const emptyAutomation: Automation = {
  mode: "manual",
  intervalMin: 60,
  trigger: { type: "daily", time: "23:00" },
  conditions: {},
};

export function automationPayload(a: Automation) {
  const event = a.mode !== "manual" && a.mode !== "interval";
  const c = a.conditions;
  const conditions: WorkflowConditions = {
    days: c.days?.length ? c.days : undefined,
    from: c.from && c.to ? c.from : undefined,
    to: c.from && c.to ? c.to : undefined,
    device_online: c.device_online || undefined,
  };
  const t = a.trigger;
  return {
    schedule_kind: a.mode === "interval" ? ("interval" as const) : ("manual" as const),
    schedule_interval_minutes: a.mode === "interval" ? a.intervalMin : undefined,
    trigger: event
      ? a.mode === "daily"
        ? { type: a.mode, time: t.time || "23:00" }
        : a.mode === "service_stopped"
          ? { type: a.mode, device_id: t.device_id, service: t.service || "ollama", target: t.target }
          : { type: a.mode as WorkflowTrigger["type"], device_id: t.device_id }
      : null,
    conditions: event && Object.values(conditions).some(Boolean) ? conditions : null,
  };
}

const DAYS = [1, 2, 3, 4, 5, 6, 0];
const DAY_NAMES = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];

/** When a workflow runs by itself, and under which conditions. */
export function AutomationFields({
  value,
  devices,
  timezone,
  onChange,
}: {
  value: Automation;
  devices: Device[];
  timezone: string;
  onChange: (next: Automation) => void;
}) {
  const { mode, trigger, conditions } = value;
  const setTrigger = (patch: Partial<WorkflowTrigger>) => onChange({ ...value, trigger: { ...trigger, ...patch } });
  const setCond = (patch: Partial<WorkflowConditions>) => onChange({ ...value, conditions: { ...conditions, ...patch } });
  const event = mode !== "manual" && mode !== "interval";
  const needsDevice = mode === "device_online" || mode === "device_offline" || mode === "service_stopped";
  return (
    <div className="space-y-2 rounded-lg border border-border p-3">
      <Label htmlFor="wf-when">Runs</Label>
      <div className="grid gap-2 sm:grid-cols-2">
        <select
          id="wf-when"
          value={mode}
          onChange={(e) => onChange({ ...value, mode: e.target.value as RunMode })}
          className={selectClass}
        >
          <option value="manual">Only when I start it</option>
          <option value="interval">Every few minutes</option>
          <option value="daily">Daily at a time</option>
          <option value="device_online">When a device comes online</option>
          <option value="device_offline">When a device goes offline</option>
          <option value="service_stopped">When a program stops</option>
        </select>
        {mode === "interval" && (
          <Input
            type="number"
            aria-label="Minutes between runs"
            min={5}
            max={10080}
            value={value.intervalMin}
            onChange={(e) => onChange({ ...value, intervalMin: Number(e.target.value) || 60 })}
          />
        )}
        {mode === "daily" && (
          <Input
            type="time"
            aria-label={`Time of day (${timezone})`}
            required
            value={trigger.time ?? "23:00"}
            onChange={(e) => setTrigger({ time: e.target.value })}
          />
        )}
        {needsDevice && (
          <select
            aria-label="Trigger device"
            required
            value={trigger.device_id ?? ""}
            onChange={(e) => setTrigger({ device_id: e.target.value, target: undefined })}
            className={selectClass}
          >
            <option value="">Select device…</option>
            {devices.map((d) => (
              <option key={d.id} value={d.id}>
                {d.name}
              </option>
            ))}
          </select>
        )}
        {mode === "service_stopped" && (
          <ServiceFields device={devices.find((d) => d.id === trigger.device_id)} value={trigger} onChange={setTrigger} />
        )}
      </div>

      {event && (
        <details className="text-sm" open={Boolean(conditions.days?.length || conditions.from || conditions.device_online)}>
          <summary className="cursor-pointer py-1 text-xs font-medium text-muted-foreground">
            Only if… (times in {timezone})
          </summary>
          <div className="mt-2 space-y-2">
            <div className="flex flex-wrap gap-1" role="group" aria-label="Weekdays">
              {DAYS.map((d) => {
                const on = conditions.days?.includes(d) ?? false;
                return (
                  <Button
                    key={d}
                    size="xs"
                    variant={on ? "default" : "outline"}
                    aria-pressed={on}
                    onClick={() =>
                      setCond({ days: on ? conditions.days?.filter((x) => x !== d) : [...(conditions.days ?? []), d] })
                    }
                  >
                    {DAY_NAMES[d]}
                  </Button>
                );
              })}
            </div>
            <div className="grid grid-cols-2 gap-2">
              <Input type="time" aria-label="From" value={conditions.from ?? ""} onChange={(e) => setCond({ from: e.target.value })} />
              <Input type="time" aria-label="To" value={conditions.to ?? ""} onChange={(e) => setCond({ to: e.target.value })} />
            </div>
            <select
              aria-label="Device that must be online"
              value={conditions.device_online ?? ""}
              onChange={(e) => setCond({ device_online: e.target.value })}
              className={selectClass}
            >
              <option value="">No device has to be online</option>
              {devices.map((d) => (
                <option key={d.id} value={d.id}>
                  {d.name} is online
                </option>
              ))}
            </select>
          </div>
        </details>
      )}
    </div>
  );
}

const MAX_APPS = 4; // wake + wait + sleep leave room for four start-and-check pairs

/** Builds "wake, start my apps, sleep when I'm done" as an ordinary workflow. */
export function SessionModal({
  open,
  devices,
  busy,
  error,
  onClose,
  onCreate,
}: {
  open: boolean;
  devices: Device[];
  busy: boolean;
  error: string;
  onClose: () => void;
  onCreate: (name: string, steps: WorkflowStep[]) => void;
}) {
  const [deviceId, setDeviceId] = useState("");
  const [picked, setPicked] = useState<string[]>([]);
  const [sleep, setSleep] = useState(true);
  const [idle, setIdle] = useState(20);

  const device = devices.find((d) => d.id === deviceId) ?? devices[0];
  const apps = appsOf(device);
  const hasOllama = device?.services.some((s) => s.id === "ollama");
  const choices = [
    ...apps.map((a) => ({ key: `app:${a.id}`, service: "app", target: a.id as string | undefined, name: a.name })),
    ...(hasOllama ? [{ key: "ollama:", service: "ollama", target: undefined, name: "Ollama" }] : []),
  ];
  const chosen = choices.filter((c) => picked.includes(c.key));
  const canStart = device?.capabilities.actions.includes("service_start") ?? false;
  const canSleep = device?.capabilities.actions.includes("sleep") ?? false;

  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    if (!device) return;
    const id = device.id;
    const steps: WorkflowStep[] = [
      { type: "wake_device", label: "Wake", device_id: id },
      { type: "wait_for_online", label: "Wait until online", device_id: id, timeout_seconds: 180 },
      ...chosen.flatMap<WorkflowStep>((c) => [
        { type: "service_action", label: `Start ${c.name}`, device_id: id, action_type: "service_start", service: c.service, target: c.target },
        { type: "wait_for_service", label: `${c.name} is running`, device_id: id, service: c.service, target: c.target, timeout_seconds: 120 },
      ]),
      ...(sleep && canSleep
        ? [{ type: "sleep_when_idle" as const, label: `Sleep after ${idle} idle min`, device_id: id, idle_minutes: idle }]
        : []),
    ];
    onCreate(`${device.name} session`, steps);
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="New session"
      description="Wake a device, start what you need, and let it sleep again when you're done."
    >
      <form onSubmit={submit} className="space-y-4">
        <div className="space-y-1">
          <Label htmlFor="se-device">Device</Label>
          <select
            id="se-device"
            value={device?.id ?? ""}
            onChange={(e) => {
              setDeviceId(e.target.value);
              setPicked([]);
            }}
            className={selectClass}
          >
            {devices.map((d) => (
              <option key={d.id} value={d.id}>
                {d.name}
              </option>
            ))}
          </select>
        </div>

        <fieldset className="space-y-1" disabled={!canStart}>
          <legend className="text-sm font-medium text-foreground">Start</legend>
          {choices.length === 0 || !canStart ? (
            <p className="text-xs text-muted-foreground">
              {canStart
                ? "No apps registered. On the device: compute-hub-agent app add --name \"T3 Code\" --path …"
                : "The agent on this device does not allow service control (--allow-service-control)."}
            </p>
          ) : (
            choices.map((c) => (
              <label key={c.key} className="flex min-h-9 items-center gap-2 text-sm text-foreground">
                <input
                  type="checkbox"
                  checked={picked.includes(c.key)}
                  disabled={!picked.includes(c.key) && picked.length >= MAX_APPS}
                  onChange={(e) => setPicked(e.target.checked ? [...picked, c.key] : picked.filter((k) => k !== c.key))}
                />
                {c.name}
              </label>
            ))
          )}
        </fieldset>

        <fieldset className="space-y-2">
          <label className="flex min-h-9 items-center gap-2 text-sm text-foreground">
            <input type="checkbox" checked={sleep && canSleep} disabled={!canSleep} onChange={(e) => setSleep(e.target.checked)} />
            Sleep when unused
          </label>
          {!canSleep ? (
            <p className="text-xs text-muted-foreground">Power actions are not enabled on this device (--allow-power-actions).</p>
          ) : (
            sleep && (
              <div className="flex items-center gap-2 text-sm text-muted-foreground">
                after
                <Input
                  type="number"
                  aria-label="Idle minutes"
                  min={1}
                  max={240}
                  value={idle}
                  onChange={(e) => setIdle(Number(e.target.value) || 20)}
                  className="w-20"
                />
                idle minutes
              </div>
            )
          )}
          {sleep && canSleep && (
            <p className="text-xs text-muted-foreground">
              Stays awake while a terminal, screen view or tunnel is in use, the CPU is busy or someone is at the keyboard.
              Cancel the job to keep it awake.
            </p>
          )}
        </fieldset>

        {error && <p className="rounded-lg border border-danger/25 bg-danger/10 px-3 py-2 text-xs text-danger">{error}</p>}

        <div className="flex justify-end gap-2">
          <Button variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" loading={busy} disabled={!device}>
            Create session
          </Button>
        </div>
      </form>
    </Modal>
  );
}
