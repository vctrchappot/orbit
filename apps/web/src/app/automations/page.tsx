"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { ChevronDown, GitBranch, ListChecks, Moon, Plus } from "lucide-react";
import type { WorkflowStep } from "@compute-hub/api-client";
import { Button, EmptyState, SegmentedControl, Skeleton, Tabs, buttonVariants } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { errorText, isLive, useCI, useJobs, useWorkflows } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { CIPanel } from "@/components/ci-panel";
import { MENU_ITEM, Menu } from "@/components/menu";
import { RunList, ciRuns, deviceRuns, jobRun, type Run } from "@/components/run-list";
import { WorkflowBuilder, type BuilderStart } from "@/components/workflow-builder";
import { SessionModal } from "@/components/workflow-fields";
import { TemplateList, WorkflowList } from "@/components/workflow-list";

type View = "workflows" | "runs" | "ci";
type Filter = "all" | Run["kind"] | "failed";

function Loading({ failed }: { failed: boolean }) {
  if (failed) return <p className="text-sm text-warning">The server does not answer. Reload the page to try again.</p>;
  return (
    <div className="space-y-3" role="status" aria-label="Loading">
      {[0, 1, 2].map((i) => (
        <Skeleton key={i} className="h-16 w-full" />
      ))}
    </div>
  );
}

/** Where "Notify me" steps show up, and the switch for alerts on this device. */
function AlertsNote({ webhook }: { webhook: boolean }) {
  const { toast } = useApp();
  const [permission, setPermission] = useState<NotificationPermission | null>(null);
  useEffect(() => {
    if ("Notification" in window) setPermission(Notification.permission);
  }, []);
  const allow = async () => {
    const p = await Notification.requestPermission();
    setPermission(p);
    if (p === "granted") toast("Alerts are on for this device", "success");
  };
  return (
    <p className="text-sm text-muted-foreground">
      Notifications appear in Orbit{permission === "granted" ? ", as alerts on this device while Orbit is open" : ""}
      {webhook ? " and at your webhook" : ""}.{" "}
      {permission === "default" && (
        <button
          type="button"
          onClick={() => void allow()}
          className="text-foreground underline decoration-border-strong underline-offset-4 hover:decoration-foreground"
        >
          Allow alerts on this device
        </button>
      )}
    </p>
  );
}

