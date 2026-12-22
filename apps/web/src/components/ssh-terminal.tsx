"use client";

import React, { useEffect, useRef, useState } from "react";
import { ShieldCheck, Square, Terminal as TerminalIcon } from "lucide-react";
import { buildWsUrl, type RemoteSession } from "@compute-hub/api-client";
import { Badge, Button, Card } from "@compute-hub/ui";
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
          setErrorMsg(msg.message || "SSH connection failed");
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
      setErrorMsg("WebSocket connection error");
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

  return (
    <Card className="overflow-hidden border-border">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border bg-muted/50 px-4 py-2.5">
        <div className="flex min-w-0 items-center gap-2">
          <TerminalIcon className="h-4 w-4 shrink-0 text-foreground" />
          <span className="truncate text-xs font-semibold text-foreground">
            {session.ssh_username}@{session.target_host}:{session.target_port}
          </span>
          <span className="hidden text-xs text-muted-foreground sm:inline">({deviceName})</span>
          <Badge
            tone={
              state === "connected"
                ? "success"
                : state === "connecting"
                  ? "warning"
                  : state === "error"
                    ? "danger"
                    : "neutral"
            }
          >
            {state}
          </Badge>
        </div>
        <div className="flex items-center gap-2">
          {idleSec != null && state === "connected" && (
            <span className="hidden text-[11px] text-muted-foreground md:inline">
              Idle timeout {Math.round(idleSec / 60)}m
            </span>
          )}
          <Button variant="destructive" size="xs" onClick={handleTerminate}>
            <Square className="h-3 w-3" />
            {state === "connected" ? "Terminate" : "Close"}
          </Button>
        </div>
      </div>

      {hostFP && (
        <div className="flex items-center gap-2 border-b border-border bg-card px-4 py-1.5 text-[11px] text-muted-foreground">
          <ShieldCheck className="h-3.5 w-3.5 shrink-0 text-success" />
          <span className="truncate font-mono">Host key: {hostFP}</span>
        </div>
      )}

      {errorMsg && (
        <div className="border-b border-danger/25 bg-danger/10 px-4 py-2.5 text-xs text-danger">
          {errorMsg}
        </div>
      )}

      <pre
        ref={outRef}
        className="h-80 overflow-y-auto bg-zinc-950 p-4 font-mono text-xs leading-relaxed text-zinc-100 whitespace-pre-wrap break-words sm:h-96"
      >
        {output || (state === "connecting" ? "Establishing SSH session over private network…" : "Session ended.")}
      </pre>

      <div className="flex flex-col gap-2 border-t border-border bg-card p-3">
        <form onSubmit={handleSubmit} className="flex gap-2">
          <input
            value={cmdLine}
            onChange={(e) => setCmdLine(e.target.value)}
            disabled={state !== "connected"}
            placeholder={state === "connected" ? "Type command and press Enter…" : "Session not active"}
            autoComplete="off"
            spellCheck={false}
            className="flex-1 rounded-lg border border-border bg-background px-3 py-1.5 font-mono text-xs text-foreground outline-none focus:ring-2 focus:ring-ring disabled:opacity-50"
          />
          <Button type="submit" size="sm" disabled={state !== "connected"}>
            Send
          </Button>
        </form>
        <div className="flex flex-wrap items-center gap-1.5">
          <Button variant="outline" size="xs" disabled={state !== "connected"} onClick={() => sendRaw("\x03")}>
            Ctrl+C
          </Button>
          <Button variant="outline" size="xs" disabled={state !== "connected"} onClick={() => sendRaw("\x04")}>
            Ctrl+D
          </Button>
          <Button variant="outline" size="xs" disabled={state !== "connected"} onClick={() => sendRaw("\t")}>
            Tab
          </Button>
          <Button variant="outline" size="xs" onClick={() => setOutput("")}>
            Clear View
          </Button>
        </div>
      </div>
    </Card>
  );
}
