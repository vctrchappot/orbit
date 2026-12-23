"use client";

import { useEffect, useRef, useState } from "react";
import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { buildWsUrl } from "@compute-hub/api-client";
import { cn } from "@compute-hub/ui";
import { RemoteWindow } from "./remote-window";

/** Keys a phone keyboard does not have. */
const KEYS: [label: string, sequence: string][] = [
  ["Esc", "\x1b"],
  ["Tab", "\t"],
  ["↑", "\x1b[A"],
  ["↓", "\x1b[B"],
  ["←", "\x1b[D"],
  ["→", "\x1b[C"],
  ["^C", "\x03"],
  ["^D", "\x04"],
  ["^Z", "\x1a"],
  ["^L", "\x0c"],
  ["|", "|"],
  ["~", "~"],
  ["/", "/"],
];

export function RemoteTerminal({ deviceId, deviceName, ticket, onClose }: { deviceId: string; deviceName: string; ticket: string; onClose: () => void }) {
  const host = useRef<HTMLDivElement>(null);
  const send = useRef<(data: string) => void>(() => {});
  const [status, setStatus] = useState("Connecting…");

  useEffect(() => {
    if (!host.current) return;
    const term = new Terminal({
      cursorBlink: true,
      fontSize: window.innerWidth < 640 ? 12 : 13,
      fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace",
      scrollback: 5000,
      theme: { background: "#0a0a0a" },
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(host.current);
    fit.fit();

    const url = buildWsUrl(
      `/api/v1/devices/${encodeURIComponent(deviceId)}/terminal/ws?ticket=${encodeURIComponent(ticket)}&cols=${term.cols}&rows=${term.rows}`,
      process.env.NEXT_PUBLIC_CORE_WS_URL || undefined,
    );
    const ws = new WebSocket(url);
    ws.binaryType = "arraybuffer";
    const encoder = new TextEncoder();
    send.current = (data) => {
      if (ws.readyState === WebSocket.OPEN) ws.send(encoder.encode(data));
      term.focus();
    };
    const resize = () => {
      if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: "resize", cols: term.cols, rows: term.rows }));
    };

    let ended = false;
    ws.onopen = () => {
      setStatus("Connected");
      term.focus();
    };
    ws.onmessage = (e) => {
      if (typeof e.data === "string") {
        const msg = JSON.parse(e.data) as { type: string; code?: number; message?: string };
        if (msg.type === "exit") {
          ended = true;
          setStatus(`Shell exited (${msg.code ?? 0})`);
        } else if (msg.type === "error") {
          ended = true;
          setStatus(msg.message ?? "The device reported an error");
        }
        return;
      }
      term.write(new Uint8Array(e.data as ArrayBuffer));
    };
    ws.onclose = (e) => {
      if (!ended) setStatus(e.reason || "Disconnected");
    };
    const onData = term.onData((d) => send.current(d));
    const onResize = term.onResize(resize);
    const observer = new ResizeObserver(() => fit.fit());
    observer.observe(host.current);

    return () => {
      observer.disconnect();
      onData.dispose();
      onResize.dispose();
      ws.close();
      term.dispose();
    };
  }, [deviceId, ticket]);

  return (
    <RemoteWindow title={`Terminal · ${deviceName}`} status={status} onClose={onClose}>
      <div ref={host} className="min-h-0 flex-1 overflow-hidden p-2" />
      <div className="flex shrink-0 gap-1 overflow-x-auto border-t border-white/10 p-1.5 sm:hidden">
        {KEYS.map(([label, seq]) => (
          <button
            key={label}
            type="button"
            onClick={() => send.current(seq)}
            className={cn("h-9 min-w-10 shrink-0 rounded-md bg-white/10 px-2 font-mono text-xs text-white active:bg-white/25")}
          >
            {label}
          </button>
        ))}
      </div>
    </RemoteWindow>
  );
}
