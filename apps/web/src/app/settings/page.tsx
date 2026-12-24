"use client";

import React, { useCallback, useEffect, useState } from "react";
import { Boxes, KeyRound, LogOut, Monitor, Moon, Palette, ShieldCheck, Sun, Trash2, UserRound } from "lucide-react";
import { ApiError, formatRelativeTime, type EnrollmentToken } from "@compute-hub/api-client";
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  DataRow,
  EmptyState,
  SectionHeader,
  SegmentedControl,
  Skeleton,
  cn,
  type Tone,
} from "@compute-hub/ui";
import { api } from "@/lib/api";
import { absoluteTime } from "@/lib/device";
import { useApp, type ThemePreference } from "@/components/app-provider";
import { EnrollDeviceModal } from "@/components/device-modals";
import { McpTokensCard } from "@/components/mcp-tokens-card";
import { UpdatesPanel } from "@/components/updates-panel";
import { BackupCard } from "@/components/backup-card";
import { ConfirmModal } from "@/components/modal";

type TokenState = "active" | "used" | "revoked" | "expired";

const TOKEN_TONE: Record<TokenState, Tone> = { active: "success", used: "info", revoked: "neutral", expired: "neutral" };

function tokenState(t: EnrollmentToken): TokenState {
  if (t.used_at) return "used";
  if (t.revoked_at) return "revoked";
  if (new Date(t.expires_at).getTime() < Date.now()) return "expired";
  return "active";
}

const ROLE_TEXT: Record<string, string> = {
  admin: "Full control, including enrollment, revocation and the device registry.",
  operator: "Can wake devices and run allowlisted actions.",
  viewer: "Read-only access to devices and activity.",
};

const POSTURE = [
  "Passwords hashed with Argon2id; no credentials are hardcoded.",
  "Sessions use HttpOnly, SameSite=Lax cookies; only SHA-256 hashes are stored.",
  "Origin-based CSRF checks on every state-changing request.",
  "No shell execution endpoint: actions are allowlisted on the server and on each agent.",
  "Agents run as your user (LaunchAgent, Scheduled Task, systemd --user) and never touch FileVault, BitLocker or the firewall.",
  "Power actions only run on devices whose agent was started with --allow-power-actions.",
];

const SECTIONS = [
  { id: "general", label: "General", adminOnly: false },
  { id: "updates", label: "Updates", adminOnly: true },
  { id: "enrollment", label: "Enrollment tokens", adminOnly: true },
  { id: "api", label: "API tokens", adminOnly: true },
  { id: "security", label: "Security", adminOnly: false },
  { id: "modules", label: "Modules", adminOnly: false },
] as const;
type SectionId = (typeof SECTIONS)[number]["id"];

