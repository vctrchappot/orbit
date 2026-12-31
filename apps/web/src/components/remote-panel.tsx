"use client";

import { useCallback, useEffect, useState } from "react";
import { ExternalLink, LockOpen, Monitor, MonitorUp, SquareTerminal, X } from "lucide-react";
import { ApiError, formatRelativeTime, type Device, type Tunnel } from "@compute-hub/api-client";
import { Button, CopyButton, Field, Input, Row, Section, Select, buttonVariants } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { configureCommand, platformFor, screenSharingHelp } from "@/lib/agent-commands";
import { unlockWay } from "@/lib/unlock";
import { useApp } from "./app-provider";
import { CodeBlock } from "./code-block";
import type { RemoteKind } from "./remote-connect";
import { NativeApps, SshConnect } from "./ssh-connect";

export function RemotePanel({ device, connect }: { device: Device; connect: (kind: RemoteKind) => void }) {
  const { user, may } = useApp();
  const [launches, setLaunches] = useState(0);
  const isAdmin = user?.role === "admin";
  const online = device.status === "online";
  const caps = device.capabilities;
  const platform = platformFor(device.os);
  const missing = { terminal: !caps.terminal, tunnels: !caps.tunnels, files: !caps.file_roots?.length };
  const setup = missing.terminal || missing.tunnels || missing.files ? configureCommand(platform, missing) : "";
  const offline = "Available while the device is online.";

  return (
    <div className="space-y-10">
      {isAdmin && (
        <Section title="In the browser">
          <Row
            title="Terminal"
            description={!may("terminal", device.id) ? "Refused by an access rule." : !caps.terminal ? "Not allowed on this device yet." : online ? "A shell as the user the agent runs as." : offline}
            action={
              caps.terminal &&
              may("terminal", device.id) && (
                <Button variant="secondary" disabled={!online} onClick={() => connect("terminal")}>
                  <SquareTerminal className="h-3.5 w-3.5" /> Open terminal
                </Button>
              )
            }
          />
          <Row
            title="Screen"
            description={
              !may("remote_desktop", device.id) ? (
                "Refused by an access rule."
              ) : !caps.tunnels ? (
                "Not allowed on this device yet."
              ) : !online ? (
                offline
              ) : caps.screen_ready === false ? (
                <span className="text-warning">Screen sharing is off. {screenSharingHelp(platform)} This page notices within a minute.</span>
              ) : (
                "Uses the device's own screen sharing (VNC, port 5900)."
              )
            }
            action={
              caps.tunnels &&
              may("remote_desktop", device.id) && (
                <Button variant="secondary" disabled={!online || caps.screen_ready === false} onClick={() => connect("vnc")}>
                  <Monitor className="h-3.5 w-3.5" /> View screen
                </Button>
              )
            }
          />
          {setup && (
            <div className="space-y-2 pt-4">
              <p className="text-sm text-muted-foreground">To allow everything, run this once on the device:</p>
              <CodeBlock value={setup} title={platform === "windows" ? "PowerShell on the device" : "Terminal on the device"} />
            </div>
          )}
        </Section>
      )}
      {device.agent_enrolled && (isAdmin || user?.role === "operator") && <WakeAndUnlock device={device} connect={connect} />}
      <NativeApps device={device} onLaunched={() => setLaunches((n) => n + 1)} />
      {isAdmin && caps.tunnels && may("ports", device.id) && <Tunnels device={device} />}
      <SshConnect device={device} refreshKey={launches} />
    </div>
  );
}

