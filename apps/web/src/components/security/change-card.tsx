"use client";

import React, { useEffect, useState } from "react";
import { ArrowRight, Check, Minus, X } from "lucide-react";
import type { SecurityChange, SecurityCheck, SecurityStep } from "@compute-hub/api-client";
import { Badge, Button, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { applyCommand, platformFor } from "@/lib/agent-commands";
import { CHANGE_STATUS, changeOpen, countdown, sentence } from "@/lib/security";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { CodeBlock } from "@/components/code-block";

/** What changes, one line per setting. */
export function Steps({ steps, className }: { steps: SecurityStep[]; className?: string }) {
  return (
    <ul className={cn("divide-y divide-border border-y border-border text-sm", className)}>
      {steps.map((s, i) => (
        <li key={i} className="flex flex-wrap items-center justify-between gap-x-4 gap-y-0.5 py-2">
          <span className="text-muted-foreground">{s.setting}</span>
          <span className="flex min-w-0 flex-wrap items-center gap-x-2 text-right break-words text-foreground">
            <span className="text-muted-foreground">{s.from}</span>
            <ArrowRight aria-label="becomes" className="h-3.5 w-3.5 shrink-0 text-subtle-foreground" />
            <span className="font-medium">{s.to}</span>
            {s.weakens && <Badge tone="warning">Less safe</Badge>}
          </span>
        </li>
      ))}
    </ul>
  );
}

const RESULT: Record<SecurityCheck["result"], { icon: typeof Check; tone: string; label: string }> = {
  ok: { icon: Check, tone: "text-success", label: "Works" },
  failed: { icon: X, tone: "text-danger", label: "Failed" },
  skipped: { icon: Minus, tone: "text-muted-foreground", label: "Not checked" },
};

function Checks({ checks }: { checks: SecurityCheck[] }) {
  return (
    <ul className="space-y-1.5 text-sm">
      {checks.map((c, i) => {
        const r = RESULT[c.result] ?? RESULT.skipped;
        return (
          <li key={i} className="flex items-start gap-2">
            <r.icon aria-label={r.label} className={cn("mt-0.5 h-4 w-4 shrink-0", r.tone)} />
            <span className="min-w-0 break-words text-muted-foreground">
              <span className="text-foreground">{c.name}.</span> {c.detail && sentence(c.detail)}
            </span>
          </li>
        );
      })}
    </ul>
  );
}

/** The seconds left, for screen and mind alike; read out only when it starts. */
function Countdown({ deadline }: { deadline: string }) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);
  return <span className="font-medium text-foreground tabular-nums">{countdown(deadline, now)}</span>;
}

/** One change with what was tested, and the decision while it is open. */
export function ChangeCard({ change: c, heading, onChanged }: { change: SecurityChange; heading?: string; onChanged: () => void }) {
  const { user, devices, toast } = useApp();
  const [busy, setBusy] = useState<"keep" | "undo" | "">("");
  const device = devices.find((d) => d.id === c.device_id);
  const status = CHANGE_STATUS[c.status];
  const open = changeOpen(c.status);
  const isAdmin = user?.role === "admin";
  // While Orbit works on its own there is nothing to decide, unless it got stuck.
  const mayUndo = c.status === "waiting" || (c.mode === "helper" && (c.status === "confirm" || (c.status === "verifying" && Boolean(c.message))));

  const decide = async (what: "keep" | "undo") => {
    setBusy(what);
    try {
      const { change } = await api.decideSecurityChange(c.id, what);
      if (change.status === "kept") toast("The change is in effect", "success");
      else toast(change.message || "The change was undone", what === "keep" ? "error" : "success");
    } catch (err) {
      toast(errorText(err, "That did not work"), "error");
    } finally {
      setBusy("");
      onChanged();
    }
  };

  return (
    <section
      aria-label={heading ?? "Security change"}
      className={cn("space-y-4 rounded-xl border bg-card p-4 sm:p-5", c.status === "confirm" ? "border-warning/50" : "border-border")}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-sm font-semibold text-foreground">{heading ?? (c.kind === "restore" ? "Going back to a backup" : "Security change")}</h3>
        <span role={open ? "status" : undefined}>
          <Badge tone={status.tone}>
            {open && c.status !== "confirm" && c.status !== "waiting" && (
              <span aria-hidden className="h-2.5 w-2.5 animate-spin rounded-full border border-current border-r-transparent" />
            )}
            {status.label}
          </Badge>
        </span>
      </div>

      {c.steps.length > 0 && <Steps steps={c.steps} />}
      {c.checks.length > 0 && <Checks checks={c.checks} />}
      {c.message && <p className={cn("text-sm break-words", c.status === "failed" ? "text-danger" : "text-muted-foreground")}>{c.message}</p>}

      {c.status === "waiting" && (
        <div className="space-y-2">
          <p className="text-sm text-muted-foreground">
            Run this on {device?.name ?? "the device"}. It shows the change, asks for your administrator password there, tests the connection and undoes the change
            unless you confirm it. Orbit does not get these rights.
          </p>
          <CodeBlock value={applyCommand(platformFor(device?.os), c.id)} title="Terminal on the device" />
        </div>
      )}
      {c.mode === "manual" && open && c.status !== "waiting" && <p className="text-sm text-muted-foreground">Go on in the terminal of the device.</p>}

      {c.status === "confirm" && c.mode === "helper" && c.deadline && (
        <p className="text-sm text-muted-foreground">
          Try yourself whether you can still get in. Without your confirmation the device undoes the change by itself in <Countdown deadline={c.deadline} />.
        </p>
      )}

      {isAdmin && mayUndo && (
        <div className="flex flex-wrap gap-2">
          {c.status === "confirm" && (
            <Button loading={busy === "keep"} disabled={busy !== ""} onClick={() => void decide("keep")}>
              Keep the change
            </Button>
          )}
          <Button variant="secondary" loading={busy === "undo"} disabled={busy !== ""} onClick={() => void decide("undo")}>
            {c.status === "waiting" ? "Withdraw" : "Undo now"}
          </Button>
        </div>
      )}
    </section>
  );
}
