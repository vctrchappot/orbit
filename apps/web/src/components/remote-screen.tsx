"use client";

import { useEffect, useRef, useState } from "react";
import { buildWsUrl } from "@compute-hub/api-client";
import { Button, Input } from "@compute-hub/ui";
import type RFB from "@novnc/novnc";
import { RemoteWindow } from "./remote-window";
import { api } from "@/lib/api";
import { typeUnlock, type UnlockResult } from "@/lib/unlock";
import { SecretInput } from "./secret-fields";

const UNLOCK_TEXT: Record<UnlockResult, string> = {
  unlocked: "Unlocked",
  not_locked: "The screen is not locked, so nothing was typed",
  unknown: "This device does not say whether it is locked, so nothing was typed. Sign in here yourself.",
  still_locked: "Still locked. Special characters can arrive differently, so type the password here yourself.",
};

/**
 * VNC in the browser. The device needs its own screen sharing turned on. With
 * `unlock` it types the password of the device into its lock screen once.
 */
export function RemoteScreen({ deviceId, deviceName, help, ticket, unlock = false, onUnlocked, onClose }: { deviceId: string; deviceName: string; help: string; ticket: string; unlock?: boolean; onUnlocked?: () => void; onClose: () => void }) {
  const host = useRef<HTMLDivElement>(null);
  const client = useRef<RFB | null>(null);
  const [status, setStatus] = useState("Connecting…");
  const [needs, setNeeds] = useState<string[] | null>(null);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [askUnlock, setAskUnlock] = useState(false);
  const [unlockPassword, setUnlockPassword] = useState("");
  /** Password of an account on the device, which also opens its lock screen. */
  const account = useRef("");
  const done = useRef(onUnlocked);
  useEffect(() => {
    done.current = onUnlocked;
  });

  const runUnlock = async (secret: string) => {
    const rfb = client.current;
    if (!rfb) return;
    setAskUnlock(false);
    setUnlockPassword("");
    setStatus("Unlocking…");
    try {
      const result = await typeUnlock(secret, {
        locked: async () => (await api.screenLock(deviceId)).locked ?? null,
        press: (key) => {
          if (client.current !== rfb) throw new Error("closed");
          rfb.sendKey(key.keysym, null, key.down);
        },
        wait: (ms) => new Promise((resolve) => setTimeout(resolve, ms)),
      });
      if (client.current !== rfb) return;
      setStatus(UNLOCK_TEXT[result]);
      if (result === "unlocked") done.current?.();
    } catch {
      if (client.current === rfb) setStatus("Could not check the lock. Sign in here yourself.");
    }
  };
  const connected = useRef(() => {});
  useEffect(() => {
    connected.current = () => {
      setStatus("Connected");
      if (!unlock) return;
      const secret = account.current;
      account.current = "";
      if (secret) void runUnlock(secret);
      else setAskUnlock(true);
    };
  });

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
      rfb.addEventListener("connect", () => connected.current());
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
            if (unlock && needs.includes("username")) account.current = password;
            client.current?.sendCredentials({ username, password });
            setPassword("");
            setNeeds(null);
          }}
        >
          <p className="w-full text-xs text-white/60">Screen sharing sign-in of {deviceName}. It is sent to the device and not stored.{unlock && needs.includes("username") && " The same password then opens the lock screen."}</p>
          {needs.includes("username") && <Input aria-label="User name" placeholder="User name" autoComplete="off" value={username} onChange={(e) => setUsername(e.target.value)} className="w-44" />}
          <SecretInput aria-label="Screen sharing password" placeholder="Password" value={password} onChange={(e) => setPassword(e.target.value)} className="w-44" />
          <Button size="sm" type="submit">Connect</Button>
        </form>
      )}
      {askUnlock && (
        <form
          className="flex flex-wrap items-center gap-2 border-b border-white/10 p-3"
          onSubmit={(e) => {
            e.preventDefault();
            void runUnlock(unlockPassword);
          }}
        >
          <p className="w-full text-xs text-white/60">Password you sign in to {deviceName} with. It is typed into the lock screen once and not stored.</p>
          <SecretInput aria-label="Password of the device" placeholder="Password" value={unlockPassword} onChange={(e) => setUnlockPassword(e.target.value)} className="w-44" />
          <Button size="sm" type="submit" disabled={!unlockPassword}>Unlock</Button>
        </form>
      )}
      <div ref={host} className="min-h-0 flex-1 overflow-hidden" />
    </RemoteWindow>
  );
}
