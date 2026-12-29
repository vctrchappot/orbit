"use client";

import React, { useState } from "react";
import { formatRelativeTime, type Device, type Workload, type WorkloadAccount, type WorkloadNewest } from "@compute-hub/api-client";
import { Button, Field, FormError, Input, Section } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { Modal } from "@/components/modal";
import { PasswordInput } from "@/components/secret-fields";

const short = (image?: string) => image?.split("@sha256:")[1]?.slice(0, 12) ?? "";

type Previous = NonNullable<Workload["previous"]>[number];

/** Looks for newer versions and installs them. The device goes back by itself when one does not run. */
export function Versions({ device, account, app }: { device: Device; account: WorkloadAccount; app: Workload }) {
  const { toast } = useApp();
  const [found, setFound] = useState<WorkloadNewest[] | null>(null);
  const [looking, setLooking] = useState(false);
  const [open, setOpen] = useState(false);
  const [back, setBack] = useState<Previous | null>(null);
  const [tags, setTags] = useState<Record<string, string>>({});
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const able = account.features.includes("updates");
  const running = app.wanted === "running";
  const last = app.last_update;

  const look = async () => {
    setLooking(true);
    try {
      setFound((await api.findWorkloadUpdate(device.id, app.id)).containers);
    } catch (err) {
      toast(errorText(err, "Orbit could not look for a newer version"), "error");
    } finally {
      setLooking(false);
    }
  };
  const start = () => {
    setTags(Object.fromEntries(app.containers.map((c) => [c.name, c.tag ?? ""])));
    setPassword("");
    setError("");
    setOpen(true);
  };
  const goBack = (p: Previous) => {
    setPassword("");
    setError("");
    setBack(p);
  };
  const close = () => {
    setOpen(false);
    setBack(null);
  };
  const install = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      if (back) {
        await api.returnToWorkloadVersion(device.id, app.id, password, back.id);
        close();
        setFound(null);
        return;
      }
      const other = app.template ? [] : app.containers.filter((c) => tags[c.name]?.trim() && tags[c.name].trim() !== c.tag).map((c) => [c.name, tags[c.name].trim()]);
      await api.updateWorkload(device.id, app.id, password, other.length > 0 ? Object.fromEntries(other) : undefined);
      setOpen(false);
      setFound(null);
    } catch (err) {
      setError(errorText(err, "The update could not be started"));
    } finally {
      setBusy(false);
      setPassword("");
    }
  };

  const available = found?.some((f) => f.available);
  return (
    <Section
      title="Version"
      action={
        able && !app.updating ? (
          <div className="flex items-center gap-2">
            <Button variant="ghost" loading={looking} onClick={() => void look()}>
              Look for updates
            </Button>
            {(!app.template || available) && (
              <Button variant="secondary" disabled={!running} title={running ? undefined : "Start the app first"} onClick={start}>
                {app.template ? "Update" : "Change version"}
              </Button>
            )}
          </div>
        ) : undefined
      }
    >
      <div className="space-y-3 pt-4 text-sm">
        {!able && <p className="max-w-prose text-muted-foreground">To update apps from here, update the Orbit agent on {device.name} first. The account for apps gets its new version there too.</p>}
        {app.updating && (
          <p role="status" className="max-w-prose text-foreground">
            A newer version is being installed. The old one runs until the new one is downloaded. If the new one does not run well, the old one comes back with its data.
          </p>
        )}
        {!app.updating && last && (
          <p className={last.ok ? "text-muted-foreground" : "max-w-prose text-warning"}>
            {last.ok ? `Last updated ${formatRelativeTime(last.at).toLowerCase()}.` : `The last update was undone ${formatRelativeTime(last.at).toLowerCase()}: ${last.message ?? "the new version did not run"}`}
          </p>
        )}
        <ul>
          {app.containers.map((c) => {
            const f = found?.find((x) => x.container === c.name);
            return (
              <li key={c.name} className="flex flex-wrap items-baseline justify-between gap-x-4 border-b border-border py-2.5">
                <span className="min-w-0 break-all text-foreground">
                  {app.containers.length > 1 && `${c.name}: `}
                  {c.tag || "Version not known"} <span className="font-mono text-xs text-muted-foreground">{short(c.image)}</span>
                </span>
                {f && (
                  <span className={f.error ? "text-warning" : f.available ? "font-medium text-foreground" : "text-muted-foreground"}>
                    {f.error ?? (f.available ? `Newer build available${f.download_mb ? `, ${f.download_mb} MB` : ""}` : "Up to date")}
                  </span>
                )}
              </li>
            );
          })}
        </ul>
        {able && !app.updating && (app.previous ?? []).length > 0 && (
          <div>
            <h3 className="font-medium text-foreground">Earlier versions</h3>
            <ul>
              {app.previous!.map((p) => (
                <li key={p.id} className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 border-b border-border py-2">
                  <span className="min-w-0 break-all text-foreground">
                    {app.containers
                      .filter((c) => p.images[c.name] && p.images[c.name].image !== c.image)
                      .map((c) => `${app.containers.length > 1 ? `${c.name}: ` : ""}${p.images[c.name].tag || short(p.images[c.name].image)}`)
                      .join(", ")}{" "}
                    <span className="text-muted-foreground">until {new Date(p.until).toLocaleDateString([], { dateStyle: "medium" })}</span>
                  </span>
                  <Button size="xs" variant="ghost" disabled={!running} title={running ? undefined : "Start the app first"} onClick={() => goBack(p)}>
                    Go back
                  </Button>
                </li>
              ))}
            </ul>
          </div>
        )}
        {!app.template && <p className="max-w-prose text-muted-foreground">Orbit looks for a newer build of the same version. To move to another version, enter it under Change version.</p>}
      </div>

      <Modal
        open={open || back !== null}
        onClose={close}
        title={back ? `Go back to an earlier version of ${app.name}?` : app.template ? `Update ${app.name}?` : `Which version of ${app.name}?`}
        description={
          back
            ? "The app is off for a moment while its data is copied and the earlier version starts. Its data stays as it is now, and some apps cannot read data of a newer version. If it does not run well, Orbit returns to the present version. To go back to old data too, restore a backup from before the update afterwards."
            : "The app is off for a moment while its data is copied and the new version starts. If it does not run well, Orbit goes back to the old version and the data from before."
        }
        className="sm:max-w-md"
        footer={
          <>
            <Button variant="outline" onClick={close} disabled={busy} className="w-full sm:w-auto">
              Cancel
            </Button>
            <Button type="submit" form="app-update" loading={busy} className="w-full sm:w-auto">
              {back ? "Go back" : "Install"}
            </Button>
          </>
        }
      >
        <form id="app-update" onSubmit={install} className="space-y-4">
          {!app.template && !back &&
            app.containers.map((c) => (
              <Field key={c.name} label={app.containers.length > 1 ? `Version of ${c.name}` : "Version"} htmlFor={`version-${c.name}`} hint={`${c.image.split("@")[0]}. The same version gets its newest build.`}>
                <Input
                  id={`version-${c.name}`}
                  autoCapitalize="none"
                  autoCorrect="off"
                  autoComplete="off"
                  spellCheck={false}
                  className="font-mono"
                  value={tags[c.name] ?? ""}
                  onChange={(e) => setTags((p) => ({ ...p, [c.name]: e.target.value }))}
                />
              </Field>
            ))}
          <Field label="Your Orbit password" htmlFor="update-password">
            <PasswordInput id="update-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
          <FormError>{error}</FormError>
        </form>
      </Modal>
    </Section>
  );
}
