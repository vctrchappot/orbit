"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, type AgentUpdateRow, type AvailableRelease, type UpdateOverview } from "@compute-hub/api-client";
import { Button, Field, FormError, Input, Row, Section, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "./app-provider";
import { Modal } from "./modal";
import { ReleaseNotes } from "./release-notes";
import { PasswordInput, SecretInput } from "./secret-fields";

const BUSY_STATES = ["requested", "verifying", "installing", "restarting"];

function agentState(row: AgentUpdateRow, release: string): { label: string; tone?: string } {
  switch (row.state) {
    case "queued":
      return { label: row.online ? "Update starts soon" : "Updates once it is online" };
    case "updating":
      return { label: "Updating…", tone: "text-foreground" };
    case "failed":
      return { label: "Update failed", tone: "text-danger" };
  }
  // Without a release there is nothing to compare with.
  if (!release) return { label: "" };
  if (!row.outdated) return { label: "Up to date" };
  return row.can_update ? { label: "Update available", tone: "text-foreground" } : { label: "Must be updated on the device", tone: "text-warning" };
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

  if (!data) return <p className="text-sm text-muted-foreground">{unreachable ? "The server does not answer." : "Loading…"}</p>;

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
      toast("Choose both files: the .tar.gz bundle and its .release.json", "error");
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

  const queue = (ids: string[]) => run("queue", async () => void (await api.queueAgentUpdates(ids)), "Could not start the update");

  return (
    <>
      <Section
        title="Server"
        description={`Version ${server.version}`}
        action={
          <>
            <Button variant="ghost" onClick={openSource}>
              Source
            </Button>
            {server.source.repo && (
              <Button variant="secondary" loading={working === "check"} onClick={() => void check()}>
                Check for updates
              </Button>
            )}
          </>
        }
      >
        {(running || unreachable) && (
          <p role="status" className="border-b border-border py-3 text-sm text-warning">
            {unreachable ? "The server is restarting…" : `Updating to ${status.to_version}: ${status.message}`}
          </p>
        )}
        {!running && status.state && !unreachable && (
          <p role="status" className={cn("border-b border-border py-3 text-sm", status.state === "succeeded" ? "text-muted-foreground" : "text-danger")}>
            {status.state === "requested" ? "The last update did not start." : status.message}
          </p>
        )}
        {loadedVersion.current !== server.version && (
          <Row title="This page is from the old version" action={<Button onClick={() => window.location.reload()}>Reload</Button>} />
        )}
        {!server.installable && <p className="border-b border-border py-3 text-sm text-muted-foreground">{server.reason}</p>}

        {server.downloaded.map((r) => (
          <Row
            key={r.version}
            title={`Orbit ${r.version}`}
            description="Downloaded, signature is valid"
            action={
              <Button disabled={!server.installable || running} onClick={() => setInstalling(r.version)}>
                Install<span className="sr-only"> {r.version}</span>
              </Button>
            }
          />
        ))}
        {available
          ?.filter((r) => !server.downloaded.some((d) => d.version === r.version))
          .map((r) => (
            <Row
              key={r.version}
              title={`Orbit ${r.version}`}
              className="items-start"
              description={r.notes ? <ReleaseNotes text={r.notes} /> : undefined}
              action={
                <Button
                  variant="secondary"
                  loading={working === r.version}
                  onClick={() => void run(r.version, async () => void (await api.downloadUpdate(r.version)), "Download failed")}
                >
                  Download<span className="sr-only"> {r.version}</span>
                </Button>
              }
            />
          ))}

        {server.installable && server.source.repo && (
          <Row
            title="Install updates on their own"
            description={server.auto_install ? "On. New signed versions are installed, but never while CI jobs run." : "Off. New versions wait for you."}
            action={
              <Button variant="secondary" onClick={() => setPolicyOpen(true)}>
                {server.auto_install ? "Turn off" : "Turn on"}
              </Button>
            }
          />
        )}
        <Row
          title="Install from files"
          description="Only needed without a source. Choose the .tar.gz file and its .release.json together."
          action={
            <Button variant="secondary" loading={working === "upload"} onClick={() => files.current?.click()}>
              {working === "upload" ? `${Math.round(progress * 100)}%` : "Choose files"}
            </Button>
          }
        />
        <input ref={files} type="file" multiple accept=".json,.gz" className="hidden" aria-label="Release files" onChange={(e) => upload(e.target.files)} />
      </Section>

      <Section
        title="Devices"
        description={agents.release_version ? `The newest version for devices is ${agents.release_version}` : "No version for devices is available yet"}
        action={
          updatable.length > 1 && (
            <Button loading={working === "queue"} onClick={() => void queue([])}>
              Update all {updatable.length}
            </Button>
          )
        }
      >
        {agents.devices.length === 0 && <p className="py-3 text-sm text-muted-foreground">No device is connected yet.</p>}
        {agents.devices.map((d) => {
          const s = agentState(d, agents.release_version);
          const note = d.state === "failed" || d.state === "updating" ? d.message : d.outdated && !d.can_update ? d.reason : "";
          return (
            <Row
              key={d.device_id}
              title={d.name}
              description={
                <>
                  <span className="block">
                    {d.version}
                    {d.target_version && d.target_version !== d.version && `, then ${d.target_version}`}
                    {!d.online && ", offline"}
                    {s.label && (
                      <>
                        . <span className={s.tone}>{s.label}</span>
                      </>
                    )}
                  </span>
                  {note && <span className="block break-words">{note}</span>}
                </>
              }
              action={
                d.can_update && d.state !== "updating" && d.state !== "queued" ? (
                  <Button variant="secondary" onClick={() => void queue([d.device_id])}>
                    {d.state === "failed" ? "Try again" : "Update"}
                    <span className="sr-only"> {d.name}</span>
                  </Button>
                ) : d.state === "queued" ? (
                  <Button variant="ghost" onClick={() => void run("cancel", () => api.cancelAgentUpdate(d.device_id), "Could not cancel")}>
                    Cancel<span className="sr-only"> the update of {d.name}</span>
                  </Button>
                ) : undefined
              }
            />
          );
        })}
      </Section>

      <Modal
        open={installing !== null}
        onClose={close}
        title={`Install Orbit ${installing ?? ""}?`}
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
            <PasswordInput id="update-password" data-autofocus value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
          <FormError>{error}</FormError>
          <Button type="submit" className="w-full" loading={working === "submit"} disabled={!password}>
            Install and restart
          </Button>
        </form>
      </Modal>

      <Modal
        open={policyOpen}
        onClose={close}
        title={server.auto_install ? "Stop installing updates on their own?" : "Install updates on their own?"}
        description={
          server.auto_install
            ? "New versions then wait until you install them."
            : "Orbit looks for a new signed version every 30 minutes and installs it, devices included. If a version does not start, the old one comes back and it is not tried again."
        }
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
            <PasswordInput id="policy-password" data-autofocus value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
          <FormError>{error}</FormError>
          <Button type="submit" className="w-full" loading={working === "submit"} disabled={!password}>
            {server.auto_install ? "Turn off" : "Turn on"}
          </Button>
        </form>
      </Modal>

      <Modal
        open={sourceOpen}
        onClose={close}
        title="Where updates come from"
        description="A public repository needs no token. A private one needs a fine-grained GitHub token for only that repository, with Contents: read-only. Leave the repository empty to look for no updates."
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
            <SecretInput id="update-token" value={token} onChange={(e) => setToken(e.target.value)} />
          </Field>
          <Field label="Your password" htmlFor="source-password">
            <PasswordInput id="source-password" value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
          <FormError>{error}</FormError>
          <Button type="submit" className="w-full" loading={working === "submit"} disabled={!password}>
            Save
          </Button>
        </form>
      </Modal>
    </>
  );
}
