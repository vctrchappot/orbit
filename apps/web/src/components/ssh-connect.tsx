"use client";

import { useCallback, useEffect, useState } from "react";
import dynamic from "next/dynamic";
import { Download, ExternalLink } from "lucide-react";
import {
  ApiError,
  formatRelativeTime,
  type Device,
  type RemoteDesktopLauncher,
  type RemoteSession,
  type SessionKind,
} from "@compute-hub/api-client";
import { Button, CopyButton, Field, Input, Row, Section, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { lanAddress, tailnetAddress } from "@/lib/device";
import { useApp } from "./app-provider";
import { SecretInput } from "./secret-fields";

/** Programs on the viewer's own computer that can reach this device. */
export function NativeApps({ device, onLaunched }: { device: Device; onLaunched: () => void }) {
  const { user, toast } = useApp();
  const [launchers, setLaunchers] = useState<RemoteDesktopLauncher[]>([]);
  const canOperate = user?.role === "admin" || user?.role === "operator";

  useEffect(() => {
    let alive = true;
    api
      .getRemoteDesktopLaunchers(device.id)
      .then((r) => alive && setLaunchers(r.launchers))
      .catch(() => alive && setLaunchers([]));
    return () => {
      alive = false;
    };
  }, [device.id, device.status]);

  const launch = (l: RemoteDesktopLauncher) => {
    if (l.kind !== "ssh" && canOperate) {
      api.createSession(device.id, { kind: l.kind as SessionKind }).then(onLaunched).catch(() => {});
    }
    if (l.rdp_profile) {
      const url = URL.createObjectURL(new Blob([l.rdp_profile], { type: "application/x-rdp" }));
      const a = document.createElement("a");
      a.href = url;
      a.download = `${device.slug || "device"}.rdp`;
      a.click();
      URL.revokeObjectURL(url);
      toast("Downloaded the .rdp file", "success");
    } else if (l.uri) {
      window.location.href = l.uri;
    }
  };

  if (launchers.length === 0) return null;
  return (
    <Section title="Apps on your computer">
      {launchers.map((l) => (
        <Row
          key={l.kind}
          title={<span className={cn(!l.available && "text-muted-foreground")}>{l.label}</span>}
          description={l.status_note}
          action={
            l.available && (
              <>
                {l.command && <CopyButton value={l.command} label="Copy command" className="h-8 w-8" />}
                {(l.rdp_profile || l.uri) && (
                  <Button variant="secondary" onClick={() => launch(l)}>
                    {l.rdp_profile ? <Download className="h-3.5 w-3.5" /> : <ExternalLink className="h-3.5 w-3.5" />}
                    {l.rdp_profile ? "Download .rdp" : "Open"}
                  </Button>
                )}
              </>
            )
          }
        />
      ))}
    </Section>
  );
}

const SshTerminal = dynamic(() => import("./ssh-terminal").then((m) => m.SshTerminal), { ssr: false });

/** SSH through the server with the user's own key, plus the sessions opened so far. */
export function SshConnect({ device, refreshKey }: { device: Device; refreshKey: number }) {
  const { user, lastEvent, toast, may } = useApp();
  const [sessions, setSessions] = useState<RemoteSession[]>([]);
  const [serverKeySet, setServerKeySet] = useState(false);
  const [shown, setShown] = useState(false);
  const [username, setUsername] = useState("");
  const [host, setHost] = useState(() => tailnetAddress(device) || lanAddress(device));
  const [port, setPort] = useState("22");
  const [privateKey, setPrivateKey] = useState("");
  const [passphrase, setPassphrase] = useState("");
  const [password, setPassword] = useState("");
  const [newKey, setNewKey] = useState("");
  const [trustNewKey, setTrustNewKey] = useState(false);
  const [connecting, setConnecting] = useState(false);
  const [active, setActive] = useState<{ session: RemoteSession; wsPath: string } | null>(null);
  const canOperate = user?.role === "admin" || user?.role === "operator";
  // The server's own key opens a shell without anybody proving who they are.
  const serverKey = serverKeySet && user?.role === "admin";

  const load = useCallback(async () => {
    try {
      const res = await api.listSessions({ device_id: device.id, limit: 20 });
      setSessions(res.sessions);
      setServerKeySet(res.server_key_set);
    } catch {
      /* the list stays as it was */
    }
  }, [device.id]);

  useEffect(() => {
    void load();
  }, [load, refreshKey]);
  useEffect(() => {
    if (lastEvent?.type === "session.updated") void load();
  }, [lastEvent, load]);

  const open = async (e: React.FormEvent) => {
    e.preventDefault();
    setConnecting(true);
    try {
      const res = await api.createSession(device.id, {
        kind: "ssh",
        target_host: host.trim() || undefined,
        target_port: Number(port) || 22,
        ssh_username: username.trim(),
        private_key_pem: privateKey.trim() || undefined,
        passphrase: passphrase || undefined,
        password: serverKey && !privateKey.trim() ? password : undefined,
        accept_host_key: newKey && trustNewKey ? newKey : undefined,
      });
      setPrivateKey("");
      setPassphrase("");
      setPassword("");
      setNewKey("");
      setTrustNewKey(false);
      if (res.ws_path) {
        setActive({ session: res.session, wsPath: res.ws_path });
        setShown(false);
      }
      await load();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Could not open the SSH session", "error");
    } finally {
      setConnecting(false);
    }
  };

  const terminate = async (id: string) => {
    try {
      await api.terminateSession(id);
      if (active?.session.id === id) setActive(null);
      await load();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Could not end the session", "error");
    }
  };

  return (
    <>
      {canOperate && may("ssh", device.id) && (
        <Section
          title="SSH with your own key"
          description="Goes through the server. The key is used once and never stored."
          action={
            !shown && (
              <Button variant="secondary" onClick={() => setShown(true)}>
                Set up
              </Button>
            )
          }
        >
          {active && (
              <SshTerminal
                session={active.session}
                wsPath={active.wsPath}
                onHostKeyChanged={(key) => {
                  setNewKey(key);
                  setShown(true);
                }}
                onEnded={() => {
                  setActive(null);
                  void load();
                }}
              />
          )}
          {shown && (
            <form onSubmit={open} className="max-w-2xl space-y-4 pt-4">
              <div className="grid gap-4 sm:grid-cols-[1fr_1fr_6rem]">
                <Field label="User" htmlFor="ssh-user">
                  <Input id="ssh-user" required autoCapitalize="none" autoComplete="off" value={username} onChange={(e) => setUsername(e.target.value)} />
                </Field>
                <Field label="Address" htmlFor="ssh-host">
                  <Input id="ssh-host" required value={host} onChange={(e) => setHost(e.target.value)} placeholder="100.x.y.z" className="font-mono" />
                </Field>
                <Field label="Port" htmlFor="ssh-port">
                  <Input id="ssh-port" inputMode="numeric" pattern="[0-9]*" value={port} onChange={(e) => setPort(e.target.value)} />
                </Field>
              </div>
              <Field label={serverKey ? "Private key (optional, the server has one)" : "Private key"} htmlFor="ssh-key">
                <textarea
                  id="ssh-key"
                  rows={4}
                  required={!serverKey}
                  spellCheck={false}
                  value={privateKey}
                  onChange={(e) => setPrivateKey(e.target.value)}
                  placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
                  className="w-full rounded-lg border border-border bg-background p-2.5 font-mono text-xs text-foreground placeholder:text-subtle-foreground focus-visible:border-accent focus-visible:ring-2 focus-visible:ring-accent/25 focus-visible:outline-none"
                />
              </Field>
              <Field label="Passphrase (if the key has one)" htmlFor="ssh-pass" className="max-w-sm">
                <SecretInput id="ssh-pass" value={passphrase} onChange={(e) => setPassphrase(e.target.value)} />
              </Field>
              {serverKey && !privateKey.trim() && (
                <Field label="Your Orbit password (to use the server's key)" htmlFor="ssh-password" className="max-w-sm">
                  <Input id="ssh-password" type="password" autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
                </Field>
              )}
              {newKey && (
                <div className="space-y-2 text-sm">
                  <p className="text-warning">
                    The device showed another host key than before: <span className="break-all font-mono">{newKey}</span>
                  </p>
                  <label className="flex min-h-8 items-center gap-2.5 text-foreground max-sm:min-h-10">
                    <input type="checkbox" checked={trustNewKey} onChange={(e) => setTrustNewKey(e.target.checked)} />
                    I set the device up again. Trust this key from now on.
                  </label>
                </div>
              )}
              <div className="flex gap-2">
                <Button type="submit" loading={connecting}>
                  Connect
                </Button>
                <Button
                  variant="ghost"
                  onClick={() => {
                    setShown(false);
                    setPrivateKey("");
                    setPassphrase("");
                    setPassword("");
                  }}
                >
                  Cancel
                </Button>
              </div>
            </form>
          )}
        </Section>
      )}

      {sessions.length > 0 && (
        <Section title="Past sessions">
          {sessions.map((s) => {
            const live = s.status === "active" || s.status === "pending";
            return (
              <Row
                key={s.id}
                title={
                  <>
                    {s.kind.toUpperCase()}
                    {s.kind === "ssh" && (
                      <span className="ml-2 font-mono font-normal text-muted-foreground">
                        {s.ssh_username ? `${s.ssh_username}@` : ""}
                        {s.target_host}
                      </span>
                    )}
                  </>
                }
                description={
                  <>
                    {formatRelativeTime(s.started_at)}, {s.user_email}
                    {s.duration_seconds != null && `, ${s.duration_seconds} s`}
                    {s.error_message && <span className="text-danger">, {s.error_message}</span>}
                  </>
                }
                action={
                  live && canOperate ? (
                    <Button variant="danger-ghost" onClick={() => void terminate(s.id)}>
                      End session
                    </Button>
                  ) : (
                    <span className={cn("text-sm", s.status === "failed" ? "text-danger" : "text-muted-foreground")}>{s.status}</span>
                  )
                }
              />
            );
          })}
        </Section>
      )}
    </>
  );
}
