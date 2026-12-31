"use client";

import { useState } from "react";
import dynamic from "next/dynamic";
import { ApiError, type Device } from "@compute-hub/api-client";
import { Button, FormError } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { platformFor, screenSharingHelp } from "@/lib/agent-commands";
import { unlockWay } from "@/lib/unlock";
import { useApp } from "./app-provider";
import { Modal } from "./modal";
import { RemoteScreen } from "./remote-screen";
import { PasswordInput } from "./secret-fields";

const RemoteTerminal = dynamic(() => import("./remote-terminal").then((m) => m.RemoteTerminal), { ssr: false });

export type RemoteKind = "terminal" | "vnc" | "unlock";

const PURPOSE: Record<RemoteKind, string> = { terminal: "open a shell on", vnc: "open the screen of", unlock: "unlock the screen of" };

/** Opens a terminal or screen, or unlocks the device, after asking for the password again. Render `element` once. */
export function useRemoteConnect(device: Device | undefined) {
  const { toast } = useApp();
  const [asking, setAsking] = useState<RemoteKind | null>(null);
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [open, setOpen] = useState<{ kind: RemoteKind; ticket: string } | null>(null);

  const cancel = () => {
    setAsking(null);
    setPassword("");
    setError("");
  };

  const confirm = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!asking || !device) return;
    setBusy(true);
    try {
      if (asking === "unlock" && unlockWay(device) === "session") {
        await api.unlockScreen(device.id, password);
        toast(`Unlock sent to ${device.name}`, "success");
      } else {
        const res = await api.remoteTicket(device.id, password, asking === "unlock" ? "vnc" : asking);
        setOpen({ kind: asking, ticket: res.ticket });
      }
      cancel();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Could not open the connection");
    } finally {
      setBusy(false);
    }
  };

  const element = device && (
    <>
      <Modal
        open={asking !== null}
        onClose={cancel}
        title="Confirm it's you"
        description={`Enter your Orbit password to ${PURPOSE[asking ?? "terminal"]} ${device.name}.`}
      >
        <form onSubmit={confirm} className="space-y-3">
          <PasswordInput aria-label="Password" data-autofocus value={password} onChange={(e) => setPassword(e.target.value)} />
          <FormError>{error}</FormError>
          <div className="flex justify-end gap-2">
            <Button variant="secondary" onClick={cancel}>
              Cancel
            </Button>
            <Button type="submit" loading={busy} disabled={!password}>
              {asking === "unlock" ? "Continue" : "Connect"}
            </Button>
          </div>
        </form>
      </Modal>
      {open?.kind === "terminal" && (
        <RemoteTerminal deviceId={device.id} deviceName={device.name} ticket={open.ticket} onClose={() => setOpen(null)} />
      )}
      {(open?.kind === "vnc" || open?.kind === "unlock") && (
        <RemoteScreen
          help={screenSharingHelp(platformFor(device.os))}
          deviceId={device.id}
          deviceName={device.name}
          ticket={open.ticket}
          unlock={open.kind === "unlock"}
          onUnlocked={() => {
            toast(`${device.name} is unlocked`, "success");
            setOpen(null);
          }}
          onClose={() => setOpen(null)}
        />
      )}
    </>
  );

  return { connect: setAsking, element };
}
