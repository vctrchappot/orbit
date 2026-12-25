"use client";

import React, { useState } from "react";
import { Download, Plus } from "lucide-react";
import { ApiError, type Device, type SSHKey } from "@compute-hub/api-client";
import { Badge, Button, EmptyState, Field, FormError, Input, Notice, Section, SegmentedControl, Select, Skeleton, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { configureCommand, platformFor } from "@/lib/agent-commands";
import { absoluteTime } from "@/lib/device";
import { TAILNET, ago, dateText, keyState, looksLikeNetwork, type KeyState } from "@/lib/security";
import { MIN_PASSPHRASE, createKey, isPrivateKey, keyFileName } from "@/lib/ssh-key";
import { errorText } from "@/lib/use-automations";
import { useSecurityData } from "@/lib/use-security";
import { useApp } from "@/components/app-provider";
import { CodeBlock } from "@/components/code-block";
import { ConfirmModal, Modal } from "@/components/modal";
import { PasswordInput, SecretInput } from "@/components/secret-fields";
import { DeviceChecks } from "./device-checks";

const DAY = 24 * 3600 * 1000;
const STATE: Record<KeyState, { label: string; tone: "neutral" | "success" | "warning" | "danger" }> = {
  active: { label: "Valid", tone: "success" },
  expiring: { label: "Ends soon", tone: "warning" },
  expired: { label: "Expired", tone: "neutral" },
  replaced: { label: "Replaced", tone: "neutral" },
  revoked: { label: "Revoked", tone: "neutral" },
};
const ON_DEVICE: Record<string, string> = { pending: "being added", active: "", removing: "being removed", removed: "removed" };

function mayHold(d: Device): string | null {
  return d.capabilities.ssh_keys ? null : "SSH keys are not allowed on this device yet";
}

function download(name: string, content: string) {
  const url = URL.createObjectURL(new Blob([content], { type: "application/octet-stream" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  window.setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

type Networks = "tailnet" | "any" | "other";

/** Splits the typed networks, or says which one is wrong. */
function networks(kind: Networks, typed: string): { from: string[]; error: string } {
  if (kind === "any") return { from: [], error: "" };
  if (kind === "tailnet") return { from: [TAILNET, "fd7a:115c:a1e0::/48"], error: "" };
  const from = typed.split(/[\s,]+/).filter(Boolean);
  const wrong = from.find((n) => !looksLikeNetwork(n));
  if (from.length === 0 || wrong) return { from, error: wrong ? `“${wrong}” is not a network such as 192.168.1.0/24.` : "Give at least one network." };
  return { from, error: "" };
}

function NetworkFields({ kind, typed, onKind, onTyped }: { kind: Networks; typed: string; onKind: (k: Networks) => void; onTyped: (v: string) => void }) {
  return (
    <>
      <Field label="Works from" htmlFor="key-from">
        <Select id="key-from" value={kind} onChange={(e) => onKind(e.target.value as Networks)}>
          <option value="tailnet">Your Tailscale network</option>
          <option value="other">Certain networks…</option>
          <option value="any">Everywhere</option>
        </Select>
      </Field>
      {kind === "other" && (
        <Field label="Networks" htmlFor="key-networks" hint="Separated by commas.">
          <Input id="key-networks" value={typed} onChange={(e) => onTyped(e.target.value)} placeholder="192.168.1.0/24" />
        </Field>
      )}
    </>
  );
}

/** Adds a key, or replaces `old`. The private half is made and kept in this browser. */
function KeyModal({ old, devices, onClose, onSaved }: { old?: SSHKey; devices: Device[]; onClose: () => void; onSaved: () => void }) {
  const [source, setSource] = useState<"new" | "own">("new");
  const [label, setLabel] = useState(old?.label ?? "");
  const [passphrase, setPassphrase] = useState("");
  const [repeat, setRepeat] = useState("");
  const [publicKey, setPublicKey] = useState("");
  const [days, setDays] = useState("365");
  const [kind, setKind] = useState<Networks>("tailnet");
  const [typed, setTyped] = useState("");
  const [ids, setIds] = useState<string[]>([]);
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [made, setMade] = useState<{ name: string; content: string } | null>(null);
  const windows = devices.some((d) => d.os === "windows" && (old ? old.devices?.some((x) => x.device_id === d.id) : ids.includes(d.id)));

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const net = networks(kind, typed);
    if (!old && net.error) return setError(net.error);
    if (source === "own" && isPrivateKey(publicKey)) return setError("This is a private key. Keep it to yourself and paste the public one, from the file that ends in .pub.");
    if (source === "new" && passphrase.length < MIN_PASSPHRASE) return setError(`The passphrase needs at least ${MIN_PASSPHRASE} characters.`);
    if (source === "new" && passphrase !== repeat) return setError("The two passphrases are not the same.");
    setError("");
    setBusy(true);
    // Lets the button show that it works before the key keeps the browser busy.
    await new Promise((r) => window.setTimeout(r, 50));
    try {
      const pair = source === "new" ? await createKey(label.trim() || "Orbit", passphrase) : null;
      const public_key = pair?.publicKey ?? publicKey.trim();
      const expires_at = days === "0" ? undefined : new Date(Date.now() + Number(days) * DAY).toISOString();
      if (old) await api.rotateSSHKey(old.id, { public_key, expires_at, password });
      else await api.createSSHKey({ label: label.trim(), public_key, expires_at, from: net.from, device_ids: ids, password });
      onSaved();
      if (!pair) return onClose();
      const file = { name: keyFileName(label), content: pair.privateKey };
      download(file.name, file.content);
      setMade(file);
      setPassphrase("");
      setRepeat("");
      setPassword("");
    } catch (err) {
      setError(err instanceof Error && !(err instanceof ApiError) ? err.message : errorText(err, "The key could not be saved"));
    } finally {
      setBusy(false);
    }
  };

  if (made) {
    return (
      <Modal
        open
        onClose={onClose}
        title="Your key is ready"
        description="The private key was made in this browser and downloaded, protected by your passphrase. Orbit does not have it and cannot give it to you again."
        footer={
          <>
            <Button variant="outline" onClick={() => download(made.name, made.content)} className="w-full sm:w-auto">
              <Download className="h-3.5 w-3.5" /> Download again
            </Button>
            <Button onClick={onClose} className="w-full sm:w-auto">
              Done
            </Button>
          </>
        }
      >
        <div className="space-y-3">
          <p className="text-sm text-muted-foreground">On your Mac or Linux computer, put it where SSH looks for keys:</p>
          <CodeBlock title="Terminal on your computer" value={`mkdir -p ~/.ssh && mv ~/Downloads/${made.name} ~/.ssh/ && chmod 600 ~/.ssh/${made.name}`} />
          <p className="text-sm text-muted-foreground">Then sign in with it:</p>
          <CodeBlock title="Terminal on your computer" value={`ssh -i ~/.ssh/${made.name} <account>@<device>`} />
          {old && <p className="text-sm text-muted-foreground">Each device drops the old key as soon as it has the new one.</p>}
        </div>
      </Modal>
    );
  }

  return (
    <Modal
      open
      onClose={onClose}
      title={old ? `Replace “${old.label}”` : "Add an SSH key"}
      description={
        old
          ? "Every device that has the key gets the new one first and drops the old one after that. Devices that are offline follow later."
          : "Orbit puts the public half on your devices. The private half stays with you."
      }
      footer={
        <>
          <Button variant="outline" onClick={onClose} className="w-full sm:w-auto">
            Cancel
          </Button>
          <Button type="submit" form="ssh-key-form" loading={busy} className="w-full sm:w-auto">
            {source === "new" ? "Create key" : old ? "Replace key" : "Add key"}
          </Button>
        </>
      }
    >
      <form id="ssh-key-form" onSubmit={submit} className="space-y-4">
        <SegmentedControl
          label="Which key"
          value={source}
          onChange={(v) => {
            setSource(v);
            setError("");
          }}
          options={[
            { value: "new", label: "Create a new one" },
            { value: "own", label: "Use one I have" },
          ]}
        />
        {!old && (
          <Field label="Name" htmlFor="key-label" hint="The computer it is for, for example.">
            <Input id="key-label" required maxLength={60} value={label} onChange={(e) => setLabel(e.target.value)} placeholder="MacBook" />
          </Field>
        )}
        {source === "new" ? (
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Passphrase" htmlFor="key-pass" hint="Protects the key file. Orbit never sees it.">
              <SecretInput id="key-pass" required value={passphrase} onChange={(e) => setPassphrase(e.target.value)} />
            </Field>
            <Field label="Repeat it" htmlFor="key-pass2">
              <SecretInput id="key-pass2" required value={repeat} onChange={(e) => setRepeat(e.target.value)} />
            </Field>
          </div>
        ) : (
          <Field label="Public key" htmlFor="key-public" hint="One line, from the file that ends in .pub.">
            <textarea
              id="key-public"
              rows={3}
              required
              spellCheck={false}
              autoCapitalize="none"
              value={publicKey}
              onChange={(e) => setPublicKey(e.target.value)}
              placeholder="ssh-ed25519 AAAA…"
              className="w-full rounded-lg border border-border bg-background p-2.5 font-mono text-xs text-foreground placeholder:text-subtle-foreground focus-visible:border-accent focus-visible:ring-2 focus-visible:ring-accent/25 focus-visible:outline-none max-sm:text-[16px]"
            />
          </Field>
        )}
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Valid for" htmlFor="key-days">
            <Select id="key-days" value={days} onChange={(e) => setDays(e.target.value)}>
              <option value="30">30 days</option>
              <option value="90">90 days</option>
              <option value="365">1 year</option>
              <option value="0">No end</option>
            </Select>
          </Field>
          {!old && <NetworkFields kind={kind} typed={typed} onKind={setKind} onTyped={setTyped} />}
        </div>
        {!old && <DeviceChecks legend="Devices it opens" devices={devices} value={ids} onChange={setIds} blocked={mayHold} />}
        {windows && (
          <Notice title="On Windows:">accounts with administrator rights ignore these keys by default. Windows reads theirs from a file only an administrator can change.</Notice>
        )}
        <Field label="Your Orbit password" htmlFor="key-password">
          <PasswordInput id="key-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
        </Field>
        <FormError>{error}</FormError>
      </form>
    </Modal>
  );
}

function EditKeyModal({ item: k, devices, onClose, onSaved }: { item: SSHKey; devices: Device[]; onClose: () => void; onSaved: () => void }) {
  const had = (k.devices ?? []).filter((d) => d.state === "active" || d.state === "pending").map((d) => d.device_id);
  const from = k.from ?? [];
  const [label, setLabel] = useState(k.label);
  const [ids, setIds] = useState(had);
  const [days, setDays] = useState("keep");
  const [kind, setKind] = useState<Networks>(from.length === 0 ? "any" : from.includes(TAILNET) && from.length <= 2 ? "tailnet" : "other");
  const [startKind] = useState(kind);
  const [typed, setTyped] = useState(kind === "other" ? from.join(", ") : "");
  const [startTyped] = useState(typed);
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [lockout, setLockout] = useState("");
  const [busy, setBusy] = useState(false);
  const netChanged = kind !== startKind || typed !== startTyped;
  const needsPassword = ids.some((id) => !had.includes(id)) || days !== "keep" || netChanged;

  const save = async (accept: boolean) => {
    const net = networks(kind, typed);
    if (netChanged && net.error) return setError(net.error);
    setBusy(true);
    setError("");
    try {
      await api.updateSSHKey(k.id, {
        label: label.trim(),
        device_ids: ids,
        ...(netChanged ? { from: net.from } : {}),
        ...(days === "keep" ? {} : { expires_at: days === "0" ? null : new Date(Date.now() + Number(days) * DAY).toISOString() }),
        ...(needsPassword ? { password } : {}),
        ...(accept ? { accept_lockout: true } : {}),
      });
      onSaved();
      onClose();
    } catch (err) {
      if (err instanceof ApiError && err.code === "last_key") setLockout(err.message);
      else setError(errorText(err, "The key could not be changed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      open
      onClose={onClose}
      title={`Change “${k.label}”`}
      footer={
        <>
          <Button variant="outline" onClick={onClose} className="w-full sm:w-auto">
            Cancel
          </Button>
          <Button type="submit" form="ssh-key-edit" variant={lockout ? "destructive" : "default"} loading={busy} className="w-full sm:w-auto">
            {lockout ? "Remove it anyway" : "Save"}
          </Button>
        </>
      }
    >
      <form
        id="ssh-key-edit"
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault();
          void save(lockout !== "");
        }}
      >
        <Field label="Name" htmlFor="key-label">
          <Input id="key-label" required maxLength={60} value={label} onChange={(e) => setLabel(e.target.value)} />
        </Field>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Valid until" htmlFor="key-days">
            <Select id="key-days" value={days} onChange={(e) => setDays(e.target.value)}>
              <option value="keep">{k.expires_at ? dateText(k.expires_at) : "No end"}</option>
              <option value="30">30 days from now</option>
              <option value="90">90 days from now</option>
              <option value="365">1 year from now</option>
              {k.expires_at && <option value="0">No end</option>}
            </Select>
          </Field>
          <NetworkFields kind={kind} typed={typed} onKind={setKind} onTyped={setTyped} />
        </div>
        <DeviceChecks
          legend="Devices it opens"
          devices={devices}
          value={ids}
          onChange={(v) => {
            setIds(v);
            setLockout("");
          }}
          blocked={mayHold}
        />
        {needsPassword && (
          <Field label="Your Orbit password" htmlFor="key-password">
            <PasswordInput id="key-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
        )}
        {lockout && <Notice tone="danger">{lockout}</Notice>}
        <FormError>{error}</FormError>
      </form>
    </Modal>
  );
}

function KeyRow({ item: k, isAdmin, onAsk }: { item: SSHKey; isAdmin: boolean; onAsk: (what: "edit" | "rotate" | "revoke" | "delete") => void }) {
  const { devices } = useApp();
  const state = keyState(k);
  const usable = state !== "revoked" && state !== "replaced";
  const places = (k.devices ?? []).filter((d) => d.state !== "removed");
  const from = k.from ?? [];
  const facts = [
    from.length === 0 ? "works from everywhere" : from.includes(TAILNET) && from.length <= 2 ? "only from Tailscale" : `only from ${from.join(", ")}`,
    usable && (k.expires_at ? `${state === "expired" ? "ended" : "valid until"} ${dateText(k.expires_at)}` : "no end date"),
    k.revoked_at && `revoked ${ago(k.revoked_at)}`,
  ].filter(Boolean);
  return (
    <li className="flex flex-col gap-3 border-b border-border py-4 sm:flex-row sm:items-start sm:justify-between">
      <div className="min-w-0 space-y-1">
        <p className={cn("flex flex-wrap items-center gap-2 text-sm font-medium", usable ? "text-foreground" : "text-muted-foreground")}>
          <span className="break-words">{k.label}</span>
          <Badge tone={STATE[state].tone}>{STATE[state].label}</Badge>
        </p>
        <p className="font-mono text-xs break-all text-muted-foreground">{k.fingerprint}</p>
        <p className="text-sm break-words text-muted-foreground" title={`Added ${absoluteTime(k.created_at)} by ${k.created_by}`}>
          {facts.join(", ").replace(/^./, (c) => c.toUpperCase())}.
        </p>
        <ul className="text-sm text-muted-foreground">
          {places.map((p) => {
            const d = devices.find((x) => x.id === p.device_id);
            const waits = p.state !== "active" && d?.status !== "online";
            return (
              <li key={p.device_id} className="break-words">
                <span className="text-foreground">{d?.name ?? "Deleted device"}</span>
                {ON_DEVICE[p.state] && `, ${ON_DEVICE[p.state]}${waits ? " once it is online" : ""}`}
                {p.message && <span className="text-danger">, {p.message}</span>}
              </li>
            );
          })}
          {places.length === 0 && <li>On no device.</li>}
        </ul>
      </div>
      {isAdmin && (
        <div className="flex shrink-0 flex-wrap gap-2">
          {usable && (
            <>
              <Button variant="secondary" onClick={() => onAsk("edit")}>
                Change<span className="sr-only"> {k.label}</span>
              </Button>
              <Button variant="secondary" onClick={() => onAsk("rotate")}>
                Replace<span className="sr-only"> {k.label}</span>
              </Button>
            </>
          )}
          {!k.revoked_at && (
            <Button variant="danger-ghost" onClick={() => onAsk("revoke")}>
              Revoke<span className="sr-only"> {k.label}</span>
            </Button>
          )}
          {!usable && places.length === 0 && (
            <Button variant="danger-ghost" onClick={() => onAsk("delete")}>
              Delete<span className="sr-only"> {k.label}</span>
            </Button>
          )}
        </div>
      )}
    </li>
  );
}

export function KeysPanel() {
  const { user, devices, toast } = useApp();
  const isAdmin = user?.role === "admin";
  const { data, error, load } = useSecurityData(
    () => api.listSSHKeys(),
    () => true
  );
  const [adding, setAdding] = useState(false);
  const [asking, setAsking] = useState<{ what: "edit" | "rotate" | "revoke" | "delete"; key: SSHKey } | null>(null);
  const [lockout, setLockout] = useState("");
  const [busy, setBusy] = useState(false);
  const [old, setOld] = useState(false);
  const real = devices.filter((d) => !d.is_demo && d.agent_enrolled);

  if (error && !data) return <p className="text-sm text-warning">{error}</p>;
  if (!data) return <Skeleton className="h-40" />;
  const live = data.keys.filter((k) => !["revoked", "replaced"].includes(keyState(k)) || (k.devices ?? []).some((d) => d.state !== "removed"));
  const gone = data.keys.filter((k) => !live.includes(k));
  const without = real.filter((d) => !d.capabilities.ssh_keys);

  const close = () => {
    setAsking(null);
    setLockout("");
  };
  const act = async () => {
    if (!asking) return;
    setBusy(true);
    try {
      if (asking.what === "revoke") {
        await api.revokeSSHKey(asking.key.id, lockout !== "");
        toast("Key revoked", "success");
      } else {
        await api.deleteSSHKey(asking.key.id);
        toast("Key deleted", "success");
      }
      close();
    } catch (err) {
      if (err instanceof ApiError && err.code === "last_key") setLockout(err.message);
      else toast(errorText(err, "That did not work"), "error");
    } finally {
      setBusy(false);
      void load();
    }
  };
  const add = isAdmin && (
    <Button onClick={() => setAdding(true)}>
      <Plus className="h-3.5 w-3.5" /> Add key
    </Button>
  );

  return (
    <>
      {live.length === 0 ? (
        <EmptyState title="No keys yet" description="A key replaces the password when you sign in over SSH. Orbit puts it on the devices you choose and takes it away again." action={add} />
      ) : (
        <Section title="SSH keys" description="Orbit only touches the keys it added itself." action={add}>
          <ul>
            {live.map((k) => (
              <KeyRow key={k.id} item={k} isAdmin={isAdmin} onAsk={(what) => setAsking({ what, key: k })} />
            ))}
          </ul>
        </Section>
      )}
      {gone.length > 0 && (
        <Section
          title="Former keys"
          description="They open nothing any more."
          action={
            <Button variant="ghost" onClick={() => setOld((v) => !v)}>
              {old ? "Hide" : `Show ${gone.length}`}
            </Button>
          }
        >
          {old && (
            <ul>
              {gone.map((k) => (
                <KeyRow key={k.id} item={k} isAdmin={isAdmin} onAsk={(what) => setAsking({ what, key: k })} />
              ))}
            </ul>
          )}
        </Section>
      )}
      {isAdmin && without.length > 0 && (
        <details className="text-sm text-muted-foreground">
          <summary className="cursor-pointer hover:text-foreground">Allow keys on {without.length === 1 ? without[0].name : `${without.length} more devices`}</summary>
          <div className="mt-3 max-w-2xl space-y-4">
            <p>Every device decides for itself whether Orbit may add keys. Run this once on it:</p>
            {without.map((d) => (
              <CodeBlock key={d.id} title={d.name} value={configureCommand(platformFor(d.os), { sshKeys: true })} />
            ))}
          </div>
        </details>
      )}

      {adding && <KeyModal devices={real} onClose={() => setAdding(false)} onSaved={() => void load()} />}
      {asking?.what === "rotate" && <KeyModal old={asking.key} devices={real} onClose={close} onSaved={() => void load()} />}
      {asking?.what === "edit" && <EditKeyModal item={asking.key} devices={real} onClose={close} onSaved={() => void load()} />}
      <ConfirmModal
        open={asking?.what === "revoke" || asking?.what === "delete"}
        onClose={close}
        onConfirm={() => void act()}
        busy={busy}
        title={asking?.what === "delete" ? `Delete “${asking.key.label}”?` : `Revoke “${asking?.key.label ?? ""}”?`}
        description={
          asking?.what === "delete"
            ? "It disappears from this list. The activity log keeps its history."
            : "It is removed from every device at once, and from those that are offline when they connect again. This cannot be undone."
        }
        confirmLabel={lockout ? "Revoke it anyway" : asking?.what === "delete" ? "Delete" : "Revoke"}
      >
        {lockout && <Notice tone="danger">{lockout}</Notice>}
      </ConfirmModal>
    </>
  );
}
