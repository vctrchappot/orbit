"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import Link from "next/link";
import {
  Bell,
  Clock,
  GitBranch,
  Play,
  Plus,
  ShieldAlert,
  Sparkles,
  Trash2,
  X,
} from "lucide-react";
import {
  ApiError,
  formatRelativeTime,
  type Workflow,
  type WorkflowStep,
  type WorkflowStepType,
  type WorkflowTemplate,
} from "@compute-hub/api-client";
import {
  Badge,
  Button,
  Card,
  EmptyState,
  Input,
  Label,
  SectionHeader,
  SegmentedControl,
} from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { ConfirmModal, Modal } from "@/components/modal";
import {
  AutomationFields,
  ServiceFields,
  SessionModal,
  automationPayload,
  emptyAutomation,
  type Automation,
} from "@/components/workflow-fields";

const STEP_TYPES: Array<{ value: WorkflowStepType; label: string }> = [
  { value: "device_action", label: "Device Action" },
  { value: "service_action", label: "Service Action" },
  { value: "wake_device", label: "Wake-on-LAN" },
  { value: "wait_for_online", label: "Wait for Agent Online" },
  { value: "delay", label: "Delay" },
  { value: "notify", label: "Send Notification" },
  { value: "wait_for_service", label: "Wait Until Running" },
  { value: "sleep_when_idle", label: "Sleep When Idle" },
];

const DEVICE_ACTIONS = [
  { value: "ping_agent", label: "Ping Agent" },
  { value: "refresh_metrics", label: "Refresh Metrics" },
  { value: "lock_screen", label: "Lock Screen" },
  { value: "sleep", label: "Sleep (Confirm)" },
  { value: "restart", label: "Restart (Admin, Confirm)" },
  { value: "shutdown", label: "Shut Down (Admin, Confirm)" },
];

function triggerLabel(wf: Workflow, name: (id?: string) => string) {
  const t = wf.trigger;
  if (!t) return "";
  if (t.type === "daily") return `Daily ${t.time}`;
  if (t.type === "device_online") return `When ${name(t.device_id)} comes online`;
  if (t.type === "device_offline") return `When ${name(t.device_id)} goes offline`;
  return `When a program stops on ${name(t.device_id)}`;
}

const SERVICE_ACTIONS = [
  { value: "service_start", label: "Start Service" },
  { value: "service_stop", label: "Stop Service (Confirm)" },
  { value: "service_restart", label: "Restart Service (Confirm)" },
  { value: "model_unload", label: "Unload Ollama Model (Confirm)" },
];

type Target = { device_id?: string; service?: string; target?: string };

