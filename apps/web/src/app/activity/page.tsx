"use client";

import React, { useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { ChevronRight, Search } from "lucide-react";
import type { AuditLog } from "@compute-hub/api-client";
import { Button, EmptyState, Input, SectionHeader, SegmentedControl, buttonVariants, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { actorLabel, auditLabel } from "@/lib/audit";
import { absoluteTime, deviceHref } from "@/lib/device";
import { dayLabel } from "@/lib/now";

type Outcome = "all" | "denied" | "failure";

/** The most the server hands out at once. */
const MAX = 200;
const PAGE = 50;

const OUTCOME: Record<Exclude<AuditLog["outcome"], "success">, { label: string; dot: string; text: string }> = {
  denied: { label: "Denied", dot: "bg-warning", text: "text-warning" },
  failure: { label: "Failed", dot: "bg-danger", text: "text-danger" },
};

/** The workflow or token an event is about, where the log names it. */
function subject(a: AuditLog): string {
  const name = a.details?.workflow_name ?? a.details?.name ?? a.details?.label;
  return typeof name === "string" ? name : "";
}

function Fact({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="grid grid-cols-[6.5rem_minmax(0,1fr)] gap-3">
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0 break-words text-foreground">{children}</dd>
    </div>
  );
}

function EventRow({ event: a, device, open, onToggle }: { event: AuditLog; device?: string; open: boolean; onToggle: () => void }) {
  const outcome = a.outcome === "success" ? null : OUTCOME[a.outcome];
  const details = Object.entries(a.details ?? {}).filter(([, v]) => v !== "" && v != null);
  return (
    <li className="border-b border-border">
      <div className="relative flex items-center gap-3 py-2.5 transition-colors hover:bg-card">
        <time dateTime={a.created_at} title={absoluteTime(a.created_at)} className="w-11 shrink-0 self-start text-sm text-muted-foreground tabular-nums">
          {new Date(a.created_at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hourCycle: "h23" })}
        </time>
        <button
          type="button"
          aria-expanded={open}
          onClick={onToggle}
          className="min-w-0 flex-1 text-left after:absolute after:inset-0 after:content-[''] focus-visible:outline-none focus-visible:after:rounded-md focus-visible:after:ring-2 focus-visible:after:ring-ring"
        >
          <span className="block text-sm font-medium break-words text-foreground">{[auditLabel(a.action), subject(a)].filter(Boolean).join(": ")}</span>
          <span className="block text-sm break-words text-muted-foreground">{[device, actorLabel(a)].filter((x, i, l) => x && l.indexOf(x) === i).join(", ")}</span>
        </button>
        <span className="flex shrink-0 items-center gap-2 text-sm">
          {outcome && (
            <>
              <span aria-hidden className={cn("h-2 w-2 rounded-full", outcome.dot)} />
              <span className={outcome.text}>{outcome.label}</span>
            </>
          )}
          <ChevronRight aria-hidden className={cn("h-4 w-4 text-muted-foreground transition-transform", open && "rotate-90")} />
        </span>
      </div>
      {open && (
        <div className="space-y-3 pb-4 text-sm sm:pl-14">
          <dl className="space-y-1">
            <Fact label="Time">{absoluteTime(a.created_at)}</Fact>
            <Fact label="Event">
              <span className="font-mono text-xs">{a.action}</span>
            </Fact>
            {a.ip_address && (
              <Fact label="Address">
                <span className="font-mono text-xs">{a.ip_address}</span>
              </Fact>
            )}
            {a.user_agent && <Fact label="Client">{a.user_agent}</Fact>}
            {details.map(([k, v]) => (
              <Fact key={k} label={k.replace(/_/g, " ").replace(/^./, (c) => c.toUpperCase())}>
                {typeof v === "object" ? <span className="font-mono text-xs">{JSON.stringify(v)}</span> : String(v)}
              </Fact>
            ))}
          </dl>
          {device && a.device_id && (
            <Link href={deviceHref(a.device_id)} className={buttonVariants({ variant: "secondary" })}>
              Open device
            </Link>
          )}
        </div>
      )}
    </li>
  );
}

export default function ActivityPage() {
  const { recentAudit, devices } = useApp();
  const [older, setOlder] = useState<AuditLog[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [query, setQuery] = useState("");
  const [outcome, setOutcome] = useState<Outcome>("all");
  const [shown, setShown] = useState(PAGE);
  const [open, setOpen] = useState<number | null>(null);
  const names = useMemo(() => new Map(devices.map((d) => [d.id, d.name])), [devices]);

  useEffect(() => {
    let alive = true;
    api
      .listAuditLogs({ limit: MAX })
      .then((r) => alive && setOlder(r.audit_logs))
      .catch(() => alive && setFailed(true));
    return () => {
      alive = false;
    };
  }, []);

  // Live events arrive in the app's own list; the rest is loaded once.
  const events = useMemo(() => {
    const byId = new Map([...(older ?? []), ...recentAudit].map((a) => [a.id, a]));
    return [...byId.values()].sort((a, b) => b.id - a.id);
  }, [older, recentAudit]);

  const q = query.trim().toLowerCase();
  const matching = events.filter(
    (a) =>
      (outcome === "all" || a.outcome === outcome) &&
      (!q ||
        [a.action, auditLabel(a.action), subject(a), a.actor_email, a.resource_id, a.ip_address, names.get(a.device_id ?? "")]
          .join(" ")
          .toLowerCase()
          .includes(q))
  );
  const days: { day: string; items: AuditLog[] }[] = [];
  for (const a of matching.slice(0, shown)) {
    const day = dayLabel(a.created_at);
    if (days[days.length - 1]?.day === day) days[days.length - 1].items.push(a);
    else days.push({ day, items: [a] });
  }
  const count = (o: Outcome) => events.filter((a) => a.outcome === o).length;

  return (
    <div className="space-y-6">
      <SectionHeader title="Activity" />

      <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
        <div className="relative w-full md:max-w-xs">
          <Search className="pointer-events-none absolute top-1/2 left-3 h-4 w-4 -translate-y-1/2 text-subtle-foreground" />
          <Input
            type="search"
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setShown(PAGE);
            }}
            placeholder="Search events, people, devices…"
            aria-label="Search activity"
            className="pl-9"
          />
        </div>
        <SegmentedControl
          label="Filter by result"
          value={outcome}
          onChange={(o) => {
            setOutcome(o);
            setShown(PAGE);
          }}
          options={[
            { value: "all", label: "All" },
            { value: "denied", label: "Denied", count: count("denied") },
            { value: "failure", label: "Failed", count: count("failure") },
          ]}
        />
      </div>

      {failed && <p className="text-sm text-warning">Older events could not be loaded. Reload the page to try again.</p>}

      {days.length === 0 ? (
        events.length === 0 ? (
          <EmptyState title="Nothing has happened yet" description="Sign-ins, wakes, device actions and changes are listed here." />
        ) : (
          <p className="text-sm text-muted-foreground">{q ? `No event matches “${query.trim()}”.` : "Nothing was denied or failed."}</p>
        )
      ) : (
        <div className="space-y-8">
          {days.map((d) => (
            <section key={d.day} aria-label={d.day}>
              <h2 className="border-b border-border pb-2 text-sm font-medium text-muted-foreground">{d.day}</h2>
              <ul>
                {d.items.map((a) => (
                  <EventRow
                    key={a.id}
                    event={a}
                    device={a.device_id ? names.get(a.device_id) : undefined}
                    open={open === a.id}
                    onToggle={() => setOpen(open === a.id ? null : a.id)}
                  />
                ))}
              </ul>
            </section>
          ))}
          {matching.length > shown ? (
            <Button variant="secondary" onClick={() => setShown((n) => n + PAGE)}>
              Show more
            </Button>
          ) : (
            (older?.length ?? 0) >= MAX && <p className="text-sm text-muted-foreground">Only the latest {MAX} events are shown. The server keeps the older ones.</p>
          )}
        </div>
      )}
    </div>
  );
}
