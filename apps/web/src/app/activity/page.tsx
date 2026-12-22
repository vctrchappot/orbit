"use client";

import React, { useMemo, useState } from "react";
import { Activity, RefreshCw, Search } from "lucide-react";
import { formatRelativeTime, type AuditLog } from "@compute-hub/api-client";
import { Badge, Button, Card, EmptyState, Input, SectionHeader, SegmentedControl, cn } from "@compute-hub/ui";
import { useApp } from "@/components/app-provider";
import { actorLabel, auditIcon, auditLabel, outcomeTone } from "@/lib/audit";
import { absoluteTime } from "@/lib/device";

type Outcome = "all" | "success" | "failure" | "denied";

function dayLabel(iso: string): string {
  const d = new Date(iso);
  const today = new Date();
  const yesterday = new Date();
  yesterday.setDate(today.getDate() - 1);
  if (d.toDateString() === today.toDateString()) return "Today";
  if (d.toDateString() === yesterday.toDateString()) return "Yesterday";
  return d.toLocaleDateString([], { weekday: "long", month: "short", day: "numeric" });
}

export default function ActivityPage() {
  const { recentAudit, refreshData, devices } = useApp();
  const [query, setQuery] = useState("");
  const [outcome, setOutcome] = useState<Outcome>("all");
  const [refreshing, setRefreshing] = useState(false);
  const deviceNames = useMemo(() => new Map(devices.map((d) => [d.id, d.name])), [devices]);

  const counts = useMemo(
    () => ({
      all: recentAudit.length,
      success: recentAudit.filter((a) => a.outcome === "success").length,
      failure: recentAudit.filter((a) => a.outcome === "failure").length,
      denied: recentAudit.filter((a) => a.outcome === "denied").length,
    }),
    [recentAudit]
  );

  const groups = useMemo(() => {
    const q = query.trim().toLowerCase();
    const list = recentAudit.filter((a) => {
      if (outcome !== "all" && a.outcome !== outcome) return false;
      if (!q) return true;
      return [a.action, auditLabel(a.action), a.actor_email, a.resource_type, a.resource_id, a.ip_address, deviceNames.get(a.device_id ?? "")]
        .join(" ")
        .toLowerCase()
        .includes(q);
    });
    const out: Array<{ day: string; items: AuditLog[] }> = [];
    for (const a of list) {
      const day = dayLabel(a.created_at);
      const last = out[out.length - 1];
      if (last && last.day === day) last.items.push(a);
      else out.push({ day, items: [a] });
    }
    return out;
  }, [recentAudit, query, outcome, deviceNames]);

  const refresh = async () => {
    setRefreshing(true);
    await refreshData();
    setRefreshing(false);
  };

  return (
    <div className="space-y-6">
      <SectionHeader
        title="Activity"
        description="Append-only audit log of sign-ins, enrollments, revocations, wake requests and device actions."
        actions={
          <Button variant="outline" size="sm" onClick={refresh} loading={refreshing}>
            {!refreshing && <RefreshCw className="h-3.5 w-3.5" />} Refresh
          </Button>
        }
      />

      <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
        <div className="relative w-full md:max-w-xs">
          <Search className="pointer-events-none absolute top-1/2 left-3 h-4 w-4 -translate-y-1/2 text-subtle-foreground" />
          <Input
            type="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search events, people, devices, IPs…"
            aria-label="Search activity"
            className="pl-9"
          />
        </div>
        <SegmentedControl
          label="Filter by outcome"
          value={outcome}
          onChange={setOutcome}
          options={[
            { value: "all", label: "All", count: counts.all },
            { value: "success", label: "Success", count: counts.success },
            { value: "denied", label: "Denied", count: counts.denied },
            { value: "failure", label: "Failed", count: counts.failure },
          ]}
        />
      </div>

      {groups.length === 0 ? (
        <EmptyState
          icon={<Activity />}
          title={recentAudit.length === 0 ? "No events yet" : "No matching events"}
          description={recentAudit.length === 0 ? "Security-relevant events appear here as they happen." : "Try a different search or outcome."}
        />
      ) : (
        <div className="space-y-6">
          {groups.map((g) => (
            <section key={g.day} aria-label={g.day} className="space-y-2">
              <h2 className="px-1 text-xs font-medium text-muted-foreground">{g.day}</h2>
              <Card>
                <ol className="divide-y divide-border">
                  {g.items.map((a) => {
                    const Icon = auditIcon(a);
                    const tone = outcomeTone(a.outcome);
                    const deviceName = a.device_id ? deviceNames.get(a.device_id) : undefined;
                    return (
                      <li key={a.id} className="flex items-start gap-3 px-4 py-3 text-xs">
                        <span
                          className={cn(
                            "mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-full border",
                            tone === "success" ? "border-border bg-muted/60 text-muted-foreground" : tone === "warning" ? "border-warning/25 bg-warning/10 text-warning" : "border-danger/25 bg-danger/10 text-danger"
                          )}
                        >
                          <Icon className="h-3.5 w-3.5" />
                        </span>
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                            <p className="font-medium text-foreground">{auditLabel(a.action)}</p>
                            {a.outcome !== "success" && <Badge tone={tone}>{a.outcome}</Badge>}
                          </div>
                          <p className="mt-0.5 text-[11px] leading-relaxed text-muted-foreground">
                            {actorLabel(a)}
                            {deviceName ? ` · ${deviceName}` : a.resource_type ? ` · ${a.resource_type.replace(/_/g, " ")}` : ""}
                            {a.ip_address ? <span className="font-mono"> · {a.ip_address}</span> : null}
                          </p>
                          <p className="mt-0.5 hidden font-mono text-[10.5px] text-subtle-foreground sm:block">{a.action}</p>
                        </div>
                        <time
                          dateTime={a.created_at}
                          title={absoluteTime(a.created_at)}
                          className="shrink-0 pt-0.5 text-[11px] tabular-nums text-subtle-foreground"
                        >
                          {formatRelativeTime(a.created_at)}
                        </time>
                      </li>
                    );
                  })}
                </ol>
              </Card>
            </section>
          ))}
          <p className="text-center text-[11px] text-subtle-foreground">Showing the {recentAudit.length} most recent events</p>
        </div>
      )}
    </div>
  );
}
