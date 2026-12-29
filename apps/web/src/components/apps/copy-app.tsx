"use client";

import React, { useState } from "react";
import Link from "next/link";
import { formatBytes, type Device, type Workload, type WorkloadBackup } from "@compute-hub/api-client";
import { Button, Field, FormError, Input, Select } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { canRunApps } from "@/lib/use-apps";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { appHref } from "@/components/apps/app-ui";
import { Modal } from "@/components/modal";
import { PasswordInput } from "@/components/secret-fields";

/** Other devices that this person may put apps on. */
export function useCopyTargets(device: Device): Device[] {
  const { devices, may } = useApp();
  return devices.filter((d) => d.id !== device.id && canRunApps(d) && may("manage", d.id));
}

/** Where the last copy is, or how it ended. */
export function CopyState({ app }: { app: Workload }) {
  const c = app.copy;
  if (!c) return null;
  if (!c.done) {
    const share = c.total_bytes > 0 ? Math.floor((c.bytes / c.total_bytes) * 100) : 0;
    return (
      <p role="status" className="max-w-prose text-sm text-foreground">
        Copying to {c.device_name}: {share < 100 ? `${share} % of ${formatBytes(c.total_bytes)}` : `${c.device_name} is checking the data`}. The app is not affected.
      </p>
    );
  }
  if (c.error) {
    return (
      <p role="alert" className="max-w-prose text-sm break-words text-warning">
        The copy to {c.device_name} did not work: {c.error}
      </p>
    );
  }
  return (
    <p className="max-w-prose text-sm text-muted-foreground">
      Copied to {c.device_name}.{" "}
      {c.workload_id && (
        <Link href={appHref(c.device_id, c.workload_id)} className="underline underline-offset-4 hover:text-foreground">
          Open the copy
        </Link>
      )}
    </p>
  );
}

/** Installs the app on another device, with the data of one backup. */
export function CopyApp({ device, app, backup, when, onClose }: { device: Device; app: Workload; backup: WorkloadBackup | null; when: string; onClose: () => void }) {
  const targets = useCopyTargets(device);
  const [target, setTarget] = useState("");
  const [name, setName] = useState(app.name);
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const close = () => {
    setPassword("");
    setError("");
    onClose();
  };
  const start = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!backup) return;
    setBusy(true);
    setError("");
    try {
      await api.copyWorkload(device.id, app.id, backup.id, { device_id: target || targets[0].id, name: name.trim(), password });
      close();
    } catch (err) {
      setError(errorText(err, "The copy could not be started"));
    } finally {
      setBusy(false);
      setPassword("");
    }
  };
  return (
    <Modal
      open={backup !== null}
      onClose={close}
      title={`Copy ${app.name} to another device`}
      description={`It starts there with the same settings and secrets and the data of ${when}. ${app.name} on ${device.name} stays as it is.`}
      className="sm:max-w-md"
      footer={
        <>
          <Button variant="outline" onClick={close} disabled={busy} className="w-full sm:w-auto">
            Cancel
          </Button>
          <Button type="submit" form="copy-app" loading={busy} className="w-full sm:w-auto">
            Copy
          </Button>
        </>
      }
    >
      <form id="copy-app" onSubmit={start} className="space-y-4">
        <Field label="Device" htmlFor="copy-device">
          <Select id="copy-device" value={target || targets[0]?.id} onChange={(e) => setTarget(e.target.value)}>
            {targets.map((d) => (
              <option key={d.id} value={d.id}>
                {d.name}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="Name there" htmlFor="copy-name">
          <Input id="copy-name" required maxLength={60} value={name} onChange={(e) => setName(e.target.value)} />
        </Field>
        <p className="text-sm text-muted-foreground">
          To move the app without losing anything: stop it, make a backup, copy that one, and remove the app here once the copy works. The copy is private at first, and its address has the name of the other device.
        </p>
        <Field label="Your Orbit password" htmlFor="copy-password">
          <PasswordInput id="copy-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
        </Field>
        <FormError>{error}</FormError>
      </form>
    </Modal>
  );
}
