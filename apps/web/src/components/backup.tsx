"use client";

import { useState } from "react";
import { Button, Field, FormError, Section } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "./app-provider";
import { PasswordInput } from "./secret-fields";

export function Backup() {
  const { user, toast } = useApp();
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  if (user?.role !== "admin") return null;

  const download = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const url = URL.createObjectURL(await api.downloadBackup(password));
      const link = document.createElement("a");
      link.href = url;
      link.download = `orbit-${new Date().toISOString().slice(0, 10)}.db`;
      link.click();
      // Safari needs the URL a moment longer than the click.
      window.setTimeout(() => URL.revokeObjectURL(url), 30_000);
      setPassword("");
      toast("Backup downloaded", "success");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Backup failed");
    } finally {
      setBusy(false);
    }
  };

  return (
    <Section
      title="Backup"
      description={
        <>
          The server keeps a daily copy of its own. A download holds accounts and device credentials, so store it like a password. Restore it on the server with{" "}
          <code className="font-mono text-xs text-foreground">~/.local/share/orbit/restore.sh</code>.
        </>
      }
    >
      <form onSubmit={download} className="flex flex-col gap-2 py-4 sm:flex-row sm:items-end">
        <Field label="Your password" htmlFor="backup-password" className="sm:w-64">
          <PasswordInput id="backup-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
        </Field>
        <Button type="submit" variant="secondary" loading={busy}>
          Download backup
        </Button>
      </form>
      <FormError>{error}</FormError>
    </Section>
  );
}
