"use client";

import React, { useCallback, useEffect, useState } from "react";
import { ChevronDown, Plus } from "lucide-react";
import { type AccessRule, type Permission, type Role, type User } from "@compute-hub/api-client";
import { Badge, Button, Field, FormError, Input, Row, Section, Select, Skeleton, buttonVariants } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { PERMISSIONS, PERMISSION_ORDER, ago } from "@/lib/security";
import { errorText } from "@/lib/use-automations";
import { useSecurityData } from "@/lib/use-security";
import { useApp } from "@/components/app-provider";
import { MENU_ITEM, Menu } from "@/components/menu";
import { ConfirmModal, Modal } from "@/components/modal";
import { NewPasswordInput, PasswordInput } from "@/components/secret-fields";

export const ROLES: Record<Role, { label: string; plural: string; text: string }> = {
  admin: { label: "Admin", plural: "Admins", text: "Everything, including terminals, new devices and security" },
  operator: { label: "Operator", plural: "Operators", text: "Wake devices, run actions, start programs, see files" },
  viewer: { label: "Viewer", plural: "Viewers", text: "Look, but change nothing" },
};

type Task = { what: "add" } | { what: "role" | "password" | "enable" | "delete"; user: User };

function UserModal({ task, onClose, onSaved }: { task: Task; onClose: () => void; onSaved: () => void }) {
  const { toast } = useApp();
  const user = task.what === "add" ? null : task.user;
  const [email, setEmail] = useState("");
  const [name, setName] = useState("");
  const [role, setRole] = useState<Role>(user?.role ?? "viewer");
  const [password, setPassword] = useState("");
  const [current, setCurrent] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const setsPassword = task.what === "add" || task.what === "password";

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      if (!user) await api.createUser({ email: email.trim(), name: name.trim(), role, password, current_password: current });
      else
        await api.updateUser(user.id, {
          current_password: current,
          ...(task.what === "role" ? { role } : task.what === "password" ? { password } : { disabled: false }),
        });
      toast(user ? "Account changed" : "Account created", "success");
      onSaved();
      onClose();
    } catch (err) {
      setError(errorText(err, "The account could not be saved"));
      setBusy(false);
    }
  };

  const title = { add: "Add a person", role: `Role of ${user?.name}`, password: `New password for ${user?.name}`, enable: `Let ${user?.name} in again?`, delete: "" }[task.what];
  return (
    <Modal
      open
      onClose={onClose}
      title={title}
      description={task.what === "password" || task.what === "role" ? "They are signed out everywhere and sign in again." : undefined}
      footer={
        <>
          <Button variant="outline" onClick={onClose} className="w-full sm:w-auto">
            Cancel
          </Button>
          <Button type="submit" form="user-form" loading={busy} className="w-full sm:w-auto">
            {task.what === "add" ? "Create account" : task.what === "enable" ? "Unlock" : "Save"}
          </Button>
        </>
      }
    >
      <form id="user-form" onSubmit={save} className="space-y-4">
        {task.what === "add" && (
          <>
            <Field label="Email" htmlFor="user-email">
              <Input id="user-email" type="email" required autoComplete="off" value={email} onChange={(e) => setEmail(e.target.value)} />
            </Field>
            <Field label="Name" htmlFor="user-name">
              <Input id="user-name" autoComplete="off" value={name} onChange={(e) => setName(e.target.value)} />
            </Field>
          </>
        )}
        {(task.what === "add" || task.what === "role") && (
          <Field label="Role" htmlFor="user-role" hint={ROLES[role].text}>
            <Select id="user-role" value={role} onChange={(e) => setRole(e.target.value as Role)}>
              {(Object.keys(ROLES) as Role[]).map((r) => (
                <option key={r} value={r}>
                  {ROLES[r].label}
                </option>
              ))}
            </Select>
          </Field>
        )}
        {setsPassword && (
          <Field label="Their password" htmlFor="user-password" hint="At least 12 characters. They can change it under Settings.">
            <NewPasswordInput id="user-password" required minLength={12} value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
        )}
        <Field label="Your own password" htmlFor="user-current">
          <PasswordInput id="user-current" required value={current} onChange={(e) => setCurrent(e.target.value)} />
        </Field>
        <FormError>{error}</FormError>
      </form>
    </Modal>
  );
}

