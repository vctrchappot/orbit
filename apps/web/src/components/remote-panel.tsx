"use client";

import { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import dynamic from "next/dynamic";
import { ExternalLink, FolderOpen, Monitor, Network, SquareTerminal, X } from "lucide-react";
import { ApiError, type Device, type Tunnel, formatRelativeTime } from "@compute-hub/api-client";
import { Button, Card, CardHeader, CopyButton, Field, Input, Select } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { configureCommand, platformFor, screenSharingHelp } from "@/lib/agent-commands";
import { useApp } from "./app-provider";
import { Modal } from "./modal";
import { RemoteScreen } from "./remote-screen";

const RemoteTerminal = dynamic(() => import("./remote-terminal").then((m) => m.RemoteTerminal), { ssr: false });

type Kind = "terminal" | "vnc";

const off = <p className="text-xs text-muted-foreground">Off on this device. Use the command above to switch it on.</p>;

export function RemotePanel({ device }: { device: Device }) {
  const { user, toast } = useApp();
  const [asking, setAsking] = useState<Kind | null>(null);
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [open, setOpen] = useState<{ kind: Kind; ticket: string } | null>(null);
  const [tunnels, setTunnels] = useState<Tunnel[]>([]);
  const [port, setPort] = useState("");
  const [minutes, setMinutes] = useState("60");

  const isAdmin = user?.role === "admin";
  const online = device.status === "online";
  const caps = device.capabilities;
  const platform = platformFor(device.os);
  const missing = { terminal: !caps.terminal, tunnels: !caps.tunnels, files: !caps.file_roots?.length };
  const setup = missing.terminal || missing.tunnels || missing.files ? configureCommand(platform, missing) : "";

  const loadTunnels = useCallback(async () => {
    if (!isAdmin) return;
    try {
      const res = await api.listTunnels();
      setTunnels(res.tunnels.filter((t) => t.device_id === device.id));
    } catch {
      setTunnels([]);
    }
  }, [device.id, isAdmin]);

  useEffect(() => {
    void loadTunnels();
    const timer = setInterval(() => void loadTunnels(), 15000);
    return () => clearInterval(timer);
  }, [loadTunnels]);

  if (!isAdmin) return <p className="text-sm text-muted-foreground">Remote access needs the admin role.</p>;

  const cancel = () => {
    setAsking(null);
    setPassword("");
    setError("");
  };

  const confirm = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!asking) return;
    setBusy(true);
    try {
      const res = await api.remoteTicket(device.id, password, asking);
      setOpen({ kind: asking, ticket: res.ticket });
      cancel();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Could not open the connection");
    } finally {
      setBusy(false);
    }
  };

  const createTunnel = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      await api.createTunnel(device.id, Number(port), Number(minutes));
      setPort("");
      await loadTunnels();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Could not open the tunnel", "error");
    }
  };

  const closeTunnel = async (id: string) => {
    try {
      await api.closeTunnel(id);
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Could not close the tunnel", "error");
    }
    await loadTunnels();
  };

  return (
    <div className="space-y-4">
      {!online && <p className="text-sm text-muted-foreground">The device is offline. Wake it to connect.</p>}
      {setup && (
        <Card>
          <CardHeader title="Switch on remote access" />
          <div className="space-y-2 px-4 pt-1 pb-4 sm:px-5">
            <p className="text-xs text-muted-foreground">Not everything is allowed on this device yet. Run this once on it:</p>
            <pre className="overflow-auto rounded-lg border border-border bg-muted/50 p-3 font-mono text-[11.5px] break-all whitespace-pre-wrap text-foreground select-all">{setup}</pre>
            <CopyButton value={setup} label="Copy command" />
          </div>
        </Card>
      )}
      <div className="grid grid-cols-1 items-start gap-4 md:grid-cols-2">
        <Card>
          <CardHeader title="Terminal" />
          <div className="space-y-3 px-4 pt-1 pb-4 sm:px-5">
            {caps.terminal ? (
              <Button size="sm" disabled={!online} onClick={() => setAsking("terminal")}>
                <SquareTerminal className="h-3.5 w-3.5" /> Open terminal
              </Button>
            ) : (
              off
            )}
          </div>
        </Card>
        <Card>
          <CardHeader title="Screen" />
          <div className="space-y-3 px-4 pt-1 pb-4 sm:px-5">
            {caps.tunnels ? (
              <>
                {online && caps.screen_ready === false && <p className="text-xs text-warning">Screen sharing is off. {screenSharingHelp(platform)} This page notices within a minute.</p>}
                <div className="flex flex-wrap gap-2">
                  <Button size="sm" variant="outline" disabled={!online || caps.screen_ready === false} onClick={() => setAsking("vnc")}>
                    <Monitor className="h-3.5 w-3.5" /> View screen
                  </Button>
                  <Link href="/sessions" className="inline-flex items-center gap-1.5 px-2 text-xs text-muted-foreground hover:text-foreground">
                    RDP and native apps <ExternalLink className="h-3 w-3" />
                  </Link>
                </div>
                <p className="text-xs text-muted-foreground">
                  Uses VNC on port 5900: Screen Sharing on macOS, a VNC server on Windows or Linux. For Windows RDP, open a tunnel to port 3389.
                </p>
              </>
            ) : (
              off
            )}
          </div>
        </Card>
      </div>

      <Card>
        <CardHeader title="Port tunnels" />
        <div className="space-y-3 px-4 pt-1 pb-4 sm:px-5">
          {caps.tunnels ? (
            <>
              <form onSubmit={createTunnel} className="flex flex-wrap items-end gap-2">
                <Field label="Device port" htmlFor="tunnel-port">
                  <Input id="tunnel-port" inputMode="numeric" pattern="[0-9]*" placeholder="3389" value={port} onChange={(e) => setPort(e.target.value)} className="w-28" required />
                </Field>
                <Field label="Open for" htmlFor="tunnel-ttl">
                  <Select id="tunnel-ttl" value={minutes} onChange={(e) => setMinutes(e.target.value)}>
                    <option value="15">15 minutes</option>
                    <option value="60">1 hour</option>
                    <option value="480">8 hours</option>
                  </Select>
                </Field>
                <Button type="submit" size="sm" variant="outline" disabled={!online || !port}>
                  <Network className="h-3.5 w-3.5" /> Open tunnel
                </Button>
              </form>
              <p className="text-xs text-muted-foreground">Listens on the server&apos;s Tailscale address and accepts only the computer you are using now.</p>
            </>
          ) : (
            off
          )}
          {tunnels.length > 0 && (
            <ul className="divide-y divide-border">
              {tunnels.map((t) => (
                <li key={t.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2">
                  <span className="font-mono text-xs text-foreground">{t.address}</span>
                  <CopyButton value={t.address} label="Copy address" />
                  <span className="min-w-0 flex-1 text-xs text-muted-foreground">
                    port {t.port} · closes {formatRelativeTime(t.expires_at)}
                  </span>
                  <a href={`http://${t.address}`} target="_blank" rel="noreferrer" className="text-xs text-accent hover:underline">
                    Open
                  </a>
                  <Button size="xs" variant="ghost" onClick={() => void closeTunnel(t.id)} aria-label="Close tunnel">
                    <X className="h-3.5 w-3.5" />
                  </Button>
                </li>
              ))}
            </ul>
          )}
        </div>
      </Card>

      {caps.file_roots?.length ? (
        <Link href={`/files?device=${device.id}`} className="inline-flex items-center gap-2 text-sm text-accent hover:underline">
          <FolderOpen className="h-4 w-4" /> Browse shared folders
        </Link>
      ) : null}

      <Modal open={asking !== null} onClose={cancel} title="Confirm it's you" description={`Enter your Orbit password to open ${asking === "vnc" ? "the screen" : "a shell"} on ${device.name}.`}>
        <form onSubmit={confirm} className="space-y-3">
          <Input type="password" aria-label="Password" autoComplete="current-password" autoFocus value={password} onChange={(e) => setPassword(e.target.value)} />
          {error && <p role="alert" className="text-xs text-danger">{error}</p>}
          <div className="flex justify-end gap-2">
            <Button type="button" variant="outline" size="sm" onClick={cancel}>Cancel</Button>
            <Button type="submit" size="sm" loading={busy} disabled={!password}>Connect</Button>
          </div>
        </form>
      </Modal>

      {open?.kind === "terminal" && <RemoteTerminal deviceId={device.id} deviceName={device.name} ticket={open.ticket} onClose={() => setOpen(null)} />}
      {open?.kind === "vnc" && <RemoteScreen help={screenSharingHelp(platform)} deviceId={device.id} deviceName={device.name} ticket={open.ticket} onClose={() => setOpen(null)} />}
    </div>
  );
}
