"use client";

import { buildWsUrl } from "@compute-hub/api-client";
import { TerminalWindow, type TerminalLink, type TerminalOutput } from "./terminal-window";

/** A shell on the device, through its agent. */
export function RemoteTerminal({ deviceId, deviceName, ticket, onClose }: { deviceId: string; deviceName: string; ticket: string; onClose: () => void }) {
  const connect = (out: TerminalOutput): TerminalLink => {
    const ws = new WebSocket(
      buildWsUrl(
        `/api/v1/devices/${encodeURIComponent(deviceId)}/terminal/ws?ticket=${encodeURIComponent(ticket)}&cols=${out.cols}&rows=${out.rows}`,
        process.env.NEXT_PUBLIC_CORE_WS_URL || undefined
      )
    );
    ws.binaryType = "arraybuffer";
    const encoder = new TextEncoder();
    let openedAt = 0;
    ws.onopen = () => {
      openedAt = Date.now();
      out.setStatus("Connected");
    };
    ws.onmessage = (e) => {
      if (typeof e.data !== "string") {
        out.write(new Uint8Array(e.data as ArrayBuffer));
        return;
      }
      const msg = JSON.parse(e.data) as { type: string; code?: number; message?: string };
      if (msg.type === "exit") {
        // Like any terminal app: leaving the shell closes the window. The code
        // is that of the last command, so it says nothing about a problem. A
        // shell that was killed or never really started is one, though.
        const code = msg.code ?? 0;
        if (code === 0 || (code > 0 && Date.now() - openedAt > 2000)) out.close();
        else out.end(code < 0 ? "The shell was terminated" : `The shell exited with code ${code}`);
      } else if (msg.type === "error") {
        out.end(msg.message ?? "The device reported an error");
      }
    };
    ws.onclose = (e) => out.end(e.reason && e.reason !== "closed" ? e.reason : "Disconnected");
    return {
      send: (data) => ws.readyState === WebSocket.OPEN && ws.send(encoder.encode(data)),
      resize: (cols, rows) => ws.readyState === WebSocket.OPEN && ws.send(JSON.stringify({ type: "resize", cols, rows })),
      close: () => ws.close(),
    };
  };
  return <TerminalWindow title={`Terminal on ${deviceName}`} connect={connect} onClose={onClose} />;
}
