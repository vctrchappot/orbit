"use client";

import React, { useCallback, useEffect, useState } from "react";
import { Plus } from "lucide-react";
import { formatRelativeTime, type EnrollmentToken } from "@compute-hub/api-client";
import { Button, Row, Section, Skeleton } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { EnrollDeviceModal } from "@/components/device-modals";
import { ConfirmModal } from "@/components/modal";

const SHOWN = 5;

function state(t: EnrollmentToken): { open: boolean; text: string } {
  if (t.used_at) return { open: false, text: `Used ${formatRelativeTime(t.used_at)}` };
  if (t.revoked_at) return { open: false, text: "Revoked" };
  if (Date.parse(t.expires_at) < Date.now()) return { open: false, text: "Expired" };
  return { open: true, text: `Waiting for a device, expires ${formatRelativeTime(t.expires_at)}` };
}

/** One-time tokens that let a new device in. */
export function EnrollmentTokens() {
  const { toast } = useApp();
  const [tokens, setTokens] = useState<EnrollmentToken[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [all, setAll] = useState(false);
  const [adding, setAdding] = useState(false);
  const [revoking, setRevoking] = useState<EnrollmentToken | null>(null);
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      setTokens((await api.listEnrollmentTokens()).tokens);
      setFailed(false);
    } catch {
      setFailed(true);
    }
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  const revoke = async () => {
    if (!revoking) return;
    setBusy(true);
    try {
      await api.revokeEnrollmentToken(revoking.id);
      toast("Token revoked", "success");
      setRevoking(null);
      await load();
    } catch (err) {
      toast(errorText(err, "Could not revoke the token"), "error");
    } finally {
      setBusy(false);
    }
  };

  const list = tokens ? [...tokens].sort((a, b) => Number(state(b).open) - Number(state(a).open)) : [];
  return (
    <Section
      title="Tokens for new devices"
      description="Each one lets a single device in and expires after a short time."
      action={
        <Button variant="secondary" onClick={() => setAdding(true)}>
          <Plus className="h-3.5 w-3.5" /> Add device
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
        <>
          <ul>
            {(all ? list : list.slice(0, SHOWN)).map((t) => {
              const s = state(t);
              return (
                <li key={t.id}>
                  <Row
                    title={t.label}
                    description={
                      <>
                        {s.text}, <span className="font-mono text-xs">{t.token_prefix}…</span>
                      </>
                    }
                    action={
                      s.open && (
                        <Button variant="danger-ghost" onClick={() => setRevoking(t)}>
                          Revoke<span className="sr-only"> {t.label}</span>
                        </Button>
                      )
                    }
                  />
                </li>
              );
            })}
          </ul>
          {list.length > SHOWN && (
            <Button variant="ghost" className="mt-2 -ml-3" onClick={() => setAll((v) => !v)}>
              {all ? "Show fewer" : `Show all ${list.length}`}
            </Button>
          )}
        </>
      )}
      <EnrollDeviceModal
        open={adding}
        onClose={() => {
          setAdding(false);
          void load();
        }}
      />
      <ConfirmModal
        open={revoking !== null}
        onClose={() => setRevoking(null)}
        onConfirm={() => void revoke()}
        busy={busy}
        title={`Revoke "${revoking?.label ?? ""}"?`}
        description="No device can be added with this token any more. Devices that are already in stay connected."
        confirmLabel="Revoke"
      />
    </Section>
  );
}
