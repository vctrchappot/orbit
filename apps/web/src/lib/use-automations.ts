"use client";

import { useCallback, useEffect, useState } from "react";
import { ApiError, type CIOverview, type Job, type Workflow, type WorkflowTemplate } from "@compute-hub/api-client";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";

export const errorText = (err: unknown, fallback: string) => (err instanceof ApiError ? err.message : fallback);

export const isLive = (j: Job) => j.status === "queued" || j.status === "running";

export interface WorkflowsState {
  workflows: Workflow[];
  templates: WorkflowTemplate[];
  webhookSet: boolean;
  timezone: string;
}

export function useWorkflows() {
  const { lastEvent } = useApp();
  const [data, setData] = useState<WorkflowsState | null>(null);
  const [failed, setFailed] = useState(false);

  const reload = useCallback(async () => {
    try {
      const res = await api.listWorkflows();
      setData({ workflows: res.workflows, templates: res.templates, webhookSet: res.webhook_set, timezone: res.server_timezone });
      setFailed(false);
    } catch {
      setFailed(true);
    }
  }, []);

  useEffect(() => {
    void reload();
  }, [reload]);
  useEffect(() => {
    if (lastEvent?.type === "workflow.updated" || lastEvent?.type === "workflow.deleted") void reload();
  }, [lastEvent, reload]);

  return { data, failed, reload };
}

/** The latest workflow runs, kept current by live events. */
export function useJobs() {
  const { lastEvent, toast } = useApp();
  const [jobs, setJobs] = useState<Job[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [cancelling, setCancelling] = useState<string | null>(null);

  const reload = useCallback(async () => {
    try {
      setJobs((await api.listJobs({ limit: 50 })).jobs);
      setFailed(false);
    } catch {
      setFailed(true);
    }
  }, []);

  const put = useCallback((job: Job) => {
    setJobs((prev) => {
      const list = prev ?? [];
      return list.some((j) => j.id === job.id) ? list.map((j) => (j.id === job.id ? job : j)) : [job, ...list].slice(0, 50);
    });
  }, []);

  useEffect(() => {
    void reload();
  }, [reload]);
  useEffect(() => {
    if (lastEvent?.type === "job.updated") put(lastEvent.payload as Job);
  }, [lastEvent, put]);

  // React keeps only the last of several events that arrive together, so check while one runs.
  const live = jobs?.some(isLive) ?? false;
  useEffect(() => {
    if (!live) return;
    const timer = window.setInterval(() => void reload(), 2000);
    return () => window.clearInterval(timer);
  }, [live, reload]);

  const cancel = async (id: string) => {
    setCancelling(id);
    try {
      await api.cancelJob(id);
      toast("Run cancelled", "success");
    } catch (err) {
      toast(errorText(err, "Could not cancel the run"), "error");
    } finally {
      setCancelling(null);
      await reload();
    }
  };

  return { jobs, failed, reload, put, cancel, cancelling };
}

export function useCI() {
  const { lastEvent } = useApp();
  const [data, setData] = useState<CIOverview | null>(null);
  const [failed, setFailed] = useState(false);

  const reload = useCallback(async () => {
    try {
      setData(await api.getCI());
      setFailed(false);
    } catch {
      setFailed(true);
    }
  }, []);

  useEffect(() => {
    void reload();
    const timer = window.setInterval(() => void reload(), 15000);
    return () => window.clearInterval(timer);
  }, [reload]);
  useEffect(() => {
    if (lastEvent?.type === "ci.updated") void reload();
  }, [lastEvent, reload]);

  return { data, failed, reload };
}
