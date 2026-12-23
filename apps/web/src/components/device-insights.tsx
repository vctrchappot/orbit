"use client";

import { useState } from "react";
import { ApiError, formatBytes, type Device, type ProcessInfo } from "@compute-hub/api-client";
import { Button, Card, CardHeader, Input } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "./app-provider";
import { ConfirmModal } from "./modal";

const failure = (err: unknown) => (err instanceof ApiError ? err.message : "The device did not answer");

/** Running programs and the agent's own log, fetched only when asked for. */
export function DeviceInsights({ device }: { device: Device }) {
  const { user, toast } = useApp();
  const [processes, setProcesses] = useState<ProcessInfo[] | null>(null);
  const [lines, setLines] = useState<string[] | null>(null);
  const [filter, setFilter] = useState("");
  const [loading, setLoading] = useState("");
  const [stopping, setStopping] = useState<ProcessInfo | null>(null);

  const online = device.status === "online" && !device.is_demo;
  const canOperate = user?.role === "admin" || user?.role === "operator";
  const canStop = canOperate && device.capabilities.actions.includes("service_stop");
  if (!canOperate) return null;

  const load = async (kind: "processes" | "logs") => {
    setLoading(kind);
    try {
      if (kind === "processes") {
        const res = await api.listProcesses(device.id);
        if (res.error) throw new ApiError(502, "device_error", res.error);
        setProcesses(res.processes ?? []);
      } else {
        const res = await api.getAgentLogs(device.id);
        setLines(res.lines ?? []);
      }
    } catch (err) {
      toast(failure(err), "error");
    } finally {
      setLoading("");
    }
  };

  const stop = async () => {
    if (!stopping) return;
    setLoading("stop");
    try {
      await api.runServiceAction(device.id, "service_stop", { service: "process", target: `${stopping.pid}:${stopping.name}` }, true);
      toast(`Asked ${device.name} to stop ${stopping.name}`, "info");
      setStopping(null);
      setTimeout(() => void load("processes"), 2500);
    } catch (err) {
      toast(failure(err), "error");
    } finally {
      setLoading("");
    }
  };

  const shown = processes?.filter((p) => p.name.toLowerCase().includes(filter.trim().toLowerCase()));

  return (
    <>
      <Card>
        <CardHeader
          title="Processes"
          description="The 40 using the most memory"
          action={
            <Button size="sm" variant="outline" disabled={!online} loading={loading === "processes"} onClick={() => void load("processes")}>
              {processes ? "Refresh" : "Show"}
            </Button>
          }
        />
        {shown && (
          <div className="px-4 py-3 sm:px-5">
            <Input type="search" placeholder="Filter by name" aria-label="Filter processes" value={filter} onChange={(e) => setFilter(e.target.value)} className="mb-2" />
            <ul className="max-h-80 divide-y divide-border overflow-y-auto">
              {shown.map((p) => (
                <li key={p.pid} className="flex items-center gap-3 py-1.5 text-xs">
                  <span className="min-w-0 flex-1 truncate text-foreground">{p.name}</span>
                  <span className="tabular-nums text-muted-foreground">{p.memory_bytes ? formatBytes(p.memory_bytes) : "—"}</span>
                  <span className="w-12 text-right tabular-nums text-muted-foreground">{p.cpu_percent != null ? `${p.cpu_percent.toFixed(0)}%` : ""}</span>
                  {canStop && (
                    <Button size="xs" variant="danger-ghost" disabled={!p.own || !online} title={p.own ? "Ask it to quit" : "Belongs to another user"} onClick={() => setStopping(p)}>
                      Stop
                    </Button>
                  )}
                </li>
              ))}
              {shown.length === 0 && <li className="py-4 text-center text-xs text-muted-foreground">Nothing matches</li>}
            </ul>
          </div>
        )}
      </Card>

      {user?.role === "admin" && (
        <Card>
          <CardHeader
            title="Agent log"
            action={
              <Button size="sm" variant="outline" disabled={!online} loading={loading === "logs"} onClick={() => void load("logs")}>
                {lines ? "Refresh" : "Show"}
              </Button>
            }
          />
          {lines && (
            <pre className="max-h-80 overflow-auto px-4 py-3 font-mono text-[11px] leading-relaxed whitespace-pre-wrap break-all text-muted-foreground sm:px-5">
              {lines.length ? lines.join("\n") : "Nothing logged since the agent started."}
            </pre>
          )}
        </Card>
      )}

      <ConfirmModal
        open={stopping !== null}
        onClose={() => setStopping(null)}
        onConfirm={() => void stop()}
        title={`Stop ${stopping?.name ?? ""}?`}
        description={`The program on ${device.name} is asked to quit. Unsaved work in it may be lost.`}
        confirmLabel="Stop process"
        busy={loading === "stop"}
      />
    </>
  );
}
