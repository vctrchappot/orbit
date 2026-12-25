"use client";

import React, { useEffect, useRef, useState } from "react";
import { buildWsUrl, type RemoteSession } from "@compute-hub/api-client";
import { Button, Input, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";

// Strip common ANSI CSI/OSC escape sequences so output renders cleanly in a lightweight console.
function stripAnsi(text: string): string {
  return text
    .replace(/\x1b\][^\x07]*(?:\x07|\x1b\\)/g, "")
    .replace(/\x1b\[[0-9;?]*[ -/]*[@-~]/g, "")
    .replace(/\r\n/g, "\n");
}

function encodeBase64Utf8(str: string): string {
  const bytes = new TextEncoder().encode(str);
  let bin = "";
  for (let i = 0; i < bytes.length; i++) {
    bin += String.fromCharCode(bytes[i]);
  }
  return btoa(bin);
}

function decodeBase64Utf8(b64: string): string {
  const bin = atob(b64);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    bytes[i] = bin.charCodeAt(i);
  }
  return new TextDecoder("utf-8", { fatal: false }).decode(bytes);
}

export function SshTerminal({
  session,
  wsPath,
  deviceName,
  onEnded,
}: {
  session: RemoteSession;
  wsPath: string;
  deviceName: string;
  onEnded: () => void;
}) {
  const [state, setState] = useState<"connecting" | "connected" | "closed" | "error">("connecting");
  const [hostFP, setHostFP] = useState("");
  const [idleSec, setIdleSec] = useState<number | null>(null);
  const [errorMsg, setErrorMsg] = useState("");
  const [output, setOutput] = useState("");
  const [cmdLine, setCmdLine] = useState("");
  const wsRef = useRef<WebSocket | null>(null);
  const outRef = useRef<HTMLPreElement | null>(null);

  useEffect(() => {
    const url = buildWsUrl(wsPath, process.env.NEXT_PUBLIC_CORE_WS_URL || undefined);
    const ws = new WebSocket(url);
    wsRef.current = ws;

    ws.onmessage = (evt) => {
      try {
        const msg = JSON.parse(evt.data) as {
          type: string;
          data_b64?: string;
          host_key_fp?: string;
          idle_timeout_s?: number;
          message?: string;
          reason?: string;
        };
        if (msg.type === "ready") {
          setState("connected");
          if (msg.host_key_fp) setHostFP(msg.host_key_fp);
          if (msg.idle_timeout_s) setIdleSec(msg.idle_timeout_s);
        } else if (msg.type === "output" && msg.data_b64) {
          const chunk = stripAnsi(decodeBase64Utf8(msg.data_b64));
          setOutput((prev) => (prev + chunk).slice(-80000));
        } else if (msg.type === "error") {
          setState("error");
          setErrorMsg(msg.message || "Could not connect");
        } else if (msg.type === "closed") {
          setState("closed");
        }
      } catch {
        // ignore malformed frames
      }
    };

    ws.onclose = () => {
      setState((cur) => (cur === "error" ? cur : "closed"));
    };

    ws.onerror = () => {
      setState("error");
      setErrorMsg("The connection broke off");
    };

    return () => {
      ws.close();
      wsRef.current = null;
    };
  }, [wsPath]);

  useEffect(() => {
    if (outRef.current) {
      outRef.current.scrollTop = outRef.current.scrollHeight;
    }
  }, [output]);

  const sendRaw = (text: string) => {
    if (!wsRef.current || wsRef.current.readyState !== WebSocket.OPEN) return;
    wsRef.current.send(JSON.stringify({ type: "input", data_b64: encodeBase64Utf8(text) }));
  };

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    sendRaw(cmdLine + "\n");
    setCmdLine("");
  };

  const handleTerminate = async () => {
    try {
      await api.terminateSession(session.id);
    } catch {
      // close socket regardless
    }
    wsRef.current?.close();
    setState("closed");
    onEnded();
  };

  const live = state === "connected";
  const label = { connecting: "Connecting…", connected: "Connected", closed: "Ended", error: "Failed" }[state];

  return (
    <section aria-label={`SSH session on ${deviceName}`}>
      <div className="flex flex-wrap items-center justify-between gap-3 pb-3">
        <div className="min-w-0">
          <h2 className="truncate text-base font-semibold text-foreground">
            {session.ssh_username}@{session.target_host}:{session.target_port}
          </h2>
          <p role="status" className={cn("text-sm", state === "error" ? "text-danger" : "text-muted-foreground")}>
            {errorMsg || label}
            {live && idleSec != null && `, closes after ${Math.round(idleSec / 60)} minutes without input`}
          </p>
          {hostFP && <p className="font-mono text-xs break-all text-muted-foreground">Host key {hostFP}</p>}
        </div>
        <Button variant="secondary" onClick={() => void handleTerminate()}>
          {live ? "End session" : "Close"}
        </Button>
      </div>

      <pre
        ref={outRef}
        tabIndex={0}
        aria-label="Output"
        className="h-80 overflow-y-auto rounded-lg bg-zinc-950 p-4 font-mono text-xs leading-relaxed break-words whitespace-pre-wrap text-zinc-100 sm:h-96"
      >
        {output}
      </pre>

      <form onSubmit={handleSubmit} className="mt-3 flex gap-2">
        <Input
          value={cmdLine}
          onChange={(e) => setCmdLine(e.target.value)}
          disabled={!live}
          placeholder="Command"
          aria-label="Command"
          autoCapitalize="none"
          autoCorrect="off"
          autoComplete="off"
          spellCheck={false}
          className="flex-1 font-mono"
        />
        <Button type="submit" disabled={!live}>
          Send
        </Button>
      </form>
      <div className="mt-2 flex flex-wrap gap-1.5">
        {(
          [
            ["Ctrl+C", "\x03"],
            ["Ctrl+D", "\x04"],
            ["Tab", "\t"],
          ] as const
        ).map(([key, code]) => (
          <Button key={key} variant="secondary" size="xs" disabled={!live} onClick={() => sendRaw(code)}>
            {key}
          </Button>
        ))}
        <Button variant="ghost" size="xs" onClick={() => setOutput("")}>
          Clear
        </Button>
      </div>
    </section>
  );
}
