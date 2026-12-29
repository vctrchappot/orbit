"use client";

import React, { useState } from "react";
import { Bookmark, Trash2 } from "lucide-react";
import type { OwnTemplate } from "@compute-hub/api-client";
import { Button, Field, FormError, Input } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { toTemplate, type AppDraft } from "@/lib/own-app";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { ConfirmModal, Modal } from "@/components/modal";

/** Apps that somebody saved to install them again. */
export function OwnTemplates({ list, onChoose, onChanged }: { list: OwnTemplate[]; onChoose: (t: OwnTemplate) => void; onChanged: () => void }) {
  const { toast } = useApp();
  const [remove, setRemove] = useState<OwnTemplate | null>(null);
  const [busy, setBusy] = useState(false);
  const erase = async () => {
    if (!remove) return;
    setBusy(true);
    try {
      await api.deleteOwnTemplate(remove.id);
      setRemove(null);
      onChanged();
    } catch (err) {
      toast(errorText(err, "The template could not be deleted"), "error");
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      <ul className="max-w-3xl border-t border-border">
        {list.map((t) => (
          <li key={t.id} className="flex items-center gap-3 border-b border-border py-3">
            <div className="min-w-0 flex-1">
              <p className="text-sm font-medium break-words text-foreground">{t.name}</p>
              <p className="text-sm break-words text-muted-foreground">
                {t.description || t.containers.map((c) => `${c.image.split("@")[0]}${c.tag ? `:${c.tag}` : ""}`).join(", ")}
              </p>
            </div>
            <Button size="xs" variant="secondary" aria-label={`Use ${t.name}`} onClick={() => onChoose(t)}>
              Use
            </Button>
            <Button size="icon-sm" variant="ghost" aria-label={`Delete ${t.name}`} title="Delete" onClick={() => setRemove(t)}>
              <Trash2 className="h-4 w-4" />
            </Button>
          </li>
        ))}
      </ul>
      <ConfirmModal
        open={remove !== null}
        onClose={() => setRemove(null)}
        onConfirm={() => void erase()}
        busy={busy}
        title={`Delete the template ${remove?.name ?? ""}?`}
        description="Apps that were installed from it stay as they are."
        confirmLabel="Delete"
      />
    </>
  );
}

/** Keeps what the form says as a template. */
export function SaveTemplate({ draft, disabled }: { draft: AppDraft; disabled?: boolean }) {
  const { toast } = useApp();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [left, setLeft] = useState<string[]>([]);

  const start = () => {
    setName(draft.name);
    setDescription("");
    setError("");
    try {
      setLeft([...new Set(toTemplate(draft).containers.flatMap((c) => (c.secrets ?? []).map((s) => s.env)))]);
    } catch (err) {
      setLeft([]);
      setError(err instanceof Error ? err.message : "The form is not complete yet");
    }
    setOpen(true);
  };
  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    e.stopPropagation(); // the form of the app is around this one
    setBusy(true);
    setError("");
    try {
      await api.saveOwnTemplate({ name: name.trim(), description: description.trim(), ...toTemplate(draft) });
      setOpen(false);
      toast(`${name.trim()} is saved. You find it under Add an app.`, "success");
    } catch (err) {
      setError(errorText(err, err instanceof Error ? err.message : "The template could not be saved"));
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      <Button variant="ghost" disabled={disabled} onClick={start}>
        <Bookmark className="h-3.5 w-3.5" /> Save as template
      </Button>
      <Modal
        open={open}
        onClose={() => setOpen(false)}
        title="Save as template"
        description="To install the same app again, on this or another device. Its settings are saved as they are in the form."
        className="sm:max-w-md"
        footer={
          <>
            <Button variant="outline" onClick={() => setOpen(false)} disabled={busy} className="w-full sm:w-auto">
              Cancel
            </Button>
            <Button type="submit" form="save-template" loading={busy} className="w-full sm:w-auto">
              Save
            </Button>
          </>
        }
      >
        <form id="save-template" onSubmit={save} className="space-y-4">
          <Field label="Name" htmlFor="template-name">
            <Input id="template-name" required maxLength={60} value={name} onChange={(e) => setName(e.target.value)} />
          </Field>
          <Field label="Description (optional)" htmlFor="template-description">
            <Input id="template-description" maxLength={300} value={description} onChange={(e) => setDescription(e.target.value)} />
          </Field>
          {left.length > 0 && <p className="text-sm break-words text-muted-foreground">Secrets are not saved. You enter them when installing: {left.join(", ")}.</p>}
          <FormError>{error}</FormError>
        </form>
      </Modal>
    </>
  );
}
