"use client";

import React, { useState } from "react";
import { Download } from "lucide-react";
import { ApiError } from "@compute-hub/api-client";
import { Button, Callout } from "@compute-hub/ui";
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
    toast(failed.length ? failed.join("; ") : `Update sent to ${ready.length} ${ready.length === 1 ? "agent" : "agents"}`, failed.length ? "error" : "success");
    await refreshData();
  };

  return (
    <>
      <Callout
        tone="info"
        icon={<Download />}
        title={`Agent v${release.version} is available for ${outdated.length} ${outdated.length === 1 ? "device" : "devices"}`}
        action={
          isAdmin && ready.length > 0 ? (
            <Button size="xs" onClick={() => setConfirming(true)}>
              Update {ready.length === outdated.length ? "all" : ready.length}
            </Button>
          ) : undefined
        }
      >
        {ready.length === outdated.length
          ? "Each agent verifies the signature, restarts, and rolls back if it cannot reconnect."
          : `${outdated.length - ready.length} cannot update from here: offline, or self-update is not enabled on the device.`}
      </Callout>
      <ConfirmModal
        open={confirming}
        onClose={() => setConfirming(false)}
        onConfirm={updateAll}
        busy={busy}
        title={`Update ${ready.length} ${ready.length === 1 ? "agent" : "agents"} to v${release.version}?`}
        description={`${ready.map((d) => d.name).join(", ")}. Each agent restarts and is briefly offline.`}
        confirmLabel="Update"
      />
    </>
  );
}