function RuleModal({ users, onClose, onSaved }: { users: User[]; onClose: () => void; onSaved: () => void }) {
  const { devices } = useApp();
  const [who, setWho] = useState("role:operator");
  const [device, setDevice] = useState("");
  const [denied, setDenied] = useState<Permission[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [kind, id] = who.split(/:(.*)/);
  const admins = kind === "role" ? id === "admin" : users.find((u) => u.id === id)?.role === "admin";

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    if (denied.length === 0) return setError("Choose at least one thing.");
    setBusy(true);
    setError("");
    try {
      await api.createAccessRule({ ...(kind === "role" ? { role: id as Role } : { user_id: id }), ...(device ? { device_id: device } : {}), denied });
      onSaved();
      onClose();
    } catch (err) {
      setError(errorText(err, "The rule could not be saved"));
      setBusy(false);
    }
  };

  return (
    <Modal
      open
      onClose={onClose}
      title="Take something away"
      description="A rule only takes rights away, it never gives any. It applies at once, also to open terminals and screens."
      footer={
        <>
          <Button variant="outline" onClick={onClose} className="w-full sm:w-auto">
            Cancel
          </Button>
          <Button type="submit" form="rule-form" loading={busy} className="w-full sm:w-auto">
            Add rule
          </Button>
        </>
      }
    >
      <form id="rule-form" onSubmit={save} className="space-y-4">
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="From" htmlFor="rule-who">
            <Select id="rule-who" value={who} onChange={(e) => setWho(e.target.value)}>
              {(Object.keys(ROLES) as Role[]).map((r) => (
                <option key={r} value={`role:${r}`}>
                  All {ROLES[r].plural.toLowerCase()}
                </option>
              ))}
              {users.map((u) => (
                <option key={u.id} value={`user:${u.id}`}>
                  {u.name || u.email}
                </option>
              ))}
            </Select>
          </Field>
          <Field label="On" htmlFor="rule-device">
            <Select id="rule-device" value={device} onChange={(e) => setDevice(e.target.value)}>
              <option value="">All devices</option>
              {devices
                .filter((d) => !d.is_demo)
                .map((d) => (
                  <option key={d.id} value={d.id}>
                    {d.name}
                  </option>
                ))}
            </Select>
          </Field>
        </div>
        <fieldset>
          <legend className="text-xs font-medium text-foreground/90">They may no longer</legend>
          <ul className="mt-1.5 divide-y divide-border border-y border-border">
            {PERMISSION_ORDER.map((p) => {
              const fixed = p === "security" && admins;
              return (
                <li key={p}>
                  <label className="flex min-h-10 items-center justify-between gap-3 py-1.5 text-sm">
                    <span className={fixed ? "text-muted-foreground" : "text-foreground"}>
                      {PERMISSIONS[p].text}
                      {fixed && <span className="block text-xs">Admins keep this, so that a rule can always be undone.</span>}
                    </span>
                    <input
                      type="checkbox"
                      className="h-5 w-5 shrink-0"
                      disabled={fixed}
                      checked={!fixed && denied.includes(p)}
                      onChange={() => setDenied(denied.includes(p) ? denied.filter((x) => x !== p) : [...denied, p])}
                    />
                  </label>
                </li>
              );
            })}
          </ul>
        </fieldset>
        <FormError>{error}</FormError>
      </form>
    </Modal>
  );
}

