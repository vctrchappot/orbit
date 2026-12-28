"use client";

import React, { useCallback, useEffect, useState } from "react";
import type { Device, WorkloadRegistry } from "@compute-hub/api-client";
import { Button, Field, FormError, Input, Section } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { ConfirmModal, Modal } from "@/components/modal";
import { PasswordInput, SecretInput } from "@/components/secret-fields";

const plain = { autoCapitalize: "none", autoCorrect: "off", spellCheck: false, autoComplete: "off" } as const;
const EMPTY = { host: "", username: "", secret: "", password: "" };

/** Logins for images that are not public. Only the device has them. */
export function Registries({ device }: { device: Device }) {
  const { toast, lastEvent } = useApp();
  const [list, setList] = useState<WorkloadRegistry[] | null>(null);
  const [open, setOpen] = useState(false);
  const [form, setForm] = useState(EMPTY);
  const [remove, setRemove] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const load = useCallback(() => {
    api
      .listWorkloadRegistries(device.id)
      .then((r) => setList(r.registries))
      .catch(() => setList(null));
  }, [device.id]);
  useEffect(load, [load]);
  useEffect(() => {
    if (lastEvent?.type === "workloads.updated") load();
  }, [lastEvent, load]);

  const close = () => {
    setOpen(false);
    setForm(EMPTY);
    setError("");
  };
  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await api.saveWorkloadRegistry(device.id, form);
      toast(`${device.name} can now use ${form.host}`, "success");
      close();
      load();
    } catch (err) {
      setError(errorText(err, "The login could not be saved"));
    } finally {
      setBusy(false);
    }
  };
  const erase = async () => {
    setBusy(true);
    try {
      await api.deleteWorkloadRegistry(device.id, remove);
      setRemove("");
      load();
    } catch (err) {
      toast(errorText(err, "The login could not be deleted"), "error");
    } finally {
      setBusy(false);
    }
  };
  const field = (key: keyof typeof EMPTY) => ({ required: true, value: form[key], onChange: (e: React.ChangeEvent<HTMLInputElement>) => setForm((p) => ({ ...p, [key]: e.target.value })) });

  return (
    <Section
      title="Private registries"
      description={`Logins for images that are not public. Only ${device.name} keeps them, and every app there can be installed with them.`}
      action={
        <Button variant="secondary" onClick={() => setOpen(true)}>
          Add a login
        </Button>
      }
    >
      {list && list.length > 0 && (
        <ul>
          {list.map((r) => (
            <li key={r.host} className="flex items-center gap-3 border-b border-border py-3 text-sm">
              <span className="min-w-0 flex-1 break-words text-foreground">
                {r.host} <span className="text-muted-foreground">as {r.username}</span>
              </span>
              <Button size="xs" variant="danger-ghost" aria-label={`Delete the login for ${r.host}`} onClick={() => setRemove(r.host)}>
                Delete
              </Button>
            </li>
          ))}
        </ul>
      )}
      <Modal
        open={open}
        onClose={close}
        title="Login for a private registry"
        description={`${device.name} tries it at the registry before it keeps it. Use a token that can only read, if the registry has such tokens.`}
        className="sm:max-w-md"
        footer={
          <>
            <Button variant="outline" onClick={close} disabled={busy} className="w-full sm:w-auto">
              Cancel
            </Button>
            <Button type="submit" form="registry-login" loading={busy} className="w-full sm:w-auto">
              Save
            </Button>
          </>
        }
      >
        <form id="registry-login" onSubmit={save} className="space-y-4">
          <Field label="Registry" htmlFor="registry-host">
            <Input id="registry-host" {...plain} placeholder="ghcr.io" {...field("host")} />
          </Field>
          <Field label="User name" htmlFor="registry-user">
            <Input id="registry-user" {...plain} {...field("username")} />
          </Field>
          <Field label="Password or token" htmlFor="registry-secret">
            <SecretInput id="registry-secret" {...field("secret")} />
          </Field>
          <Field label="Your Orbit password" htmlFor="registry-password">
            <PasswordInput id="registry-password" {...field("password")} />
          </Field>
          <FormError>{error}</FormError>
        </form>
      </Modal>
      <ConfirmModal
        open={remove !== ""}
        onClose={() => setRemove("")}
        onConfirm={() => void erase()}
        busy={busy}
        title={`Delete the login for ${remove}?`}
        description="Installed apps keep running. New versions of their images cannot be downloaded any more."
        confirmLabel="Delete"
      />
    </Section>
  );
}
