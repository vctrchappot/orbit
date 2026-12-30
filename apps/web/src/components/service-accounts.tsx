"use client";

import React, { useCallback, useEffect, useState } from "react";
import { Plus } from "lucide-react";
import { formatRelativeTime, type ServiceAccount, type ServiceBlueprint, type ServiceCredential, type ServiceQuota, type ServiceSettings } from "@compute-hub/api-client";
import { Badge, Button, Field, FormError, Input, Row, Section, Skeleton } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { QUOTA_FIELDS, SCOPE_TEXT, containerFacts, plainAddress, sortBlueprints, splitList } from "@/lib/service-accounts";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { CodeBlock } from "@/components/code-block";
import { ConfirmModal, Modal } from "@/components/modal";
import { PasswordInput } from "@/components/secret-fields";

const START_QUOTA: ServiceQuota = { workloads: 5, memory_mb: 4096, cpus: 4, pids: 2048, ports: 20, data_mb: 20480, backups: 5 };

/** A form in a dialog that ends with the password of the administrator. */
function PasswordForm({ title, description, submit, onClose, onSave, children, needsPassword = true }: {
  title: string;
  description?: React.ReactNode;
  submit: string;
  onClose: () => void;
  onSave: (password: string) => Promise<void>;
  children?: React.ReactNode;
  needsPassword?: boolean;
}) {
  const id = React.useId();
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await onSave(password);
    } catch (err) {
      setError(errorText(err, "That did not work"));
      setBusy(false);
    }
  };
  return (
    <Modal
      open
      onClose={onClose}
      title={title}
      description={description}
      footer={
        <>
          <Button variant="outline" onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <Button type="submit" form={id} loading={busy}>
            {submit}
          </Button>
        </>
      }
    >
      <form id={id} onSubmit={(e) => void save(e)} className="space-y-5">
        {children}
        {needsPassword && (
          <Field label="Your Orbit password" htmlFor={`${id}-password`}>
            <PasswordInput id={`${id}-password`} required value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
        )}
        <FormError>{error}</FormError>
      </form>
    </Modal>
  );
}

function Choices({ legend, options, value, onChange }: { legend: string; options: { value: string; label: string }[]; value: string[]; onChange: (v: string[]) => void }) {
  return (
    <fieldset>
      <legend className="mb-1 text-xs font-medium text-foreground">{legend}</legend>
      {options.map((o) => (
        <label key={o.value} title={o.value} className="flex min-h-8 items-center gap-2.5 text-sm text-foreground max-sm:min-h-10">
          <input type="checkbox" checked={value.includes(o.value)} onChange={() => onChange(value.includes(o.value) ? value.filter((x) => x !== o.value) : [...value, o.value])} />
          {o.label}
        </label>
      ))}
    </fieldset>
  );
}

