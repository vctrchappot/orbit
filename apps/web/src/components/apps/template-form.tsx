"use client";

import React, { useState } from "react";
import type { Device, WorkloadTemplate } from "@compute-hub/api-client";
import { Button, Field, FormError, Input } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { Placement } from "@/components/apps/placement";
import { errorText } from "@/lib/use-automations";

/** An app that comes with Orbit: a few questions instead of all settings. */
export function TemplateForm({ device, template: t, onSaved, onDevice }: { device: Device; template: WorkloadTemplate; onDevice?: (id: string) => void; onSaved: (id: string) => void }) {
  const [name, setName] = useState(t.name);
  const [options, setOptions] = useState<Record<string, string>>(() => Object.fromEntries(t.options.map((o) => [o.key, o.default ?? ""])));
  const [accepted, setAccepted] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const filled = Object.fromEntries(Object.entries(options).filter(([, v]) => v.trim()));
      onSaved((await api.installWorkload(device.id, { template: t.id, name, options: filled, accept_license: accepted })).workload.id);
    } catch (err) {
      setError(errorText(err, "It could not be installed"));
      setBusy(false);
    }
  };
  return (
    <form onSubmit={save} className="max-w-xl space-y-5">
      <p className="text-sm text-muted-foreground">{t.description}</p>
      <Field label="Name" htmlFor="tpl-name">
        <Input id="tpl-name" required maxLength={60} value={name} onChange={(e) => setName(e.target.value)} />
      </Field>
      {t.options.map((o) => (
        <Field key={o.key} label={o.required ? o.label : `${o.label} (optional)`} htmlFor={`tpl-${o.key}`} hint={o.help}>
          <Input
            id={`tpl-${o.key}`}
            required={o.required}
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            inputMode={o.max ? "numeric" : undefined}
            value={options[o.key]}
            onChange={(e) => setOptions((p) => ({ ...p, [o.key]: e.target.value }))}
          />
        </Field>
      ))}
      {t.license && (
        <label className="flex cursor-pointer items-start gap-2.5 text-sm text-foreground">
          <input type="checkbox" required checked={accepted} onChange={(e) => setAccepted(e.target.checked)} className="mt-0.5" />
          <span>
            I accept the{" "}
            <a href={t.license.url} target="_blank" rel="noreferrer" className="underline underline-offset-4">
              {t.license.name}
            </a>
          </span>
        </label>
      )}
      {onDevice && <Placement device={device} demand={() => ({ template: t.id, memory_mb: Number(options.memory_mb) || undefined })} onChoose={onDevice} />}
      <FormError>{error}</FormError>
      <Button type="submit" loading={busy}>
        Install
      </Button>
    </form>
  );
}
