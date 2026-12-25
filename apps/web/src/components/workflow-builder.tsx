"use client";

import React, { useEffect, useMemo, useState } from "react";
import { ArrowUp, Plus, X } from "lucide-react";
import type { Workflow, WorkflowStep, WorkflowStepType, WorkflowTemplate } from "@compute-hub/api-client";
import { Button, Field, Input, Label, Select } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { errorText } from "@/lib/use-automations";
import { stepText } from "@/lib/workflows";
import { useApp } from "@/components/app-provider";
import { Modal } from "@/components/modal";
import { AutomationFields, ServiceFields, automationPayload, emptyAutomation, type Automation } from "@/components/workflow-fields";

const MAX_STEPS = 12;

const STEP_TYPES: Array<{ value: WorkflowStepType; label: string }> = [
  { value: "wake_device", label: "Wake a device" },
  { value: "wait_for_online", label: "Wait until a device is online" },
  { value: "service_action", label: "Start or stop a program" },
  { value: "wait_for_service", label: "Wait until a program runs" },
  { value: "device_action", label: "Do something on a device" },
  { value: "sleep_when_idle", label: "Let a device sleep when unused" },
  { value: "delay", label: "Wait a moment" },
  { value: "notify", label: "Notify me" },
];

const DEVICE_ACTIONS = [
  { value: "ping_agent", label: "Ping" },
  { value: "refresh_metrics", label: "Refresh measurements" },
  { value: "lock_screen", label: "Lock the screen" },
  { value: "sleep", label: "Sleep (asks first)" },
  { value: "restart", label: "Restart (admins, asks first)" },
  { value: "shutdown", label: "Shut down (admins, asks first)" },
];

const SERVICE_ACTIONS = [
  { value: "service_start", label: "Start" },
  { value: "service_stop", label: "Stop (asks first)" },
  { value: "service_restart", label: "Restart (asks first)" },
  { value: "model_unload", label: "Unload a model (asks first)" },
];

type Target = { device_id?: string; service?: string; target?: string };

export type BuilderStart = { workflow?: Workflow; template?: WorkflowTemplate };

function initial(start: BuilderStart, defaultDeviceId: string) {
  const { workflow: wf, template: tpl } = start;
  if (wf) {
    const auto: Automation = {
      mode: wf.trigger?.type ?? wf.schedule_kind,
      intervalMin: wf.schedule_interval_minutes ?? 60,
      trigger: wf.trigger ?? emptyAutomation.trigger,
      conditions: wf.conditions ?? {},
    };
    return { name: wf.name, description: wf.description, auto, steps: wf.steps.map((s) => ({ ...s })) };
  }
  if (tpl) {
    const auto: Automation = {
      ...emptyAutomation,
      mode: tpl.trigger?.type ?? "manual",
      trigger: tpl.trigger ?? emptyAutomation.trigger,
      conditions: tpl.conditions ?? {},
    };
    const steps = tpl.steps.map((s) => (s.type === "delay" || s.type === "notify" ? { ...s } : { ...s, device_id: s.device_id || defaultDeviceId }));
    return { name: tpl.name, description: tpl.description, auto, steps };
  }
  const steps: WorkflowStep[] = [{ type: "wake_device", device_id: defaultDeviceId }];
  return { name: "", description: "", auto: emptyAutomation, steps };
}