function AccountForm({ account, scopes: available, onClose, onSaved }: { account?: ServiceAccount; scopes: string[]; onClose: () => void; onSaved: () => void }) {
  const { devices } = useApp();
  const [name, setName] = useState(account?.name ?? "");
  const [networks, setNetworks] = useState(account?.networks.map(plainAddress).join(", ") ?? "");
  const [scopes, setScopes] = useState(account?.scopes ?? available);
  const [chosen, setChosen] = useState(account?.devices ?? []);
  const [quota, setQuota] = useState(() => Object.fromEntries(QUOTA_FIELDS.map((f) => [f.key, String((account?.quota ?? START_QUOTA)[f.key])])) as Record<keyof ServiceQuota, string>);
  const ready = devices.filter((d) => d.capabilities?.workloads || chosen.includes(d.id));
  return (
    <PasswordForm
      title={account ? `Change ${account.name}` : "New service account"}
      description="You vouch for this account: it can never do more than you may, and it stops working when you are no longer an administrator."
      submit={account ? "Save" : "Create account"}
      onClose={onClose}
      onSave={async (password) => {
        await api.saveServiceAccount(
          { name: name.trim(), networks: splitList(networks), scopes, devices: chosen, quota: Object.fromEntries(QUOTA_FIELDS.map((f) => [f.key, Number(quota[f.key])])) as unknown as ServiceQuota, password },
          account?.id
        );
        onSaved();
      }}
    >
      <Field label="Name" htmlFor="service-name">
        <Input id="service-name" data-autofocus required maxLength={60} value={name} onChange={(e) => setName(e.target.value)} placeholder="Name of the other system" />
      </Field>
      <Field label="It calls from" htmlFor="service-networks" hint="Its address in the tailnet, or 127.0.0.1 if it runs on this server. Several with commas. Other networks are not possible.">
        <Input id="service-networks" required value={networks} onChange={(e) => setNetworks(e.target.value)} placeholder="100.101.102.103" autoCapitalize="none" spellCheck={false} />
      </Field>
      {ready.length > 0 ? (
        <Choices legend="It may use these devices" options={ready.map((d) => ({ value: d.id, label: d.name }))} value={chosen} onChange={setChosen} />
      ) : (
        <p className="text-sm text-muted-foreground">No device is set up for apps yet. You can choose devices later.</p>
      )}
      <fieldset>
        <legend className="mb-2 text-xs font-medium text-foreground">All its apps together get at most</legend>
        <div className="grid gap-3 sm:grid-cols-2">
          {QUOTA_FIELDS.map((f) => (
            <Field key={f.key} label={f.label} htmlFor={`quota-${f.key}`}>
              <Input id={`quota-${f.key}`} type="number" required min={0} step={f.step ?? 1} value={quota[f.key]} onChange={(e) => setQuota((q) => ({ ...q, [f.key]: e.target.value }))} />
            </Field>
          ))}
        </div>
      </fieldset>
      <Choices legend="It may" options={available.map((s) => ({ value: s, label: SCOPE_TEXT[s] ?? s }))} value={scopes} onChange={setScopes} />
    </PasswordForm>
  );
}

function CredentialForm({ account, basePath, onClose, onCreated }: { account: ServiceAccount; basePath: string; onClose: () => void; onCreated: () => void }) {
  const [label, setLabel] = useState("");
  const [days, setDays] = useState("90");
  const [token, setToken] = useState("");
  if (token) {
    return (
      <Modal open onClose={onClose} title="Copy the credential now" description="It is shown only once. Enter it in the other system." footer={<Button onClick={onClose}>Done</Button>}>
        <div className="space-y-4">
          <CodeBlock value={token} title="Credential" />
          <CodeBlock value={`${window.location.origin}${basePath}`} title="Address of the Service API" />
        </div>
      </Modal>
    );
  }
  return (
    <PasswordForm
      title={`New credential for ${account.name}`}
      description="To replace one, create a new credential first and revoke the old one afterwards."
      submit="Create credential"
      onClose={onClose}
      onSave={async (password) => {
        setToken((await api.createServiceCredential(account.id, { label: label.trim(), expires_in_days: Number(days), password })).token);
        onCreated();
      }}
    >
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="What for" htmlFor="credential-label">
          <Input id="credential-label" data-autofocus maxLength={60} value={label} onChange={(e) => setLabel(e.target.value)} placeholder="Production" />
        </Field>
        <Field label="Valid for (days)" htmlFor="credential-days">
          <Input id="credential-days" type="number" required min={1} max={365} value={days} onChange={(e) => setDays(e.target.value)} />
        </Field>
      </div>
    </PasswordForm>
  );
}

