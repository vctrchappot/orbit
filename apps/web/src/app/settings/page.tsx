"use client";

import React, { useEffect, useState } from "react";
import { LogOut, Monitor, Moon, Sun } from "lucide-react";
import { Button, Row, Section, SectionHeader, SegmentedControl, Tabs } from "@compute-hub/ui";
import { useApp, type ThemePreference } from "@/components/app-provider";
import { ApiTokens } from "@/components/api-tokens";
import { Backup } from "@/components/backup";
import { EnrollmentTokens } from "@/components/enrollment-tokens";
import { UpdatesPanel } from "@/components/updates-panel";

const ROLE_TEXT: Record<string, string> = {
  admin: "Admin, with full control",
  operator: "Operator, can wake devices and run actions",
  viewer: "Viewer, can look but not change anything",
};

type Tab = "general" | "updates" | "access";

/** Older links used one address per kind of token. */
const HASHES: Record<string, Tab> = { updates: "updates", access: "access", enrollment: "access", api: "access" };

function General() {
  const { user, capabilities, themePreference, setThemePreference, logout } = useApp();
  return (
    <div className="space-y-10">
      <Section title="Account">
        <Row
          title={user?.name || user?.email}
          description={
            <>
              {user?.name && <span className="block">{user.email}</span>}
              <span className="block">{ROLE_TEXT[user?.role ?? ""]}</span>
            </>
          }
          action={
            <Button variant="secondary" onClick={logout}>
              <LogOut className="h-3.5 w-3.5" /> Sign out
            </Button>
          }
        />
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
  const active = isAdmin ? tab : "general";

  return (
    <div className="space-y-6">
      <SectionHeader title="Settings" />
      {isAdmin && (
        <Tabs
          label="Settings"
          idPrefix="settings"
          value={active}
          onChange={show}
          options={[
            { value: "general", label: "General" },
            { value: "updates", label: "Updates and backup" },
            { value: "access", label: "Access" },
          ]}
        />
      )}
      <div id="settings-panel" {...(isAdmin && { role: "tabpanel", "aria-labelledby": `settings-tab-${active}` })} className="space-y-10 pt-2">
        {active === "general" && <General />}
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
      </div>
    </div>
  );
}