export default function AutomationsPage() {
  const { devices, user, toast, recentWakes, recentActions } = useApp();
  const wf = useWorkflows();
  const runs = useJobs();
  const ci = useCI();

  const [view, setView] = useState<View>("workflows");
  const [filter, setFilter] = useState<Filter>("all");
  const [openRun, setOpenRun] = useState<string | null>(null);
  const [builder, setBuilder] = useState<BuilderStart | null>(null);
  const [sessionOpen, setSessionOpen] = useState(false);
  const [sessionBusy, setSessionBusy] = useState(false);
  const [sessionError, setSessionError] = useState("");

  const canOperate = user?.role === "admin" || user?.role === "operator";
  const lookup = useMemo(() => new Map(devices.map((d) => [d.id, d])), [devices]);
  const real = useMemo(() => devices.filter((d) => !d.is_demo), [devices]);

  // The open tab lives in the URL hash, like on a device page. "#new" opens the form.
  useEffect(() => {
    const read = () => {
      const h = window.location.hash.slice(1);
      if (h === "new") {
        window.history.replaceState(null, "", window.location.pathname);
        if (canOperate) setBuilder({});
      }
      setView(h === "runs" || h === "ci" ? h : "workflows");
    };
    read();
    window.addEventListener("hashchange", read);
    return () => window.removeEventListener("hashchange", read);
  }, [canOperate]);

  const show = useCallback((next: View) => {
    setView(next);
    window.history.replaceState(null, "", next === "workflows" ? window.location.pathname : `#${next}`);
  }, []);

  const showRun = (id: string) => {
    setFilter("all");
    setOpenRun(id);
    show("runs");
  };
  // Runs open where they are in the list, which may be further down.
  useEffect(() => {
    if (view === "runs" && openRun) document.getElementById(openRun)?.scrollIntoView({ block: "nearest" });
    // Only when switching to the list, not on every click in it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view]);

  const all = useMemo<Run[]>(
    () => [...(runs.jobs ?? []).map(jobRun), ...ciRuns(ci.data), ...deviceRuns(recentWakes, recentActions, devices)],
    [runs.jobs, ci.data, recentWakes, recentActions, devices]
  );
  const matching = (f: Filter) => all.filter((r) => f === "all" || (f === "failed" ? r.state === "failed" : r.kind === f));
  const shown = matching(filter);
  const live = all.filter((r) => r.state === "live").length;
  const count = (f: Filter) => matching(f).length;
  const hasCI = (ci.data?.settings.repos.length ?? 0) > 0;

  const createSession = async (name: string, steps: WorkflowStep[]) => {
    setSessionBusy(true);
    setSessionError("");
    try {
      await api.createWorkflow({ name, steps });
      toast("Session created. Press Run to start it.", "success");
      setSessionOpen(false);
      await wf.reload();
    } catch (err) {
      setSessionError(errorText(err, "Could not create the session"));
    } finally {
      setSessionBusy(false);
    }
  };

  // Whatever runs now comes first, then by the next start, then by name.
  const ordered = useMemo(() => {
    const running = new Set((runs.jobs ?? []).filter(isLive).map((j) => j.workflow_id));
    const next = (w: { enabled: boolean; next_run_at?: string }) => (w.enabled && w.next_run_at ? Date.parse(w.next_run_at) : Infinity);
    return [...(wf.data?.workflows ?? [])].sort(
      (a, b) => Number(running.has(b.id)) - Number(running.has(a.id)) || (next(a) === next(b) ? 0 : next(a) - next(b)) || a.name.localeCompare(b.name)
    );
  }, [wf.data, runs.jobs]);

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between gap-4">
        <h1 className="text-2xl font-semibold tracking-[-0.02em] text-foreground">Automations</h1>
        {canOperate &&
          real.length > 0 && (
            <Menu
              trigger={
                <>
                  <Plus className="h-3.5 w-3.5" /> New <ChevronDown className="h-3.5 w-3.5" />
                </>
              }
              triggerClassName={buttonVariants({ className: "max-sm:h-10" })}
              className="w-72"
            >
              <button
                type="button"
                className={MENU_ITEM}
                onClick={() => {
                  setSessionError("");
                  setSessionOpen(true);
                }}
              >
                <Moon />
                <span>
                  <span className="block">Session</span>
                  <span className="block text-xs text-muted-foreground">Wake a device, start apps, sleep afterwards</span>
                </span>
              </button>
              <button type="button" className={MENU_ITEM} onClick={() => setBuilder({})}>
                <GitBranch />
                <span>
                  <span className="block">Workflow</span>
                  <span className="block text-xs text-muted-foreground">Choose the steps yourself</span>
                </span>
              </button>
            </Menu>
          )}
      </div>

      <Tabs
        label="Automations"
        idPrefix="auto"
        value={view}
        onChange={show}
        options={[
          { value: "workflows", label: "Workflows" },
          { value: "runs", label: live > 0 ? `Runs (${live} live)` : "Runs" },
          { value: "ci", label: "CI" },
        ]}
      />

      <div id="auto-panel" role="tabpanel" aria-labelledby={`auto-tab-${view}`} className="pt-2">
        {view === "workflows" &&
          (!wf.data ? (
            <Loading failed={wf.failed} />
          ) : (
            <div className="space-y-10">
              {ordered.length > 0 ? (
                <WorkflowList
                  workflows={ordered}
                  jobs={runs.jobs ?? []}
                  devices={lookup}
                  cancelling={runs.cancelling}
                  onCancel={(id) => void runs.cancel(id)}
                  onStarted={runs.put}
                  onEdit={(w) => setBuilder({ workflow: w })}
                  onChanged={wf.reload}
                  onOpenRun={showRun}
                />
              ) : (
                <p className="text-sm text-muted-foreground">
                  {real.length > 0 ? (
                    "Nothing is automated yet. Pick a template below, or press New to choose the steps yourself."
                  ) : (
                    <>
                      Workflows need a device with an agent.{" "}
                      <Link href="/devices" className="text-foreground underline decoration-border-strong underline-offset-4 hover:decoration-foreground">
                        Add a device
                      </Link>
                    </>
                  )}
                </p>
              )}
              <TemplateList templates={wf.data.templates} disabled={!canOperate || real.length === 0} onUse={(t) => setBuilder({ template: t })} />
              <AlertsNote webhook={wf.data.webhookSet} />
            </div>
          ))}

        {view === "runs" &&
          (!runs.jobs ? (
            <Loading failed={runs.failed} />
          ) : all.length === 0 ? (
            <EmptyState icon={<ListChecks />} title="Nothing has run yet" description="Workflows, CI jobs, wakes and device actions are listed here once they run." />
          ) : (
            <div className="space-y-6">
              <SegmentedControl
                label="Filter runs"
                value={filter}
                onChange={setFilter}
                options={[
                  { value: "all", label: "All" },
                  { value: "workflow", label: "Workflows", count: count("workflow") },
                  ...(hasCI ? [{ value: "ci" as const, label: "CI", count: count("ci") }] : []),
                  { value: "device", label: "Devices", count: count("device") },
                  { value: "failed", label: "Failed", count: count("failed") },
                ]}
              />
              {shown.length === 0 ? (
                <p className="text-sm text-muted-foreground">{filter === "failed" ? "Nothing failed." : "Nothing here yet."}</p>
              ) : (
                <RunList
                  runs={shown}
                  open={openRun}
                  onOpen={setOpenRun}
                  onCancel={canOperate ? (id) => void runs.cancel(id) : undefined}
                  cancelling={runs.cancelling}
                />
              )}
            </div>
          ))}

        {view === "ci" &&
          (!ci.data ? (
            <Loading failed={ci.failed} />
          ) : (
            <CIPanel
              data={ci.data}
              onChanged={ci.reload}
              openRun={openRun}
              onOpenRun={setOpenRun}
              onShowAll={() => {
                setFilter("ci");
                show("runs");
              }}
            />
          ))}
      </div>

      {builder && (
        <WorkflowBuilder
          key={builder.workflow?.id ?? builder.template?.id ?? "new"}
          start={builder}
          timezone={wf.data?.timezone ?? "server time"}
          onClose={() => setBuilder(null)}
          onSaved={wf.reload}
        />
      )}
      <SessionModal
        open={sessionOpen}
        devices={real}
        busy={sessionBusy}
        error={sessionError}
        onClose={() => setSessionOpen(false)}
        onCreate={(name, steps) => void createSession(name, steps)}
      />
    </div>
  );
}