/** Turning the screen on, and opening the desktop where the system lets Orbit do that. */
function WakeAndUnlock({ device, connect }: { device: Device; connect: (kind: RemoteKind) => void }) {
  const { user, may, toast, recentActions } = useApp();
  const [busy, setBusy] = useState(false);
  const online = device.status === "online";
  const platform = platformFor(device.os);
  const can = (id: string) => device.capabilities.actions?.includes(id) ?? false;
  const last = (id: string) => recentActions.find((a) => a.device_id === device.id && a.action_type === id);
  const result = (id: string, fallback: string) => {
    const a = last(id);
    if (!a || a.status === "dispatched") return fallback;
    return <span className={a.status === "succeeded" ? undefined : "text-warning"}>{`${a.message} (${formatRelativeTime(a.completed_at ?? a.created_at)})`}</span>;
  };

  const wake = async () => {
    setBusy(true);
    try {
      await api.runAction(device.id, "wake_screen");
      toast(`Waking the screen of ${device.name}`, "success");
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Could not wake the screen", "error");
    } finally {
      setBusy(false);
    }
  };

  const way = unlockWay(device);
  return (
    <Section title="Wake and unlock">
      <Row
        title="Wake the screen"
        description={
          !may("power", device.id)
            ? "Refused by an access rule."
            : !online
              ? "The device is asleep or off. Use Wake at the top of this page first."
              : !can("wake_screen")
                ? "Needs a newer agent on this device."
                : result("wake_screen", "Turns the display on. A locked session stays locked.")
        }
        action={
          may("power", device.id) &&
          can("wake_screen") && (
            <Button variant="secondary" disabled={!online} loading={busy} onClick={() => void wake()}>
              <MonitorUp className="h-3.5 w-3.5" /> Wake screen
            </Button>
          )
        }
      />
      {user?.role === "admin" && (
        <Row
          title="Unlock"
          description={
            !may("remote_desktop", device.id)
              ? "Refused by an access rule."
              : !online
                ? "Available while the device is online."
                : way === "session"
                  ? result("unlock_screen", "Opens the locked desktop. Asks for your Orbit password.")
                  : way === "screen"
                    ? "Types the password of the device into its lock screen. You enter it each time; Orbit does not store it."
                    : device.capabilities.tunnels
                      ? `Needs screen sharing. ${screenSharingHelp(platform)}${platform === "windows" ? " It has to run as a service to reach the lock screen." : ""}`
                      : "Needs screen access, see the command under In the browser."
          }
          action={
            way &&
            may("remote_desktop", device.id) && (
              <Button variant="secondary" disabled={!online} onClick={() => connect("unlock")}>
                <LockOpen className="h-3.5 w-3.5" /> Unlock
              </Button>
            )
          }
        />
      )}
      {user?.role === "admin" && platform === "linux" && way !== "session" && (
        <div className="space-y-2 pt-4">
          <p className="text-sm text-muted-foreground">To unlock without the password of the device, allow it there. Whoever is at the device then gets an open desktop.</p>
          <CodeBlock value={configureCommand(platform, { unlock: true })} title="Terminal on the device" />
        </div>
      )}
    </Section>
  );
}

function Tunnels({ device }: { device: Device }) {
  const { toast } = useApp();
  const [tunnels, setTunnels] = useState<Tunnel[]>([]);
  const [port, setPort] = useState("");
  const [minutes, setMinutes] = useState("60");
  const online = device.status === "online";

  const load = useCallback(async () => {
    try {
      const res = await api.listTunnels();
      setTunnels(res.tunnels.filter((t) => t.device_id === device.id));
    } catch {
      setTunnels([]);
    }
  }, [device.id]);

  useEffect(() => {
    void load();
    const timer = setInterval(() => void load(), 15000);
    return () => clearInterval(timer);
  }, [load]);

  const create = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      await api.createTunnel(device.id, Number(port), Number(minutes));
      setPort("");
      await load();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Could not open the tunnel", "error");
    }
  };

  const close = async (id: string) => {
    try {
      await api.closeTunnel(id);
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Could not close the tunnel", "error");
    }
    await load();
  };

  return (
    <Section title="Port tunnels" description="Reach a port of this device from the computer you are using now, and only from there.">
      {tunnels.map((t) => (
        <Row
          key={t.id}
          title={
            <span className="inline-flex items-center gap-1 font-mono">
              {t.address}
              <CopyButton value={t.address} label="Copy address" />
            </span>
          }
          description={`Port ${t.port}, closes ${formatRelativeTime(t.expires_at)}`}
          action={
            <>
              <a href={`http://${t.address}`} target="_blank" rel="noreferrer" className={buttonVariants({ variant: "secondary" })}>
                <ExternalLink className="h-3.5 w-3.5" /> Open
              </a>
              <Button size="icon" variant="ghost" onClick={() => void close(t.id)} aria-label={`Close tunnel to port ${t.port}`}>
                <X className="h-4 w-4" />
              </Button>
            </>
          }
        />
      ))}
      <form onSubmit={create} className="flex flex-wrap items-end gap-3 pt-4">
        <Field label="Port on the device" htmlFor="tunnel-port">
          <Input id="tunnel-port" inputMode="numeric" pattern="[0-9]*" placeholder="3389" value={port} onChange={(e) => setPort(e.target.value)} className="w-32" required />
        </Field>
        <Field label="Open for" htmlFor="tunnel-ttl">
          <Select id="tunnel-ttl" value={minutes} onChange={(e) => setMinutes(e.target.value)} className="w-36">
            <option value="15">15 minutes</option>
            <option value="60">1 hour</option>
            <option value="480">8 hours</option>
          </Select>
        </Field>
        <Button type="submit" variant="secondary" disabled={!online || !port} className="max-sm:h-10">
          Open tunnel
        </Button>
      </form>
    </Section>
  );
}