export default function WorkflowsPage() {
  const { devices, user, lastEvent, toast } = useApp();
  const realDevices = useMemo(() => devices.filter((d) => !d.is_demo), [devices]);
  const deviceMap = useMemo(() => new Map(devices.map((d) => [d.id, d])), [devices]);
  const isAdmin = user?.role === "admin";
  const canOperate = isAdmin || user?.role === "operator";

  const [workflows, setWorkflows] = useState<Workflow[]>([]);
  const [templates, setTemplates] = useState<WorkflowTemplate[]>([]);
  const [category, setCategory] = useState("All");
  const [fromTemplate, setFromTemplate] = useState(false);
  const [webhookSet, setWebhookSet] = useState(false);
  const [loading, setLoading] = useState(true);
  const [notifPerm, setNotifPerm] = useState<string>("default");

  const [builderOpen, setBuilderOpen] = useState(false);
  const [editing, setEditing] = useState<Workflow | null>(null);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [auto, setAuto] = useState<Automation>(emptyAutomation);
  const [timezone, setTimezone] = useState("server time");
  const [sessionOpen, setSessionOpen] = useState(false);
  const [steps, setSteps] = useState<WorkflowStep[]>([]);
  const [saving, setSaving] = useState(false);
  const [formErr, setFormErr] = useState("");

  const [confirmRun, setConfirmRun] = useState<Workflow | null>(null);
  const [confirmDelete, setConfirmDelete] = useState<Workflow | null>(null);
  const [busyId, setBusyId] = useState<string | null>(null);

  useEffect(() => {
    if (typeof window !== "undefined" && "Notification" in window) {
      setNotifPerm(Notification.permission);
    }
  }, []);

  const load = useCallback(async () => {
    try {
      const res = await api.listWorkflows();
      setWorkflows(res.workflows);
      setTemplates(res.templates);
      setWebhookSet(res.webhook_set);
      setTimezone(res.server_timezone);
    } catch {
      // handled gracefully
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  useEffect(() => {
    if (lastEvent?.type === "workflow.updated" || lastEvent?.type === "workflow.deleted") {
      load();
    }
  }, [lastEvent, load]);

  const defaultDeviceId = useMemo(() => {
    const mac = realDevices.find((d) => d.os.toLowerCase() === "darwin");
    return mac?.id ?? realDevices[0]?.id ?? "";
  }, [realDevices]);

  const openNew = (tpl?: WorkflowTemplate) => {
    setEditing(null);
    setFormErr("");
    setFromTemplate(Boolean(tpl));
    if (tpl) {
      setName(tpl.name);
      setDescription(tpl.description);
      setAuto({
        ...emptyAutomation,
        mode: tpl.trigger?.type ?? "manual",
        trigger: tpl.trigger ?? emptyAutomation.trigger,
        conditions: tpl.conditions ?? {},
      });
      setSteps(tpl.steps.map((s) => (s.type === "delay" || s.type === "notify" ? { ...s } : { ...s, device_id: s.device_id || defaultDeviceId })));
    } else {
      setName("");
      setDescription("");
      setAuto(emptyAutomation);
      setSteps([
        {
          type: "device_action",
          label: "Refresh metrics",
          device_id: defaultDeviceId,
          action_type: "refresh_metrics",
        },
        {
          type: "notify",
          label: "Notify ready",
          message: "Workflow completed.",
        },
      ]);
    }
    setBuilderOpen(true);
  };

  const openEdit = (wf: Workflow) => {
    setEditing(wf);
    setFromTemplate(false);
    setFormErr("");
    setName(wf.name);
    setDescription(wf.description);
    setAuto({
      mode: wf.trigger?.type ?? wf.schedule_kind,
      intervalMin: wf.schedule_interval_minutes ?? 60,
      trigger: wf.trigger ?? emptyAutomation.trigger,
      conditions: wf.conditions ?? {},
    });
    setSteps(wf.steps.map((s) => ({ ...s })));
    setBuilderOpen(true);
  };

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

  const addStep = () => {
    if (steps.length >= 12) return;
    setSteps((prev) => [
      ...prev,
      { type: "notify", label: "Notify", message: "Done." },
    ]);
  };

  const removeStep = (idx: number) => {
    setSteps((prev) => prev.filter((_, i) => i !== idx));
  };

  const armsSleep = auto.mode !== "manual" && steps.some((s) => s.type === "sleep_when_idle");

  const createSession = async (sessionName: string, sessionSteps: WorkflowStep[]) => {
    setSaving(true);
    setFormErr("");
    try {
      await api.createWorkflow({ name: sessionName, steps: sessionSteps });
      toast("Session created. Press Run to start it.", "success");
      setSessionOpen(false);
      await load();
    } catch (err) {
      setFormErr(err instanceof ApiError ? err.message : "Failed to create session");
    } finally {
      setSaving(false);
    }
  };

  const saveWorkflow = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    setFormErr("");
    const cleanedSteps = steps.map((s) => {
      const out: WorkflowStep = { type: s.type };
      if (s.label?.trim()) out.label = s.label.trim();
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
      if (editing) {
        await api.updateWorkflow(editing.id, payload);
        toast("Workflow updated", "success");
      } else {
        await api.createWorkflow({
          ...payload,
          trigger: payload.trigger ?? undefined,
          conditions: payload.conditions ?? undefined,
        });
        toast("Workflow created", "success");
      }
      setBuilderOpen(false);
      await load();
    } catch (err) {
      setFormErr(err instanceof ApiError ? err.message : "Failed to save workflow");
    } finally {
      setSaving(false);
    }
  };

  const runWorkflow = async (wf: Workflow, confirm: boolean) => {
    setBusyId(wf.id);
    try {
      const res = await api.runWorkflow(wf.id, confirm);
      toast(`Started "${wf.name}" (Job ${res.job.id.slice(0, 12)})`, "success");
      setConfirmRun(null);
      await load();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Failed to start workflow", "error");
    } finally {
      setBusyId(null);
    }
  };

  const toggleEnabled = async (wf: Workflow) => {
    setBusyId(wf.id);
    try {
      await api.updateWorkflow(wf.id, { enabled: !wf.enabled });
      await load();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Failed to update workflow", "error");
    } finally {
      setBusyId(null);
    }
  };

  const deleteWorkflow = async (wf: Workflow) => {
    setBusyId(wf.id);
    try {
      await api.deleteWorkflow(wf.id);
      toast("Workflow deleted", "success");
      setConfirmDelete(null);
      await load();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Failed to delete workflow", "error");
    } finally {
      setBusyId(null);
    }
  };

  const requestNotifPermission = async () => {
    if (typeof window === "undefined" || !("Notification" in window)) return;
    const perm = await Notification.requestPermission();
    setNotifPerm(perm);
    if (perm === "granted") {
      toast("Browser / PWA notifications enabled", "success");
    }
  };

  return (
    <div className="space-y-6">
      <SectionHeader
        title="Workflows"
        description="Declarative multi-step automation composed strictly from allowlisted Orbit operations."
        actions={
          <>
            {notifPerm === "default" && (
              <Button variant="outline" size="sm" onClick={requestNotifPermission}>
                <Bell className="h-3.5 w-3.5" /> Enable Alerts
              </Button>
            )}
            {canOperate && (
              <>
                <Button
                  size="sm"
                  disabled={realDevices.length === 0}
                  onClick={() => {
                    setFormErr("");
                    setSessionOpen(true);
                  }}
                >
                  <Play className="h-3.5 w-3.5" /> New Session
                </Button>
                <Button variant="outline" size="sm" onClick={() => openNew()}>
                  <Plus className="h-3.5 w-3.5" /> New Workflow
                </Button>
              </>
            )}
          </>
        }
      />

      {realDevices.length === 0 && (
        <div className="flex items-start gap-2.5 rounded-xl border border-warning/30 bg-warning/10 px-4 py-3 text-xs text-warning-foreground">
          <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0" />
          <p>
            Workflows only target enrolled real devices (demo devices cannot be automated).{" "}
            <Link href="/devices" className="font-medium underline underline-offset-4">
              Enroll your MacBook Pro first
            </Link>
            .
          </p>
        </div>
      )}

      {/* Saved Workflows */}
      <section className="space-y-3">
        <div className="flex items-center justify-between">
          <h2 className="text-sm font-semibold text-foreground">Your Workflows</h2>
          <Link href="/jobs" className="text-xs font-medium text-muted-foreground hover:text-foreground">
            View running & past jobs →
          </Link>
        </div>

        {loading ? (
          <p className="py-8 text-center text-xs text-muted-foreground">Loading workflows…</p>
        ) : workflows.length === 0 ? (
          <EmptyState
            icon={<GitBranch className="h-5 w-5" />}
            title="No workflows created yet"
            description="Start from one of the templates below or build a custom multi-step workflow."
          />
        ) : (
          <div className="grid gap-3 md:grid-cols-2">
            {workflows.map((wf) => (
              <Card key={wf.id} className="flex flex-col justify-between gap-4 p-4">
                <div className="space-y-2.5">
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <h3 className="truncate text-sm font-semibold text-foreground">{wf.name}</h3>
                        {wf.requires_confirm && <Badge tone="warning">Confirm</Badge>}
                        {wf.schedule_kind === "interval" && wf.schedule_interval_minutes && (
                          <Badge tone={wf.enabled ? "info" : "neutral"}>
                            <Clock className="h-3 w-3" />
                            Every {wf.schedule_interval_minutes}m
                          </Badge>
                        )}
                        {wf.trigger && (
                          <Badge tone={wf.enabled ? "info" : "neutral"}>
                            <Clock className="h-3 w-3" />
                            {triggerLabel(wf, (id) => (id && deviceMap.get(id)?.name) || "a device")}
                          </Badge>
                        )}
                      </div>
                      {wf.description && (
                        <p className="mt-0.5 text-xs text-muted-foreground">{wf.description}</p>
                      )}
                    </div>
                  </div>

                  <div className="flex flex-wrap gap-1.5">
                    {wf.steps.map((s, idx) => {
                      const devName = s.device_id ? deviceMap.get(s.device_id)?.name : null;
                      return (
                        <span
                          key={idx}
                          className="inline-flex items-center gap-1 rounded-md border border-border bg-muted/50 px-2 py-0.5 text-[11px] text-foreground"
                        >
                          <span className="text-muted-foreground">{idx + 1}.</span>
                          <span>{s.label || s.action_type || s.type}</span>
                          {devName && <span className="text-muted-foreground">({devName})</span>}
                        </span>
                      );
                    })}
                  </div>
                </div>

                <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-3 text-[11px] text-muted-foreground">
                  <span>
                    {wf.last_run_at ? `Last run ${formatRelativeTime(wf.last_run_at)}` : "Never run"}
                    {wf.enabled && wf.next_run_at ? ` · Next ${formatRelativeTime(wf.next_run_at)}` : ""}
                  </span>
                  <div className="flex items-center gap-1.5">
                    {canOperate && (
                      <>
                        <Button
                          size="xs"
                          loading={busyId === wf.id}
                          onClick={() =>
                            wf.requires_confirm ? setConfirmRun(wf) : runWorkflow(wf, false)
                          }
                        >
                          <Play className="h-3 w-3" /> Run
                        </Button>
                        <Button variant="outline" size="xs" onClick={() => openEdit(wf)}>
                          Edit
                        </Button>
                        {(wf.schedule_kind === "interval" || wf.trigger) && (
                          <Button variant="ghost" size="xs" onClick={() => toggleEnabled(wf)}>
                            {wf.enabled ? "Pause" : "Resume"}
                          </Button>
                        )}
                      </>
                    )}
                    {isAdmin && (
                      <Button
                        variant="ghost"
                        size="icon-sm"
                        className="text-muted-foreground hover:text-danger"
                        onClick={() => setConfirmDelete(wf)}
                        aria-label="Delete workflow"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    )}
                  </div>
                </div>
              </Card>
            ))}
          </div>
        )}
      </section>

      {/* Starter templates */}
      <section className="space-y-3">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Sparkles className="h-4 w-4 text-muted-foreground" />
            <h2 className="text-sm font-semibold text-foreground">Templates</h2>
          </div>
          <span className="text-[11px] text-muted-foreground">
            Notifications: {notifPerm === "granted" ? "PWA alerts ON" : "In-app toasts"}
            {webhookSet ? " + self-hosted webhook" : ""}
          </span>
        </div>

        <SegmentedControl
          label="Filter templates"
          value={category}
          onChange={setCategory}
          options={["All", ...new Set(templates.map((t) => t.category))].map((c) => ({ value: c, label: c }))}
        />

        <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
          {templates.filter((t) => category === "All" || t.category === category).map((tpl) => (
            <Card key={tpl.id} className="flex flex-col justify-between gap-3 p-4">
              <div>
                <div className="flex items-center justify-between gap-2">
                  <h3 className="text-sm font-medium text-foreground">{tpl.name}</h3>
                  <Badge tone="neutral">{tpl.badge}</Badge>
                </div>
                <p className="mt-1 text-xs text-muted-foreground">{tpl.description}</p>
              </div>
              <div className="flex justify-end">
                <Button
                  variant="outline"
                  size="xs"
                  disabled={!canOperate || realDevices.length === 0}
                  onClick={() => openNew(tpl)}
                >
                  Use Template
                </Button>
              </div>
            </Card>
          ))}
        </div>
      </section>

      {/* Builder Modal */}
      <Modal
        open={builderOpen}
        onClose={() => setBuilderOpen(false)}
        title={editing ? "Edit Workflow" : "Create Workflow"}
        description="Compose allowlisted steps. Steps that need confirmation cannot run on their own."
        className="max-w-2xl"
      >
        <form onSubmit={saveWorkflow} className="space-y-4">
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-1.5">
              <Label htmlFor="wf-name">Name</Label>
              <Input
                id="wf-name"
                required
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="MacBook Health Check"
              />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="wf-desc">Description</Label>
              <Input
                id="wf-desc"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder="Optional summary"
              />
            </div>
          </div>

          <AutomationFields value={auto} devices={realDevices} timezone={timezone} onChange={changeAutomation} />

          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <Label>Steps ({steps.length}/12)</Label>
              <Button variant="outline" size="xs" onClick={addStep} disabled={steps.length >= 12}>
                <Plus className="h-3 w-3" /> Add Step
              </Button>
            </div>

            <div className="max-h-72 space-y-2 overflow-y-auto pr-1">
              {steps.map((s, idx) => (
                <div key={idx} className="space-y-2 rounded-lg border border-border bg-muted/30 p-3">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-medium text-muted-foreground">Step {idx + 1}</span>
                    {steps.length > 1 && (
                      <button
                        type="button"
                        onClick={() => removeStep(idx)}
                        className="text-muted-foreground hover:text-danger"
                        aria-label="Remove step"
                      >
                        <X className="h-3.5 w-3.5" />
                      </button>
                    )}
                  </div>

                  <div className="grid gap-2 sm:grid-cols-2">
                    <select
                      value={s.type}
                      onChange={(e) => updateStep(idx, { type: e.target.value as WorkflowStepType })}
                      className="flex h-8 rounded-lg border border-border bg-background px-2 text-xs text-foreground"
                    >
                      {STEP_TYPES.map((t) => (
                        <option key={t.value} value={t.value}>
                          {t.label}
                        </option>
                      ))}
                    </select>

                    {s.type !== "delay" && s.type !== "notify" && (
                      <select
                        value={s.device_id ?? ""}
                        onChange={(e) => updateStep(idx, { device_id: e.target.value })}
                        className="flex h-8 rounded-lg border border-border bg-background px-2 text-xs text-foreground"
                      >
                        <option value="">Select enrolled device…</option>
                        {realDevices.map((d) => (
                          <option key={d.id} value={d.id}>
                            {d.name}
                          </option>
                        ))}
                      </select>
                    )}

                    {s.type === "device_action" && (
                      <select
                        value={s.action_type ?? "refresh_metrics"}
                        onChange={(e) => updateStep(idx, { action_type: e.target.value })}
                        className="flex h-8 rounded-lg border border-border bg-background px-2 text-xs text-foreground sm:col-span-2"
                      >
                        {DEVICE_ACTIONS.map((a) => (
                          <option key={a.value} value={a.value}>
                            {a.label}
                          </option>
                        ))}
                      </select>
                    )}

                    {s.type === "service_action" && (
                      <select
                        aria-label="Service action"
                        value={s.action_type ?? "service_start"}
                        onChange={(e) => updateStep(idx, { action_type: e.target.value })}
                        className="flex h-9 rounded-lg border border-border bg-background px-2 text-xs text-foreground"
                      >
                        {SERVICE_ACTIONS.map((a) => (
                          <option key={a.value} value={a.value}>
                            {a.label}
                          </option>
                        ))}
                      </select>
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
                      <div className="flex items-center gap-2 text-xs text-muted-foreground sm:col-span-2">
                        after
                        <Input
                          type="number"
                          aria-label="Idle minutes"
                          min={1}
                          max={240}
                          value={s.idle_minutes ?? 20}
                          onChange={(e) => updateStep(idx, { idle_minutes: Number(e.target.value) || 20 })}
                          className="h-8 w-20 text-xs"
                        />
                        idle minutes (last step only)
                      </div>
                    )}

                    {s.type === "wait_for_online" && (
                      <Input
                        type="number"
                        min={5}
                        max={600}
                        value={s.timeout_seconds ?? 90}
                        onChange={(e) => updateStep(idx, { timeout_seconds: Number(e.target.value) || 90 })}
                        placeholder="Timeout (seconds)"
                        className="h-8 text-xs sm:col-span-2"
                      />
                    )}

                    {s.type === "delay" && (
                      <Input
                        type="number"
                        min={1}
                        max={300}
                        value={s.delay_seconds ?? 5}
                        onChange={(e) => updateStep(idx, { delay_seconds: Number(e.target.value) || 5 })}
                        placeholder="Seconds (1–300)"
                        className="h-8 text-xs"
                      />
                    )}

                    {s.type === "notify" && (
                      <Input
                        value={s.message ?? ""}
                        onChange={(e) => updateStep(idx, { message: e.target.value })}
                        placeholder="Notification message"
                        className="h-8 text-xs"
                      />
                    )}
                  </div>
                </div>
              ))}
            </div>
          </div>

          {armsSleep && (
            <p className="rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-xs text-warning-foreground">
              Saving arms this: it will put the device to sleep on its own once it is unused.
            </p>
          )}

          {formErr && (
            <p className="rounded-lg border border-danger/25 bg-danger/10 px-3 py-2 text-xs text-danger">
              {formErr}
            </p>
          )}

          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setBuilderOpen(false)}>
              Cancel
            </Button>
            <Button type="submit" loading={saving}>
              {editing ? "Save Changes" : "Create Workflow"}
            </Button>
          </div>
        </form>
      </Modal>

      <SessionModal
        open={sessionOpen}
        devices={realDevices}
        busy={saving}
        error={formErr}
        onClose={() => setSessionOpen(false)}
        onCreate={createSession}
      />

      <ConfirmModal
        open={Boolean(confirmRun)}
        onClose={() => setConfirmRun(null)}
        onConfirm={() => confirmRun && runWorkflow(confirmRun, true)}
        title={`Confirm "${confirmRun?.name ?? ""}"`}
        description={
          confirmRun?.steps.some((s) => s.type === "sleep_when_idle")
            ? "This session puts the device to sleep once it is unused. Cancel its job to keep the device awake."
            : "This workflow includes destructive or service-interrupting steps. Confirm you want to execute it now."
        }
        confirmLabel="Run Workflow"
        busy={busyId === confirmRun?.id}
      />

      <ConfirmModal
        open={Boolean(confirmDelete)}
        onClose={() => setConfirmDelete(null)}
        onConfirm={() => confirmDelete && deleteWorkflow(confirmDelete)}
        title="Delete Workflow"
        description={`Delete "${confirmDelete?.name ?? ""}"? Historical job logs will be retained.`}
        confirmLabel="Delete Workflow"
        busy={busyId === confirmDelete?.id}
      />
    </div>
  );
}
