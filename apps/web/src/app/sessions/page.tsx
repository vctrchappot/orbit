"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import Link from "next/link";
import {
  Check,
  Copy,
  Download,
  ExternalLink,
  KeyRound,
  Monitor,
  ShieldCheck,
  Square,
  Terminal,
} from "lucide-react";
import {
  ApiError,
  formatRelativeTime,
  type RemoteDesktopLauncher,
  type RemoteSession,
  type SessionKind,
} from "@compute-hub/api-client";
import {
  Badge,
  Button,
  Card,
  EmptyState,
  Input,
  Label,
  SectionHeader,
  StatusBadge,
} from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { SecretInput } from "@/components/secret-fields";
import { SshTerminal } from "@/components/ssh-terminal";
import { lanAddress, tailnetAddress } from "@/lib/device";

export default function SessionsPage() {
  const { devices, user, lastEvent, toast } = useApp();
  const realDevices = useMemo(() => devices.filter((d) => !d.is_demo), [devices]);

  const [selectedDeviceId, setSelectedDeviceId] = useState<string>("");
  const [sessions, setSessions] = useState<RemoteSession[]>([]);
  const [serverKeySet, setServerKeySet] = useState(false);
  const [launchers, setLaunchers] = useState<RemoteDesktopLauncher[]>([]);
  const [loading, setLoading] = useState(true);

  const [sshUser, setSshUser] = useState("");
  const [sshHost, setSshHost] = useState("");
  const [sshPort, setSshPort] = useState(22);
  const [privateKey, setPrivateKey] = useState("");
  const [passphrase, setPassphrase] = useState("");
  const [connecting, setConnecting] = useState(false);
  const [activeTerminal, setActiveTerminal] = useState<{
    session: RemoteSession;
    wsPath: string;
    deviceName: string;
  } | null>(null);
  const [copiedId, setCopiedId] = useState<string | null>(null);

  const canOperate = user?.role === "admin" || user?.role === "operator";
  const deviceMap = useMemo(() => new Map(devices.map((d) => [d.id, d])), [devices]);

  useEffect(() => {
    if (selectedDeviceId) return;
    if (typeof window !== "undefined") {
      const fromUrl = new URLSearchParams(window.location.search).get("device");
      if (fromUrl && devices.some((d) => d.id === fromUrl)) {
        setSelectedDeviceId(fromUrl);
        return;
      }
    }
    if (realDevices[0]) {
      setSelectedDeviceId(realDevices[0].id);
    } else if (devices[0]) {
      setSelectedDeviceId(devices[0].id);
    }
  }, [devices, realDevices, selectedDeviceId]);

  const selectedDevice = deviceMap.get(selectedDeviceId) ?? null;

  useEffect(() => {
    if (!selectedDevice) return;
    setSshHost(tailnetAddress(selectedDevice) || lanAddress(selectedDevice));
  }, [selectedDevice]);

  const loadSessions = useCallback(async () => {
    try {
      const res = await api.listSessions({ limit: 40 });
      setSessions(res.sessions);
      setServerKeySet(res.server_key_set);
    } catch {
      // handled gracefully
    } finally {
      setLoading(false);
    }
  }, []);

  const loadLaunchers = useCallback(async () => {
    if (!selectedDeviceId) {
      setLaunchers([]);
      return;
    }
    try {
      const res = await api.getRemoteDesktopLaunchers(selectedDeviceId);
      setLaunchers(res.launchers);
    } catch {
      setLaunchers([]);
    }
  }, [selectedDeviceId]);

  useEffect(() => {
    loadSessions();
  }, [loadSessions]);

  useEffect(() => {
    loadLaunchers();
  }, [loadLaunchers]);

  useEffect(() => {
    if (lastEvent?.type === "session.updated") {
      loadSessions();
    }
  }, [lastEvent, loadSessions]);

  const openSSH = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedDevice) return;
    setConnecting(true);
    try {
      const res = await api.createSession(selectedDevice.id, {
        kind: "ssh",
        target_host: sshHost.trim() || undefined,
        target_port: sshPort || 22,
        ssh_username: sshUser.trim(),
        private_key_pem: privateKey.trim() || undefined,
        passphrase: passphrase || undefined,
      });
      setPrivateKey("");
      setPassphrase("");
      if (res.ws_path) {
        setActiveTerminal({
          session: res.session,
          wsPath: res.ws_path,
          deviceName: selectedDevice.name,
        });
      }
      await loadSessions();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Failed to open SSH session", "error");
    } finally {
      setConnecting(false);
    }
  };

  const launchNative = async (l: RemoteDesktopLauncher) => {
    if (!selectedDevice) return;
    if (l.kind !== "ssh" && canOperate && !selectedDevice.is_demo) {
      api.createSession(selectedDevice.id, { kind: l.kind as SessionKind }).then(() => loadSessions()).catch(() => {});
    }
    if (l.rdp_profile) {
      const blob = new Blob([l.rdp_profile], { type: "application/x-rdp" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = `${selectedDevice.slug || "device"}.rdp`;
      a.click();
      URL.revokeObjectURL(url);
      toast("Downloaded .rdp profile", "success");
      return;
    }
    if (l.uri) {
      window.location.href = l.uri;
    }
  };

  const copyText = async (id: string, text: string) => {
    await navigator.clipboard.writeText(text);
    setCopiedId(id);
    window.setTimeout(() => setCopiedId(null), 1600);
  };

  const terminate = async (id: string) => {
    try {
      await api.terminateSession(id);
      toast("Session terminated", "success");
      if (activeTerminal?.session.id === id) {
        setActiveTerminal(null);
      }
      await loadSessions();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Failed to terminate session", "error");
    }
  };

  return (
    <div className="space-y-6">
      <SectionHeader
        title="Sessions"
        description="Short-lived, audited SSH sessions over Tailscale/LAN and native remote desktop launchers."
      />

      {activeTerminal && (
        <SshTerminal
          session={activeTerminal.session}
          wsPath={activeTerminal.wsPath}
          deviceName={activeTerminal.deviceName}
          onEnded={() => {
            setActiveTerminal(null);
            loadSessions();
          }}
        />
      )}

      <div className="grid gap-4 lg:grid-cols-5">
        <Card className="space-y-4 p-4 lg:col-span-3">
          <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div>
              <h2 className="text-sm font-semibold text-foreground">Brokered SSH Session</h2>
              <p className="text-xs text-muted-foreground">
                Private Tailscale/LAN targets only. Keys stay in memory for one handshake and are never stored.
              </p>
            </div>
            {selectedDevice && <StatusBadge status={selectedDevice.status} />}
          </div>

          <form onSubmit={openSSH} className="space-y-3">
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label htmlFor="sess-dev">Target Device</Label>
                <select
                  id="sess-dev"
                  value={selectedDeviceId}
                  onChange={(e) => setSelectedDeviceId(e.target.value)}
                  className="flex h-9 w-full rounded-lg border border-border bg-background px-3 text-sm text-foreground"
                >
                  {devices.map((d) => (
                    <option key={d.id} value={d.id}>
                      {d.name} {d.is_demo ? "(DEMO)" : `(${d.status})`}
                    </option>
                  ))}
                </select>
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="sess-user">SSH Username</Label>
                <Input
                  id="sess-user"
                  required
                  value={sshUser}
                  onChange={(e) => setSshUser(e.target.value)}
                  placeholder="e.g. vctr"
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="sess-host">Tailscale / LAN IP</Label>
                <Input
                  id="sess-host"
                  required
                  value={sshHost}
                  onChange={(e) => setSshHost(e.target.value)}
                  placeholder="100.x.y.z or 192.168.1.x"
                  className="font-mono text-xs"
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="sess-port">Port</Label>
                <Input
                  id="sess-port"
                  type="number"
                  min={1}
                  max={65535}
                  value={sshPort}
                  onChange={(e) => setSshPort(Number(e.target.value) || 22)}
                />
              </div>
            </div>

            <div className="space-y-1">
              <div className="flex items-center justify-between">
                <Label htmlFor="sess-key">
                  SSH Private Key (PEM){serverKeySet ? " — optional, server key configured" : ""}
                </Label>
                <span className="inline-flex items-center gap-1 text-[11px] text-muted-foreground">
                  <KeyRound className="h-3 w-3" /> Never persisted
                </span>
              </div>
              <textarea
                id="sess-key"
                rows={3}
                required={!serverKeySet}
                value={privateKey}
                onChange={(e) => setPrivateKey(e.target.value)}
                placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
                className="w-full rounded-lg border border-border bg-background p-2.5 font-mono text-xs text-foreground placeholder:text-muted-foreground focus:outline-none focus:ring-2 focus:ring-ring"
              />
            </div>

            <div className="grid gap-3 sm:grid-cols-2 sm:items-end">
              <div className="space-y-1.5">
                <Label htmlFor="sess-pass">Key Passphrase (optional)</Label>
                <SecretInput
                  id="sess-pass"
                  value={passphrase}
                  onChange={(e) => setPassphrase(e.target.value)}
                  placeholder="Leave blank if unencrypted"
                />
              </div>
              <Button
                type="submit"
                disabled={!canOperate || !selectedDevice || selectedDevice.is_demo || connecting}
                loading={connecting}
                className="w-full"
              >
                <Terminal className="h-3.5 w-3.5" />
                {selectedDevice?.is_demo ? "Disabled for Demo Device" : "Open SSH Session"}
              </Button>
            </div>
          </form>
        </Card>

        <Card className="space-y-3 p-4 lg:col-span-2">
          <div className="flex items-center gap-2">
            <Monitor className="h-4 w-4 text-muted-foreground" />
            <h2 className="text-sm font-semibold text-foreground">Remote Desktop Launchers</h2>
          </div>
          <p className="text-xs text-muted-foreground">
            Native client deep links over Tailscale. Availability reflects real detected IPs and service probes.
          </p>
          <div className="space-y-2.5">
            {launchers.length === 0 ? (
              <p className="py-4 text-center text-xs text-muted-foreground">Select a device to inspect launchers.</p>
            ) : (
              launchers.map((l) => (
                <div key={l.kind} className="rounded-lg border border-border p-3 text-xs">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-medium text-foreground">{l.label}</span>
                    <Badge tone={l.available ? "success" : "neutral"}>
                      {l.available ? "Ready" : "Unavailable"}
                    </Badge>
                  </div>
                  <p className="mt-1 text-[11px] text-muted-foreground">{l.status_note}</p>
                  {l.available && (
                    <div className="mt-2.5 flex flex-wrap gap-1.5">
                      {l.rdp_profile ? (
                        <Button variant="outline" size="xs" onClick={() => launchNative(l)}>
                          <Download className="h-3 w-3" /> Download .rdp
                        </Button>
                      ) : l.uri ? (
                        <Button variant="outline" size="xs" onClick={() => launchNative(l)}>
                          <ExternalLink className="h-3 w-3" /> Open
                        </Button>
                      ) : null}
                      {l.command && (
                        <Button
                          variant="ghost"
                          size="xs"
                          onClick={() => copyText(l.kind, l.command!)}
                        >
                          {copiedId === l.kind ? (
                            <Check className="h-3 w-3 text-success" />
                          ) : (
                            <Copy className="h-3 w-3" />
                          )}
                          Copy command
                        </Button>
                      )}
                    </div>
                  )}
                </div>
              ))
            )}
          </div>
        </Card>
      </div>

      <Card className="p-4">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <ShieldCheck className="h-4 w-4 text-muted-foreground" />
            <h2 className="text-sm font-semibold text-foreground">Session Audit History</h2>
          </div>
          <span className="text-xs text-muted-foreground">{sessions.length} recorded</span>
        </div>

        {loading ? (
          <p className="py-8 text-center text-xs text-muted-foreground">Loading sessions…</p>
        ) : sessions.length === 0 ? (
          <div className="mt-3">
            <EmptyState
              icon={<Terminal className="h-5 w-5" />}
              title="No sessions recorded yet"
              description="Open a brokered SSH session or launch a remote desktop helper above to see audited session history here."
            />
          </div>
        ) : (
          <div className="mt-3 divide-y divide-border text-xs">
            {sessions.map((s) => {
              const dev = deviceMap.get(s.device_id);
              const isLive = s.status === "active" || s.status === "pending";
              return (
                <div key={s.id} className="flex flex-col gap-2 py-3 sm:flex-row sm:items-center sm:justify-between">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <Badge tone="info">{s.kind.toUpperCase()}</Badge>
                      <Link
                        href={`/devices/${s.device_id}`}
                        className="font-medium text-foreground hover:underline"
                      >
                        {dev?.name ?? s.device_id}
                      </Link>
                      <span className="font-mono text-[11px] text-muted-foreground">
                        {s.ssh_username ? `${s.ssh_username}@` : ""}
                        {s.target_host}:{s.target_port}
                      </span>
                    </div>
                    <p className="mt-0.5 text-[11px] text-muted-foreground">
                      {s.user_email} · Started {formatRelativeTime(s.started_at)}
                      {s.duration_seconds != null ? ` · ${s.duration_seconds}s` : ""}
                      {s.error_message ? ` · ${s.error_message}` : ""}
                    </p>
                  </div>
                  <div className="flex items-center gap-2">
                    <Badge
                      tone={
                        s.status === "active"
                          ? "success"
                          : s.status === "pending"
                            ? "warning"
                            : s.status === "failed" || s.status === "terminated"
                              ? "danger"
                              : "neutral"
                      }
                    >
                      {s.status}
                    </Badge>
                    {isLive && canOperate && (
                      <Button variant="destructive" size="xs" onClick={() => terminate(s.id)}>
                        <Square className="h-3 w-3" /> Terminate
                      </Button>
                    )}
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </Card>
    </div>
  );
}
