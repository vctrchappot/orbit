"use client";

import React, { useState } from "react";
import { ApiError } from "@compute-hub/api-client";
import { Button, Notice } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { ConfirmModal } from "@/components/modal";
import { canSelfUpdate, updateFor, useAgentRelease } from "@/lib/updates";

/** Fleet-wide "newer agent available" notice with a single confirmed rollout. */
export function AgentUpdatesBanner() {
  const { devices, user, toast, refreshData } = useApp();
  const release = useAgentRelease();
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);

  const outdated = devices.filter((d) => updateFor(d, release));
  if (!release || outdated.length === 0) return null;
  const ready = outdated.filter(canSelfUpdate);
  const isAdmin = user?.role === "admin";

  const updateAll = async () => {
    setBusy(true);
    const failed: string[] = [];
    for (const d of ready) {
      try {
        await api.runAction(d.id, "update_agent", true);
      } catch (err) {
        failed.push(`${d.name}: ${err instanceof ApiError ? err.message : "request failed"}`);
      }
    }
    setBusy(false);
    setConfirming(false);
    toast(failed.length ? failed.join("; ") : `Update sent to ${ready.length} ${ready.length === 1 ? "device" : "devices"}`, failed.length ? "error" : "success");
    await refreshData();
  };

  return (
    <>
      <Notice
        tone="neutral"
        title={`${outdated.length === 1 ? `${outdated[0].name} can` : `${outdated.length} devices can`} be updated to ${release.version}.`}
        action={
          isAdmin && ready.length > 0 ? (
            <Button variant="secondary" onClick={() => setConfirming(true)}>
              Update {ready.length === outdated.length ? "all" : ready.length}
            </Button>
          ) : undefined
        }
      >
        {ready.length === outdated.length
          ? "Each one goes back to its old version if the new one does not connect."
          : `${outdated.length - ready.length} cannot be updated from here now: offline, or updates are not allowed on the device.`}
      </Notice>
      <ConfirmModal
        open={confirming}
        onClose={() => setConfirming(false)}
        onConfirm={updateAll}
        busy={busy}
        title={`Update ${ready.length === 1 ? ready[0]?.name : `${ready.length} devices`} to ${release.version}?`}
        description={`${ready.map((d) => d.name).join(", ")}. Orbit on each device restarts and is briefly offline.`}
        destructive={false}
        confirmLabel="Update"
      />
    </>
  );
}
