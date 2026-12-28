"use client";

import React, { useState } from "react";
import { useRouter } from "next/navigation";
import { formatRelativeTime, type KeptWorkload } from "@compute-hub/api-client";
import { Button, Field, FormError } from "@compute-hub/ui";
import { api } from "@/lib/api";
import type { DeviceApps } from "@/lib/use-apps";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { accountReady } from "@/components/apps/account-setup";
import { appHref } from "@/components/apps/app-ui";
import { ConfirmModal, Modal } from "@/components/modal";
import { PasswordInput } from "@/components/secret-fields";

/** Apps that were removed while their data stayed. */
export function KeptData({ entry: { device, account, kept } }: { entry: DeviceApps }) {
  const { may, toast } = useApp();
  const router = useRouter();
  const [ask, setAsk] = useState<{ what: "back" | "delete"; app: KeptWorkload } | null>(null);
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  if (!may("manage", device.id)) return null;

  const close = () => {
    setAsk(null);
    setPassword("");
    setError("");
  };
  const bringBack = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!ask) return;
    setBusy(true);
    setError("");
    try {
      const { workload } = await api.bringBackWorkload(device.id, ask.app.id, password);
      router.push(appHref(device.id, workload.id));
    } catch (err) {
      setError(errorText(err, "It could not be brought back"));
      setPassword("");
    } finally {
      setBusy(false);
    }
  };
  const erase = async () => {
    if (!ask) return;
    setBusy(true);
    try {
      await api.deleteKeptWorkload(device.id, ask.app.id);
      close();
    } catch (err) {
      toast(errorText(err, "The data could not be deleted"), "error");
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="pt-6">
      <h3 className="text-sm text-muted-foreground">Removed from {device.name}, data still there</h3>
      <ul>
        {kept.map((k) => (
          <li key={k.id} className="flex flex-wrap items-center gap-x-3 gap-y-2 border-b border-border py-3">
            <div className="min-w-0 flex-1 basis-40">
              <p className="text-sm font-medium break-words text-foreground">{k.name}</p>
              <p className="text-sm text-muted-foreground">Removed {formatRelativeTime(k.kept_at).toLowerCase()}</p>
            </div>
            <div className="flex shrink-0 items-center gap-1">
              <Button size="xs" variant="secondary" disabled={!accountReady(account)} aria-label={`Bring back ${k.name}`} onClick={() => setAsk({ what: "back", app: k })}>
                Bring back
              </Button>
              <Button size="xs" variant="danger-ghost" aria-label={`Delete the data of ${k.name}`} onClick={() => setAsk({ what: "delete", app: k })}>
                Delete data
              </Button>
            </div>
          </li>
        ))}
      </ul>
      <Modal
        open={ask?.what === "back"}
        onClose={close}
        title={`Bring back ${ask?.app.name ?? ""}?`}
        description="It is installed again as it was, with its data, passwords and backups. If another app uses one of its ports by now, it gets a new one."
        className="sm:max-w-md"
        footer={
          <>
            <Button variant="outline" onClick={close} disabled={busy} className="w-full sm:w-auto">
              Cancel
            </Button>
            <Button type="submit" form="app-back" loading={busy} className="w-full sm:w-auto">
              Bring back
            </Button>
          </>
        }
      >
        <form id="app-back" onSubmit={bringBack} className="space-y-4">
          <Field label="Your Orbit password" htmlFor="back-password">
            <PasswordInput id="back-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
          <FormError>{error}</FormError>
        </form>
      </Modal>
      <ConfirmModal
        open={ask?.what === "delete"}
        onClose={close}
        onConfirm={() => void erase()}
        busy={busy}
        title={`Delete the data of ${ask?.app.name ?? ""}?`}
        description="Its data, passwords and backups are gone for good. Nobody can bring them back."
        confirmLabel="Delete for good"
      />
    </div>
  );
}
