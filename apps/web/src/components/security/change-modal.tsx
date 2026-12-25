"use client";

import React, { useEffect, useState } from "react";
import type { Device, HelperBackup, SecurityChange, SecurityChangeSettings, SecurityPlan } from "@compute-hub/api-client";
import { Button, Field, FormError, Notice, Skeleton } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { helperCommand, platformFor } from "@/lib/agent-commands";
import { absoluteTime } from "@/lib/device";
import { isEmptyChange } from "@/lib/security";
import { errorText } from "@/lib/use-automations";
import { CodeBlock } from "@/components/code-block";
import { Modal } from "@/components/modal";
import { PasswordInput } from "@/components/secret-fields";
import { Steps } from "./change-card";

export const NO_HELPER = "This server has no helper program to offer. It comes with the releases of Orbit, so install the next update first.";

/** Shows exactly what would change, before anything does, and starts it after the password. */
export function ChangeModal({
  device,
  change,
  backup,
  helperAvailable,
  onClose,
  onStarted,
}: {
  device: Device;
  change?: SecurityChangeSettings;
  backup?: HelperBackup;
  helperAvailable: boolean;
  onClose: () => void;
  onStarted: (change: SecurityChange) => void;
}) {
  const [plan, setPlan] = useState<SecurityPlan | null>(null);
  const [loadError, setLoadError] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!change || isEmptyChange(change)) return;
    let alive = true;
    api
      .planSecurityChange(device.id, change)
      .then((p) => alive && setPlan(p))
      .catch((err) => alive && setLoadError(errorText(err, "The change could not be prepared")));
    return () => {
      alive = false;
    };
    // The change is fixed while the dialog is open.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [device.id]);

  const platform = platformFor(device.os);
  const mode = backup ? "helper" : plan?.mode.mode;
  const offline = mode === "helper" && device.status !== "online";
  const same = Boolean(plan && plan.steps.length === 0 && !plan.refusal);
  const ready = (backup || (plan && !plan.refusal && !same && mode !== "none")) && !offline;

  const start = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const res = await api.startSecurityChange(device.id, backup ? { backup_id: backup.id, password } : { change, password });
      onStarted(res.change);
    } catch (err) {
      setError(errorText(err, "The change could not be started"));
      setBusy(false);
    }
  };

  return (
    <Modal
      open
      onClose={onClose}
      title={backup ? `Go back on ${device.name}?` : `Change ${device.name}`}
      description={backup ? `The settings from ${absoluteTime(backup.created_at)} replace the present ones.` : "Nothing has changed yet. This is what would happen."}
      footer={
        <>
          <Button variant="outline" onClick={onClose} className="w-full sm:w-auto">
            {ready ? "Cancel" : "Close"}
          </Button>
          {ready && (
            <Button type="submit" form="security-change" loading={busy} disabled={!password} className="w-full sm:w-auto">
              {mode === "manual" ? "Prepare" : "Apply"}
            </Button>
          )}
        </>
      }
    >
      <form id="security-change" onSubmit={start} className="space-y-4">
        {loadError && <FormError>{loadError}</FormError>}
        {!backup && !plan && !loadError && (
          <div role="status" aria-label="Preparing" className="space-y-2">
            <Skeleton className="h-9" />
            <Skeleton className="h-9" />
          </div>
        )}
        {same && <p className="text-sm text-foreground">The device is already set up this way.</p>}
        {plan && plan.steps.length > 0 && <Steps steps={plan.steps} />}
        {plan?.warnings.map((w) => (
          <Notice key={w}>{w}</Notice>
        ))}
        {plan?.refusal && (
          <Notice tone="danger" title="The device refuses this.">
            {plan.refusal.message}
          </Notice>
        )}
        {offline && !same && <Notice title="The device is offline.">Wake it, then try again.</Notice>}

        {plan && !same && !plan.refusal && mode === "none" && (
          <div className="space-y-3">
            <Notice title="Orbit cannot change this here.">{plan.mode.reason}</Notice>
            <p className="text-sm text-muted-foreground">
              You can change it in the settings of the device. {helperAvailable ? "Or install the helper there:" : NO_HELPER}
            </p>
            {helperAvailable && <CodeBlock value={helperCommand(platform, "setup")} title={platform === "windows" ? "PowerShell on the device" : "Terminal on the device"} />}
          </div>
        )}

        {ready && (
          <>
            {mode === "manual" ? (
              <p className="text-sm text-muted-foreground">
                {plan?.mode.reason} Orbit prepares the change, and you apply it with one command on the device. It tests the connection and undoes the change unless you
                confirm it there.
              </p>
            ) : (
              <p className="text-sm text-muted-foreground">
                Orbit first tests that you can still get in, saves the present settings and applies the change. Then you have five minutes to confirm it. Otherwise the
                device undoes it by itself.
              </p>
            )}
            <Field label="Your Orbit password" htmlFor="security-password">
              <PasswordInput id="security-password" data-autofocus value={password} onChange={(e) => setPassword(e.target.value)} required />
            </Field>
            <FormError>{error}</FormError>
          </>
        )}
      </form>
    </Modal>
  );
}
