"use client";

import React, { useId, useState } from "react";
import { X } from "lucide-react";
import type { FirewallRule } from "@compute-hub/api-client";
import { Button, Field, FormError, Input, Select } from "@compute-hub/ui";
import { TAILNET, describeRule, looksLikeNetwork, type SettingsDraft } from "@/lib/security";

const ANYWHERE = "any";
const OTHER = "other";

function RuleEditor({ rules, interfaces, onChange }: { rules: FirewallRule[]; interfaces: string[]; onChange: (r: FirewallRule[]) => void }) {
  const id = useId();
  const [action, setAction] = useState<"allow" | "deny">("allow");
  const [protocol, setProtocol] = useState<"tcp" | "udp">("tcp");
  const [port, setPort] = useState("");
  const [source, setSource] = useState(TAILNET);
  const [network, setNetwork] = useState("");
  const [iface, setIface] = useState("");
  const [error, setError] = useState("");

  const add = () => {
    const m = /^(\d{1,5})(?:\s*[-–]\s*(\d{1,5}))?$/.exec(port.trim());
    const [from, to] = [Number(m?.[1]), m?.[2] ? Number(m[2]) : undefined];
    if (!m || from < 1 || from > 65535 || (to !== undefined && (to < from || to > 65535))) return setError("Give a port such as 443, or a range such as 8000-8010.");
    if (source === OTHER && !looksLikeNetwork(network.trim())) return setError("Give a network such as 192.168.1.0/24.");
    setError("");
    const src = source === ANYWHERE ? "" : source === OTHER ? network.trim() : source;
    onChange([
      ...rules,
      { id: "", action, protocol, port: from, ...(to && to > from ? { port_end: to } : {}), ...(src ? { source: src } : {}), ...(iface ? { interface: iface } : {}) },
    ]);
    setPort("");
  };

  return (
    <div className="space-y-3">
      {rules.length > 0 ? (
        <ul className="divide-y divide-border border-y border-border text-sm">
          {rules.map((r, i) => (
            <li key={r.id || i} className="flex min-h-10 items-center justify-between gap-3 text-foreground">
              <span className="min-w-0 break-words">
                {describeRule(r)}
                {r.label && <span className="text-muted-foreground"> ({r.label})</span>}
              </span>
              <Button size="icon-sm" variant="ghost" aria-label={`Remove: ${describeRule(r)}`} onClick={() => onChange(rules.filter((_, k) => k !== i))}>
                <X className="h-4 w-4" />
              </Button>
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-sm text-muted-foreground">No rules yet.</p>
      )}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3">
        <Field label="Rule" htmlFor={`${id}-action`}>
          <Select id={`${id}-action`} value={action} onChange={(e) => setAction(e.target.value as "allow" | "deny")}>
            <option value="allow">Let in</option>
            <option value="deny">Block</option>
          </Select>
        </Field>
        <Field label="Port" htmlFor={`${id}-port`}>
          <Input id={`${id}-port`} value={port} onChange={(e) => setPort(e.target.value)} placeholder="443" inputMode="numeric" />
        </Field>
        <Field label="Protocol" htmlFor={`${id}-protocol`}>
          <Select id={`${id}-protocol`} value={protocol} onChange={(e) => setProtocol(e.target.value as "tcp" | "udp")}>
            <option value="tcp">TCP</option>
            <option value="udp">UDP</option>
          </Select>
        </Field>
        <Field label="From" htmlFor={`${id}-source`}>
          <Select id={`${id}-source`} value={source} onChange={(e) => setSource(e.target.value)}>
            <option value={TAILNET}>Tailscale</option>
            <option value={OTHER}>A network…</option>
            <option value={ANYWHERE}>Everywhere</option>
          </Select>
        </Field>
        {source === OTHER && (
          <Field label="Network" htmlFor={`${id}-network`}>
            <Input id={`${id}-network`} value={network} onChange={(e) => setNetwork(e.target.value)} placeholder="192.168.1.0/24" />
          </Field>
        )}
        {interfaces.length > 0 && (
          <Field label="Adapter" htmlFor={`${id}-iface`}>
            <Select id={`${id}-iface`} value={iface} onChange={(e) => setIface(e.target.value)}>
              <option value="">Any</option>
              {interfaces.map((n) => (
                <option key={n}>{n}</option>
              ))}
            </Select>
          </Field>
        )}
      </div>
      <FormError>{error}</FormError>
      <Button variant="secondary" disabled={!port.trim()} onClick={add}>
        Add rule
      </Button>
    </div>
  );
}

/**
 * The settings of SSH and the firewall. In a profile every setting can stay
 * open; on a device the form starts with what is set there.
 */
export function SettingsFields({
  draft,
  onChange,
  parts,
  profile = false,
  sshPorts = true,
  features = ["enable", "default", "stealth", "rules"],
  interfaces = [],
}: {
  draft: SettingsDraft;
  onChange: (next: SettingsDraft) => void;
  parts: ("ssh" | "firewall")[];
  profile?: boolean;
  /** False where the system decides the port itself. */
  sshPorts?: boolean;
  features?: string[];
  interfaces?: string[];
}) {
  const id = useId();
  const pick = <K extends keyof SettingsDraft>(key: K, label: string, options: [string, string][], hint?: string) => (
    <Field label={label} htmlFor={`${id}-${key}`} hint={hint}>
      <Select id={`${id}-${key}`} value={(draft[key] as string) ?? ""} onChange={(e) => onChange({ ...draft, [key]: e.target.value })}>
        {(profile || !draft[key]) && <option value="">{profile ? "Not part of it" : "Unknown"}</option>}
        {options.map(([v, l]) => (
          <option key={v} value={v}>
            {l}
          </option>
        ))}
      </Select>
    </Field>
  );
  const type = (key: "ports" | "users" | "tries", label: string, placeholder: string, hint?: string) => (
    <Field label={label} htmlFor={`${id}-${key}`} hint={hint}>
      <Input
        id={`${id}-${key}`}
        value={draft[key]}
        placeholder={placeholder}
        autoCapitalize="none"
        autoCorrect="off"
        spellCheck={false}
        onChange={(e) => onChange({ ...draft, [key]: e.target.value })}
      />
    </Field>
  );
  const onOff: [string, string][] = [
    ["on", "On"],
    ["off", "Off"],
  ];

  return (
    <div className="space-y-6">
      {parts.includes("ssh") && (
        <fieldset className="space-y-4">
          {parts.length > 1 && <legend className="text-sm font-semibold text-foreground">SSH</legend>}
          <div className="grid gap-4 sm:grid-cols-2">
            {pick("password", "Password login", onOff, "Off is safer. Keys keep working.")}
            {pick("pubkey", "Key login", onOff)}
            {pick("root", "Root login", [
              ["no", "Off"],
              ["prohibit-password", "Only with a key"],
              ["yes", "Also with a password"],
            ])}
            {type("users", "Who may sign in", profile ? "Not part of it" : "Everybody", "Account names, separated by commas.")}
            {sshPorts && type("ports", "Port", profile ? "Not part of it" : "22")}
            {type("tries", "Attempts per connection", profile ? "Not part of it" : "6")}
            {pick("x11", "X11 forwarding", onOff)}
          </div>
        </fieldset>
      )}
      {parts.includes("firewall") && (
        <fieldset className="space-y-4">
          {parts.length > 1 && <legend className="text-sm font-semibold text-foreground">Firewall</legend>}
          <div className="grid gap-4 sm:grid-cols-2">
            {features.includes("enable") && pick("firewall", "Firewall", onOff)}
            {features.includes("default") &&
              pick("inbound", "Connections without a rule", [
                ["deny", "Block"],
                ["allow", "Let in"],
              ])}
            {features.includes("stealth") && pick("stealth", "Stealth mode", onOff, "The device does not answer strangers who look for it.")}
          </div>
          {features.includes("rules") && (
            <div className="space-y-3">
              <h4 className="text-xs font-medium text-foreground/90">Rules made with Orbit</h4>
              {profile && draft.rules === null ? (
                <Button variant="secondary" onClick={() => onChange({ ...draft, rules: [] })}>
                  Add rules to the profile
                </Button>
              ) : (
                <RuleEditor rules={draft.rules ?? []} interfaces={interfaces} onChange={(rules) => onChange({ ...draft, rules })} />
              )}
              {profile && draft.rules !== null && (
                <Button variant="ghost" className="-ml-3" onClick={() => onChange({ ...draft, rules: null })}>
                  Leave rules out of the profile
                </Button>
              )}
            </div>
          )}
        </fieldset>
      )}
    </div>
  );
}