export default function SettingsPage() {
  const { user, capabilities, themePreference, setThemePreference, toast, logout } = useApp();
  const [tokens, setTokens] = useState<EnrollmentToken[] | null>(null);
  const [enrollOpen, setEnrollOpen] = useState(false);
  const [revoking, setRevoking] = useState<EnrollmentToken | null>(null);
  const [busy, setBusy] = useState(false);

  const isAdmin = user?.role === "admin";
  const [section, setSection] = useState<SectionId>("general");
  const sections = SECTIONS.filter((x) => isAdmin || !x.adminOnly);

  useEffect(() => {
    const read = () => {
      const h = window.location.hash.slice(1);
      setSection(SECTIONS.find((x) => x.id === h)?.id ?? "general");
    };
    read();
    window.addEventListener("hashchange", read);
    return () => window.removeEventListener("hashchange", read);
  }, []);

  const active = sections.some((x) => x.id === section) ? section : "general";

  const loadTokens = useCallback(async () => {
    if (!isAdmin) return;
    try {
      const res = await api.listEnrollmentTokens();
      setTokens(res.tokens);
    } catch {
      setTokens([]);
    }
  }, [isAdmin]);

  useEffect(() => {
    loadTokens();
  }, [loadTokens]);

  const confirmRevoke = async () => {
    if (!revoking) return;
    setBusy(true);
    try {
      await api.revokeEnrollmentToken(revoking.id);
      toast("Enrollment token revoked", "success");
      setRevoking(null);
      await loadTokens();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Failed to revoke token", "error");
    } finally {
      setBusy(false);
    }
  };

  const initials = (user?.name || user?.email || "?")
    .split(/\s+/)
    .map((p) => p[0])
    .join("")
    .slice(0, 2)
    .toUpperCase();

  const activeTokens = tokens?.filter((t) => tokenState(t) === "active").length ?? 0;

  return (
    <div className="space-y-6">
      <SectionHeader title="Settings" description="Your account, appearance, enrollment tokens and what this control plane can do." />

      <div className="flex flex-col gap-6 md:flex-row md:items-start">
        <nav aria-label="Settings sections" className="flex shrink-0 gap-1 overflow-x-auto md:sticky md:top-20 md:w-44 md:flex-col">
          {sections.map((x) => (
            <a
              key={x.id}
              href={`#${x.id}`}
              aria-current={active === x.id ? "page" : undefined}
              className={cn(
                "flex h-8 shrink-0 items-center rounded-lg px-2.5 text-[13px] whitespace-nowrap transition-colors",
                active === x.id ? "bg-muted font-medium text-foreground" : "text-muted-foreground hover:text-foreground"
              )}
            >
              {x.label}
            </a>
          ))}
        </nav>

        <div className="min-w-0 flex-1 space-y-4">
          {active === "general" && (
            <>
      <div className="space-y-4">
        <Card>
          <CardHeader title="Account" icon={<UserRound />} />
          <CardBody>
            <div className="flex items-center gap-3 pb-3">
              <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-accent/12 text-sm font-semibold text-accent">
                {initials}
              </span>
              <div className="min-w-0">
                <p className="truncate text-sm font-medium text-foreground">{user?.name}</p>
                <p className="truncate text-xs text-muted-foreground">{user?.email}</p>
              </div>
              <Badge tone="accent" className="ml-auto capitalize">
                {user?.role}
              </Badge>
            </div>
            <p className="border-t border-border pt-3 text-xs text-muted-foreground">{ROLE_TEXT[user?.role ?? ""] ?? ""}</p>
            <div className="mt-3">
              <Button variant="outline" size="sm" onClick={logout}>
                <LogOut className="h-3.5 w-3.5" /> Sign out
              </Button>
            </div>
          </CardBody>
        </Card>

        <Card>
          <CardHeader title="Appearance" description="System follows your device's light or dark setting." icon={<Palette />} />
          <CardBody>
            <SegmentedControl<ThemePreference>
              label="Theme"
              size="md"
              value={themePreference}
              onChange={setThemePreference}
              options={[
                { value: "light", label: "Light", icon: <Sun className="h-3.5 w-3.5" /> },
                { value: "dark", label: "Dark", icon: <Moon className="h-3.5 w-3.5" /> },
                { value: "system", label: "System", icon: <Monitor className="h-3.5 w-3.5" /> },
              ]}
            />
            <dl className="-mb-2 mt-4 divide-y divide-border border-t border-border">
              <DataRow label="Control plane" mono>
                v{capabilities?.version ?? "—"}
              </DataRow>
              <DataRow label="Environment">{capabilities?.env ?? "—"}</DataRow>
            </dl>
          </CardBody>
        </Card>
      </div>

            </>
          )}

          {active === "enrollment" && (
        <Card>
          <CardHeader
            title="Enrollment tokens"
            description="Single-use and short-lived. Each one is exchanged once for a device-scoped agent token."
            icon={<KeyRound />}
            action={
              <Button size="sm" onClick={() => setEnrollOpen(true)}>
                <KeyRound className="h-3.5 w-3.5" /> New token
              </Button>
            }
          />
          <CardBody>
            {tokens === null ? (
              <div className="space-y-2">
                <Skeleton className="h-10" />
                <Skeleton className="h-10" />
              </div>
            ) : tokens.length === 0 ? (
              <EmptyState compact icon={<KeyRound />} title="No tokens issued" description="Create one to enroll your first device." />
            ) : (
              <>
                <p className="mb-1 text-[11px] text-subtle-foreground">
                  {activeTokens} active · {tokens.length} total
                </p>
                <ul className="divide-y divide-border">
                  {tokens.map((t) => {
                    const state = tokenState(t);
                    return (
                      <li key={t.id} className="flex items-center justify-between gap-3 py-2.5 text-xs">
                        <div className="min-w-0">
                          <p className="truncate font-medium text-foreground">{t.label}</p>
                          <p className="mt-0.5 text-[11px] text-muted-foreground">
                            <span className="font-mono">{t.token_prefix}…</span>
                            <span title={absoluteTime(t.created_at)}> · created {formatRelativeTime(t.created_at)}</span>
                            {state === "active" && <span title={absoluteTime(t.expires_at)}> · expires {formatRelativeTime(t.expires_at)}</span>}
                          </p>
                        </div>
                        <div className="flex shrink-0 items-center gap-1.5">
                          <Badge tone={TOKEN_TONE[state]} className="capitalize">
                            {state}
                          </Badge>
                          {state === "active" && (
                            <Button variant="danger-ghost" size="icon-sm" onClick={() => setRevoking(t)} aria-label={`Revoke ${t.label}`} title="Revoke">
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          )}
                        </div>
                      </li>
                    );
                  })}
                </ul>
              </>
            )}
          </CardBody>
        </Card>
          )}

          {active === "api" && <McpTokensCard />}

          {active === "updates" && (
            <div className="space-y-4">
              <UpdatesPanel />
              <BackupCard />
            </div>
          )}

          {active === "security" && (
        <Card>
          <CardHeader title="Security posture" icon={<ShieldCheck />} />
          <CardBody>
            <ul className="space-y-2 text-xs text-muted-foreground">
              {POSTURE.map((p) => (
                <li key={p} className="flex gap-2 leading-relaxed">
                  <ShieldCheck className="mt-0.5 h-3.5 w-3.5 shrink-0 text-success" />
                  <span>{p}</span>
                </li>
              ))}
            </ul>
          </CardBody>
        </Card>

          )}

          {active === "modules" && (
        <Card>
          <CardHeader title="Modules" description="What is live today and what is on the roadmap." icon={<Boxes />} />
          <CardBody>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              {(capabilities?.modules ?? []).map((m) => (
                <div key={m.id} className="rounded-lg border border-border p-3 text-xs">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-medium text-foreground">{m.name}</span>
                    <Badge tone={m.status === "active" ? "success" : "neutral"}>{m.status === "active" ? "Live" : m.target_phase}</Badge>
                  </div>
                  <p className="mt-1 text-[11px] leading-relaxed text-muted-foreground">{m.summary}</p>
                </div>
              ))}
            </div>
          </CardBody>
        </Card>
          )}
        </div>
      </div>

      <EnrollDeviceModal
        open={enrollOpen}
        onClose={() => {
          setEnrollOpen(false);
          loadTokens();
        }}
      />
      <ConfirmModal
        open={revoking !== null}
        onClose={() => setRevoking(null)}
        onConfirm={confirmRevoke}
        busy={busy}
        title="Revoke enrollment token?"
        description={
          <>
            <span className="font-medium text-foreground">{revoking?.label}</span> can no longer be used to enroll a device. Agents that already enrolled
            are not affected.
          </>
        }
        confirmLabel="Revoke token"
      />
    </div>
  );
}
