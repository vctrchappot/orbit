"use client";

import React, { useMemo, useState } from "react";
import Link from "next/link";
import { ArrowRight, FlaskConical, KeyRound, Laptop, Plug, Power, ShieldAlert, Wifi } from "lucide-react";
import { formatRelativeTime } from "@compute-hub/api-client";
import { Badge, Button, Callout, Card, CardHeader, EmptyState, SectionHeader, StatGrid, StatTile, cn } from "@compute-hub/ui";
import { NeedsAttention } from "@/components/needs-attention";
import { useApp } from "@/components/app-provider";
import { EnrollDeviceModal } from "@/components/device-modals";
import { DeviceCard } from "@/components/device-ui";
import { actorLabel, auditIcon, auditLabel, outcomeTone } from "@/lib/audit";
import { pendingWake, sortDevices } from "@/lib/device";

function greeting(): string {
  const h = new Date().getHours();
  return h < 5 ? "Good night" : h < 12 ? "Good morning" : h < 18 ? "Good afternoon" : "Good evening";
}

export default function OverviewPage() {
  const { devices, recentWakes, recentAudit, capabilities, user } = useApp();
  const [enrollOpen, setEnrollOpen] = useState(false);
  const isAdmin = user?.role === "admin";

  const stats = useMemo(() => {
    const real = devices.filter((d) => !d.is_demo);
    const online = real.filter((d) => d.status === "online");
    const enrolled = real.filter((d) => d.agent_enrolled);
    const offlineEnrolled = enrolled.filter((d) => d.status !== "online");
    const inFlight = real.filter((d) => pendingWake(d.id, recentWakes)).length;
    const dayAgo = Date.now() - 86_400_000;
    const securityIssues = recentAudit.filter(
      (a) => a.outcome !== "success" && new Date(a.created_at).getTime() > dayAgo
    ).length;
    const lastWake = [...recentWakes].sort((a, b) => b.sent_at.localeCompare(a.sent_at))[0];
    return { real, online, enrolled, offlineEnrolled, inFlight, securityIssues, lastWake, demo: devices.length - real.length };
  }, [devices, recentWakes, recentAudit]);

  const sorted = useMemo(() => sortDevices(devices), [devices]);
  const firstName = user?.name.split(/\s+/)[0] ?? "";

  return (
    <div className="space-y-8">
      <SectionHeader
        eyebrow={`${greeting()}${firstName && firstName !== "Owner" ? `, ${firstName}` : ""}`}
        title="Overview"
        description={
          stats.real.length === 0
            ? "Enroll your first device to see live status and metrics."
            : `${stats.online.length} of ${stats.real.length} ${stats.real.length === 1 ? "device" : "devices"} online${
                stats.inFlight ? ` · ${stats.inFlight} waking` : ""
              }`
        }
        actions={
          isAdmin ? (
            <Button onClick={() => setEnrollOpen(true)}>
              <KeyRound className="h-3.5 w-3.5" />
              Enroll device
            </Button>
          ) : null
        }
      />

      {stats.demo > 0 && (
        <Callout
          tone="demo"
          icon={<FlaskConical />}
          title={`${stats.demo} demo ${stats.demo === 1 ? "record" : "records"} in your registry`}
          action={
            isAdmin ? (
              <Button size="xs" variant="outline" onClick={() => setEnrollOpen(true)}>
                Enroll a real device
              </Button>
            ) : undefined
          }
        >
          They&apos;re clearly labeled and never show live status, wake, or run actions. Open one and use Enroll agent to replace it with the real machine.
        </Callout>
      )}

      <StatGrid className="grid-cols-2 lg:grid-cols-4">
        <StatTile
          label="Online now"
          value={stats.online.length}
          suffix={`/ ${stats.real.length}`}
          icon={<Wifi />}
          tone={stats.online.length > 0 ? "success" : "neutral"}
          hint={stats.online.length > 0 ? stats.online.map((d) => d.name).join(", ") : "No device is connected"}
        />
        <StatTile
          label="Agents enrolled"
          value={stats.enrolled.length}
          suffix={`/ ${stats.real.length}`}
          icon={<Plug />}
          hint={
            stats.offlineEnrolled.length > 0
              ? `${stats.offlineEnrolled.length} currently disconnected`
              : stats.enrolled.length > 0
                ? "All enrolled agents connected"
                : "No agents yet"
          }
        />
        <StatTile
          label="Wakes in flight"
          value={stats.inFlight}
          icon={<Power />}
          tone={stats.inFlight > 0 ? "warning" : "neutral"}
          hint={stats.lastWake ? `Last sent ${formatRelativeTime(stats.lastWake.sent_at)}` : "No wake requests yet"}
        />
        <StatTile
          label="Denied or failed · 24h"
          value={stats.securityIssues}
          icon={<ShieldAlert />}
          tone={stats.securityIssues > 0 ? "danger" : "neutral"}
          hint={stats.securityIssues > 0 ? "Review in the activity log" : "Nothing unusual"}
        />
      </StatGrid>

      <NeedsAttention />

      <section className="space-y-3" aria-labelledby="devices-heading">
        <div className="flex items-center justify-between">
          <h2 id="devices-heading" className="text-sm font-semibold tracking-tight text-foreground">
            Devices
          </h2>
          <Link
            href="/devices"
            className="inline-flex items-center gap-1 rounded-md text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
          >
            View all
            <ArrowRight className="h-3.5 w-3.5" />
          </Link>
        </div>

        {devices.length === 0 ? (
          <EmptyState
            icon={<Laptop />}
            title="No devices yet"
            description="Generate a single-use enrollment token and run the installer on your MacBook, Windows desktops, or ZBook."
            action={isAdmin ? <Button onClick={() => setEnrollOpen(true)}>Enroll your first device</Button> : undefined}
          />
        ) : (
          <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
            {sorted.map((d) => (
              <DeviceCard key={d.id} device={d} />
            ))}
          </div>
        )}
      </section>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-5">
        <Card className="lg:col-span-3">
          <CardHeader
            title="Recent activity"
            description="Security-relevant events from the audit log"
            action={
              <Link href="/activity" className="text-xs font-medium text-muted-foreground hover:text-foreground">
                View all
              </Link>
            }
          />
          <ol className="px-2 pt-2 pb-2">
            {recentAudit.length === 0 ? (
              <li className="py-8 text-center text-xs text-muted-foreground">No events recorded yet.</li>
            ) : (
              recentAudit.slice(0, 7).map((a) => {
                const Icon = auditIcon(a);
                const tone = outcomeTone(a.outcome);
                return (
                  <li key={a.id} className="flex items-center gap-3 rounded-lg px-2.5 py-2 text-xs">
                    <span
                      className={cn(
                        "flex h-7 w-7 shrink-0 items-center justify-center rounded-full border",
                        tone === "success" ? "border-border bg-muted/60 text-muted-foreground" : tone === "warning" ? "border-warning/25 bg-warning/10 text-warning" : "border-danger/25 bg-danger/10 text-danger"
                      )}
                    >
                      <Icon className="h-3.5 w-3.5" />
                    </span>
                    <div className="min-w-0 flex-1">
                      <p className="truncate font-medium text-foreground">{auditLabel(a.action)}</p>
                      <p className="truncate text-[11px] text-muted-foreground">{actorLabel(a)}</p>
                    </div>
                    {a.outcome !== "success" && <Badge tone={tone}>{a.outcome}</Badge>}
                    <time dateTime={a.created_at} className="w-14 shrink-0 text-right text-[11px] tabular-nums text-subtle-foreground">
                      {formatRelativeTime(a.created_at)}
                    </time>
                  </li>
                );
              })
            )}
          </ol>
        </Card>

        <Card className="lg:col-span-2">
          <CardHeader title="Platform" description={`Control plane v${capabilities?.version ?? "—"}`} />
          <ul className="space-y-0.5 px-2 pt-2 pb-2">
            {(capabilities?.modules ?? []).map((m) => (
              <li key={m.id} className="flex items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-xs">
                <span className={cn("truncate", m.status === "active" ? "text-foreground" : "text-muted-foreground")}>{m.name}</span>
                {m.status === "active" ? (
                  <Badge tone="success">
                    <span className="h-1.5 w-1.5 rounded-full bg-success" />
                    Live
                  </Badge>
                ) : (
                  <span className="text-[11px] tabular-nums text-subtle-foreground">{m.target_phase}</span>
                )}
              </li>
            ))}
          </ul>
        </Card>
      </div>

      <EnrollDeviceModal open={enrollOpen} onClose={() => setEnrollOpen(false)} />
    </div>
  );
}
