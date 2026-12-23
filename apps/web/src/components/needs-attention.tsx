"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import { ChevronRight } from "lucide-react";
import type { Issue } from "@compute-hub/api-client";
import { Card, CardHeader, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";

const DOT: Record<Issue["severity"], string> = { error: "bg-danger", warning: "bg-warning", info: "bg-info" };

/** Problems across the fleet. Renders nothing while everything is fine. */
export function NeedsAttention() {
  const [issues, setIssues] = useState<Issue[]>([]);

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
  return (
    <Card>
      <CardHeader title="Needs attention" />
      <ul className="divide-y divide-border">
        {issues.map((i) => (
          <li key={`${i.device_id}:${i.title}`}>
            <Link href={i.device_id ? `/devices/${i.device_id}` : "/settings#updates"} className="flex items-center gap-3 px-4 py-2.5 hover:bg-muted/50 sm:px-5">
              <span aria-hidden className={cn("h-1.5 w-1.5 shrink-0 rounded-full", DOT[i.severity])} />
              <span className="min-w-0 flex-1">
                <span className="block text-[13px] text-foreground">{i.title}</span>
                <span className="block text-xs break-words text-muted-foreground">{i.detail}</span>
              </span>
              <ChevronRight className="h-4 w-4 shrink-0 text-subtle-foreground" />
            </Link>
          </li>
        ))}
      </ul>
    </Card>
  );
}
