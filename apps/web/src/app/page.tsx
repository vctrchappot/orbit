"use client";

import React, { useMemo, useState } from "react";
import Link from "next/link";
import { Laptop } from "lucide-react";
import type { Device, Timeline } from "@compute-hub/api-client";
import { Button, EmptyState, buttonVariants, cn } from "@compute-hub/ui";
import { useApp } from "@/components/app-provider";
import { DayAxis, DayTrack, useTimeline } from "@/components/day-track";
import { EnrollDeviceModal } from "@/components/device-modals";
import { WakeButton } from "@/components/device-ui";
import { OsLogo } from "@/components/os-logo";
import { NeedsAttention } from "@/components/needs-attention";
import { ROW_COLUMNS, deviceHref, osLabel, pendingWake, sortDevices } from "@/lib/device";
import { clock, doingNow, isNews, newsText, plannedDetail } from "@/lib/now";

function headline(real: Device[]): string {
  const online = real.filter((d) => d.status === "online").length;
  if (real.length === 1) return `${real[0].name} is ${online ? "online" : "offline"}`;
  if (online === 0) return "No device is online";
  if (online === real.length) return `All ${real.length} devices are online`;
  return `${online} of ${real.length} devices ${online === 1 ? "is" : "are"} online`;
}

function DeviceRow({ device: d, data, now }: { device: Device; data: Timeline | null; now: number }) {
  const { user, recentWakes, may } = useApp();
  const online = d.status === "online";
  const waking = !online && pendingWake(d.id, recentWakes) !== null;
  const terminal = online && d.capabilities.terminal && user?.role === "admin" && may("terminal", d.id);
  return (
    <li
      className={cn(
        "relative grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-2 border-t border-border py-3 transition-colors hover:bg-card",
        ROW_COLUMNS
      )}
    >
      <div className="min-w-0">
        <Link
          href={deviceHref(d.id)}
          title={[d.name, d.os_version || osLabel(d.os)].filter(Boolean).join(", ")}
          className={cn(
            "flex items-center gap-2 text-base font-semibold after:absolute after:inset-0 after:content-[''] focus-visible:outline-none focus-visible:after:rounded-md focus-visible:after:ring-2 focus-visible:after:ring-ring",
            online ? "text-foreground" : "text-muted-foreground"
          )}
        >
          <OsLogo device={d} />
          <span className="truncate">{d.name}</span>
        </Link>
        <p className="truncate text-sm text-muted-foreground">{waking ? "Wake sent, waiting for its agent" : doingNow(d)}</p>
      </div>
      <DayTrack device={d} data={data} now={now} className="max-md:order-last max-md:col-span-2" />
      <div className="relative z-20 justify-self-end">
        {online ? (
          <Link href={deviceHref(d.id, terminal ? "terminal" : undefined)} className={buttonVariants({ variant: "secondary", className: "max-md:h-10" })}>
            {terminal ? "Terminal" : "Open"}
            <span className="sr-only"> {d.name}</span>
          </Link>
        ) : (
          <WakeButton device={d} variant="outline" hideWhenBlocked className="max-md:h-10" />
        )}
      </div>
    </li>
  );
}

function Entry({ time, children }: { time: string; children: React.ReactNode }) {
  return (
    <li className="grid grid-cols-[5.25rem_minmax(0,1fr)] py-1 text-sm">
      <time dateTime={time} className="text-muted-foreground tabular-nums">
        {clock(time)}
      </time>
      <span className="break-words text-foreground">{children}</span>
    </li>
  );
}

export default function HomePage() {
  const { devices, recentAudit, user } = useApp();
  const [enrollOpen, setEnrollOpen] = useState(false);
  const { data, failed, now } = useTimeline(devices);
  const isAdmin = user?.role === "admin";

  const real = useMemo(() => sortDevices(devices.filter((d) => !d.is_demo)), [devices]);
  const names = useMemo(() => new Map(devices.map((d) => [d.id, d.name])), [devices]);
  const news = useMemo(() => recentAudit.filter(isNews).slice(0, 6), [recentAudit]);
  const demo = devices.length - real.length;

  if (real.length === 0) {
    return (
      <>
        <h1 className="sr-only">Home</h1>
        <EmptyState
          title="Add your first device"
          description="Run one command on the device, and it shows up here on its own."
          action={isAdmin ? <Button onClick={() => setEnrollOpen(true)}>Add device</Button> : undefined}
        />
        <EnrollDeviceModal open={enrollOpen} onClose={() => setEnrollOpen(false)} />
      </>
    );
  }

  return (
    <>
      <h1 className="text-2xl font-semibold tracking-[-0.02em] text-balance text-foreground">{headline(real)}</h1>
      <NeedsAttention className="mt-4" />

      <section aria-label="Devices" className="mt-8">
        <div className={cn("pb-1", ROW_COLUMNS)}>
          <DayAxis now={now} className="col-start-2" />
        </div>
        <ul className="border-b border-border">
          {real.map((d) => (
            <DeviceRow key={d.id} device={d} data={data} now={now} />
          ))}
        </ul>
        {failed && !data && <p className="mt-2 text-sm text-warning">The last 18 hours could not be loaded. Trying again every minute.</p>}
        {demo > 0 && (
          <p className="mt-3 text-sm text-muted-foreground">
            {demo} demo {demo === 1 ? "record is" : "records are"} listed under{" "}
            <Link href="/devices" className="text-foreground underline decoration-border-strong underline-offset-4 hover:decoration-foreground">
              Devices
            </Link>
            .
          </p>
        )}
      </section>

      <div className="mt-10 grid gap-x-12 gap-y-8 md:grid-cols-2">
        <section aria-labelledby="coming-up">
          <h2 id="coming-up" className="mb-2 text-base font-semibold text-foreground">
            Coming up
          </h2>
          {data && data.planned.length > 0 ? (
            <ol>
              {data.planned.slice(0, 6).map((p) => {
                const detail = plannedDetail(p, names);
                return (
                  <Entry key={p.workflow_id} time={p.at}>
                    {p.workflow_name}
                    {detail && <span className="text-muted-foreground">, {detail}</span>}
                  </Entry>
                );
              })}
            </ol>
          ) : (
            data && (
              <p className="text-sm text-muted-foreground">
                Nothing is scheduled for the next 24 hours.{" "}
                <Link href="/automations" className="text-foreground underline decoration-border-strong underline-offset-4 hover:decoration-foreground">
                  Set up a workflow
                </Link>
              </p>
            )
          )}
        </section>
        <section aria-labelledby="just-happened">
          <h2 id="just-happened" className="mb-2 text-base font-semibold text-foreground">
            Just happened
          </h2>
          {news.length > 0 ? (
            <ol>
              {news.map((a) => (
                <Entry key={a.id} time={a.created_at}>
                  <span className={cn(a.outcome !== "success" && "text-danger")}>{newsText(a, names)}</span>
                </Entry>
              ))}
            </ol>
          ) : (
            <p className="text-sm text-muted-foreground">Nothing yet.</p>
          )}
        </section>
      </div>
    </>
  );
}
