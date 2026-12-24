"use client";

import React, { useCallback, useEffect, useState } from "react";
import { Bot, Check, Copy, Plus, Trash2 } from "lucide-react";
import { ApiError, formatRelativeTime, type APIToken } from "@compute-hub/api-client";
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  EmptyState,
  Input,
  Label,
  Skeleton,
} from "@compute-hub/ui";
import { api } from "@/lib/api";
import { absoluteTime } from "@/lib/device";
import { useApp } from "@/components/app-provider";
import { ConfirmModal, Modal } from "@/components/modal";

const DEFAULT_READ_SCOPES = ["read:devices", "read:audit", "read:workflows"];

export function McpTokensCard() {
  const { toast } = useApp();
  const [tokens, setTokens] = useState<APIToken[] | null>(null);
  const [availableScopes, setAvailableScopes] = useState<string[]>([
    ...DEFAULT_READ_SCOPES,
    "write:wake",
    "write:actions",
    "write:workflows",
  ]);
  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("MacBook MCP Client");
  const [scopes, setScopes] = useState<string[]>(DEFAULT_READ_SCOPES);
  const [expiresDays, setExpiresDays] = useState(90);
  const [busy, setBusy] = useState(false);
  const [errMsg, setErrMsg] = useState("");
  const [issuedRaw, setIssuedRaw] = useState<string | null>(null);
  const [copied, setCopied] = useState<string | null>(null);
  const [revoking, setRevoking] = useState<APIToken | null>(null);

  const load = useCallback(async () => {
    try {
      const res = await api.listApiTokens();
      setTokens(res.tokens);
      if (res.available_scopes?.length) {
        setAvailableScopes(res.available_scopes);
      }
    } catch {
      setTokens([]);
    }
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  const toggleScope = (sc: string) => {
    setScopes((prev) => (prev.includes(sc) ? prev.filter((x) => x !== sc) : [...prev, sc]));
  };

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setErrMsg("");
    try {
      const res = await api.createApiToken({
        name: name.trim(),
        scopes,
        expires_in_days: expiresDays > 0 ? expiresDays : undefined,
      });
      setIssuedRaw(res.token);
      toast("Scoped MCP API token created", "success");
      await load();
    } catch (err) {
      setErrMsg(err instanceof ApiError ? err.message : "Failed to create token");
    } finally {
      setBusy(false);
    }
  };

  const handleRevoke = async () => {
    if (!revoking) return;
    setBusy(true);
    try {
      await api.revokeApiToken(revoking.id);
      toast("API token revoked", "success");
      setRevoking(null);
      await load();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Failed to revoke token", "error");
    } finally {
      setBusy(false);
    }
  };

  const copy = async (id: string, text: string) => {
    await navigator.clipboard.writeText(text);
    setCopied(id);
    window.setTimeout(() => setCopied(null), 1600);
  };

  const serverOrigin = typeof window !== "undefined" ? window.location.origin : "http://127.0.0.1:8080";
  const hasWriteScope = scopes.some((s) => s.startsWith("write:"));
  const mcpSnippet = issuedRaw
    ? JSON.stringify(
        {
          mcpServers: {
            "compute-hub": {
              command: "/path/to/compute-hub-mcp",
              args: hasWriteScope ? ["--allow-mutations"] : [],
              env: {
                COMPUTE_HUB_URL: serverOrigin,
                COMPUTE_HUB_MCP_TOKEN: issuedRaw,
              },
            },
          },
        },
        null,
        2
      )
    : "";

  const resetModal = () => {
    setCreateOpen(false);
    setIssuedRaw(null);
    setErrMsg("");
    setScopes(DEFAULT_READ_SCOPES);
  };

  return (
    <>
      <Card>
        <CardHeader
          title="MCP & API tokens"
          description="Scoped, revocable bearer tokens for services/mcp. Read-only by default; all calls are logged with actor_type=mcp."
          icon={<Bot />}
          action={
            <Button size="sm" onClick={() => setCreateOpen(true)}>
              <Plus className="h-3.5 w-3.5" /> New MCP token
            </Button>
          }
        />
        <CardBody>
          {tokens === null ? (
            <div className="space-y-2">
              <Skeleton className="h-10" />
            </div>
          ) : tokens.length === 0 ? (
            <EmptyState
              compact
              icon={<Bot />}
              title="No MCP tokens issued"
              description="Create a read-only or scoped token to connect an AI assistant via services/mcp."
            />
          ) : (
            <ul className="divide-y divide-border">
              {tokens.map((t) => {
                const revoked = Boolean(t.revoked_at);
                const expired = Boolean(t.expires_at && new Date(t.expires_at).getTime() < Date.now());
                const active = !revoked && !expired;
                return (
                  <li key={t.id} className="flex flex-col gap-2 py-2.5 text-xs sm:flex-row sm:items-center sm:justify-between">
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="truncate font-medium text-foreground">{t.name}</span>
                        <Badge tone="neutral" className="capitalize">
                          {t.role}
                        </Badge>
                      </div>
                      <p className="mt-0.5 text-[11px] text-muted-foreground">
                        <span className="font-mono">{t.token_prefix}…</span>
                        <span> · {t.scopes.join(", ")}</span>
                        {t.last_used_at && (
                          <span title={absoluteTime(t.last_used_at)}> · used {formatRelativeTime(t.last_used_at)}</span>
                        )}
                      </p>
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5 self-end sm:self-center">
                      <Badge tone={active ? "success" : "neutral"}>
                        {revoked ? "Revoked" : expired ? "Expired" : "Active"}
                      </Badge>
                      {active && (
                        <Button
                          variant="danger-ghost"
                          size="icon-sm"
                          onClick={() => setRevoking(t)}
                          aria-label={`Revoke ${t.name}`}
                          title="Revoke"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      )}
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </CardBody>
      </Card>

      <Modal
        open={createOpen}
        onClose={resetModal}
        title="Create Scoped MCP / API Token"
        description="API tokens can only call endpoints matching their scopes and can never manage users, enrollment, SSH, or other tokens."
      >
        {!issuedRaw ? (
          <form onSubmit={handleCreate} className="space-y-4">
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label htmlFor="mcp-name">Token Name</Label>
                <Input
                  id="mcp-name"
                  required
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="MacBook MCP Client"
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="mcp-exp">Expires In (days)</Label>
                <Input
                  id="mcp-exp"
                  type="number"
                  min={1}
                  max={365}
                  value={expiresDays}
                  onChange={(e) => setExpiresDays(Number(e.target.value) || 90)}
                />
              </div>
            </div>

            <div className="space-y-2">
              <Label>Allowed Scopes</Label>
              <div className="grid grid-cols-2 gap-2">
                {availableScopes.map((sc) => (
                  <label
                    key={sc}
                    className="flex items-center gap-2 rounded-lg border border-border bg-muted/30 px-2.5 py-2 text-xs text-foreground"
                  >
                    <input
                      type="checkbox"
                      checked={scopes.includes(sc)}
                      onChange={() => toggleScope(sc)}
                      className="rounded border-border"
                    />
                    <span className="font-mono text-[11px]">{sc}</span>
                  </label>
                ))}
              </div>
            </div>

            {errMsg && (
              <p className="rounded-lg border border-danger/25 bg-danger/10 px-3 py-2 text-xs text-danger">
                {errMsg}
              </p>
            )}

            <div className="flex justify-end gap-2">
              <Button variant="outline" onClick={resetModal}>
                Cancel
              </Button>
              <Button type="submit" disabled={scopes.length === 0 || busy} loading={busy}>
                Create Token
              </Button>
            </div>
          </form>
        ) : (
          <div className="space-y-4">
            <div className="rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-xs text-warning-foreground">
              Shown <strong>once</strong>. Save it to a <code>0600</code> file or your local MCP client config.
            </div>
            <div className="space-y-1.5">
              <Label>Scoped Token</Label>
              <div className="flex gap-2">
                <code className="flex-1 overflow-x-auto rounded-lg border border-border bg-muted px-3 py-2 font-mono text-xs">
                  {issuedRaw}
                </code>
                <Button variant="outline" size="icon" onClick={() => copy("tok", issuedRaw)} aria-label="Copy token">
                  {copied === "tok" ? <Check className="h-4 w-4 text-success" /> : <Copy className="h-4 w-4" />}
                </Button>
              </div>
            </div>
            <div className="space-y-1.5">
              <Label>MCP Client Config Snippet</Label>
              <pre className="max-h-48 overflow-auto rounded-lg border border-border bg-muted p-3 font-mono text-[11px] text-foreground">
                {mcpSnippet}
              </pre>
            </div>
            <div className="flex justify-end gap-2">
              <Button variant="outline" onClick={() => copy("cfg", mcpSnippet)}>
                {copied === "cfg" ? <Check className="h-3.5 w-3.5 text-success" /> : <Copy className="h-3.5 w-3.5" />}
                Copy JSON Config
              </Button>
              <Button onClick={resetModal}>Done</Button>
            </div>
          </div>
        )}
      </Modal>

      <ConfirmModal
        open={revoking !== null}
        onClose={() => setRevoking(null)}
        onConfirm={handleRevoke}
        title="Revoke MCP / API Token"
        description={`Immediately revoke "${revoking?.name ?? ""}"? Any MCP client using it will receive 401 Unauthorized.`}
        confirmLabel="Revoke Token"
        busy={busy}
      />
    </>
  );
}