function Decision({ blueprint: b, account, approve, onClose, onDone }: { blueprint: ServiceBlueprint; account: string; approve: boolean; onClose: () => void; onDone: () => void }) {
  const [note, setNote] = useState("");
  const [root, setRoot] = useState(false);
  const decision = approve ? "approved" : b.status === "approved" ? "revoked" : "rejected";
  return (
    <PasswordForm
      title={approve ? `Approve ${b.spec.name} ${b.spec.version}?` : decision === "revoked" ? `Take back the approval of ${b.spec.name} ${b.spec.version}?` : `Reject ${b.spec.name} ${b.spec.version}?`}
      description={
        approve
          ? `${account} may then run exactly this on its devices, as often as its limits allow. Only approve images whose source you trust.`
          : decision === "revoked"
            ? "Apps that run go on. They cannot be installed, changed or started with it any more."
            : `${account} cannot run it.`
      }
      submit={approve ? "Approve" : decision === "revoked" ? "Take back" : "Reject"}
      needsPassword={approve}
      onClose={onClose}
      onSave={async (password) => {
        await api.decideServiceBlueprint(b.id, { decision, note: note.trim(), allow_root: root, password: approve ? password : undefined });
        onDone();
      }}
    >
      {approve && <Contents blueprint={b} />}
      {approve && b.root_containers.length > 0 && (
        <label className="flex items-start gap-2.5 text-sm text-foreground">
          <input type="checkbox" required checked={root} onChange={(e) => setRoot(e.target.checked)} className="mt-0.5" />
          <span>
            Allow root inside {b.root_containers.join(" and ")}
            <span className="block text-muted-foreground">It is not root on the device, but a program that breaks out reaches the data of all apps there.</span>
          </span>
        </label>
      )}
      <Field label="Note for the service (optional)" htmlFor="decision-note">
        <Input id="decision-note" maxLength={500} value={note} onChange={(e) => setNote(e.target.value)} />
      </Field>
    </PasswordForm>
  );
}

function Contents({ blueprint: b }: { blueprint: ServiceBlueprint }) {
  return (
    <div className="space-y-4">
      {b.spec.description && <p className="text-sm text-muted-foreground">{b.spec.description}</p>}
      {b.spec.containers.map((c) => (
        <div key={c.name}>
          <h3 className="text-sm font-medium text-foreground">{c.name}</h3>
          <dl className="mt-1 space-y-1.5 text-sm">
            {containerFacts(c, b.spec).map(([label, value]) => (
              <div key={label}>
                <dt className="text-xs text-muted-foreground">{label}</dt>
                <dd className="break-all whitespace-pre-wrap text-foreground">{value}</dd>
              </div>
            ))}
          </dl>
        </div>
      ))}
    </div>
  );
}

const works = (c: ServiceCredential) => !c.revoked_at && Date.parse(c.expires_at) > Date.now();
const STATUS = { pending: ["Waits for you", "warning"], approved: ["Approved", "success"], rejected: ["Rejected", "neutral"], revoked: ["Taken back", "neutral"] } as const;

type Open =
  | { kind: "enable" | "new" }
  | { kind: "edit" | "credential" | "disable" | "delete"; account: ServiceAccount }
  | { kind: "revoke"; account: ServiceAccount; credential: ServiceCredential }
  | { kind: "look" | "approve" | "refuse"; blueprint: ServiceBlueprint }
  | null;

