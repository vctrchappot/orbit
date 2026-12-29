"use client";

import React, { useEffect, useRef, useState } from "react";
import { Download, Pause, Play } from "lucide-react";
import type { Workload } from "@compute-hub/api-client";
import { Button, Section, SegmentedControl, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { errorText } from "@/lib/use-automations";
import { LOG_BOX } from "@/components/runner-log";

const MOST_LINES = 5000;
const wait = (ms: number, signal: AbortSignal) =>
  new Promise<void>((done) => {
    const timer = window.setTimeout(done, ms);
    signal.addEventListener("abort", () => (window.clearTimeout(timer), done()), { once: true });
  });

/** The log of one container as it grows. The device answers as soon as there is something new. */
export function LiveLog({ deviceId, app }: { deviceId: string; app: Workload }) {
  const [container, setContainer] = useState(app.containers[app.containers.length - 1].name);
  const [lines, setLines] = useState<string[] | null>(null);
  const [error, setError] = useState("");
  const [paused, setPaused] = useState(false);
  const box = useRef<HTMLPreElement>(null);
  const follow = useRef(true);
  const cursor = useRef("");
  const known = app.containers.some((c) => c.name === container) ? container : app.containers[0].name;

  useEffect(() => {
    cursor.current = "";
    setLines(null);
  }, [deviceId, app.id, known]);

  useEffect(() => {
    if (paused) return;
    const stop = new AbortController();
    const read = async () => {
      while (!stop.signal.aborted) {
        if (document.hidden) {
          await wait(1000, stop.signal);
          continue;
        }
        const after = cursor.current;
        const started = Date.now();
        let pause = 5000;
        try {
          const res = await api.getWorkloadLogs(deviceId, app.id, known, after, stop.signal);
          if (stop.signal.aborted) return;
          cursor.current = res.cursor ?? "";
          // Without a cursor the device is older and sends its last lines every time.
          setLines((old) => (after && res.cursor ? (res.lines.length > 0 ? [...(old ?? []), ...res.lines].slice(-MOST_LINES) : old) : res.lines));
          setError("");
          // An app that writes all the time should not keep both sides busy.
          if (res.cursor) pause = Math.max(0, 1000 - (Date.now() - started));
        } catch (err) {
          if (stop.signal.aborted) return;
          setError(errorText(err, "The log could not be read"));
        }
        await wait(pause, stop.signal);
      }
    };
    void read();
    return () => stop.abort();
  }, [deviceId, app.id, known, paused]);

  useEffect(() => {
    if (follow.current && box.current) box.current.scrollTop = box.current.scrollHeight;
  }, [lines]);

  const save = () => {
    const url = URL.createObjectURL(new Blob([(lines ?? []).join("\n") + "\n"], { type: "text/plain" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = `${app.name.replace(/[^\p{L}\p{N}_-]+/gu, "-")}-${known}.log`;
    a.click();
    URL.revokeObjectURL(url);
  };

  return (
    <Section
      title="Log"
      action={
        <div className="flex items-center gap-1">
          <Button variant="ghost" onClick={() => setPaused((p) => !p)}>
            {paused ? <Play className="h-3.5 w-3.5" /> : <Pause className="h-3.5 w-3.5" />} {paused ? "Go on" : "Pause"}
          </Button>
          <Button variant="ghost" disabled={!lines?.length} onClick={save}>
            <Download className="h-3.5 w-3.5" /> Save
          </Button>
        </div>
      }
    >
      <div className="space-y-3 pt-4">
        {app.containers.length > 1 && (
          <SegmentedControl label="Container" value={known} onChange={setContainer} options={app.containers.map((c) => ({ value: c.name, label: c.name }))} />
        )}
        <pre
          ref={box}
          aria-label={`Log of ${known}`}
          tabIndex={0}
          onScroll={(e) => {
            const el = e.currentTarget;
            follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
          }}
          className={cn(LOG_BOX, "max-h-[28rem] break-all whitespace-pre-wrap")}
        >
          {lines === null ? error || "Loading…" : lines.length === 0 ? "Nothing yet." : lines.join("\n")}
        </pre>
        {error && lines !== null && (
          <p role="status" className="text-sm text-warning">
            {error}
          </p>
        )}
        {paused && <p className="text-sm text-muted-foreground">Paused. Going on shows everything that came meanwhile.</p>}
      </div>
    </Section>
  );
}
