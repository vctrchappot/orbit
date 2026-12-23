"use client";

import { useState } from "react";
import { Download } from "lucide-react";
import { Button, Card, CardBody, CardHeader, Field, Input } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "./app-provider";

export function BackupCard() {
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
    <Card>
      <CardHeader title="Backup" icon={<Download />} />
      <CardBody>
        <p className="text-xs text-muted-foreground">
          The server also keeps a daily copy. A download holds accounts and device credentials, so store it like a password.
          Restore on the server with <code className="font-mono">~/.local/share/orbit/restore.sh</code>.
        </p>
        <form onSubmit={download} className="mt-3 flex flex-col gap-2 sm:flex-row sm:items-end">
          <Field label="Your password" htmlFor="backup-password" className="sm:w-64">
            <Input
              id="backup-password"
              type="password"
              autoComplete="current-password"
              required
              value={password}
              onChange={(e) => setPassword(e.target.value)}
            />
          </Field>
          <Button type="submit" variant="outline" loading={busy}>
            Download backup
          </Button>
        </form>
        {error && <p className="mt-2 text-xs text-danger">{error}</p>}
      </CardBody>
    </Card>
  );
}
