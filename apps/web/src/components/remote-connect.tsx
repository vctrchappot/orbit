"use client";

import { useState } from "react";
import dynamic from "next/dynamic";
import { ApiError, type Device } from "@compute-hub/api-client";
import { Button } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { platformFor, screenSharingHelp } from "@/lib/agent-commands";
import { Modal } from "./modal";
import { RemoteScreen } from "./remote-screen";
import { SecretInput } from "./secret-fields";

const RemoteTerminal = dynamic(() => import("./remote-terminal").then((m) => m.RemoteTerminal), { ssr: false });

export type RemoteKind = "terminal" | "vnc";

/** Opens a terminal or screen after asking for the password again. Render `element` once. */
export function useRemoteConnect(device: Device | undefined) {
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
      const res = await api.remoteTicket(device.id, password, asking);
      setOpen({ kind: asking, ticket: res.ticket });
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
        description={`Enter your Orbit password to open ${asking === "vnc" ? "the screen" : "a shell"} on ${device.name}.`}
      >
        <form onSubmit={confirm} className="space-y-3">
          <SecretInput aria-label="Password" autoFocus value={password} onChange={(e) => setPassword(e.target.value)} />
          {error && (
            <p role="alert" className="text-sm text-danger">
              {error}
            </p>
          )}
          <div className="flex justify-end gap-2">
            <Button variant="secondary" onClick={cancel}>
              Cancel
            </Button>
            <Button type="submit" loading={busy} disabled={!password}>
              Connect
            </Button>
          </div>
        </form>
      </Modal>
      {open?.kind === "terminal" && (
        <RemoteTerminal deviceId={device.id} deviceName={device.name} ticket={open.ticket} onClose={() => setOpen(null)} />
      )}
      {open?.kind === "vnc" && (
        <RemoteScreen
          help={screenSharingHelp(platformFor(device.os))}
          deviceId={device.id}
          deviceName={device.name}
          ticket={open.ticket}
          onClose={() => setOpen(null)}
        />
      )}
    </>
  );

  return { connect: setAsking, element };
}
