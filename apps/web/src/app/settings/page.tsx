"use client";

import React, { useEffect, useState } from "react";
import { KeyRound, LogOut, Monitor, Moon, Sun } from "lucide-react";
import { Button, Field, FormError, Row, Section, SectionHeader, SegmentedControl, Tabs } from "@compute-hub/ui";
import { useApp, type ThemePreference } from "@/components/app-provider";
import { ApiTokens } from "@/components/api-tokens";
import { Backup } from "@/components/backup";
import { EnrollmentTokens } from "@/components/enrollment-tokens";
import { NotificationSettingsPanel } from "@/components/notification-settings";
import { Modal } from "@/components/modal";
import { NewPasswordInput, PasswordInput } from "@/components/secret-fields";
import { ROLES } from "@/components/security/access";
import { api } from "@/lib/api";
import { errorText } from "@/lib/use-automations";
import { ServiceAccounts } from "@/components/service-accounts";
import { UpdatesPanel } from "@/components/updates-panel";

type Tab = "general" | "notifications" | "updates" | "access" | "services";

/** Older links used one address per kind of token. */
const HASHES: Record<string, Tab> = { notifications: "notifications", updates: "updates", access: "access", enrollment: "access", api: "access", services: "services" };

function PasswordModal({ onClose }: { onClose: () => void }) {
  const { toast } = useApp();
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await api.changePassword(current, next);
      toast("Password changed", "success");
      onClose();
    } catch (err) {
      setError(errorText(err, "The password could not be changed"));
      setBusy(false);
    }
  };
  return (
    <Modal
      open
      onClose={onClose}
      title="Change your password"
      description="Every other device you are signed in on is signed out."
      className="sm:max-w-md"
      footer={
        <>
          <Button variant="outline" onClick={onClose} className="w-full sm:w-auto">
            Cancel
          </Button>
          <Button type="submit" form="own-password" loading={busy} className="w-full sm:w-auto">
            Change password
          </Button>
        </>
      }
    >
      <form id="own-password" onSubmit={save} className="space-y-4">
        <Field label="Present password" htmlFor="own-current">
          <PasswordInput id="own-current" required value={current} onChange={(e) => setCurrent(e.target.value)} />
        </Field>
        <Field label="New password" htmlFor="own-next" hint="At least 12 characters.">
          <NewPasswordInput id="own-next" required minLength={12} value={next} onChange={(e) => setNext(e.target.value)} />
        </Field>
        <FormError>{error}</FormError>
      </form>
    </Modal>
  );
}

function General() {
  const [changing, setChanging] = useState(false);
  const { user, capabilities, themePreference, setThemePreference, logout } = useApp();
  return (
    <div className="space-y-10">
      <Section title="Account">
        <Row
          title={user?.name || user?.email}
          description={
            <>
              {user?.name && <span className="block">{user.email}</span>}
              <span className="block">{user && `${ROLES[user.role].label}. ${ROLES[user.role].text}.`}</span>
            </>
          }
          action={
            <Button variant="secondary" onClick={logout}>
              <LogOut className="h-3.5 w-3.5" /> Sign out
            </Button>
          }
        />
        <Row
          title="Password"
          action={
            <Button variant="secondary" onClick={() => setChanging(true)}>
              <KeyRound className="h-3.5 w-3.5" /> Change password
            </Button>
          }
        />
        {changing && <PasswordModal onClose={() => setChanging(false)} />}
      </Section>
      <Section title="Appearance">
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border py-3">
          <div>
            <p className="text-sm font-medium text-foreground">Theme</p>
            <p className="text-sm text-muted-foreground">Applies to this browser. System follows its light or dark setting.</p>
          </div>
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
        </div>
      </Section>
      <Section title="About">
        <Row
          title="Version"
          action={<span className="text-sm text-foreground tabular-nums">{capabilities ? `Orbit ${capabilities.version}${capabilities.env === "production" ? "" : ` (${capabilities.env})`}` : "Unknown"}</span>}
        />
      </Section>
    </div>
  );
}

export default function SettingsPage() {
  const { user } = useApp();
  const isAdmin = user?.role === "admin";
  const [tab, setTab] = useState<Tab>("general");

  useEffect(() => {
    const read = () => setTab(HASHES[window.location.hash.slice(1)] ?? "general");
    read();
    window.addEventListener("hashchange", read);
    return () => window.removeEventListener("hashchange", read);
  }, []);

  const show = (next: Tab) => {
    setTab(next);
    window.history.replaceState(null, "", next === "general" ? window.location.pathname : `#${next}`);
  };
  const options: { value: Tab; label: string }[] = [
    { value: "general", label: "General" },
    { value: "notifications", label: "Notifications" },
  ];
  if (isAdmin) options.push({ value: "updates", label: "Updates and backup" }, { value: "access", label: "Tokens" }, { value: "services", label: "Service API" });
  const active = options.some((o) => o.value === tab) ? tab : "general";

  return (
    <div className="space-y-6">
      <SectionHeader title="Settings" />
      <Tabs label="Settings" idPrefix="settings" value={active} onChange={show} options={options} />
      <div id="settings-panel" role="tabpanel" aria-labelledby={`settings-tab-${active}`} className="space-y-10 pt-2">
        {active === "general" && <General />}
        {active === "notifications" && <NotificationSettingsPanel />}
        {active === "updates" && (
          <>
            <UpdatesPanel />
            <Backup />
          </>
        )}
        {active === "access" && (
          <>
            <EnrollmentTokens />
            <ApiTokens />
          </>
        )}
        {active === "services" && <ServiceAccounts />}
      </div>
    </div>
  );
}
