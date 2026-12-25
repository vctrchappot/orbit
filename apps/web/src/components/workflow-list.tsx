"use client";

import React, { useMemo, useState } from "react";
import { ChevronRight, MoreHorizontal, Pause, Pencil, Play, Trash2 } from "lucide-react";
import type { Job, Workflow, WorkflowTemplate } from "@compute-hub/api-client";
import { Button, Section, SegmentedControl, buttonVariants, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { clock } from "@/lib/now";
import { errorText, isLive } from "@/lib/use-automations";
import { runsByItself, stepText, whenText, type DeviceLookup } from "@/lib/workflows";
import { useApp } from "@/components/app-provider";
import { MENU_ITEM, Menu } from "@/components/menu";
import { ConfirmModal } from "@/components/modal";
import { jobStatus } from "@/components/run-list";

/** The question before a workflow that interrupts something. Shared with the command palette. */
export function runQuestion(wf: Workflow) {
  return {
    title: `Run "${wf.name}"?`,
    description: wf.steps.some((s) => s.type === "sleep_when_idle")
      ? "It puts the device to sleep once nobody uses it. Cancel the run to keep the device awake."
      : "It contains steps that stop or restart something. Unsaved work there may be lost.",
    confirmLabel: "Run",
  };
}

function LastRun({ wf, job, onOpen }: { wf: Workflow; job?: Job; onOpen: (id: string) => void }) {
  if (!job) {
    return <p className="text-sm text-muted-foreground">{wf.last_run_at ? `Last run ${clock(wf.last_run_at)}` : "Never run"}</p>;
  }
  const { state, status } = jobStatus(job);
  const current = job.steps.find((s) => s.status === "running");
  return (
    <button
      type="button"
      onClick={() => onOpen(`job:${job.id}`)}
      className="max-w-full rounded-md text-left text-sm text-muted-foreground hover:text-foreground"
    >
      <span className={cn("inline-flex items-center gap-2", state === "failed" && "text-danger", state === "live" && "text-foreground")}>
        <span
          aria-hidden
          className={cn("h-2 w-2 shrink-0 rounded-full", state === "live" ? "bg-accent motion-safe:animate-pulse" : state === "failed" ? "bg-danger" : "bg-border-strong")}
        />
        {state === "live" ? status : `${status} ${clock(job.completed_at ?? job.created_at)}`}
      </span>
      {current && <span className="block truncate">{current.label}</span>}
    </button>
  );
}

function WorkflowRow({
  wf,
  job,
  devices,
  busy,
  cancelling,
  onRun,
  onCancel,
  onToggle,
  onEdit,
  onDelete,
  onOpenRun,
}: {
  wf: Workflow;
  job?: Job;
  devices: DeviceLookup;
  busy: boolean;
  cancelling: boolean;
  onRun: () => void;
  onCancel: (jobId: string) => void;
  onToggle: () => void;
  onEdit: () => void;
  onDelete: () => void;
  onOpenRun: (id: string) => void;
}) {
  const { user } = useApp();
  const isAdmin = user?.role === "admin";
  const canOperate = isAdmin || user?.role === "operator";
  const mayRun = isAdmin || (canOperate && wf.min_role !== "admin");
  const auto = runsByItself(wf);
  const paused = auto && !wf.enabled;
  const live = job && isLive(job);
  return (
    <li className="grid grid-cols-[minmax(0,1fr)_auto] items-start gap-x-4 gap-y-2 border-b border-border py-3.5 md:grid-cols-[minmax(0,1fr)_11rem_9rem] md:gap-x-8">
      <div className="min-w-0">
        <h3 className={cn("text-base font-semibold break-words", paused ? "text-muted-foreground" : "text-foreground")}>{wf.name}</h3>
        <p className="text-sm text-foreground">
          {paused ? "Paused. " : ""}
          <span className={cn(paused && "text-muted-foreground")}>{whenText(wf, devices)}</span>
          {!paused && wf.next_run_at && <span className="text-muted-foreground">, next {clock(wf.next_run_at)}</span>}
        </p>
        {wf.description && <p className="mt-0.5 text-sm text-muted-foreground">{wf.description}</p>}
        <ol aria-label="Steps" className="mt-1.5 flex flex-wrap items-center gap-y-0.5 text-sm text-muted-foreground">
          {wf.steps.map((s, i) => (
            <li key={i} className="flex max-w-full items-center">
              <span className="min-w-0 break-words">{stepText(s, devices)}</span>
              {i < wf.steps.length - 1 && <ChevronRight aria-hidden className="mx-1 h-3.5 w-3.5 shrink-0 text-subtle-foreground" />}
            </li>
          ))}
        </ol>
      </div>
      <div className="min-w-0 max-md:order-last max-md:col-span-2 md:pt-0.5">
        <LastRun wf={wf} job={job} onOpen={onOpenRun} />
      </div>
      {canOperate && (
        <div className="flex items-center justify-end gap-1">
          {live ? (
            <Button variant="secondary" className="max-md:h-10" loading={cancelling} onClick={() => onCancel(job.id)}>
              Cancel
            </Button>
          ) : (
            <Button
              variant="secondary"
              className="max-md:h-10"
              loading={busy}
              disabled={!mayRun}
              title={mayRun ? undefined : "Only admins can run this"}
              onClick={onRun}
            >
              <Play className="h-3.5 w-3.5" /> Run<span className="sr-only"> {wf.name}</span>
            </Button>
          )}
          <Menu
            label={`More for ${wf.name}`}
            trigger={<MoreHorizontal className="h-4 w-4" />}
            triggerClassName={buttonVariants({ variant: "ghost", size: "icon", className: "max-md:h-10 max-md:w-10" })}
            className="w-44"
          >
            <button type="button" className={MENU_ITEM} onClick={onEdit}>
              <Pencil /> Edit
            </button>
            {auto && (
              <button type="button" className={MENU_ITEM} onClick={onToggle}>
                {wf.enabled ? <Pause /> : <Play />} {wf.enabled ? "Pause" : "Resume"}
              </button>
            )}
            {isAdmin && (
              <button type="button" className={cn(MENU_ITEM, "text-danger")} onClick={onDelete}>
                <Trash2 /> Delete
              </button>
            )}
          </Menu>
        </div>
      )}
    </li>
  );
}

export function WorkflowList({
  workflows,
  jobs,
  devices,
  cancelling,
  onCancel,
  onStarted,
  onEdit,
  onChanged,
  onOpenRun,
}: {
  workflows: Workflow[];
  jobs: Job[];
  devices: DeviceLookup;
  cancelling: string | null;
  onCancel: (jobId: string) => void;
  onStarted: (job: Job) => void;
  onEdit: (wf: Workflow) => void;
  onChanged: () => Promise<void>;
  onOpenRun: (id: string) => void;
}) {
  const { toast } = useApp();
  const [busy, setBusy] = useState<string | null>(null);
  const [asking, setAsking] = useState<Workflow | null>(null);
  const [deleting, setDeleting] = useState<Workflow | null>(null);

  // Jobs come newest first, so the first one per workflow is its latest.
  const latest = useMemo(() => {
    const m = new Map<string, Job>();
    for (const j of jobs) if (j.workflow_id && !m.has(j.workflow_id)) m.set(j.workflow_id, j);
    return m;
  }, [jobs]);

  const act = async (wf: Workflow, fn: () => Promise<unknown>, fallback: string) => {
    setBusy(wf.id);
    try {
      await fn();
    } catch (err) {
      toast(errorText(err, fallback), "error");
    } finally {
      setAsking(null);
      setDeleting(null);
      await onChanged();
      setBusy(null);
    }
  };
  const run = (wf: Workflow, confirm: boolean) =>
    act(wf, async () => onStarted((await api.runWorkflow(wf.id, confirm)).job), "Could not start the workflow");

  const question = asking && runQuestion(asking);
  return (
    <>
      <ul className="border-t border-border">
        {workflows.map((wf) => (
          <WorkflowRow
            key={wf.id}
            wf={wf}
            job={latest.get(wf.id)}
            devices={devices}
            busy={busy === wf.id}
            cancelling={cancelling !== null && cancelling === latest.get(wf.id)?.id}
            onRun={() => (wf.requires_confirm ? setAsking(wf) : void run(wf, false))}
            onCancel={onCancel}
            onToggle={() => void act(wf, () => api.updateWorkflow(wf.id, { enabled: !wf.enabled }), "Could not change the workflow")}
            onEdit={() => onEdit(wf)}
            onDelete={() => setDeleting(wf)}
            onOpenRun={onOpenRun}
          />
        ))}
      </ul>
      <ConfirmModal
        open={asking !== null}
        onClose={() => setAsking(null)}
        onConfirm={() => asking && void run(asking, true)}
        title={question?.title ?? ""}
        description={question?.description ?? ""}
        confirmLabel={question?.confirmLabel}
        busy={busy !== null}
      />
      <ConfirmModal
        open={deleting !== null}
        onClose={() => setDeleting(null)}
        onConfirm={() => deleting && void act(deleting, () => api.deleteWorkflow(deleting.id), "Could not delete the workflow")}
        title={`Delete "${deleting?.name ?? ""}"?`}
        description="It will not run again. Its past runs stay in the list."
        confirmLabel="Delete"
        busy={busy !== null}
      />
    </>
  );
}

export function TemplateList({ templates, disabled, onUse }: { templates: WorkflowTemplate[]; disabled: boolean; onUse: (t: WorkflowTemplate) => void }) {
  const [category, setCategory] = useState("All");
  const categories = ["All", ...new Set(templates.map((t) => t.category))];
  return (
    <Section
      title="Start from a template"
      action={<SegmentedControl label="Filter templates" value={category} onChange={setCategory} options={categories.map((c) => ({ value: c, label: c }))} />}
    >
      <ul className="grid gap-x-12 md:grid-cols-2">
        {templates
          .filter((t) => category === "All" || t.category === category)
          .map((t) => (
            <li key={t.id} className="flex items-center justify-between gap-4 border-b border-border py-3">
              <div className="min-w-0">
                <h3 className="text-sm font-medium text-foreground">{t.name}</h3>
                <p className="text-sm text-muted-foreground">{t.description}</p>
              </div>
              <Button variant="secondary" disabled={disabled} onClick={() => onUse(t)}>
                Use<span className="sr-only"> {t.name}</span>
              </Button>
            </li>
          ))}
      </ul>
    </Section>
  );
}
