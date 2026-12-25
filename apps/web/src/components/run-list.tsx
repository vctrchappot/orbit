"use client";

import React, { useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { ChevronRight, ExternalLink } from "lucide-react";
import type { CIJob, CIOverview, Device, DeviceAction, Job, JobLog, WakeRequest } from "@compute-hub/api-client";
import { Button, buttonVariants, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { LOG_BOX, RunnerLog } from "@/components/runner-log";
import { absoluteTime, deviceHref } from "@/lib/device";
import { actionStatusLabel, describeAction, wakeStatusLabel } from "@/lib/jobs";
import { dayLabel } from "@/lib/now";
import { isLive } from "@/lib/use-automations";

type State = "live" | "ok" | "failed" | "off";

/** Anything that ran: a workflow, a CI job, a wake or a device action. */
export interface Run {
  id: string;
  kind: "workflow" | "ci" | "device";
  title: string;
  detail: string;
  at: string;
  state: State;
  status: string;
  job?: Job;
  ci?: CIJob & { log?: string };
  deviceId?: string;
}

const DOT: Record<State, string> = {
  live: "bg-accent motion-safe:animate-pulse",
  ok: "bg-border-strong",
  failed: "bg-danger",
  off: "bg-border-strong",
};

const JOB_STATUS: Record<Job["status"], [State, string]> = {
  queued: ["live", "Waiting"],
  running: ["live", "Running"],
  succeeded: ["ok", "Done"],
  failed: ["failed", "Failed"],
  cancelled: ["off", "Cancelled"],
};

export function jobStatus(j: Job): { state: State; status: string } {
  const [state, label] = JOB_STATUS[j.status];
  return { state, status: j.status === "running" ? `Step ${j.current_step} of ${j.total_steps}` : label };
}

export function jobRun(j: Job): Run {
  const by = j.triggered_by === "schedule" ? "Started by itself" : j.requested_by_email;
  return { id: `job:${j.id}`, kind: "workflow", title: j.title, detail: j.error_message || by, at: j.created_at, ...jobStatus(j), job: j };
}

export function ciRuns(ci: CIOverview | null): Run[] {
  const runners = new Set((ci?.runners ?? []).map((r) => r.name));
  return (ci?.jobs ?? []).map((j) => {
    const [state, status]: [State, string] =
      j.status === "queued"
        ? ["live", "Waiting"]
        : j.status === "in_progress"
          ? ["live", "Running"]
          : j.conclusion === "success"
            ? ["ok", "Passed"]
            : j.conclusion === "failure" || j.conclusion === "timed_out"
              ? ["failed", "Failed"]
              : ["off", j.conclusion ? j.conclusion.replace(/_/g, " ").replace(/^./, (c) => c.toUpperCase()) : "Finished"];
    return {
      id: `ci:${j.id}`,
      kind: "ci",
      title: j.workflow ? `${j.workflow}, ${j.name}` : j.name,
      detail: [j.repo, j.branch, j.note].filter(Boolean).join(", "),
      at: j.queued_at,
      state,
      status,
      ci: { ...j, log: j.runner_name && runners.has(j.runner_name) ? j.runner_name : undefined },
    };
  });
}

export function deviceRuns(wakes: WakeRequest[], actions: DeviceAction[], devices: Device[]): Run[] {
  const byId = new Map(devices.map((d) => [d.id, d]));
  const name = (id: string) => byId.get(id)?.name ?? "a removed device";
  const upper = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);
  return [
    ...wakes.map<Run>((w) => ({
      id: `wake:${w.id}`,
      kind: "device",
      title: `Wake ${name(w.device_id)}`,
      detail: w.error_message || w.requested_by_email,
      at: w.sent_at,
      state: w.status === "sent" ? "live" : w.status === "reconnected" ? "ok" : "failed",
      status: upper(wakeStatusLabel(w.status)),
      deviceId: byId.has(w.device_id) ? w.device_id : undefined,
    })),
    ...actions.map<Run>((a) => ({
      id: `action:${a.id}`,
      kind: "device",
      title: `${describeAction(a, undefined, byId.get(a.device_id))} on ${name(a.device_id)}`,
      detail: a.message || a.requested_by_email,
      at: a.created_at,
      state: a.status === "queued" || a.status === "dispatched" ? "live" : a.status === "succeeded" ? "ok" : a.status === "unsupported" ? "off" : "failed",
      status: a.status === "succeeded" ? "Done" : a.status === "dispatched" ? "Sent" : upper(actionStatusLabel(a.status)),
      deviceId: byId.has(a.device_id) ? a.device_id : undefined,
    })),
  ];
}

const STEP_DOT: Record<Job["steps"][number]["status"], string> = {
  pending: "border border-border-strong",
  running: "bg-accent motion-safe:animate-pulse",
  succeeded: "bg-success",
  failed: "bg-danger",
  skipped: "border border-border-strong",
};

/** The steps of a workflow run and what each of them reported. */
function JobDetail({ job }: { job: Job }) {
  const { lastEvent } = useApp();
  const [logs, setLogs] = useState<JobLog[] | null>(null);

  // Read again on every step, so nothing is missing even if a live line was.
  useEffect(() => {
    let alive = true;
    api
      .getJob(job.id)
      .then((r) => alive && setLogs(r.logs))
      .catch(() => alive && setLogs((l) => l ?? []));
    return () => {
      alive = false;
    };
  }, [job.id, job.status, job.current_step]);

  useEffect(() => {
    if (lastEvent?.type !== "job.log") return;
    const entry = lastEvent.payload as JobLog;
    if (entry.job_id === job.id) setLogs((l) => (l && !l.some((x) => x.id === entry.id) ? [...l, entry] : l));
  }, [lastEvent, job.id]);

  return (
    <div className="space-y-3">
      <ol className="space-y-1 text-sm">
        {job.steps.map((s) => (
          <li key={s.index} className="flex items-baseline gap-2.5">
            <span aria-hidden className={cn("h-2 w-2 shrink-0 rounded-full", STEP_DOT[s.status])} />
            <span className={cn("min-w-0 break-words", s.status === "pending" || s.status === "skipped" ? "text-muted-foreground" : "text-foreground")}>
              {s.label}
              {s.status === "failed" && <span className="text-danger"> failed</span>}
              {s.status === "skipped" && " (skipped)"}
              <span className="sr-only">, {s.status}</span>
            </span>
          </li>
        ))}
      </ol>
      <div className={LOG_BOX} tabIndex={0} aria-label="Log">
        {logs === null ? (
          <span className="text-zinc-400">Loading…</span>
        ) : logs.length === 0 ? (
          <span className="text-zinc-400">Nothing logged.</span>
        ) : (
          logs.map((l) => (
            <div key={l.id} className="flex gap-3">
              <span className="shrink-0 text-zinc-400">{new Date(l.created_at).toLocaleTimeString([], { hourCycle: "h23" })}</span>
              <span className={cn("min-w-0 break-words", l.level === "error" ? "text-rose-400" : l.level === "warn" ? "text-amber-300" : "text-zinc-200")}>
                {l.message}
              </span>
            </div>
          ))
        )}
      </div>
    </div>
  );
}

function RunRow({ run, open, onToggle, action }: { run: Run; open: boolean; onToggle: () => void; action?: React.ReactNode }) {
  const { user } = useApp();
  const canOperate = user?.role === "admin" || user?.role === "operator";
  const time = new Date(run.at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
  return (
    <li id={run.id} className="border-b border-border">
      <div className="relative flex items-center gap-3 py-2.5 transition-colors hover:bg-card">
        <time dateTime={run.at} title={absoluteTime(run.at)} className="w-11 shrink-0 self-start text-sm text-muted-foreground tabular-nums">
          {time}
        </time>
        <button
          type="button"
          aria-expanded={open}
          onClick={onToggle}
          className="min-w-0 flex-1 text-left after:absolute after:inset-0 after:content-[''] focus-visible:outline-none focus-visible:after:rounded-md focus-visible:after:ring-2 focus-visible:after:ring-ring"
        >
          <span className="block text-sm font-medium break-words text-foreground">{run.title}</span>
          <span className={cn("block text-sm break-words", run.state === "failed" && !run.ci ? "text-danger" : "text-muted-foreground", !open && "line-clamp-2")}>
            {run.detail}
          </span>
        </button>
        {action && <div className="relative z-10 shrink-0">{action}</div>}
        <span className="flex shrink-0 items-center gap-2 text-sm text-muted-foreground">
          <span aria-hidden className={cn("h-2 w-2 rounded-full", DOT[run.state])} />
          <span className={cn(run.state === "live" && "text-foreground", run.state === "failed" && "text-danger")}>{run.status}</span>
          <ChevronRight aria-hidden className={cn("h-4 w-4 transition-transform", open && "rotate-90")} />
        </span>
      </div>
      {open && (
        <div className="space-y-3 pb-4 sm:pl-14">
          {run.job && <JobDetail job={run.job} />}
          {run.ci && (
            <>
              {run.ci.log && canOperate ? (
                <RunnerLog runner={run.ci.log} />
              ) : (
                <p className="text-sm text-muted-foreground">
                  {run.ci.status === "queued" ? "No runner has taken this job yet." : "Its output is no longer on the server. GitHub keeps it."}
                </p>
              )}
              <a href={run.ci.url} target="_blank" rel="noreferrer" className={buttonVariants({ variant: "secondary" })}>
                Open on GitHub <ExternalLink className="h-3.5 w-3.5" />
              </a>
            </>
          )}
          {run.kind === "device" && (
            <div className="flex flex-wrap items-center gap-3 text-sm text-muted-foreground">
              <span>{absoluteTime(run.at)}</span>
              {run.deviceId && (
                <Link href={deviceHref(run.deviceId)} className={buttonVariants({ variant: "secondary" })}>
                  Open device
                </Link>
              )}
            </div>
          )}
        </div>
      )}
    </li>
  );
}

/** Runs by day, newest first. Each one opens to show its steps or output. */
export function RunList({
  runs,
  open,
  onOpen,
  onCancel,
  cancelling,
}: {
  runs: Run[];
  open: string | null;
  onOpen: (id: string | null) => void;
  onCancel?: (jobId: string) => void;
  cancelling?: string | null;
}) {
  const days = useMemo(() => {
    const out: { day: string; items: Run[] }[] = [];
    for (const r of [...runs].sort((a, b) => Date.parse(b.at) - Date.parse(a.at))) {
      const day = dayLabel(r.at);
      if (out[out.length - 1]?.day === day) out[out.length - 1].items.push(r);
      else out.push({ day, items: [r] });
    }
    return out;
  }, [runs]);

  return (
    <div className="space-y-8">
      {days.map((d) => (
        <section key={d.day} aria-label={d.day}>
          <h3 className="border-b border-border pb-2 text-sm font-medium text-muted-foreground">{d.day}</h3>
          <ul>
            {d.items.map((r) => (
              <RunRow
                key={r.id}
                run={r}
                open={open === r.id}
                onToggle={() => onOpen(open === r.id ? null : r.id)}
                action={
                  onCancel && r.job && isLive(r.job) ? (
                    <Button variant="secondary" size="xs" loading={cancelling === r.job.id} onClick={() => onCancel(r.job!.id)}>
                      Cancel
                    </Button>
                  ) : undefined
                }
              />
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}
