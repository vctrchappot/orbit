"use client";

import React, { useCallback, useEffect, useState } from "react";
import { Plus } from "lucide-react";
import { formatRelativeTime, type APIToken } from "@compute-hub/api-client";
import { Button, Field, FormError, Input, Row, Section, Skeleton } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { CodeBlock } from "@/components/code-block";
import { ConfirmModal, Modal } from "@/components/modal";

const READ_SCOPES = ["read:devices", "read:audit", "read:workflows"];

const SCOPE_TEXT: Record<string, string> = {
  "read:devices": "See devices and their services",
  "read:audit": "See the activity log",
  "read:workflows": "See workflows and runs",
  "write:wake": "Wake devices",
  "write:actions": "Run device and service actions",
  "write:workflows": "Run and change workflows",
};

const scopeText = (s: string) => SCOPE_TEXT[s] ?? s;

function status(t: APIToken): { active: boolean; text: string } {
  if (t.revoked_at) return { active: false, text: "Revoked" };
  if (t.expires_at && Date.parse(t.expires_at) < Date.now()) return { active: false, text: "Expired" };
  const used = t.last_used_at ? `Used ${formatRelativeTime(t.last_used_at)}` : "Never used";
  return { active: true, text: t.expires_at ? `${used}, expires ${formatRelativeTime(t.expires_at)}` : used };
}

/** Tokens for the CLI, AI assistants over MCP, and own scripts. */
export function ApiTokens() {
  const { toast } = useApp();
  const [tokens, setTokens] = useState<APIToken[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [available, setAvailable] = useState(Object.keys(SCOPE_TEXT));
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState("");
  const [scopes, setScopes] = useState(READ_SCOPES);
  const [days, setDays] = useState("90");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [issued, setIssued] = useState("");
  const [revoking, setRevoking] = useState<APIToken | null>(null);

  const load = useCallback(async () => {
    try {
      const res = await api.listApiTokens();
      setTokens(res.tokens);
      if (res.available_scopes?.length) setAvailable(res.available_scopes);
      setFailed(false);
    } catch {
      setFailed(true);
    }
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  const open = () => {
    setName("");
    setScopes(READ_SCOPES);
    setDays("90");
    setPassword("");
    setError("");
    setIssued("");
    setCreating(true);
  };
  const close = () => {
    setCreating(false);
    setIssued("");
  };

  const create = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      setIssued((await api.createApiToken({ name: name.trim(), scopes, expires_in_days: Number(days), password })).token);
      await load();
    } catch (err) {
      setError(errorText(err, "Could not create the token"));
    } finally {
      setBusy(false);
    }
  };

  const revoke = async () => {
    if (!revoking) return;
    setBusy(true);
    try {
      await api.revokeApiToken(revoking.id);
      toast("Token revoked", "success");
      setRevoking(null);
      await load();
    } catch (err) {
      toast(errorText(err, "Could not revoke the token"), "error");
    } finally {
      setBusy(false);
    }
  };

  const mcpConfig =
    issued &&
    JSON.stringify(
      {
        mcpServers: {
          "compute-hub": {
            command: "/path/to/compute-hub-mcp",
            args: scopes.some((s) => s.startsWith("write:")) ? ["--allow-mutations"] : [],
            env: { COMPUTE_HUB_URL: window.location.origin, COMPUTE_HUB_MCP_TOKEN: issued },
          },
        },
      },
      null,
      2
    );

  return (
    <Section
      title="Tokens for programs"
      description="For AI assistants over MCP, the command line and your own scripts. A token can never open a terminal, add devices or manage tokens."
      action={
        <Button variant="secondary" onClick={open}>
          <Plus className="h-3.5 w-3.5" /> New token
        </Button>
      }
    >
      {failed ? (
        <p className="py-3 text-sm text-warning">The tokens could not be loaded. Reload the page to try again.</p>
      ) : tokens === null ? (
        <Skeleton className="mt-3 h-12" />
      ) : tokens.length === 0 ? (
        <p className="py-3 text-sm text-muted-foreground">None yet.</p>
      ) : (
        <ul>
          {tokens.map((t) => {
            const s = status(t);
            return (
              <li key={t.id}>
                <Row
                  title={t.name}
                  description={
                    <>
                      <span className="block">
                        {s.text}, <span className="font-mono text-xs">{t.token_prefix}…</span>
                      </span>
                      <span className="block">{t.scopes.map((x, i) => (i === 0 ? scopeText(x) : scopeText(x).replace(/^./, (c) => c.toLowerCase()))).join(", ")}</span>
                    </>
                  }
                  action={
                    s.active && (
                      <Button variant="danger-ghost" onClick={() => setRevoking(t)}>
                        Revoke<span className="sr-only"> {t.name}</span>
                      </Button>
                    )
                  }
                />
              </li>
            );
          })}
        </ul>
      )}

      <Modal
        open={creating}
        onClose={close}
        title={issued ? "Copy the token now" : "New token"}
        description={issued ? "It is shown only once. Keep it in a file that only you can read." : undefined}
        footer={
          issued ? (
            <Button onClick={close}>Done</Button>
          ) : (
            <>
              <Button variant="outline" onClick={close} disabled={busy}>
                Cancel
              </Button>
              <Button type="submit" form="api-token-form" loading={busy} disabled={scopes.length === 0}>
                Create token
              </Button>
            </>
          )
        }
      >
        {issued ? (
          <div className="space-y-4">
            <CodeBlock value={issued} title="Token" />
            <CodeBlock value={mcpConfig} title="Configuration for an MCP client" />
          </div>
        ) : (
          <form id="api-token-form" onSubmit={(e) => void create(e)} className="space-y-5">
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="Name" htmlFor="token-name">
                <Input id="token-name" data-autofocus required value={name} onChange={(e) => setName(e.target.value)} placeholder="Assistant on my MacBook" />
              </Field>
              <Field label="Valid for (days)" htmlFor="token-days">
                <Input id="token-days" type="number" required min={1} max={365} value={days} onChange={(e) => setDays(e.target.value)} />
              </Field>
            </div>
            <fieldset>
              <legend className="mb-1 text-xs font-medium text-foreground">It may</legend>
              {available.map((s) => (
                <label key={s} title={s} className="flex min-h-8 items-center gap-2.5 text-sm text-foreground max-sm:min-h-10">
                  <input type="checkbox" checked={scopes.includes(s)} onChange={() => setScopes((p) => (p.includes(s) ? p.filter((x) => x !== s) : [...p, s]))} />
                  {scopeText(s)}
                </label>
              ))}
            </fieldset>
            <Field label="Your Orbit password" htmlFor="token-password">
              <Input id="token-password" type="password" autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
            </Field>
            <FormError>{error}</FormError>
          </form>
        )}
      </Modal>

      <ConfirmModal
        open={revoking !== null}
        onClose={() => setRevoking(null)}
        onConfirm={() => void revoke()}
        busy={busy}
        title={`Revoke "${revoking?.name ?? ""}"?`}
        description="Programs that use it are locked out at once."
        confirmLabel="Revoke"
      />
    </Section>
  );
}