/** Who has an account, and what the rules take from them. */
export function AccessPanel() {
  const { user: me, devices, toast } = useApp();
  const rules = useSecurityData(
    () => api.listAccessRules(),
    (p) => p.part === "access"
  );
  const [users, setUsers] = useState<User[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [task, setTask] = useState<Task | null>(null);
  const [adding, setAdding] = useState(false);
  const [busy, setBusy] = useState("");

  const load = useCallback(async () => {
    try {
      setUsers((await api.listUsers()).users);
      setFailed(false);
    } catch {
      setFailed(true);
    }
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  const run = async (key: string, fn: () => Promise<unknown>, done: string) => {
    setBusy(key);
    try {
      await fn();
      toast(done, "success");
      setTask(null);
    } catch (err) {
      toast(errorText(err, "That did not work"), "error");
    } finally {
      setBusy("");
      void load();
      void rules.load();
    }
  };

  const whom = (r: AccessRule) => (r.user_id ? (users?.find((u) => u.id === r.user_id)?.name ?? "A deleted account") : ROLES[r.role as Role].plural);
  const where = (r: AccessRule) => (r.device_id ? (devices.find((d) => d.id === r.device_id)?.name ?? "a deleted device") : "all devices");

  if (failed && !users) return <p className="text-sm text-warning">The accounts could not be loaded. Reload the page to try again.</p>;
  return (
    <>
      <Section
        title="People"
        description="Everybody signs in with their own account."
        action={
          <Button variant="secondary" onClick={() => setTask({ what: "add" })}>
            <Plus className="h-3.5 w-3.5" /> Add person
          </Button>
        }
      >
        {!users && <Skeleton className="mt-3 h-16" />}
        {(users ?? []).map((u) => (
          <Row
            key={u.id}
            title={
              <span className="flex flex-wrap items-center gap-2">
                {u.name || u.email}
                {u.disabled && <Badge tone="warning">Locked</Badge>}
                {u.id === me?.id && <Badge>You</Badge>}
              </span>
            }
            description={`${ROLES[u.role].label}, ${u.email}, ${u.last_login_at ? `last signed in ${ago(u.last_login_at)}` : "never signed in"}`}
            action={
              u.id !== me?.id && (
                <Menu
                  label={`Change ${u.name || u.email}`}
                  trigger={
                    <>
                      Change <ChevronDown className="h-3.5 w-3.5" />
                    </>
                  }
                  triggerClassName={buttonVariants({ variant: "secondary" })}
                >
                  <button type="button" className={MENU_ITEM} onClick={() => setTask({ what: "role", user: u })}>
                    Role
                  </button>
                  <button type="button" className={MENU_ITEM} onClick={() => setTask({ what: "password", user: u })}>
                    New password
                  </button>
                  {u.disabled ? (
                    <button type="button" className={MENU_ITEM} onClick={() => setTask({ what: "enable", user: u })}>
                      Unlock
                    </button>
                  ) : (
                    <button
                      type="button"
                      className={MENU_ITEM}
                      disabled={busy !== ""}
                      onClick={() => void run(u.id, () => api.updateUser(u.id, { disabled: true, current_password: "" }), `${u.name || u.email} is locked and signed out`)}
                    >
                      Lock at once
                    </button>
                  )}
                  <button type="button" className={`${MENU_ITEM} text-danger`} onClick={() => setTask({ what: "delete", user: u })}>
                    Delete
                  </button>
                </Menu>
              )
            }
          />
        ))}
      </Section>

      <Section
        title="Access rules"
        description="Roles say what somebody may do in general. Rules take single things away, on one device or on all."
        action={
          <Button variant="secondary" disabled={!users} onClick={() => setAdding(true)}>
            <Plus className="h-3.5 w-3.5" /> Add rule
          </Button>
        }
      >
        {rules.error && !rules.data && <p className="py-3 text-sm text-warning">{rules.error}</p>}
        {!rules.data && !rules.error && <Skeleton className="mt-3 h-12" />}
        {rules.data?.rules.length === 0 && <p className="py-3 text-sm text-muted-foreground">None. Everybody may do what their role allows.</p>}
        {(rules.data?.rules ?? []).map((r) => (
          <Row
            key={r.id}
            title={`${whom(r)} on ${where(r)}`}
            description={`Without: ${r.denied.map((p) => PERMISSIONS[p]?.label ?? p).join(", ")}`}
            action={
              <Button variant="danger-ghost" loading={busy === r.id} onClick={() => void run(r.id, () => api.deleteAccessRule(r.id), "Rule removed")}>
                Remove<span className="sr-only"> the rule for {whom(r)}</span>
              </Button>
            }
          />
        ))}
      </Section>

      {task && task.what !== "delete" && <UserModal task={task} onClose={() => setTask(null)} onSaved={() => void load()} />}
      {adding && users && <RuleModal users={users} onClose={() => setAdding(false)} onSaved={() => void rules.load()} />}
      <ConfirmModal
        open={task?.what === "delete"}
        onClose={() => setTask(null)}
        onConfirm={() => task?.what === "delete" && void run(task.user.id, () => api.deleteUser(task.user.id), "Account deleted")}
        busy={busy !== ""}
        title={`Delete the account of ${task?.what === "delete" ? task.user.name || task.user.email : ""}?`}
        description="They are signed out at once, and their tokens and rules go too. SSH keys on your devices stay; revoke those under SSH keys."
        confirmLabel="Delete account"
      />
    </>
  );
}
