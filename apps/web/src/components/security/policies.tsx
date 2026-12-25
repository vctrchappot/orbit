"use client";

import React, { useState } from "react";
import { Plus } from "lucide-react";
import type { Device, SecurityChangeSettings, SecurityOverview, SecurityPolicy } from "@compute-hub/api-client";
import { Badge, Button, Field, FormError, Input, Section, Skeleton } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { EMPTY_DRAFT, describeSettings, draftChange, isEmptyChange, settingsDraft } from "@/lib/security";
import { errorText } from "@/lib/use-automations";
import { useSecurityData } from "@/lib/use-security";
import { useApp } from "@/components/app-provider";
import { ConfirmModal, Modal } from "@/components/modal";
import { ChangeModal } from "./change-modal";
import { DeviceChecks } from "./device-checks";
import { SettingsFields } from "./settings-fields";

type Editing = { id: string | null; name: string; description: string; settings: SecurityChangeSettings };

function EditPolicy({ start, onClose, onSaved }: { start: Editing; onClose: () => void; onSaved: () => void }) {
  const [name, setName] = useState(start.name);
  const [description, setDescription] = useState(start.description);
  const [draft, setDraft] = useState(() => settingsDraft(start.settings));
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    const { change, error: wrong } = draftChange(EMPTY_DRAFT, draft);
    if (wrong) return setError(wrong);
    if (isEmptyChange(change)) return setError("Choose at least one setting.");
    setBusy(true);
    setError("");
    try {
      await api.saveSecurityPolicy(start.id, { name: name.trim(), description: description.trim(), settings: change });
      onSaved();
      onClose();
    } catch (err) {
      setError(errorText(err, "The profile could not be saved"));
      setBusy(false);
    }
  };

  return (
    <Modal
      open
      onClose={onClose}
      title={start.id ? `Change “${start.name}”` : "New profile"}
      description="Saving changes no device. What a device cannot do is left out there."
      className="sm:max-w-xl"
      footer={
        <>
          <Button variant="outline" onClick={onClose} className="w-full sm:w-auto">
            Cancel
          </Button>
          <Button type="submit" form="policy-form" loading={busy} className="w-full sm:w-auto">
            Save profile
          </Button>
        </>
      }
    >
      <form id="policy-form" onSubmit={save} className="space-y-6">
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Name" htmlFor="policy-name">
            <Input id="policy-name" required maxLength={60} value={name} onChange={(e) => setName(e.target.value)} />
          </Field>
          <Field label="Description" htmlFor="policy-text">
            <Input id="policy-text" maxLength={300} value={description} onChange={(e) => setDescription(e.target.value)} />
          </Field>
        </div>
        <SettingsFields profile parts={["ssh", "firewall"]} draft={draft} onChange={setDraft} />
        <FormError>{error}</FormError>
      </form>
    </Modal>
  );
}

