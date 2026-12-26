"use client";

import { buildWsUrl, type RemoteSession } from "@compute-hub/api-client";
import { api } from "@/lib/api";
import { TerminalWindow, type TerminalLink, type TerminalOutput } from "./terminal-window";

interface Frame {
  type: string;
  data_b64?: string;
  host_key_fp?: string;
  idle_timeout_s?: number;
  message?: string;
  changed_host_key?: string;
}

const fromBase64 = (text: string) => Uint8Array.from(atob(text), (c) => c.charCodeAt(0));
const toBase64 = (bytes: Uint8Array) => btoa(Array.from(bytes, (b) => String.fromCharCode(b)).join(""));

/** An SSH session with the user's own key, which the server opens. */
export function SshTerminal({
  session,
  wsPath,
  onEnded,
  onHostKeyChanged,
}: {
  session: RemoteSession;
  wsPath: string;
  onEnded: () => void;
  onHostKeyChanged: (fingerprint: string) => void;
}) {
  const connect = (out: TerminalOutput): TerminalLink => {
    const ws = new WebSocket(buildWsUrl(wsPath, process.env.NEXT_PUBLIC_CORE_WS_URL || undefined));
    const encoder = new TextEncoder();
    const send = (msg: object) => ws.readyState === WebSocket.OPEN && ws.send(JSON.stringify(msg));
    let opened = false;
    ws.onopen = () => (opened = true);
    let size = { cols: out.cols, rows: out.rows };
    ws.onmessage = (e) => {
      let msg: Frame;
      try {
        msg = JSON.parse(e.data as string) as Frame;
      } catch {
        return;
      }
      if (msg.type === "ready") {
        const minutes = Math.round((msg.idle_timeout_s ?? 0) / 60);
        out.setStatus(minutes ? `Connected, closes after ${minutes} minutes without input` : "Connected");
        if (msg.host_key_fp) out.write(`\x1b[2mHost key ${msg.host_key_fp}\x1b[0m\r\n`);
        send({ type: "resize", ...size });
      } else if (msg.type === "output" && msg.data_b64) {
        out.write(fromBase64(msg.data_b64));
      } else if (msg.type === "error") {
        out.end(msg.message || "Could not connect");
        if (msg.changed_host_key) onHostKeyChanged(msg.changed_host_key);
      } else if (msg.type === "closed") {
        out.end("Session ended");
      }
    };
    ws.onclose = () => out.end("Session ended");
    return {
      send: (data) => void send({ type: "input", data_b64: toBase64(encoder.encode(data)) }),
      resize: (cols, rows) => {
        size = { cols, rows };
        send({ type: "resize", cols, rows });
      },
      close: () => {
        ws.close();
        // The server ends a session with its connection, but knows nothing of one that never opened.
        if (!opened) void api.terminateSession(session.id).catch(() => undefined);
      },
    };
  };
  return <TerminalWindow title={`${session.ssh_username}@${session.target_host}`} connect={connect} onClose={onEnded} />;
}
