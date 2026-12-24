"use client";

import React, { useCallback, useEffect, useRef, useState } from "react";
import { Boxes, ExternalLink, Settings2, X } from "lucide-react";
import { ApiError, formatRelativeTime, type CIJob, type CINode, type CIOverview, type CIRunner } from "@compute-hub/api-client";
import { Badge, Button, Callout, Card, CardBody, CardHeader, CopyButton, EmptyState, Field, Input, SectionHeader, type Tone } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { Modal } from "@/components/modal";
import { PasswordInput, SecretInput } from "@/components/secret-fields";

const message = (err: unknown, fallback: string) => (err instanceof ApiError ? err.message : fallback);
const gb = (mb: number) => `${Math.round((mb / 1024) * 10) / 10} GB`;

function jobBadge(j: CIJob): { tone: Tone; label: string } {
  if (j.status === "queued") return { tone: "info", label: "Waiting" };
  if (j.status === "in_progress") return { tone: "warning", label: "Running" };
  if (j.conclusion === "success") return { tone: "success", label: "Passed" };
  if (j.conclusion === "failure" || j.conclusion === "timed_out") return { tone: "danger", label: "Failed" };
  return { tone: "neutral", label: j.conclusion || "Done" };
}

const RUNNER_TONES: Record<CIRunner["status"], Tone> = { starting: "info", running: "warning", done: "success", failed: "danger" };

/** Live output of one runner, refreshed when the server announces new lines. */
function RunnerLog({ runner }: { runner: string }) {
  const { lastEvent } = useApp();
  const [lines, setLines] = useState<string[] | null>(null);
  const [error, setError] = useState("");
  const [tick, setTick] = useState(0);
  const box = useRef<HTMLPreElement>(null);
  const follow = useRef(true);

  useEffect(() => {
    if (lastEvent?.type === "ci.log" && (lastEvent.payload as { runner?: string }).runner === runner) setTick((t) => t + 1);
  }, [lastEvent, runner]);

  useEffect(() => {
    let stale = false;
    api
      .getCILog(runner)
      .then((res) => !stale && setLines(res.lines ?? []))
      .catch((err) => !stale && setError(message(err, "Could not load the output")));
    return () => {
      stale = true;
    };
  }, [runner, tick]);

  useEffect(() => {
    if (follow.current && box.current) box.current.scrollTop = box.current.scrollHeight;
  }, [lines]);

  return (
    <pre
      ref={box}
      aria-label="Runner output"
      tabIndex={0}
      onScroll={(e) => {
        const el = e.currentTarget;
        follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
      }}
      className="max-h-80 overflow-auto rounded-lg border border-border bg-zinc-950 p-3 font-mono text-[11px] leading-relaxed whitespace-pre-wrap break-all text-zinc-200"
    >
      {error || (lines === null ? "Loading…" : lines.length === 0 ? "No output yet." : lines.join("\n"))}
    </pre>
  );
}

