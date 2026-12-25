"use client";

import React, { useEffect, useState } from "react";
import Link from "next/link";
import { ChevronRight } from "lucide-react";
import { formatRelativeTime, type Device, type SecuritySummary } from "@compute-hub/api-client";
import { Badge, EmptyState, Row, Section, Skeleton, Tabs } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { absoluteTime } from "@/lib/device";
import { CHANGE_STATUS, ago, changeOpen } from "@/lib/security";
import { useSecurityData } from "@/lib/use-security";
import { useApp } from "@/components/app-provider";
import { AccessPanel } from "@/components/security/access";
import { ChangeCard } from "@/components/security/change-card";
import { KeysPanel } from "@/components/security/keys";
import { PoliciesPanel } from "@/components/security/policies";
import { Score, ScoreExplained } from "@/components/security/score";

type Tab = "overview" | "keys" | "access" | "profiles" | "changes";

const HELPER: Record<SecuritySummary["helper"], string> = { none: "", on: "Helper on", off: "Helper off", error: "Helper does not answer" };

function DeviceRow({ device, summary: s }: { device: Device; summary: SecuritySummary }) {
  const notes = [
    s.drift > 0 && (s.drift === 1 ? "One setting differs from its profile" : `${s.drift} settings differ from its profile`),
    HELPER[s.helper],
    s.checked_at && `Checked ${ago(s.checked_at)}`,
  ].filter(Boolean);
  return (
    <li className="relative flex items-start justify-between gap-4 border-b border-border py-4 transition-colors hover:bg-card">
      <div className="min-w-0 space-y-1">
        <Link
          href={`/devices/${device.id}#security`}
          className="text-sm font-medium break-words text-foreground after:absolute after:inset-0 after:content-[''] focus-visible:outline-none focus-visible:after:rounded-md focus-visible:after:ring-2 focus-visible:after:ring-ring"
        >
          {device.name}
        </Link>
        <p className="text-sm break-words text-foreground">
          {s.top.length > 0
            ? `${s.top.join(". ")}.`
            : s.grade
              ? "Nothing important to improve."
              : !s.supported
                ? "The agent is too old for this. Update it to see the state here."
                : device.status === "online"
                  ? "The first check takes a moment."
                  : "Checked as soon as it is online."}
        </p>
        {notes.length > 0 && <p className="text-sm text-muted-foreground">{notes.join(". ")}.</p>}
      </div>
      <div className="flex shrink-0 items-center gap-2">
        {s.grade ? <Score score={s.score} grade={s.grade} /> : <span className="text-sm text-muted-foreground">Unknown</span>}
        <ChevronRight aria-hidden className="h-4 w-4 text-subtle-foreground" />
      </div>
    </li>
  );
}

