"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { Download, RefreshCw, Upload } from "lucide-react";
import { ApiError, type AgentUpdateRow, type AvailableRelease, type UpdateOverview } from "@compute-hub/api-client";
import { Badge, Button, Card, CardBody, CardHeader, Field, Input, type Tone } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "./app-provider";
import { Modal } from "./modal";

const BUSY_STATES = ["requested", "verifying", "installing", "restarting"];

function agentBadge(row: AgentUpdateRow): { tone: Tone; label: string } {
  switch (row.state) {
    case "queued":
      return { tone: "info", label: row.online ? "Queued" : "Waits for device" };
    case "updating":
      return { tone: "warning", label: "Updating" };
    case "failed":
      return { tone: "danger", label: "Failed" };
  }
  if (row.outdated) return row.can_update ? { tone: "accent", label: "Update available" } : { tone: "neutral", label: "Manual update" };
  return { tone: "success", label: "Up to date" };
}

const message = (err: unknown, fallback: string) => (err instanceof ApiError ? err.message : fallback);

export function UpdatesPanel() {
  const { toast } = useApp();
  const [data, setData] = useState<UpdateOverview | null>(null);
  const [unreachable, setUnreachable] = useState(false);
  const [available, setAvailable] = useState<AvailableRelease[] | null>(null);
  const [working, setWorking] = useState("");
  const [progress, setProgress] = useState(0);
  const [installing, setInstalling] = useState<string | null>(null);
  const [sourceOpen, setSourceOpen] = useState(false);
  const [policyOpen, setPolicyOpen] = useState(false);
  const [password, setPassword] = useState("");
  const [updateAgents, setUpdateAgents] = useState(true);
  const [repo, setRepo] = useState("");
  const [token, setToken] = useState("");
  const [error, setError] = useState("");
  const loadedVersion = useRef("");
  const files = useRef<HTMLInputElement>(null);

  const load = useCallback(async () => {
    try {
      const next = await api.getUpdates();
      loadedVersion.current ||= next.server.version;
      setData(next);
      setUnreachable(false);
    } catch {
      // Expected for a moment while the server restarts.
      setUnreachable(true);
    }
  }, []);

  const moving =
    unreachable || Boolean(data?.server.busy) || Boolean(data?.agents.devices.some((d) => d.state === "updating" || (d.state === "queued" && d.online)));

  useEffect(() => {
    void load();
    const timer = setInterval(() => void load(), moving ? 2000 : 15000);
    return () => clearInterval(timer);
  }, [load, moving]);

  if (!data) return <p className="text-sm text-muted-foreground">{unreachable ? "Cannot reach the server." : "Loading…"}</p>;

  const { server, agents } = data;
  const status = server.status;
  const running = BUSY_STATES.includes(status.state) && server.busy;
  const updatable = agents.devices.filter((d) => d.can_update && d.state !== "updating" && d.state !== "queued");

  const run = async (key: string, fn: () => Promise<void>, fallback: string) => {
    setWorking(key);
    try {
      await fn();
    } catch (err) {
      toast(message(err, fallback), "error");
    } finally {
      setWorking("");
      await load();
    }
  };

  const openSource = () => {
    setRepo(server.source.repo);
    setSourceOpen(true);
  };

  const check = () =>
    run("check", async () => {
      const res = await api.checkUpdates();
      setAvailable(res.releases);
      if (res.releases.length === 0) toast("The server is up to date", "success");
    }, "Could not check for releases");

  const upload = (list: FileList | null) => {
    const picked = Array.from(list ?? []);
    const descriptor = picked.find((f) => f.name.endsWith(".release.json"));
    const bundle = picked.find((f) => f.name.endsWith(".tar.gz"));
    if (files.current) files.current.value = "";
    if (!descriptor || !bundle) {
      toast("Select both files: the .tar.gz bundle and its .release.json", "error");
      return;
    }
    setProgress(0);
    void run("upload", async () => {
      await api.uploadUpdate(descriptor, bundle, setProgress);
      toast("Release verified and ready to install", "success");
    }, "Upload failed");
  };

  const close = () => {
    setInstalling(null);
    setSourceOpen(false);
    setPolicyOpen(false);
    setPassword("");
    setToken("");
    setError("");
  };

  const submit = async (fn: () => Promise<unknown>) => {
    setWorking("submit");
    setError("");
    try {
      await fn();
      close();
    } catch (err) {
      setError(message(err, "That did not work"));
    } finally {
      setWorking("");
      await load();
    }
  };

  const queue = (ids: string[]) => run("queue", async () => void (await api.queueAgentUpdates(ids)), "Could not queue the update");

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title={`Server ${server.version}`}
          action={
            <>
              <Button
                size="sm"
                variant="ghost"
                onClick={openSource}
              >
                Source
              </Button>
              {server.source.repo && (
                <Button size="sm" variant="outline" loading={working === "check"} onClick={() => void check()}>
                  <RefreshCw className="h-3.5 w-3.5" /> Check
                </Button>
              )}
            </>
          }
        />
        <CardBody className="space-y-3">
          {(running || unreachable) && (
            <p role="status" className="text-sm text-warning">
              {unreachable ? "The server is restarting…" : `Updating to ${status.to_version}: ${status.message}`}
            </p>
          )}
          {!running && status.state && !unreachable && (
            <p role="status" className={`text-sm ${status.state === "succeeded" ? "text-success" : "text-danger"}`}>
              {status.state === "requested" ? "The last update did not start." : status.message}
            </p>
          )}
          {loadedVersion.current !== server.version && (
            <Button size="sm" onClick={() => window.location.reload()}>
              Reload to use the new version
            </Button>
          )}
          {!server.installable && <p className="text-xs text-muted-foreground">{server.reason}</p>}

          {server.downloaded.map((r) => (
            <div key={r.version} className="flex items-center justify-between gap-3">
              <span className="text-sm">
                <span className="font-medium">{r.version}</span> <span className="text-muted-foreground">signature verified</span>
              </span>
              <Button size="sm" disabled={!server.installable || running} onClick={() => setInstalling(r.version)}>
                Install
              </Button>
            </div>
          ))}
          {available
            ?.filter((r) => !server.downloaded.some((d) => d.version === r.version))
            .map((r) => (
              <div key={r.version} className="space-y-1">
                <div className="flex items-center justify-between gap-3">
                  <span className="text-sm font-medium">{r.version}</span>
                  <Button
                    size="sm"
                    variant="outline"
                    loading={working === r.version}
                    onClick={() => void run(r.version, async () => void (await api.downloadUpdate(r.version)), "Download failed")}
                  >
                    <Download className="h-3.5 w-3.5" /> Download
                  </Button>
                </div>
                {r.notes && <p className="line-clamp-4 text-xs whitespace-pre-line text-muted-foreground">{r.notes}</p>}
              </div>
            ))}

          {server.installable && server.source.repo && (
            <div className="flex items-center justify-between gap-3 border-t border-border pt-3">
              <div className="min-w-0">
                <p className="text-sm font-medium">Automatic deployment</p>
                <p className="text-xs text-muted-foreground">
                  {server.auto_install
                    ? "New signed releases install on their own, never while CI jobs run."
                    : "Off. New releases wait for you."}
                </p>
              </div>
              <Button size="sm" variant="outline" onClick={() => setPolicyOpen(true)}>
                {server.auto_install ? "Turn off" : "Turn on"}
              </Button>
            </div>
          )}

          <div className="flex flex-wrap items-center gap-3 border-t border-border pt-3">
            <Button size="sm" variant="outline" loading={working === "upload"} onClick={() => files.current?.click()}>
              <Upload className="h-3.5 w-3.5" /> {working === "upload" ? `${Math.round(progress * 100)} %` : "Upload release"}
            </Button>
            <p className="text-xs text-muted-foreground">The .tar.gz bundle together with its .release.json.</p>
            <input ref={files} type="file" multiple accept=".json,.gz" className="hidden" aria-label="Release files" onChange={(e) => upload(e.target.files)} />
          </div>
        </CardBody>
      </Card>

      <Card>
        <CardHeader
          title="Devices"
          description={agents.release_version ? `Agent release ${agents.release_version}` : "No agent release published yet"}
          action={
            updatable.length > 1 && (
              <Button size="sm" loading={working === "queue"} onClick={() => void queue([])}>
                Update all {updatable.length}
              </Button>
            )
          }
        />
        <CardBody className="divide-y divide-border py-0 sm:py-0">
          {agents.devices.length === 0 && <p className="py-4 text-sm text-muted-foreground">No enrolled devices.</p>}
          {agents.devices.map((d) => {
            const badge = agentBadge(d);
            const note = d.state === "failed" || d.state === "updating" ? d.message : d.outdated && !d.can_update ? d.reason : "";
            return (
              <div key={d.device_id} className="flex flex-wrap items-center gap-x-3 gap-y-1.5 py-3">
                <div className="min-w-0 flex-1">
                  <p className="truncate text-sm font-medium">{d.name}</p>
                  <p className="text-xs text-muted-foreground">
                    {d.version}
                    {d.target_version && d.target_version !== d.version ? ` → ${d.target_version}` : ""} · {d.online ? "online" : "offline"}
                  </p>
                </div>
                <Badge tone={badge.tone}>{badge.label}</Badge>
                {d.can_update && d.state !== "updating" && d.state !== "queued" && (
                  <Button size="sm" variant="outline" onClick={() => void queue([d.device_id])}>
                    {d.state === "failed" ? "Retry" : "Update"}
                  </Button>
                )}
                {d.state === "queued" && (
                  <Button size="sm" variant="ghost" onClick={() => void run("cancel", () => api.cancelAgentUpdate(d.device_id), "Could not cancel")}>
                    Cancel
                  </Button>
                )}
                {note && <p className="w-full text-xs break-words text-muted-foreground">{note}</p>}
              </div>
            );
          })}
        </CardBody>
      </Card>

      <Modal
        open={installing !== null}
        onClose={close}
        title={`Install Orbit ${installing ?? ""}`}
        description="The server restarts and is unreachable for about a minute. If the new version does not come up, the previous one and its database are restored."
        className="sm:max-w-md"
      >
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            void submit(() => api.installUpdate(installing ?? "", password, updateAgents));
          }}
        >
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked={updateAgents} onChange={(e) => setUpdateAgents(e.target.checked)} />
            Also update devices afterwards
          </label>
          <Field label="Your password" htmlFor="update-password">
            <Input id="update-password" type="password" autoComplete="current-password" data-autofocus value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
          {error && <p role="alert" className="text-xs text-danger">{error}</p>}
          <Button type="submit" className="w-full" loading={working === "submit"} disabled={!password}>
            Install and restart
          </Button>
        </form>
      </Modal>

      <Modal
        open={policyOpen}
        onClose={close}
        title={server.auto_install ? "Turn off automatic deployment" : "Turn on automatic deployment"}
        description="Orbit checks every 30 minutes and installs signed releases newer than this one, devices included. A version that fails its health check is rolled back and not tried again."
        className="sm:max-w-md"
      >
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            void submit(() => api.setUpdatePolicy(!server.auto_install, password));
          }}
        >
          <Field label="Your password" htmlFor="policy-password">
            <Input id="policy-password" type="password" autoComplete="current-password" data-autofocus value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
          {error && <p role="alert" className="text-xs text-danger">{error}</p>}
          <Button type="submit" className="w-full" loading={working === "submit"} disabled={!password}>
            Confirm
          </Button>
        </form>
      </Modal>

      <Modal
        open={sourceOpen}
        onClose={close}
        title="Release source"
        description="Where new releases are looked for. A private repository needs a fine-grained GitHub token for only that repository, with Contents: read-only. Leave the repository empty to turn this off."
        className="sm:max-w-md"
      >
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            void submit(async () => {
              await api.setUpdateSource(repo, token, password);
              setAvailable(null);
              if (repo.trim()) void check();
            });
          }}
        >
          <Field label="GitHub repository" htmlFor="update-repo">
            <Input id="update-repo" placeholder="owner/name" autoCapitalize="none" autoComplete="off" value={repo} onChange={(e) => setRepo(e.target.value)} />
          </Field>
          <Field label="Access token" htmlFor="update-token" hint={server.source.has_token ? "A token is stored. Leave empty to keep it." : undefined}>
            <Input id="update-token" type="password" autoComplete="off" value={token} onChange={(e) => setToken(e.target.value)} />
          </Field>
          <Field label="Your password" htmlFor="source-password">
            <Input id="source-password" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
          {error && <p role="alert" className="text-xs text-danger">{error}</p>}
          <Button type="submit" className="w-full" loading={working === "submit"} disabled={!password}>
            Save
          </Button>
        </form>
      </Modal>
    </div>
  );
}
