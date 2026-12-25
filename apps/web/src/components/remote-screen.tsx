"use client";

import { useEffect, useRef, useState } from "react";
import { buildWsUrl } from "@compute-hub/api-client";
import { Button, Input } from "@compute-hub/ui";
import type RFB from "@novnc/novnc";
import { RemoteWindow } from "./remote-window";
import { SecretInput } from "./secret-fields";

/** VNC in the browser. The device needs its own screen sharing turned on. */
export function RemoteScreen({ deviceId, deviceName, help, ticket, onClose }: { deviceId: string; deviceName: string; help: string; ticket: string; onClose: () => void }) {
  const host = useRef<HTMLDivElement>(null);
  const client = useRef<RFB | null>(null);
  const [status, setStatus] = useState("Connecting…");
  const [needs, setNeeds] = useState<string[] | null>(null);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");

  useEffect(() => {
    let disposed = false;
    const url = buildWsUrl(
      `/api/v1/devices/${encodeURIComponent(deviceId)}/vnc/ws?ticket=${encodeURIComponent(ticket)}`,
      process.env.NEXT_PUBLIC_CORE_WS_URL || undefined,
    );
    void import("@novnc/novnc").then(({ default: Client }) => {
      if (disposed || !host.current) return;
      const rfb = new Client(host.current, url, { wsProtocols: ["binary"] });
      rfb.scaleViewport = true;
      rfb.addEventListener("connect", () => setStatus("Connected"));
      rfb.addEventListener("disconnect", (e) => {
        const clean = (e as CustomEvent<{ clean: boolean }>).detail?.clean;
        setStatus(clean ? "Disconnected" : `Connection failed. ${help}`);
      });
      rfb.addEventListener("securityfailure", () => setStatus("The device rejected the credentials"));
      rfb.addEventListener("credentialsrequired", (e) => setNeeds((e as CustomEvent<{ types: string[] }>).detail.types));
      client.current = rfb;
    });
    return () => {
      disposed = true;
      client.current?.disconnect();
      client.current = null;
    };
  }, [deviceId, ticket, help]);

  return (
    <RemoteWindow title={`Screen of ${deviceName}`} status={status} onClose={onClose}>
      {needs && (
        <form
          className="flex flex-wrap items-center gap-2 border-b border-white/10 p-3"
          onSubmit={(e) => {
            e.preventDefault();
            client.current?.sendCredentials({ username, password });
            setNeeds(null);
          }}
        >
          <p className="w-full text-xs text-white/60">Screen sharing sign-in of {deviceName}. It is sent to the device and not stored.</p>
          {needs.includes("username") && <Input aria-label="User name" placeholder="User name" autoComplete="off" value={username} onChange={(e) => setUsername(e.target.value)} className="w-44" />}
          <SecretInput aria-label="Screen sharing password" placeholder="Password" value={password} onChange={(e) => setPassword(e.target.value)} className="w-44" />
          <Button size="sm" type="submit">Connect</Button>
        </form>
      )}
      <div ref={host} className="min-h-0 flex-1 overflow-hidden" />
    </RemoteWindow>
  );
}