/** Creates or edits one workflow. Mount it with a new key for every opening. */
export function WorkflowBuilder({
  start,
  timezone,
  onClose,
  onSaved,
}: {
  start: BuilderStart;
  timezone: string;
  onClose: () => void;
  onSaved: () => Promise<void>;
}) {
  const { devices, toast } = useApp();
  const realDevices = useMemo(() => devices.filter((d) => !d.is_demo), [devices]);
  const deviceMap = useMemo(() => new Map(devices.map((d) => [d.id, d])), [devices]);
  const defaultDeviceId = realDevices[0]?.id ?? "";
  const [first] = useState(() => initial(start, defaultDeviceId));
  const [name, setName] = useState(first.name);
  const [description, setDescription] = useState(first.description);
  const [auto, setAuto] = useState<Automation>(first.auto);
  const [steps, setSteps] = useState<WorkflowStep[]>(first.steps);
  const [saving, setSaving] = useState(false);
  const [formErr, setFormErr] = useState("");
  const editing = start.workflow;
  const fromTemplate = Boolean(start.template);

  /** In a template, another device or app is meant for every step that used the old one. */
  const retarget = (old: Target, patch: Target) => {
    const nameOf = (deviceId?: string, target?: string) =>
      target === undefined
        ? deviceMap.get(deviceId ?? "")?.name
        : deviceMap.get(deviceId ?? "")?.services.find((s) => s.id === "app")?.apps?.find((a) => a.id === target)?.name;
    const newDevice = patch.device_id && patch.device_id !== old.device_id ? patch.device_id : undefined;
    const newTarget = patch.target !== undefined && patch.target !== old.target ? patch.target : undefined;
    const from = newDevice ? nameOf(old.device_id) : nameOf(old.device_id, old.target ?? "");
    const to = newDevice ? nameOf(newDevice) : nameOf(old.device_id, newTarget ?? "");
    const text = (s?: string) => (s && from && to ? s.replaceAll(from, to) : s);
    const move = <T extends Target>(s: T): T => {
      if (newDevice) return s.device_id === old.device_id ? { ...s, device_id: newDevice } : s;
      const same = s.device_id === old.device_id && s.service === old.service && (s.target ?? "") === (old.target ?? "");
      return newTarget !== undefined && same ? { ...s, target: newTarget } : s;
    };
    if (!newDevice && newTarget === undefined) return;
    setSteps((prev) => prev.map((s) => ({ ...move(s), label: text(s.label), message: text(s.message) })));
    setAuto((prev) => ({
      ...prev,
      trigger: move(prev.trigger),
      conditions:
        newDevice && prev.conditions.device_online === old.device_id
          ? { ...prev.conditions, device_online: newDevice }
          : prev.conditions,
    }));
  };

  const changeAutomation = (next: Automation) => {
    setAuto(next);
    if (fromTemplate && next.mode === auto.mode) retarget(auto.trigger, next.trigger);
  };

  const updateStep = (idx: number, patch: Partial<WorkflowStep>) => {
    if (fromTemplate && !patch.type) retarget(steps[idx], patch);
    setSteps((prev) =>
      prev.map((s, i) => {
        if (i !== idx) return s;
        const next = { ...s, ...patch };
        // A label describes the old choice; a new one is written when saving.
        const changed = (["type", "device_id", "action_type", "service", "target"] as const).some((k) => k in patch && patch[k] !== s[k]);
        if (changed && (!fromTemplate || patch.type || patch.action_type || patch.service)) next.label = undefined;
        if (patch.type && patch.type !== s.type) {
          next.action_type =
            patch.type === "device_action"
              ? "refresh_metrics"
              : patch.type === "service_action"
                ? "service_start"
                : undefined;
          next.service = patch.type === "service_action" || patch.type === "wait_for_service" ? "app" : undefined;
          next.target = undefined;
          next.timeout_seconds =
            patch.type === "wait_for_online" ? 90 : patch.type === "wait_for_service" ? 120 : undefined;
          next.idle_minutes = patch.type === "sleep_when_idle" ? 20 : undefined;
          next.delay_seconds = patch.type === "delay" ? 5 : undefined;
          next.message = patch.type === "notify" ? "Workflow step complete." : undefined;
          next.device_id =
            patch.type === "delay" || patch.type === "notify"
              ? undefined
              : s.device_id || defaultDeviceId;
        }
        return next;
      })
    );
  };

  const moveUp = (idx: number) => {
    setSteps((prev) => {
      const next = [...prev];
      [next[idx - 1], next[idx]] = [next[idx], next[idx - 1]];
      return next;
    });
  };

  const armsSleep = auto.mode !== "manual" && steps.some((s) => s.type === "sleep_when_idle");

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    setFormErr("");
    const cleanedSteps = steps.map((s) => {
      const out: WorkflowStep = { type: s.type, label: stepText(s, deviceMap) };
      if (s.type !== "delay" && s.type !== "notify" && s.device_id) out.device_id = s.device_id;
      if (s.type === "device_action" || s.type === "service_action") out.action_type = s.action_type;
      if (s.type === "sleep_when_idle") out.idle_minutes = s.idle_minutes || 20;
      if (s.type === "wait_for_service") out.timeout_seconds = s.timeout_seconds || 120;
      if (s.type === "service_action" || s.type === "wait_for_service") {
        out.service = s.service || "app";
        if (s.target?.trim()) out.target = s.target.trim();
      }
      if (s.type === "wait_for_online") out.timeout_seconds = s.timeout_seconds || 90;
      if (s.type === "delay") out.delay_seconds = s.delay_seconds || 5;
      if (s.type === "notify") out.message = s.message?.trim() || "Workflow complete.";
      return out;
    });

    try {
      const payload = {
        name: name.trim(),
        description: description.trim(),
        steps: cleanedSteps,
        ...automationPayload(auto),
        // The note under the form says what saving arms.
        confirm: armsSleep,
      };
      if (editing) await api.updateWorkflow(editing.id, payload);
      else await api.createWorkflow({ ...payload, trigger: payload.trigger ?? undefined, conditions: payload.conditions ?? undefined });
      toast(editing ? "Workflow saved" : "Workflow created", "success");
      await onSaved();
      onClose();
    } catch (err) {
      setFormErr(errorText(err, "Could not save the workflow"));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Modal
      open
      onClose={onClose}
      title={editing ? "Edit workflow" : "New workflow"}
      className="sm:max-w-2xl"
      footer={
        <>
          <Button variant="outline" onClick={onClose} disabled={saving}>
            Cancel
          </Button>
          <Button type="submit" form="wf-form" loading={saving}>
            {editing ? "Save" : "Create workflow"}
          </Button>
        </>
      }
    >
      <form id="wf-form" onSubmit={(e) => void save(e)} className="space-y-6">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Name" htmlFor="wf-name">
            <Input id="wf-name" data-autofocus required value={name} onChange={(e) => setName(e.target.value)} placeholder="Gaming session" />
          </Field>
          <Field label="Note (optional)" htmlFor="wf-desc">
            <Input id="wf-desc" value={description} onChange={(e) => setDescription(e.target.value)} />
          </Field>
        </div>

        <AutomationFields value={auto} devices={realDevices} timezone={timezone} onChange={changeAutomation} />

        <div>
          <Label>Steps</Label>
          <ol className="mt-1.5 border-t border-border">
            {steps.map((s, idx) => (
              <li key={idx} className="flex gap-3 border-b border-border py-3">
                <span className="w-4 shrink-0 pt-1.5 text-sm text-muted-foreground tabular-nums max-sm:pt-2.5">{idx + 1}</span>
                <div className="grid min-w-0 flex-1 gap-2 sm:grid-cols-2">
                  <Select aria-label={`Step ${idx + 1}`} value={s.type} onChange={(e) => updateStep(idx, { type: e.target.value as WorkflowStepType })}>
                    {STEP_TYPES.map((t) => (
                      <option key={t.value} value={t.value}>
                        {t.label}
                      </option>
                    ))}
                  </Select>

                  {s.type !== "delay" && s.type !== "notify" && (
                    <Select aria-label="Device" required value={s.device_id ?? ""} onChange={(e) => updateStep(idx, { device_id: e.target.value })}>
                      <option value="">Select a device…</option>
                      {realDevices.map((d) => (
                        <option key={d.id} value={d.id}>
                          {d.name}
                        </option>
                      ))}
                    </Select>
                  )}

                  {s.type === "device_action" && (
                    <Select aria-label="Action" value={s.action_type ?? "refresh_metrics"} onChange={(e) => updateStep(idx, { action_type: e.target.value })}>
                      {DEVICE_ACTIONS.map((a) => (
                        <option key={a.value} value={a.value}>
                          {a.label}
                        </option>
                      ))}
                    </Select>
                  )}

                  {s.type === "service_action" && (
                    <Select aria-label="Action" value={s.action_type ?? "service_start"} onChange={(e) => updateStep(idx, { action_type: e.target.value })}>
                      {SERVICE_ACTIONS.map((a) => (
                        <option key={a.value} value={a.value}>
                          {a.label}
                        </option>
                      ))}
                    </Select>
                  )}

                  {(s.type === "service_action" || s.type === "wait_for_service") && (
                    <ServiceFields
                      device={deviceMap.get(s.device_id ?? "")}
                      value={s}
                      needsModel={s.action_type === "model_unload"}
                      onChange={(patch) => updateStep(idx, patch)}
                    />
                  )}

                  {s.type === "sleep_when_idle" && (
                    <NumberField label="after" unit="unused minutes" min={1} max={240} value={s.idle_minutes ?? 20} onChange={(v) => updateStep(idx, { idle_minutes: v })} />
                  )}
                  {s.type === "wait_for_online" && (
                    <NumberField label="at most" unit="seconds" min={5} max={600} value={s.timeout_seconds ?? 90} onChange={(v) => updateStep(idx, { timeout_seconds: v })} />
                  )}
                  {s.type === "wait_for_service" && (
                    <NumberField label="at most" unit="seconds" min={5} max={600} value={s.timeout_seconds ?? 120} onChange={(v) => updateStep(idx, { timeout_seconds: v })} />
                  )}
                  {s.type === "delay" && (
                    <NumberField label="for" unit="seconds" min={1} max={300} value={s.delay_seconds ?? 5} onChange={(v) => updateStep(idx, { delay_seconds: v, label: undefined })} />
                  )}
                  {s.type === "notify" && (
                    <Input aria-label="Message" value={s.message ?? ""} onChange={(e) => updateStep(idx, { message: e.target.value })} placeholder="Message" />
                  )}
                </div>
                <div className="flex shrink-0 flex-col max-sm:gap-1 sm:flex-row">
                  <Button variant="ghost" size="icon-sm" disabled={idx === 0} onClick={() => moveUp(idx)} aria-label={`Move step ${idx + 1} up`}>
                    <ArrowUp className="h-3.5 w-3.5" />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    disabled={steps.length === 1}
                    onClick={() => setSteps((prev) => prev.filter((_, i) => i !== idx))}
                    aria-label={`Remove step ${idx + 1}`}
                  >
                    <X className="h-3.5 w-3.5" />
                  </Button>
                </div>
              </li>
            ))}
          </ol>
          <Button
            variant="ghost"
            className="mt-2 -ml-2"
            disabled={steps.length >= MAX_STEPS}
            onClick={() => setSteps((prev) => [...prev, { type: "notify", message: "Done." }])}
          >
            <Plus className="h-3.5 w-3.5" /> {steps.length >= MAX_STEPS ? `At most ${MAX_STEPS} steps` : "Add step"}
          </Button>
        </div>

        {armsSleep && (
          <p className="text-sm text-warning">Once saved, this puts the device to sleep on its own whenever it runs and the device is unused.</p>
        )}
        {formErr && (
          <p role="alert" className="text-sm text-danger">
            {formErr}
          </p>
        )}
      </form>
    </Modal>
  );
}

function NumberField({
  label,
  unit,
  value,
  min,
  max,
  onChange,
}: {
  label: string;
  unit: string;
  value: number;
  min: number;
  max: number;
  onChange: (v: number) => void;
}) {
  // Kept as text, so the field can be emptied while typing.
  const [text, setText] = useState(String(value));
  useEffect(() => {
    setText((t) => (Number(t) === value ? t : String(value)));
  }, [value]);
  return (
    <label className="flex items-center gap-2 text-sm text-muted-foreground">
      {label}
      <Input
        type="number"
        required
        min={min}
        max={max}
        value={text}
        onChange={(e) => {
          setText(e.target.value);
          if (Number(e.target.value) > 0) onChange(Number(e.target.value));
        }}
        className="w-20"
      />
      {unit}
    </label>
  );
}
