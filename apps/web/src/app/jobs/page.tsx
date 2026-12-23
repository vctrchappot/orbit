"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import Link from "next/link";
import {
  ChevronDown,
  ChevronRight,
  Clock,
  GitBranch,
  ListChecks,
  Power,
  Square,
  Zap,
} from "lucide-react";
import {
  ApiError,
  formatRelativeTime,
  type Job,
  type JobLog,
} from "@compute-hub/api-client";
import {
  Badge,
  Button,
  Callout,
  Card,
  EmptyState,
  SectionHeader,
  SegmentedControl,
  StatGrid, StatTile,
} from "@compute-hub/ui";
import type { Tone } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { absoluteTime } from "@/lib/device";
import {
  ACTION_ICONS,
  actionStatusLabel,
  actionTone,
  describeAction,
  wakeStatusLabel,
  wakeTone,
} from "@/lib/jobs";

type Kind = "all" | "workflow" | "wake" | "action";

function jobTone(status: Job["status"]): Tone {
  if (status === "succeeded") return "success";
  if (status === "running" || status === "queued") return "warning";
  if (status === "failed" || status === "cancelled") return "danger";
  return "neutral";
}

export default function JobsPage() {
  const { recentActions, recentWakes, devices, capabilities, user, lastEvent, toast } = useApp();
  const [kind, setKind] = useState<Kind>("all");
  const [jobs, setJobs] = useState<Job[]>([]);
  const [expandedJobId, setExpandedJobId] = useState<string | null>(null);
  const [logsByJob, setLogsByJob] = useState<Record<string, JobLog[]>>({});
  const [cancellingId, setCancellingId] = useState<string | null>(null);

  const canOperate = user?.role === "admin" || user?.role === "operator";
  const deviceMap = useMemo(() => new Map(devices.map((d) => [d.id, d.name])), [devices]);

  const loadJobs = useCallback(async () => {
    try {
      const res = await api.listJobs({ limit: 50 });
      setJobs(res.jobs);
    } catch {
      // handled gracefully
    }
  }, []);

  useEffect(() => {
    loadJobs();
  }, [loadJobs]);

  // Stream live job updates and logs over WebSocket.
  useEffect(() => {
    if (!lastEvent) return;
    if (lastEvent.type === "job.updated") {
      const updated = lastEvent.payload as Job;
      setJobs((prev) => {
        const idx = prev.findIndex((j) => j.id === updated.id);
        if (idx === -1) return [updated, ...prev].slice(0, 50);
        const next = [...prev];
        next[idx] = updated;
        return next;
      });
    } else if (lastEvent.type === "job.log") {
      const entry = lastEvent.payload as JobLog;
      setLogsByJob((prev) => {
        const existing = prev[entry.job_id];
        if (!existing) return prev;
        if (existing.some((l) => l.id === entry.id)) return prev;
        return { ...prev, [entry.job_id]: [...existing, entry] };
      });
    }
  }, [lastEvent]);

  const toggleExpand = async (jobId: string) => {
    if (expandedJobId === jobId) {
      setExpandedJobId(null);
      return;
    }
    setExpandedJobId(jobId);
    try {
      const res = await api.getJob(jobId);
      setLogsByJob((prev) => ({ ...prev, [jobId]: res.logs }));
    } catch {
      // ignore
    }
  };

  const cancelJob = async (jobId: string) => {
    setCancellingId(jobId);
    try {
      await api.cancelJob(jobId);
      toast("Job cancelled", "success");
      await loadJobs();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Failed to cancel job", "error");
    } finally {
      setCancellingId(null);
    }
  };

  const inFlight =
    jobs.filter((j) => j.status === "queued" || j.status === "running").length +
    recentWakes.filter((w) => w.status === "sent").length +
    recentActions.filter((a) => a.status === "queued" || a.status === "dispatched").length;

  const failed =
    jobs.filter((j) => j.status === "failed").length +
    recentWakes.filter((w) => w.status === "failed" || w.status === "timed_out").length +
    recentActions.filter((a) => a.status === "failed" || a.status === "timeout").length;

  const totalCount = jobs.length + recentWakes.length + recentActions.length;

  return (
    <div className="space-y-6">
      <SectionHeader
        title="Jobs"
        description="Persistent workflow runs with live log streaming and cancellation, alongside Wake-on-LAN and device actions."
        actions={
          <Link href="/workflows">
            <Button variant="outline" size="sm">
              <GitBranch className="h-3.5 w-3.5" /> Manage Workflows
            </Button>
          </Link>
        }
      />

      <StatGrid className="grid-cols-3">
        <StatTile label="Total" value={totalCount} icon={<ListChecks />} />
        <StatTile label="In flight" value={inFlight} icon={<Clock />} tone={inFlight > 0 ? "warning" : "neutral"} />
        <StatTile label="Failed" value={failed} icon={<Zap />} tone={failed > 0 ? "danger" : "neutral"} />
      </StatGrid>

      <Callout tone="info" icon={<Power />}>
        Workflow jobs persist across requests with live step progress and streamed logs. A wake step shows{" "}
        <span className="font-medium">awaiting agent</span> until the device&apos;s agent actually reconnects.
      </Callout>

      <div className="flex items-center justify-between gap-3">
        <SegmentedControl
          label="Filter jobs"
          value={kind}
          onChange={setKind}
          options={[
            { value: "all", label: "All", count: totalCount },
            { value: "workflow", label: "Workflows", count: jobs.length },
            { value: "wake", label: "Wake", count: recentWakes.length },
            { value: "action", label: "Actions", count: recentActions.length },
          ]}
        />
      </div>

      {/* Persistent Workflow Jobs */}
      {(kind === "all" || kind === "workflow") && jobs.length > 0 && (
        <section className="space-y-2.5">
          {kind === "all" && <h2 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">Workflow Runs</h2>}
          <Card className="divide-y divide-border overflow-hidden">
            {jobs.map((j) => {
              const expanded = expandedJobId === j.id;
              const isLive = j.status === "queued" || j.status === "running";
              const logs = logsByJob[j.id] ?? [];
              return (
                <div key={j.id} className="p-4">
                  <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
                    <button
                      onClick={() => toggleExpand(j.id)}
                      className="flex min-w-0 items-start gap-2.5 text-left"
                    >
                      {expanded ? (
                        <ChevronDown className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
                      ) : (
                        <ChevronRight className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
                      )}
                      <div className="min-w-0">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="truncate text-sm font-medium text-foreground">{j.title}</span>
                          <Badge tone="neutral">{j.triggered_by === "schedule" ? "automatic" : j.triggered_by}</Badge>
                          <span className="text-xs tabular-nums text-muted-foreground">
                            Step {j.current_step}/{j.total_steps}
                          </span>
                        </div>
                        <p className="mt-0.5 text-xs text-muted-foreground">
                          {j.requested_by_email} ·{" "}
                          <span title={absoluteTime(j.created_at)}>{formatRelativeTime(j.created_at)}</span>
                          {j.error_message ? ` · ${j.error_message}` : ""}
                        </p>
                      </div>
                    </button>

                    <div className="flex items-center gap-2 self-end sm:self-center">
                      <Badge tone={jobTone(j.status)}>{j.status}</Badge>
                      {isLive && canOperate && (
                        <Button
                          variant="destructive"
                          size="xs"
                          loading={cancellingId === j.id}
                          onClick={() => cancelJob(j.id)}
                        >
                          <Square className="h-3 w-3" /> Cancel
                        </Button>
                      )}
                    </div>
                  </div>

                  {expanded && (
                    <div className="mt-3 space-y-3 border-t border-border pt-3">
                      <div className="flex flex-wrap gap-1.5">
                        {j.steps.map((s) => (
                          <Badge
                            key={s.index}
                            tone={
                              s.status === "succeeded"
                                ? "success"
                                : s.status === "running"
                                  ? "warning"
                                  : s.status === "failed"
                                    ? "danger"
                                    : "neutral"
                            }
                          >
                            {s.index + 1}. {s.label} ({s.status})
                          </Badge>
                        ))}
                      </div>

                      <div className="rounded-lg border border-border bg-zinc-950 p-3 font-mono text-[11px] leading-relaxed text-zinc-200">
                        {logs.length === 0 ? (
                          <span className="text-zinc-500">No log lines yet…</span>
                        ) : (
                          logs.map((l) => (
                            <div key={l.id} className="flex gap-2">
                              <span className="shrink-0 text-zinc-500">
                                {new Date(l.created_at).toLocaleTimeString()}
                              </span>
                              <span
                                className={
                                  l.level === "error"
                                    ? "text-rose-400"
                                    : l.level === "warn"
                                      ? "text-amber-300"
                                      : "text-zinc-200"
                                }
                              >
                                {l.message}
                              </span>
                            </div>
                          ))
                        )}
                      </div>
                    </div>
                  )}
                </div>
              );
            })}
          </Card>
        </section>
      )}

      {/* Wake & Device Actions History */}
      {(kind === "all" || kind === "wake" || kind === "action") && (
        <section className="space-y-2.5">
          {kind === "all" && (recentWakes.length > 0 || recentActions.length > 0) && (
            <h2 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
              Device Operations
            </h2>
          )}
          {(() => {
            const items = [
              ...(kind === "all" || kind === "wake"
                ? recentWakes.map((w) => ({
                    id: `w-${w.id}`,
                    deviceId: w.device_id,
                    title: `Wake ${deviceMap.get(w.device_id) ?? "device"}`,
                    detail: `${w.mac_address} → ${w.broadcast_address}:${w.port}${w.error_message ? ` · ${w.error_message}` : ` · ${w.requested_by_email}`}`,
                    at: w.sent_at,
                    tone: wakeTone(w.status),
                    status: wakeStatusLabel(w.status),
                    icon: Power,
                  }))
                : []),
              ...(kind === "all" || kind === "action"
                ? recentActions.map((a) => ({
                    id: `a-${a.id}`,
                    deviceId: a.device_id,
                    title: `${describeAction(a, capabilities?.actions, devices.find((d) => d.id === a.device_id))} · ${deviceMap.get(a.device_id) ?? "device"}`,
                    detail: `${a.message || a.requested_by_email}${a.duration_ms != null ? ` · ${a.duration_ms} ms` : ""}`,
                    at: a.created_at,
                    tone: actionTone(a.status),
                    status: actionStatusLabel(a.status),
                    icon: ACTION_ICONS[a.action_type] ?? Zap,
                  }))
                : []),
            ].sort((x, y) => new Date(y.at).getTime() - new Date(x.at).getTime());

            if (items.length === 0 && (kind !== "all" || jobs.length === 0)) {
              return (
                <EmptyState
                  icon={<ListChecks />}
                  title="Nothing here yet"
                  description="Run a workflow, wake a device, or trigger an action to see it tracked here."
                  action={
                    <Link href="/workflows" className="text-xs font-medium text-accent hover:underline">
                      Open Workflows
                    </Link>
                  }
                />
              );
            }
            if (items.length === 0) return null;

            return (
              <Card className="divide-y divide-border overflow-hidden">
                {items.map((r) => {
                  const Icon = r.icon;
                  return (
                    <div key={r.id} className="flex items-center justify-between gap-3 px-4 py-3 text-xs">
                      <div className="flex min-w-0 items-center gap-3">
                        <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-border bg-muted/40 text-muted-foreground">
                          <Icon className="h-4 w-4" />
                        </div>
                        <div className="min-w-0">
                          <Link
                            href={`/devices/${r.deviceId}`}
                            className="block truncate font-medium text-foreground hover:underline"
                          >
                            {r.title}
                          </Link>
                          <p className="truncate text-[11px] text-muted-foreground">{r.detail}</p>
                        </div>
                      </div>
                      <div className="flex shrink-0 items-center gap-2.5">
                        <Badge tone={r.tone}>{r.status}</Badge>
                        <span
                          title={absoluteTime(r.at)}
                          className="hidden w-16 text-right tabular-nums text-[11px] text-muted-foreground sm:inline"
                        >
                          {formatRelativeTime(r.at)}
                        </span>
                      </div>
                    </div>
                  );
                })}
              </Card>
            );
          })()}
        </section>
      )}
    </div>
  );
}
