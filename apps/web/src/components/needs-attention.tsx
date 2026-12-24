"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import type { Issue } from "@compute-hub/api-client";
import { buttonVariants, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";

const DOT: Record<Issue["severity"], string> = { error: "bg-danger", warning: "bg-warning", info: "bg-warning" };
const SHOWN = 3;

function target(i: Issue): { href: string; label: string } {
  if (!i.device_id) return { href: "/settings#updates", label: "Open updates" };
  if (i.title.endsWith("agent is outdated") || i.title.endsWith("update failed")) return { href: "/settings#updates", label: "Open updates" };
  return { href: `/devices/${i.device_id}`, label: "Open device" };
}

/** Problems across the fleet, worst first. Renders nothing while everything is fine. */
export function NeedsAttention({ className }: { className?: string }) {
  const [issues, setIssues] = useState<Issue[]>([]);
  const [all, setAll] = useState(false);

  useEffect(() => {
    let alive = true;
    const load = () =>
      api
        .getDiagnostics()
        .then((r) => alive && setIssues(r.issues))
        .catch(() => {});
    void load();
    const timer = setInterval(load, 30000);
    return () => {
      alive = false;
      clearInterval(timer);
    };
  }, []);

  if (issues.length === 0) return null;
  const hidden = issues.length - SHOWN;
  return (
    <section aria-label="Needs attention" className={className}>
      <ul className="space-y-2">
        {(all ? issues : issues.slice(0, SHOWN)).map((i) => {
          const to = target(i);
          return (
            <li key={`${i.device_id}:${i.title}`} className="flex items-start gap-3">
              <span aria-hidden className={cn("mt-3 h-2 w-2 shrink-0 rounded-[2px]", DOT[i.severity])} />
              <p className="min-w-0 flex-1 py-1.5 text-sm break-words text-muted-foreground">
                <span className="font-medium text-foreground">{i.title}.</span> {i.detail}
              </p>
              <Link href={to.href} className={buttonVariants({ variant: "secondary" })}>
                {to.label}
              </Link>
            </li>
          );
        })}
      </ul>
      {hidden > 0 && (
        <button
          type="button"
          onClick={() => setAll((v) => !v)}
          className="mt-2 ml-5 rounded-md text-sm text-muted-foreground hover:text-foreground"
        >
          {all ? "Show fewer" : `Show ${hidden} more`}
        </button>
      )}
    </section>
  );
}