export default function SecurityPage() {
  const { user, devices } = useApp();
  const isAdmin = user?.role === "admin";
  const canOperate = isAdmin || user?.role === "operator";
  const [tab, setTab] = useState<Tab>("overview");
  const overview = useSecurityData(
    () => api.getSecurity(),
    () => true
  );
  const changes = useSecurityData(
    async () => (canOperate ? (await api.listSecurityChanges()).changes : []),
    (p) => Boolean(p.id)
  );

  const options: { value: Tab; label: string }[] = [
    { value: "overview", label: "Overview" },
    ...(canOperate ? [{ value: "keys" as const, label: "SSH keys" }] : []),
    ...(isAdmin ? [{ value: "access" as const, label: "Access" }] : []),
    { value: "profiles", label: "Profiles" },
    ...(canOperate ? [{ value: "changes" as const, label: "Changes" }] : []),
  ];
  const active = options.some((o) => o.value === tab) ? tab : "overview";

  // The open tab lives in the URL hash, like on a device page.
  useEffect(() => {
    const read = () => {
      const h = window.location.hash.slice(1);
      setTab(["keys", "access", "profiles", "changes"].includes(h) ? (h as Tab) : "overview");
    };
    read();
    window.addEventListener("hashchange", read);
    return () => window.removeEventListener("hashchange", read);
  }, []);
  const show = (next: Tab) => {
    setTab(next);
    window.history.replaceState(null, "", next === "overview" ? window.location.pathname : `#${next}`);
  };

  const name = (id: string) => devices.find((d) => d.id === id)?.name ?? "Deleted device";
  const open = (changes.data ?? []).filter((c) => changeOpen(c.status));
  const past = (changes.data ?? []).filter((c) => !changeOpen(c.status));
  // Worst first; what nobody could check comes last.
  const list = (overview.data?.devices ?? [])
    .flatMap((s) => {
      const device = devices.find((d) => d.id === s.device_id);
      return device && device.agent_enrolled ? [{ s, device }] : [];
    })
    .sort((a, b) => Number(!a.s.grade) - Number(!b.s.grade) || a.s.score - b.s.score || a.device.name.localeCompare(b.device.name));

  return (
    <div className="space-y-6">
      <div className="flex h-8.5 items-center">
        <h1 className="text-2xl font-semibold tracking-[-0.02em] text-foreground">Security</h1>
      </div>
      <Tabs label="Security" idPrefix="security" value={active} onChange={show} options={options} />
      <div id="security-panel" role="tabpanel" aria-labelledby={`security-tab-${active}`} className="space-y-10 pt-2">
        {active === "overview" && (
          <>
            {open.map((c) => (
              <ChangeCard key={c.id} change={c} heading={name(c.device_id)} onChanged={() => void changes.load()} />
            ))}
            {overview.error && !overview.data && <p className="text-sm text-warning">{overview.error}</p>}
            {!overview.data && !overview.error && (
              <div className="space-y-3" role="status" aria-label="Loading">
                {[0, 1, 2].map((i) => (
                  <Skeleton key={i} className="h-16" />
                ))}
              </div>
            )}
            {overview.data && list.length === 0 && (
              <EmptyState title="No devices to check yet" description="Once the agent runs on a device, you see here how well it is protected and what to do about it." />
            )}
            {list.length > 0 && (
              <Section title="Devices">
                <ul>
                  {list.map(({ s, device }) => (
                    <DeviceRow key={device.id} device={device} summary={s} />
                  ))}
                </ul>
                <ScoreExplained />
              </Section>
            )}
          </>
        )}
        {active === "keys" && <KeysPanel />}
        {active === "access" && <AccessPanel />}
        {active === "profiles" && <PoliciesPanel overview={overview.data} />}
        {active === "changes" && (
          <>
            {open.map((c) => (
              <ChangeCard key={c.id} change={c} heading={name(c.device_id)} onChanged={() => void changes.load()} />
            ))}
            {changes.error && !changes.data ? (
              <p className="text-sm text-warning">{changes.error}</p>
            ) : !changes.data ? (
              <Skeleton className="h-40" />
            ) : past.length === 0 && open.length === 0 ? (
              <EmptyState title="Nothing changed yet" description="Changes to SSH and the firewall are listed here, with what Orbit tested before and after." />
            ) : (
              past.length > 0 && (
                <Section title="Past changes">
                  {past.map((c) => (
                    <Row
                      key={c.id}
                      title={
                        <>
                          {name(c.device_id)}: {c.steps.length ? c.steps.map((x) => `${x.setting} ${x.to}`).join(", ") : c.kind === "restore" ? "back to a backup" : "change"}
                        </>
                      }
                      description={
                        <>
                          <time dateTime={c.created_at} title={absoluteTime(c.created_at)}>
                            {formatRelativeTime(c.created_at)}
                          </time>
                          , {c.requested_by}. {c.message}
                        </>
                      }
                      action={<Badge tone={CHANGE_STATUS[c.status].tone}>{CHANGE_STATUS[c.status].label}</Badge>}
                    />
                  ))}
                </Section>
              )
            )}
          </>
        )}
      </div>
    </div>
  );
}
