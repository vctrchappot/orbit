"use client";

import React, { useCallback, useEffect, useState } from "react";
import { Archive, CopyPlus, RotateCcw, Trash2 } from "lucide-react";
import { formatBytes, type Device, type Workload, type WorkloadAccount, type WorkloadBackup } from "@compute-hub/api-client";
import { Button, Section, Select } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { CopyApp, CopyState, useCopyTargets } from "@/components/apps/copy-app";
import { ConfirmModal } from "@/components/modal";

const KINDS: Record<WorkloadBackup["kind"], string> = { daily: "Daily", manual: "By hand", before_restore: "Before a restore", before_update: "Before an update", copied: "From another device" };
const when = (iso: string) => new Date(iso).toLocaleString([], { dateStyle: "medium", timeStyle: "short" });
const hourText = (h: number) => `${String(h).padStart(2, "0")}:00`;

function tested(b: WorkloadBackup, testing?: string): { text: string; warn?: boolean } | null {
  if (testing === b.id) return { text: "Testing: a second copy is starting…" };
  if (b.test_problem) return { text: `Test failed: ${b.test_problem}`, warn: true };
  return b.tested_at ? { text: `Test passed ${when(b.tested_at)}` } : null;
}

/** Copies of the data of an app: made every night or by hand, tested and brought back. */
export function Backups({ device, account, app, admin }: { device: Device; account: WorkloadAccount; app: Workload; admin: boolean }) {
  const { toast } = useApp();
  const [list, setList] = useState<WorkloadBackup[] | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [ask, setAsk] = useState<{ what: "make" } | { what: "restore" | "delete"; backup: WorkloadBackup } | null>(null);
  const [copy, setCopy] = useState<WorkloadBackup | null>(null);
  const canCopy = useCopyTargets(device).length > 0 && account.features.includes("copies") && admin;
  const copying = !!app.copy && !app.copy.done;
  const working = busy || !!app.testing || !!app.checking || !!app.updating || app.state === "backing_up" || app.state === "restoring";

  const load = useCallback(async () => {
    try {
      setList((await api.listWorkloadBackups(device.id, app.id)).backups);
      setError("");
    } catch (err) {
      setError(errorText(err, "The backups could not be listed"));
    }
  }, [device.id, app.id]);
  useEffect(() => {
    void load();
  }, [load, app.last_backup, app.state, app.testing, app.checking, app.backup_problem]);

  const run = async (action: () => Promise<unknown>, done: string) => {
    setBusy(true);
    try {
      await action();
      setAsk(null);
      if (done) toast(done, "success");
      await load();
    } catch (err) {
      setAsk(null);
      toast(errorText(err, "That did not work"), "error");
    } finally {
      setBusy(false);
    }
  };

  const confirm = () => {
    if (!ask) return;
    if (ask.what === "make") return void run(() => api.backUpWorkload(device.id, app.id), "");
    if (ask.what === "restore") return void run(() => api.restoreWorkloadBackup(device.id, app.id, ask.backup.id), "The restore has started");
    return void run(() => api.deleteWorkloadBackup(device.id, app.id, ask.backup.id), "Backup deleted");
  };

  return (
    <Section
      title="Backups"
      action={
        <Button variant="ghost" disabled={working} onClick={() => setAsk({ what: "make" })}>
          <Archive className="h-3.5 w-3.5" /> Back up now
        </Button>
      }
    >
      <div className="space-y-4 pt-4">
        {app.backup_problem && (
          <p role="alert" className="max-w-prose text-sm text-warning">
            {app.backup_problem}
          </p>
        )}
        <div className="space-y-1">
          <label className="flex flex-wrap items-center gap-2 text-sm text-foreground">
            Every day at
            {admin ? (
              <Select
                aria-label="Hour of the daily backup"
                className="w-28"
                disabled={busy}
                value={app.backup_hour ?? ""}
                onChange={(e) => void run(() => api.planWorkloadBackup(device.id, app.id, e.target.value === "" ? null : Number(e.target.value)), "Saved")}
              >
                <option value="">Never</option>
                {Array.from({ length: 24 }, (_, h) => (
                  <option key={h} value={h}>
                    {hourText(h)}
                  </option>
                ))}
              </Select>
            ) : (
              <span className="font-medium">{app.backup_hour === null ? "Never" : hourText(app.backup_hour)}</span>
            )}
          </label>
          <p className="max-w-prose text-sm text-muted-foreground">
            In the time of {device.name}. The app is off while its data is copied. Orbit keeps the last 7 daily backups, on the same disk as the app: they help after a mistake, not when the disk breaks.
          </p>
        </div>
        {app.checking && (
          <p role="status" className="text-sm text-foreground">
            Checking that the backup can be read. The app is running.
          </p>
        )}
        <CopyState app={app} />
        {error ? (
          <p className="text-sm text-muted-foreground">{error}</p>
        ) : list === null ? (
          <p className="text-sm text-muted-foreground">Loading…</p>
        ) : list.length === 0 ? (
          <p className="text-sm text-muted-foreground">No backup yet.</p>
        ) : (
          <ul className="border-t border-border">
            {list.map((b) => {
              const result = tested(b, app.testing);
              return (
                <li key={b.id} className="flex flex-wrap items-center gap-x-3 gap-y-2 border-b border-border py-3">
                  <div className="min-w-0 flex-1 basis-56">
                    <p className="text-sm font-medium text-foreground">{when(b.created_at)}</p>
                    <p className="text-sm break-words text-muted-foreground">
                      {KINDS[b.kind]}, {formatBytes(b.bytes)}
                      {result && <span className={result.warn ? "block text-warning" : "block"}>{result.text}</span>}
                    </p>
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    <Button size="xs" variant="ghost" disabled={working} aria-label={`Test the backup of ${when(b.created_at)}`} onClick={() => void run(() => api.testWorkloadBackup(device.id, app.id, b.id), "")}>
                      Test
                    </Button>
                    {admin && (
                      <>
                        <Button size="xs" variant="secondary" disabled={working} aria-label={`Restore the backup of ${when(b.created_at)}`} onClick={() => setAsk({ what: "restore", backup: b })}>
                          <RotateCcw className="h-3.5 w-3.5" /> Restore
                        </Button>
                        {canCopy && (
                          <Button size="icon-sm" variant="ghost" disabled={working || copying} aria-label={`Copy the app to another device with the backup of ${when(b.created_at)}`} title="Copy to another device" onClick={() => setCopy(b)}>
                            <CopyPlus className="h-4 w-4" />
                          </Button>
                        )}
                        <Button size="icon-sm" variant="ghost" disabled={working} aria-label={`Delete the backup of ${when(b.created_at)}`} title="Delete" onClick={() => setAsk({ what: "delete", backup: b })}>
                          <Trash2 className="h-4 w-4" />
                        </Button>
                      </>
                    )}
                  </div>
                </li>
              );
            })}
          </ul>
        )}
      </div>
      {canCopy && <CopyApp device={device} app={app} backup={copy} when={copy ? when(copy.created_at) : ""} onClose={() => setCopy(null)} />}
      <ConfirmModal
        open={ask !== null}
        onClose={() => setAsk(null)}
        onConfirm={confirm}
        busy={busy}
        title={ask?.what === "restore" ? `Go back to ${when(ask.backup.created_at)}?` : ask?.what === "delete" ? "Delete this backup?" : `Back up ${app.name} now?`}
        description={
          ask?.what === "restore"
            ? "Everything the app stored since then is replaced. Orbit makes a backup of it first, so that you can change your mind. Settings and passwords stay as they are now."
            : ask?.what === "delete"
              ? `The backup of ${when(ask.backup.created_at)} is gone for good.`
              : "The app is off while its data is copied, usually for less than a minute. Large data takes longer."
        }
        confirmLabel={ask?.what === "restore" ? "Restore" : ask?.what === "delete" ? "Delete" : "Back up"}
        destructive={ask?.what !== "make"}
      />
    </Section>
  );
}
