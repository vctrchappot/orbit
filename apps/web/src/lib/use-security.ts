"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError } from "@compute-hub/api-client";
import { useApp } from "@/components/app-provider";

/** Loads something about security and again whenever a live event may have changed it. */
export function useSecurityData<T>(fetcher: () => Promise<T>, concerns: (p: { device_id?: string; part?: string; id?: string }) => boolean) {
  const { lastEvent, wsState } = useApp();
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState("");
  const latest = useRef({ fetcher, concerns });
  latest.current = { fetcher, concerns };

  const load = useCallback(async () => {
    try {
      setData(await latest.current.fetcher());
      setError("");
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "The server does not answer. Reload the page to try again.");
    }
  }, []);

  // Also after the live connection came back: what happened meanwhile is not repeated.
  useEffect(() => {
    if (wsState !== "connecting") void load();
  }, [load, wsState]);
  useEffect(() => {
    if (lastEvent?.type !== "security.updated" && lastEvent?.type !== "security.change") return;
    if (latest.current.concerns((lastEvent.payload ?? {}) as { device_id?: string; part?: string; id?: string })) void load();
  }, [lastEvent, load]);

  return { data, error, load, setData };
}