function AssignPolicy({ policy, devices, onClose, onSaved }: { policy: SecurityPolicy; devices: Device[]; onClose: () => void; onSaved: () => void }) {
  const [ids, setIds] = useState(policy.device_ids ?? []);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  return (
    <Modal
      open
      onClose={onClose}
      title={`Devices with “${policy.name}”`}
      description="Orbit compares them with the profile. You decide per device when a difference is changed."
      footer={
        <>
          <Button variant="outline" onClick={onClose} className="w-full sm:w-auto">
            Cancel
          </Button>
          <Button
            loading={busy}
            className="w-full sm:w-auto"
            onClick={async () => {
              setBusy(true);
              try {
                await api.assignSecurityPolicy(policy.id, ids);
                onSaved();
                onClose();
              } catch (err) {
                setError(errorText(err, "Could not assign the profile"));
                setBusy(false);
              }
            }}
          >
            Save
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <DeviceChecks legend="A device has one profile at a time" devices={devices} value={ids} onChange={setIds} />
        <FormError>{error}</FormError>
      </div>
    </Modal>
  );
}

export function PoliciesPanel({ overview }: { overview: SecurityOverview | null }) {
  const { user, devices, toast } = useApp();
  const isAdmin = user?.role === "admin";
  const { data, error, load } = useSecurityData(
    () => api.listSecurityPolicies(),
    (p) => p.part === "policies"
  );
  const [editing, setEditing] = useState<Editing | null>(null);
  const [assigning, setAssigning] = useState<SecurityPolicy | null>(null);
  const [deleting, setDeleting] = useState<SecurityPolicy | null>(null);
  const [fixing, setFixing] = useState<{ device: Device; change: SecurityChangeSettings } | null>(null);
  const [busy, setBusy] = useState("");
  const real = devices.filter((d) => !d.is_demo && d.agent_enrolled);

  if (error && !data) return <p className="text-sm text-warning">{error}</p>;
  if (!data) return <Skeleton className="h-40" />;

  const remove = async () => {
    if (!deleting) return;
    setBusy("delete");
    try {
      await api.deleteSecurityPolicy(deleting.id);
      setDeleting(null);
    } catch (err) {
      toast(errorText(err, "The profile could not be deleted"), "error");
    } finally {
      setBusy("");
      void load();
    }
  };
  // The list only counts differences; the exact ones come from the device.
  const fix = async (device: Device) => {
    setBusy(device.id);
    try {
      const change = (await api.getDeviceSecurity(device.id)).drift_fix;
      if (change && !isEmptyChange(change)) setFixing({ device, change });
      else toast("There is nothing left to change", "info");
    } catch (err) {
      toast(errorText(err, "The differences could not be loaded"), "error");
    } finally {
      setBusy("");
    }
  };

  return (
    <Section
      title="Profiles"
      description="Settings you decide on once and use for several devices. Orbit tells you when a device differs."
      action={
        isAdmin && (
          <Button variant="secondary" onClick={() => setEditing({ id: null, name: "", description: "", settings: {} })}>
            <Plus className="h-3.5 w-3.5" /> New profile
          </Button>
        )
      }
    >
      <ul>
        {data.policies.map((p) => {
          const assigned = real.filter((d) => p.device_ids?.includes(d.id));
          return (
            <li key={p.id} className="space-y-3 border-b border-border py-4">
              <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
                <div className="min-w-0 space-y-1">
                  <p className="flex flex-wrap items-center gap-2 text-sm font-medium text-foreground">
                    {p.name}
                    {p.built_in && <Badge>From Orbit</Badge>}
                  </p>
                  {p.description && <p className="text-sm text-muted-foreground">{p.description}</p>}
                  <p className="text-sm break-words text-muted-foreground">{describeSettings(p.settings).join(", ")}</p>
                </div>
                {isAdmin && (
                  <div className="flex shrink-0 flex-wrap gap-2">
                    <Button variant="secondary" onClick={() => setAssigning(p)}>
                      Devices<span className="sr-only"> with {p.name}</span>
                    </Button>
                    <Button
                      variant="ghost"
                      onClick={() => setEditing(p.built_in ? { id: null, name: `${p.name} (copy)`, description: p.description, settings: p.settings } : { ...p })}
                    >
                      {p.built_in ? "Copy" : "Change"}
                      <span className="sr-only"> {p.name}</span>
                    </Button>
                    {!p.built_in && (
                      <Button variant="danger-ghost" onClick={() => setDeleting(p)}>
                        Delete<span className="sr-only"> {p.name}</span>
                      </Button>
                    )}
                  </div>
                )}
              </div>
              {assigned.length > 0 && (
                <ul className="text-sm">
                  {assigned.map((d) => {
                    const s = overview?.devices.find((x) => x.device_id === d.id);
                    return (
                      <li key={d.id} className="flex min-h-9 items-center justify-between gap-3">
                        <span className="min-w-0 break-words">
                          <span className="text-foreground">{d.name}</span>{" "}
                          <span className={s?.drift ? "text-warning" : "text-muted-foreground"}>
                            {!s?.grade ? "not checked yet" : s.drift === 0 ? "matches" : s.drift === 1 ? "differs in one setting" : `differs in ${s.drift} settings`}
                          </span>
                        </span>
                        {isAdmin && Boolean(s?.drift) && !s?.change_id && (
                          <Button variant="secondary" loading={busy === d.id} onClick={() => void fix(d)}>
                            Show the change<span className="sr-only"> for {d.name}</span>
                          </Button>
                        )}
                      </li>
                    );
                  })}
                </ul>
              )}
            </li>
          );
        })}
      </ul>

      {editing && <EditPolicy start={editing} onClose={() => setEditing(null)} onSaved={() => void load()} />}
      {assigning && <AssignPolicy policy={assigning} devices={real} onClose={() => setAssigning(null)} onSaved={() => void load()} />}
      {fixing && (
        <ChangeModal
          {...fixing}
          helperAvailable={overview?.helper_available ?? false}
          onClose={() => setFixing(null)}
          onStarted={() => {
            toast("The change is under way. Follow it under Overview.", "info");
            setFixing(null);
          }}
        />
      )}
      <ConfirmModal
        open={deleting !== null}
        onClose={() => setDeleting(null)}
        onConfirm={() => void remove()}
        busy={busy === "delete"}
        title={`Delete “${deleting?.name ?? ""}”?`}
        description="The settings on your devices stay as they are. Orbit only stops comparing them."
        confirmLabel="Delete profile"
      />
    </Section>
  );
}