export default function CIPage() {
  const { user, lastEvent, toast } = useApp();
  const [data, setData] = useState<CIOverview | null>(null);
  const [failed, setFailed] = useState(false);
  const [openLog, setOpenLog] = useState("");
  const [editing, setEditing] = useState(false);
  const [form, setForm] = useState({ repos: [] as string[], repo: "", token: "", enabled: true, suspend_minutes: 10, password: "" });
  const [formError, setFormError] = useState("");
  const [saving, setSaving] = useState(false);

  const isAdmin = user?.role === "admin";
  const canOperate = isAdmin || user?.role === "operator";

  const load = useCallback(async () => {
    try {
      setData(await api.getCI());
      setFailed(false);
    } catch {
      setFailed(true);
    }
  }, []);

  useEffect(() => {
    void load();
    const timer = setInterval(() => void load(), 15000);
    return () => clearInterval(timer);
  }, [load]);

  useEffect(() => {
    if (lastEvent?.type === "ci.updated") void load();
  }, [lastEvent, load]);

  if (!data) return <p className="text-sm text-muted-foreground">{failed ? "Cannot reach the server." : "Loading…"}</p>;

  const settings = data.settings;
  const connected = settings.repos.length > 0;
  const repoErrors = Object.entries(data.repo_errors ?? {});
  const jobs = data.jobs ?? [];
  const runners = data.runners ?? [];
  const nodes = data.nodes ?? [];
  const nodeName = (id: string) => nodes.find((n) => n.device_id === id)?.name ?? "removed device";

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
      await load();
    } catch (err) {
      setFormError(message(err, "Could not save"));
    } finally {
      setSaving(false);
    }
  };

  const act = async (fn: () => Promise<unknown>, fallback: string) => {
    try {
      await fn();
    } catch (err) {
      toast(message(err, fallback), "error");
    }
    await load();
  };

  const nodeState = (n: CINode): { tone: Tone; label: string } => {
    if (!n.enabled) return { tone: "neutral", label: "Not used" };
    if (!n.online) return { tone: "neutral", label: "Offline" };
    if (n.ci.problem) return { tone: "danger", label: "Problem" };
    if (n.active_jobs > 0) return { tone: "warning", label: `${n.active_jobs} running` };
    return { tone: "success", label: "Ready" };
  };

  return (
    <div className="space-y-6">
      <SectionHeader
        title="CI/CD"
        description="GitHub Actions jobs on your own devices, one throwaway container per job."
        actions={
          isAdmin && (
            <Button variant="outline" size="sm" onClick={edit}>
              <Settings2 className="h-3.5 w-3.5" /> {connected ? "Settings" : "Connect"}
            </Button>
          )
        }
      />

      {data.error && <Callout tone="warning">Could not schedule: {data.error}</Callout>}
      {repoErrors.map(([repo, reason]) => (
        <Callout key={repo} tone="warning">
          {repo}: {reason}
        </Callout>
      ))}
      {connected && !settings.enabled && <Callout tone="info">CI is paused. No new runners are started.</Callout>}

      {!connected && (
        <Card>
          <EmptyState
            icon={<Boxes />}
            title="No repository connected"
            description="Connect your private GitHub repositories, then allow CI on a device: compute-hub-agent configure --allow-ci"
            action={isAdmin ? <Button size="sm" onClick={edit}>Connect repositories</Button> : undefined}
          />
        </Card>
      )}

      {connected && (
        <Card>
          <CardHeader
            title="Jobs"
            description={`${settings.repos.length === 1 ? settings.repos[0] : `${settings.repos.length} repositories`}${data.polled_at ? ` · checked ${formatRelativeTime(data.polled_at)}` : ""}`}
          />
          <CardBody className="divide-y divide-border py-0 sm:py-0">
            {jobs.length === 0 && (
              <p className="py-4 text-sm text-muted-foreground">
                No jobs yet. Use <code className="font-mono text-xs">runs-on: [self-hosted, orbit, orbit-m]</code> in a workflow.
              </p>
            )}
            {jobs.map((j) => {
              const badge = jobBadge(j);
              const logName = j.runner_name && runners.some((r) => r.name === j.runner_name) ? j.runner_name : "";
              return (
                <div key={j.id} className="space-y-2 py-3">
                  <div className="flex items-start justify-between gap-3">
                    <div className="min-w-0">
                      <a href={j.url} target="_blank" rel="noreferrer" className="inline-flex max-w-full items-center gap-1.5 text-sm font-medium hover:underline">
                        <span className="truncate">{j.workflow ? `${j.workflow} · ${j.name}` : j.name}</span>
                        <ExternalLink className="h-3 w-3 shrink-0 text-muted-foreground" />
                      </a>
                      <p className="text-xs break-words text-muted-foreground">
                        {j.repo} · {j.branch} · {formatRelativeTime(j.queued_at)}
                        {j.note ? ` · ${j.note}` : ""}
                      </p>
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                      {logName && canOperate && (
                        <Button size="xs" variant="ghost" aria-expanded={openLog === `job-${j.id}`} onClick={() => setOpenLog(openLog === `job-${j.id}` ? "" : `job-${j.id}`)}>
                          Output
                        </Button>
                      )}
                      <Badge tone={badge.tone}>{badge.label}</Badge>
                    </div>
                  </div>
                  {openLog === `job-${j.id}` && logName && <RunnerLog runner={logName} />}
                </div>
              );
            })}
          </CardBody>
        </Card>
      )}

      {runners.length > 0 && (
        <Card>
          <CardHeader title="Runners" description="Each takes one job and is then removed." />
          <CardBody className="divide-y divide-border py-0 sm:py-0">
            {runners.map((r) => {
              const active = r.status === "starting" || r.status === "running";
              return (
                <div key={r.name} className="space-y-2 py-3">
                  <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1.5">
                    <div className="min-w-0 flex-1">
                      <p className="truncate text-sm font-medium">{nodeName(r.device_id)}</p>
                      <p className="text-xs break-words text-muted-foreground">
                        {r.repo} · {r.cpus} CPU · {gb(r.memory_mb)} · {formatRelativeTime(r.created_at)}
                        {r.message ? ` · ${r.message}` : ""}
                      </p>
                    </div>
                    {canOperate && (
                      <Button size="xs" variant="ghost" aria-expanded={openLog === r.name} onClick={() => setOpenLog(openLog === r.name ? "" : r.name)}>
                        Output
                      </Button>
                    )}
                    {active && canOperate && (
                      <Button size="xs" variant="destructive" onClick={() => void act(() => api.cancelCIRunner(r.name), "Could not stop the runner")}>
                        Stop
                      </Button>
                    )}
                    <Badge tone={RUNNER_TONES[r.status]}>{r.status}</Badge>
                  </div>
                  {openLog === r.name && <RunnerLog runner={r.name} />}
                </div>
              );
            })}
          </CardBody>
        </Card>
      )}

      <Card>
        <CardHeader title="Devices" description="The server’s own machine only takes orbit-s jobs, one at a time, and only when it is idle enough." />
        <CardBody className="divide-y divide-border py-0 sm:py-0">
          {nodes.length === 0 && (
            <div className="flex items-center justify-between gap-3 py-4">
              <p className="min-w-0 text-sm text-muted-foreground">
                No device offers CI yet. Install podman or docker, then run <code className="font-mono text-xs break-all">compute-hub-agent configure --allow-ci</code> and restart the agent.
              </p>
              <CopyButton value="compute-hub-agent configure --allow-ci" />
            </div>
          )}
          {nodes.map((n) => {
            const state = nodeState(n);
            return (
              <div key={n.device_id} className="flex flex-wrap items-center gap-x-4 gap-y-2 py-3">
                <div className="min-w-0 flex-1 basis-48">
                  <p className="truncate text-sm font-medium">{n.name}</p>
                  <p className="text-xs break-words text-muted-foreground">
                    {n.ci.problem ?? `${n.ci.cpus} CPU · ${gb(n.ci.memory_mb)} · ${n.ci.arch} · ${n.ci.rootless ? "rootless " : ""}${n.ci.runtime}`}
                  </p>
                </div>
                {isAdmin && (
                  <div className="flex items-center gap-4 text-xs">
                    <label className="flex items-center gap-1.5">
                      <input type="checkbox" checked={n.enabled} onChange={(e) => void act(() => api.setCINode(n.device_id, e.target.checked, n.primary), "Could not save")} />
                      Use for CI
                    </label>
                    <label className="flex items-center gap-1.5">
                      <input type="checkbox" checked={n.primary} onChange={(e) => void act(() => api.setCINode(n.device_id, n.enabled, e.target.checked), "Could not save")} />
                      Runs Orbit
                    </label>
                  </div>
                )}
                <Badge tone={state.tone}>{state.label}</Badge>
              </div>
            );
          })}
        </CardBody>
      </Card>

      {(data.sizes ?? []).length > 0 && (
        <p className="text-xs text-muted-foreground">
          Job sizes: {data.sizes.map((s) => `${s.name} (${s.cpus} CPU, ${gb(s.memory_mb)}, ${s.max_minutes} min)`).join(" · ")}
        </p>
      )}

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
          <Field label="Your password" htmlFor="ci-password">
            <PasswordInput id="ci-password" value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} />
          </Field>
          {formError && <p role="alert" className="text-xs text-danger">{formError}</p>}
          <Button type="submit" className="w-full" loading={saving} disabled={!form.password}>
            Save
          </Button>
        </form>
      </Modal>
    </div>
  );
}
