"use client";

import { useEffect, useRef, useState } from "react";
import { cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";

export const LOG_BOX = "max-h-80 overflow-auto rounded-lg border border-border bg-zinc-950 p-3 font-mono text-xs leading-relaxed text-zinc-200";

/** Live output of one CI runner, refreshed when the server announces new lines. */
export function RunnerLog({ runner }: { runner: string }) {
  const { lastEvent } = useApp();
  const [lines, setLines] = useState<string[] | null>(null);
  const [error, setError] = useState("");
  const [tick, setTick] = useState(0);
  const box = useRef<HTMLPreElement>(null);
  const follow = useRef(true);

  useEffect(() => {
    if (lastEvent?.type === "ci.log" && (lastEvent.payload as { runner?: string }).runner === runner) setTick((t) => t + 1);
  }, [lastEvent, runner]);

  useEffect(() => {
    let stale = false;
    api
      .getCILog(runner)
      .then((res) => !stale && setLines(res.lines ?? []))
      .catch((err) => !stale && setError(errorText(err, "Could not load the output")));
    return () => {
      stale = true;
    };
  }, [runner, tick]);

  useEffect(() => {
    if (follow.current && box.current) box.current.scrollTop = box.current.scrollHeight;
  }, [lines]);

  return (
    <pre
      ref={box}
      aria-label="Runner output"
      tabIndex={0}
      onScroll={(e) => {
        const el = e.currentTarget;
        follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
      }}
      className={cn(LOG_BOX, "break-all whitespace-pre-wrap")}
    >
      {error || (lines === null ? "Loading…" : lines.length === 0 ? "No output yet." : lines.join("\n"))}
    </pre>
  );
}