/** Other systems that run apps here. Off until an administrator turns it on. */
export function ServiceAccounts() {
  const { toast, lastEvent, devices } = useApp();
  const [data, setData] = useState<ServiceSettings | null>(null);
  const [failed, setFailed] = useState(false);
  const [open, setOpen] = useState<Open>(null);
  const [busy, setBusy] = useState(false);

  const load = useCallback(() => {
    api.serviceSettings().then(
      (d) => {
        setData(d);
        setFailed(false);
      },
      () => setFailed(true)
    );
  }, []);
  useEffect(load, [load]);
  useEffect(() => {
    if (lastEvent?.type === "services.updated") load();
  }, [lastEvent, load]);

  if (failed) return <p className="text-sm text-warning">The service accounts could not be loaded. Reload the page to try again.</p>;
  if (!data) return <Skeleton className="h-40 w-full" />;

  const close = () => setOpen(null);
  const done = () => {
    close();
    load();
  };
  const act = async (what: () => Promise<void>, said: string) => {
    setBusy(true);
    try {
      await what();
      toast(said, "success");
      done();
    } catch (err) {
      toast(errorText(err, "That did not work"), "error");
    } finally {
      setBusy(false);
    }
  };
  const nameOf = (id: string) => data.accounts.find((a) => a.id === id)?.name ?? "A deleted account";
  const deviceNames = (a: ServiceAccount) => a.devices.map((id) => devices.find((d) => d.id === id)?.name ?? "a deleted device").join(", ");

  return (
    <>
      <Section title="Service API" description="Lets another system install and manage apps on your devices, only with what you approve. Orbit does not need it.">
        <Row
          title={data.enabled ? "On" : "Off"}
          description={
            data.enabled ? (
              <>
                Reachable at <span className="font-mono text-xs break-all">{data.base_path}</span>, only from the addresses of each account.
              </>
            ) : (
              "Every request is refused. Apps that run go on."
            )
          }
          action={
            data.enabled ? (
              <Button variant="danger-ghost" loading={busy} onClick={() => void act(() => api.enableServiceApi(false), "Service API turned off")}>
                Turn off
              </Button>
            ) : (
              <Button variant="secondary" onClick={() => setOpen({ kind: "enable" })}>
                Turn on
              </Button>
            )
          }
        />
      </Section>

      {data.blueprints.length > 0 && (
        <Section title="What services want to run" description="A service can only run what an administrator approved. A new version needs a new approval.">
          <ul>
            {sortBlueprints(data.blueprints).map((b) => (
              <li key={b.id}>
                <Row
                  className="max-sm:flex-col max-sm:items-start"
                  title={
                    <span className="flex flex-wrap items-center gap-2">
                      {b.spec.name} {b.spec.version} <Badge tone={STATUS[b.status][1]}>{STATUS[b.status][0]}</Badge>
                      {b.root_containers.length > 0 && <Badge tone="warning">Root inside</Badge>}
                    </span>
                  }
                  description={
                    <>
                      <span className="block">
                        {nameOf(b.service_account_id)}, {formatRelativeTime(b.decided_at ?? b.created_at)}
                        {b.decided_by && ` by ${b.decided_by}`}
                      </span>
                      <span className="block">{b.spec.containers.map((c) => `${c.image.split("@")[0]}${c.tag ? `:${c.tag}` : ""}`).join(", ")}</span>
                    </>
                  }
                  action={
                    <>
                      <Button variant="ghost" onClick={() => setOpen({ kind: "look", blueprint: b })}>
                        Details<span className="sr-only"> of {b.spec.name} {b.spec.version}</span>
                      </Button>
                      {(b.status === "pending" || b.status === "approved") && (
                        <Button variant="danger-ghost" onClick={() => setOpen({ kind: "refuse", blueprint: b })}>
                          {b.status === "pending" ? "Reject" : "Take back"}
                          <span className="sr-only"> {b.spec.name} {b.spec.version}</span>
                        </Button>
                      )}
                      {b.status !== "approved" && (
                        <Button variant={b.status === "pending" ? "default" : "secondary"} onClick={() => setOpen({ kind: "approve", blueprint: b })}>
                          Approve<span className="sr-only"> {b.spec.name} {b.spec.version}</span>
                        </Button>
                      )}
                    </>
                  }
                />
              </li>
            ))}
          </ul>
        </Section>
      )}

      <Section
        title="Service accounts"
        description="One for each system."
        action={
          <Button variant="secondary" onClick={() => setOpen({ kind: "new" })}>
            <Plus className="h-3.5 w-3.5" /> New account
          </Button>
        }
      >
        {data.accounts.length === 0 && <p className="py-3 text-sm text-muted-foreground">None yet.</p>}
        <ul>
          {data.accounts.map((a) => (
            <li key={a.id}>
              <Row
                className="items-start max-sm:flex-col"
                title={
                  <span className="flex flex-wrap items-center gap-2">
                    {a.name}
                    {a.disabled ? <Badge>Disabled</Badge> : !a.sponsor && <Badge tone="warning">Nobody vouches for it</Badge>}
                  </span>
                }
                description={
                  <>
                    <span className="block">
                      {a.usage.workloads} of {a.quota.workloads} apps, {a.usage.memory_mb} of {a.quota.memory_mb} MB of memory, {a.usage.data_mb} of {a.quota.data_mb} MB of data
                    </span>
                    <span className="block">{a.devices.length > 0 ? `On ${deviceNames(a)}` : "No device chosen"}, called from {a.networks.map(plainAddress).join(", ")}</span>
                    <span className="block">
                      {a.sponsor ? `${a.sponsor} vouches for it.` : "The administrator who vouched for it is gone or lost the right to. Save it again to take it over."}
                    </span>
                    {a.credentials.filter(works).map((c) => (
                      <span key={c.id} className="mt-1 flex flex-wrap items-center gap-x-2">
                        <span>
                          {c.label || "Credential"} <span className="font-mono text-xs">{c.token_prefix}…</span>, {c.last_used_at ? `used ${formatRelativeTime(c.last_used_at).toLowerCase()}` : "never used"}, expires{" "}
                          {formatRelativeTime(c.expires_at).toLowerCase()}
                        </span>
                        <Button size="xs" variant="danger-ghost" onClick={() => setOpen({ kind: "revoke", account: a, credential: c })}>
                          Revoke<span className="sr-only"> {c.label || c.token_prefix}</span>
                        </Button>
                      </span>
                    ))}
                  </>
                }
                action={
                  <>
                    <Button variant="secondary" onClick={() => setOpen({ kind: "credential", account: a })}>
                      New credential<span className="sr-only"> for {a.name}</span>
                    </Button>
                    <Button variant="ghost" onClick={() => setOpen({ kind: "edit", account: a })}>
                      {a.disabled ? "Enable" : "Change"}
                      <span className="sr-only"> {a.name}</span>
                    </Button>
                    {!a.disabled && (
                      <Button variant="danger-ghost" onClick={() => setOpen({ kind: "disable", account: a })}>
                        Disable<span className="sr-only"> {a.name}</span>
                      </Button>
                    )}
                    <Button variant="danger-ghost" onClick={() => setOpen({ kind: "delete", account: a })}>
                      Delete<span className="sr-only"> {a.name}</span>
                    </Button>
                  </>
                }
              />
            </li>
          ))}
        </ul>
      </Section>

      {open?.kind === "enable" && (
        <PasswordForm
          title="Turn on the Service API?"
          description="Accounts below can then call it from their addresses in the tailnet. Orbit does not become reachable from anywhere else."
          submit="Turn on"
          onClose={close}
          onSave={async (password) => {
            await api.enableServiceApi(true, password);
            done();
          }}
        />
      )}
      {open?.kind === "new" && <AccountForm scopes={data.available_scopes} onClose={close} onSaved={done} />}
      {open?.kind === "edit" && <AccountForm account={open.account} scopes={data.available_scopes} onClose={close} onSaved={done} />}
      {open?.kind === "credential" && <CredentialForm account={open.account} basePath={data.base_path} onClose={close} onCreated={load} />}
      {(open?.kind === "approve" || open?.kind === "refuse") && (
        <Decision blueprint={open.blueprint} account={nameOf(open.blueprint.service_account_id)} approve={open.kind === "approve"} onClose={close} onDone={done} />
      )}
      {open?.kind === "look" && (
        <Modal open onClose={close} title={`${open.blueprint.spec.name} ${open.blueprint.spec.version}`} description={open.blueprint.note || undefined} footer={<Button onClick={close}>Close</Button>}>
          <Contents blueprint={open.blueprint} />
        </Modal>
      )}
      <ConfirmModal
        open={open?.kind === "revoke"}
        onClose={close}
        onConfirm={() => open?.kind === "revoke" && void act(() => api.revokeServiceCredential(open.account.id, open.credential.id), "Credential revoked")}
        busy={busy}
        title="Revoke this credential?"
        description="Whoever uses it is locked out at once. Apps go on."
        confirmLabel="Revoke"
      />
      <ConfirmModal
        open={open?.kind === "disable"}
        onClose={close}
        onConfirm={() => open?.kind === "disable" && void act(() => api.disableServiceAccount(open.account.id), `${open.account.name} disabled`)}
        busy={busy}
        title={`Disable ${open?.kind === "disable" ? open.account.name : ""}?`}
        description="It is locked out at once until somebody enables it again. Its apps go on."
        confirmLabel="Disable"
      />
      <ConfirmModal
        open={open?.kind === "delete"}
        onClose={close}
        onConfirm={() => open?.kind === "delete" && void act(() => api.deleteServiceAccount(open.account.id), `${open.account.name} deleted`)}
        busy={busy}
        title={`Delete ${open?.kind === "delete" ? open.account.name : ""}?`}
        description="Its credentials and blueprints go. Its apps stay, go on and belong to you. Logins for registries stay on the devices; delete them under Services."
        confirmLabel="Delete"
      />
    </>
  );
}
