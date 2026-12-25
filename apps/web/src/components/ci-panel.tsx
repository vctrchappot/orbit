"use client";

import React, { useMemo, useState } from "react";
import { Boxes, Settings2, X } from "lucide-react";
import { formatRelativeTime, type CINode, type CIOverview } from "@compute-hub/api-client";
import { Button, CopyButton, EmptyState, Field, Input, Row, Section, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { Modal } from "@/components/modal";
import { RunList, ciRuns } from "@/components/run-list";
import { RunnerLog } from "@/components/runner-log";
import { SecretInput } from "@/components/secret-fields";

const RECENT = 8;
const gb = (mb: number) => `${Math.round((mb / 1024) * 10) / 10} GB`;

function nodeState(n: CINode): { text: string; tone?: string } {
  if (!n.enabled) return { text: "Not used" };
  if (!n.online) return { text: "Offline" };
  if (n.ci.problem) return { text: "Problem", tone: "text-danger" };
  if (n.active_jobs > 0) return { text: `${n.active_jobs} running`, tone: "text-foreground" };
  return { text: "Ready", tone: "text-success" };
}

/** GitHub Actions jobs on the own devices: what is connected, what runs, and where. */
export function CIPanel({
  data,
  onChanged,
  openRun,
  onOpenRun,
  onShowAll,
}: {
  data: CIOverview;
  onChanged: () => Promise<void>;
  openRun: string | null;
  onOpenRun: (id: string | null) => void;
  onShowAll: () => void;
}) {
  const { user, toast } = useApp();
  const [openLog, setOpenLog] = useState("");
  const [editing, setEditing] = useState(false);
  const [form, setForm] = useState({ repos: [] as string[], repo: "", token: "", enabled: true, suspend_minutes: 10, password: "" });
  const [formError, setFormError] = useState("");
  const [saving, setSaving] = useState(false);
  const runs = useMemo(() => ciRuns(data), [data]);

  const isAdmin = user?.role === "admin";
  const canOperate = isAdmin || user?.role === "operator";
  const settings = data.settings;
  const connected = settings.repos.length > 0;
  const nodes = data.nodes ?? [];
  const sizes = data.sizes ?? [];
  const taken = new Set((data.jobs ?? []).map((j) => j.runner_name));
  // A finished runner whose job is listed above has nothing to add.
  const runners = (data.runners ?? []).filter((r) => r.status === "starting" || r.status === "running" || (r.status === "failed" && !taken.has(r.name)));
  const nodeName = (id: string) => nodes.find((n) => n.device_id === id)?.name ?? "Removed device";
  const problems = [
    ...(data.error ? [`No runners could be started: ${data.error}`] : []),
    ...Object.entries(data.repo_errors ?? {}).map(([repo, reason]) => `${repo}: ${reason}`),
  ];

  const edit = () => {
    setForm({ repos: settings.repos, repo: "", token: "", enabled: connected ? settings.enabled : true, suspend_minutes: settings.suspend_minutes, password: "" });
    setFormError("");
    setEditing(true);
  };

  // Also takes several at once, for example from a pasted list.
  const withTyped = () => {
    const repos = [...form.repos];
    for (const r of form.repo.split(/[\s,]+/).filter(Boolean)) {
      if (!repos.some((x) => x.toLowerCase() === r.toLowerCase())) repos.push(r);
    }
    return repos;
  };
  const addRepo = () => setForm({ ...form, repos: withTyped(), repo: "" });

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    setFormError("");
    try {
      const { token, enabled, suspend_minutes, password } = form;
      const repos = withTyped();
      // Without a repository there is nothing to start: that disconnects.
      await api.setCISettings({ repos, token, enabled: enabled && repos.length > 0, suspend_minutes, password });
      setEditing(false);
      await onChanged();
    } catch (err) {
      setFormError(errorText(err, "Could not save"));
    } finally {
      setSaving(false);
    }
  };

  const act = async (fn: () => Promise<unknown>, fallback: string) => {
    try {
      await fn();
    } catch (err) {
      toast(errorText(err, fallback), "error");
    }
    await onChanged();
  };

  const repositories = connected ? (
    <Section
      title="Repositories"
      description={
        settings.enabled
          ? data.polled_at
            ? `Checked ${formatRelativeTime(data.polled_at).toLowerCase()}`
            : "Not checked yet"
          : "Paused. Waiting jobs get no runner."
      }
      action={
        isAdmin && (
          <Button variant="secondary" onClick={edit}>
            <Settings2 className="h-3.5 w-3.5" /> Change
          </Button>
        )
      }
    >
      <ul>
        {settings.repos.map((r) => {
          const reason = Object.entries(data.repo_errors ?? {}).find(([k]) => k.toLowerCase() === r.toLowerCase())?.[1];
          return (
            <li key={r}>
              <Row title={r} description={reason && <span className="text-warning">{reason}</span>} />
            </li>
          );
        })}
      </ul>
    </Section>
  ) : (
    <EmptyState
      icon={<Boxes />}
      title="Run GitHub Actions on your devices"
      description="Connect your private repositories. Each job then gets its own throwaway container on one of your devices."
      action={isAdmin ? <Button onClick={edit}>Connect repositories</Button> : undefined}
    />
  );

  return (
    <div className="space-y-10">
      {problems.length > 0 && (
        <ul className="space-y-2">
          {problems.map((p) => (
            <li key={p} className="flex items-start gap-3 text-sm break-words text-foreground">
              <span aria-hidden className="mt-1.5 h-2 w-2 shrink-0 rounded-[2px] bg-warning" />
              {p}
            </li>
          ))}
        </ul>
      )}

      {!connected && repositories}

      {connected && (
        <Section
          title="Latest jobs"
          action={
            runs.length > RECENT && (
              <Button variant="ghost" onClick={onShowAll}>
                Show all {runs.length}
              </Button>
            )
          }
        >
          {runs.length === 0 ? (
            <p className="py-3 text-sm text-muted-foreground">
              No jobs yet. Use <code className="font-mono break-words text-foreground">runs-on: [self-hosted, orbit, orbit-m]</code> in a GitHub workflow.
            </p>
          ) : (
            <div className="pt-4">
              <RunList runs={runs.slice(0, RECENT)} open={openRun} onOpen={onOpenRun} />
            </div>
          )}
        </Section>
      )}

      {runners.length > 0 && (
        <Section title="Runners" description="Each takes one job and is then removed.">
          <ul>
            {runners.map((r) => (
              <li key={r.name} className="border-b border-border last:border-b-0">
                <Row
                  className="border-b-0"
                  title={nodeName(r.device_id)}
                  description={
                    <span className={cn(r.status === "failed" && "text-danger")}>
                      {[r.repo, `${r.cpus} CPU`, gb(r.memory_mb), r.message].filter(Boolean).join(", ")}
                    </span>
                  }
                  action={
                    <>
                      <span className="text-sm text-muted-foreground">{{ starting: "Starting", running: "Running", failed: "Failed", done: "Done" }[r.status]}</span>
                      {canOperate && (
                        <Button variant="ghost" aria-expanded={openLog === r.name} onClick={() => setOpenLog(openLog === r.name ? "" : r.name)}>
                          Output
                        </Button>
                      )}
                      {canOperate && r.status !== "failed" && (
                        <Button variant="secondary" onClick={() => void act(() => api.cancelCIRunner(r.name), "Could not stop the runner")}>
                          Stop
                        </Button>
                      )}
                    </>
                  }
                />
                {openLog === r.name && (
                  <div className="pb-4">
                    <RunnerLog runner={r.name} />
                  </div>
                )}
              </li>
            ))}
          </ul>
        </Section>
      )}

      <Section title="Devices" description="The machine Orbit runs on only takes small jobs, one at a time, and only while it is idle enough.">
        {nodes.length === 0 && (
          <Row
            title="No device offers CI yet"
            description={
              <>
                Install podman or docker on it, then run <code className="font-mono break-all text-foreground">compute-hub-agent configure --allow-ci</code> and
                restart the agent.
              </>
            }
            action={<CopyButton value="compute-hub-agent configure --allow-ci" />}
          />
        )}
        <ul>
          {nodes.map((n) => {
            const state = nodeState(n);
            return (
              <li key={n.device_id} className="flex flex-wrap items-center gap-x-6 gap-y-2 border-b border-border py-3">
                <div className="min-w-0 flex-1 basis-56">
                  <p className="text-sm font-medium break-words text-foreground">{n.name}</p>
                  <p className={cn("text-sm break-words", n.ci.problem ? "text-danger" : "text-muted-foreground")}>
                    {n.ci.problem ?? [`${n.ci.cpus} CPU`, gb(n.ci.memory_mb), n.ci.arch, `${n.ci.rootless ? "rootless " : ""}${n.ci.runtime}`].join(", ")}
                  </p>
                </div>
                {isAdmin && (
                  <div className="flex items-center gap-4 text-sm">
                    <label className="flex min-h-8 items-center gap-2">
                      <input type="checkbox" checked={n.enabled} onChange={(e) => void act(() => api.setCINode(n.device_id, e.target.checked, n.primary), "Could not save")} />
                      Use for CI
                    </label>
                    <label className="flex min-h-8 items-center gap-2">
                      <input type="checkbox" checked={n.primary} onChange={(e) => void act(() => api.setCINode(n.device_id, n.enabled, e.target.checked), "Could not save")} />
                      Runs Orbit
                    </label>
                  </div>
                )}
                <span className={cn("ml-auto w-20 text-right text-sm text-muted-foreground", state.tone)}>{state.text}</span>
              </li>
            );
          })}
        </ul>
        {sizes.length > 0 && (
          <p className="pt-3 text-sm text-muted-foreground">
            Job sizes: {sizes.map((s) => `${s.name} (${s.cpus} CPU, ${gb(s.memory_mb)}, ${s.max_minutes} min)`).join(", ")}
          </p>
        )}
      </Section>

      {connected && repositories}

      <Modal
        open={editing}
        onClose={() => setEditing(false)}
        title="GitHub repositories"
        description="Only private repositories are accepted: anyone could run code on your devices through a public one. The token needs Administration (read and write) and Actions (read) on every repository listed here."
        className="sm:max-w-md"
      >
        <form className="space-y-3" onSubmit={(e) => void save(e)}>
          {form.repos.length > 0 && (
            <ul aria-label="Repositories" className="divide-y divide-border rounded-lg border border-border">
              {form.repos.map((r) => (
                <li key={r} className="flex items-center justify-between gap-2 py-1 pr-1 pl-3">
                  <span className="min-w-0 truncate text-sm">{r}</span>
                  <Button type="button" size="xs" variant="ghost" aria-label={`Remove ${r}`} onClick={() => setForm({ ...form, repos: form.repos.filter((x) => x !== r) })}>
                    <X className="h-3.5 w-3.5" />
                  </Button>
                </li>
              ))}
            </ul>
          )}
          <Field label="Add repository" htmlFor="ci-repo">
            <div className="flex gap-2">
              <Input
                id="ci-repo"
                placeholder="owner/name"
                autoCapitalize="none"
                autoComplete="off"
                value={form.repo}
                onChange={(e) => setForm({ ...form, repo: e.target.value })}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && form.repo.trim()) {
                    e.preventDefault();
                    addRepo();
                  }
                }}
              />
              <Button type="button" variant="outline" disabled={!form.repo.trim()} onClick={addRepo}>
                Add
              </Button>
            </div>
          </Field>
          <Field label="Access token" htmlFor="ci-token" hint={settings.has_token ? "A token is stored. Leave empty to keep it." : undefined}>
            <SecretInput id="ci-token" value={form.token} onChange={(e) => setForm({ ...form, token: e.target.value })} />
          </Field>
          <Field label="Sleep woken devices after (minutes, 0 = never)" htmlFor="ci-suspend">
            <Input id="ci-suspend" type="number" min={0} max={240} value={form.suspend_minutes} onChange={(e) => setForm({ ...form, suspend_minutes: Number(e.target.value) })} />
          </Field>
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked={form.enabled} onChange={(e) => setForm({ ...form, enabled: e.target.checked })} />
            Start runners for waiting jobs
          </label>
          <Field label="Your password" htmlFor="ci-confirm">
            <SecretInput id="ci-confirm" value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} />
          </Field>
          {formError && <p role="alert" className="text-sm text-danger">{formError}</p>}
          <Button type="submit" className="w-full" loading={saving} disabled={!form.password}>
            Save
          </Button>
        </form>
      </Modal>
    </div>
  );
}
