"use client";

import React, { useState } from "react";
import Link from "next/link";
import { RefreshCw } from "lucide-react";
import {
  formatRelativeTime,
  type Device,
  type DeviceSecurity,
  type HelperBackup,
  type SecurityChangeSettings,
  type SecurityFinding,
  type SecurityReport,
} from "@compute-hub/api-client";
import { Badge, Button, DataRow, EmptyState, FormError, Notice, Row, Section, SegmentedControl, Select, Skeleton, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { configureCommand, helperCommand, helperLocalCommand, platformFor } from "@/lib/agent-commands";
import { absoluteTime } from "@/lib/device";
import {
  CHANGE_STATUS,
  FIREWALL_NAME,
  ROOT_LOGIN,
  SCOPE,
  SEVERITY,
  ago,
  changeOpen,
  dateText,
  describeRule,
  describeSettings,
  draftChange,
  isEmptyChange,
  reportDraft,
  type SettingsDraft,
} from "@/lib/security";
import { errorText } from "@/lib/use-automations";
import { useSecurityData } from "@/lib/use-security";
import { useApp } from "@/components/app-provider";
import { CodeBlock } from "@/components/code-block";
import { ConfirmModal, Modal } from "@/components/modal";
import { ChangeCard, Steps } from "./change-card";
import { ChangeModal, NO_HELPER } from "./change-modal";
import { Score, ScoreExplained } from "./score";
import { SettingsFields } from "./settings-fields";

type View = "status" | "ssh" | "firewall" | "network" | "system" | "helper";
type Ask = { change: SecurityChangeSettings } | { backup: HelperBackup };

const LINK = "text-foreground underline decoration-border-strong underline-offset-4 hover:decoration-foreground";
const yesNo = (v: boolean | undefined, yes = "On", no = "Off") => (v === undefined ? "Unknown" : v ? yes : no);

function Unknown({ report, part, children }: { report: SecurityReport; part: string; children: React.ReactNode }) {
  const why = report.unknown?.[part];
  return why ? <p className="py-3 text-sm text-muted-foreground">Orbit cannot see this: {why}</p> : <>{children}</>;
}

function Finding({ finding: f, onFix }: { finding: SecurityFinding; onFix?: () => void }) {
  const s = SEVERITY[f.severity];
  return (
    <li className="flex flex-col gap-3 border-b border-border py-4 sm:flex-row sm:items-start sm:justify-between sm:gap-6">
      <div className="min-w-0 space-y-1">
        <p className="flex flex-wrap items-center gap-2 text-sm font-medium text-foreground">
          {f.title}
          <Badge tone={s.tone}>{s.label}</Badge>
        </p>
        <p className="text-sm break-words text-muted-foreground">{f.detail}</p>
        <p className="text-sm break-words text-foreground">{f.advice}</p>
      </div>
      {onFix && (
        <Button variant="secondary" onClick={onFix} className="shrink-0 self-start">
          Show the fix<span className="sr-only"> for: {f.title}</span>
        </Button>
      )}
    </li>
  );
}

function Status({ data, ask, isAdmin, canFix }: { data: DeviceSecurity; ask: (a: Ask) => void; isAdmin: boolean; canFix: boolean }) {
  const { rating } = data;
  if (!rating) return null;
  return (
    <>
      <Section title={rating.findings.length > 0 ? "What could be better" : "Nothing to improve"} description={rating.findings.length === 0 ? "Everything Orbit can see is set up well." : undefined}>
        {rating.findings.length > 0 && (
          <ul>
            {rating.findings.map((f) => (
              <Finding key={f.id} finding={f} onFix={isAdmin && canFix && f.fix ? () => ask({ change: f.fix! }) : undefined} />
            ))}
          </ul>
        )}
        {rating.unchecked.length > 0 && (
          <details className="border-b border-border py-3 text-sm text-muted-foreground">
            <summary className="cursor-pointer hover:text-foreground">
              {rating.unchecked.length === 1 ? "1 part" : `${rating.unchecked.length} parts`} Orbit cannot see
            </summary>
            <ul className="mt-2 space-y-1">
              {rating.unchecked.map((u) => (
                <li key={u} className="break-words">
                  {u}
                </li>
              ))}
            </ul>
          </details>
        )}
        <ScoreExplained />
      </Section>
    </>
  );
}

function Profile({ device, data, ask, isAdmin, reload }: { device: Device; data: DeviceSecurity; ask: (a: Ask) => void; isAdmin: boolean; reload: () => void }) {
  const { toast } = useApp();
  const list = useSecurityData(() => api.listSecurityPolicies(), (p) => p.part === "policies");
  const [busy, setBusy] = useState(false);
  const policies = list.data?.policies ?? [];
  const drift = data.drift ?? [];

  const assign = async (id: string) => {
    setBusy(true);
    try {
      const next = policies.find((p) => p.id === id);
      const now = policies.find((p) => p.id === data.policy?.id);
      if (next) await api.assignSecurityPolicy(next.id, [...(next.device_ids ?? []), device.id]);
      else if (now) await api.assignSecurityPolicy(now.id, (now.device_ids ?? []).filter((d) => d !== device.id));
    } catch (err) {
      toast(errorText(err, "Could not assign the profile"), "error");
    } finally {
      setBusy(false);
      reload();
      void list.load();
    }
  };

  return (
    <Section title="Profile" description="How this device should be set up. Orbit tells you when it differs and changes nothing on its own.">
      <Row
        title={data.policy ? data.policy.name : "No profile"}
        description={data.policy ? describeSettings(data.policy.settings).join(", ") : undefined}
        action={
          isAdmin && (
            <Select aria-label="Profile of this device" className="w-40" disabled={busy || !list.data} value={data.policy?.id ?? ""} onChange={(e) => void assign(e.target.value)}>
              <option value="">No profile</option>
              {policies.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </Select>
          )
        }
      />
      {data.policy && data.report && (
        <div className="space-y-3 pt-4">
          {drift.length === 0 ? (
            <p className="text-sm text-muted-foreground">The device matches its profile, as far as Orbit can see.</p>
          ) : (
            <>
              <p className="text-sm text-foreground">
                {drift.length === 1 ? "One setting differs" : `${drift.length} settings differ`} from the profile:
              </p>
              <Steps steps={drift} />
              {isAdmin && data.drift_fix && !isEmptyChange(data.drift_fix) && (
                <Button variant="secondary" onClick={() => ask({ change: data.drift_fix! })}>
                  Show the change
                </Button>
              )}
            </>
          )}
        </div>
      )}
    </Section>
  );
}

/** The present settings as a form. Only what is touched becomes a change. */
function EditModal({ device, report, part, onClose, onNext }: { device: Device; report: SecurityReport; part: "ssh" | "firewall"; onClose: () => void; onNext: (c: SecurityChangeSettings) => void }) {
  const [base] = useState<SettingsDraft>(() => reportDraft(report));
  const [draft, setDraft] = useState(base);
  const [error, setError] = useState("");
  const fw = report.firewall;
  return (
    <Modal
      open
      onClose={onClose}
      title={part === "ssh" ? `SSH on ${device.name}` : `Firewall of ${device.name}`}
      description="Orbit shows you the exact change before anything happens."
      className="sm:max-w-xl"
      footer={
        <>
          <Button variant="outline" onClick={onClose} className="w-full sm:w-auto">
            Cancel
          </Button>
          <Button type="submit" form="security-edit" className="w-full sm:w-auto">
            Show the change
          </Button>
        </>
      }
    >
      <form
        id="security-edit"
        className="space-y-5"
        onSubmit={(e) => {
          e.preventDefault();
          const next = draftChange(base, draft);
          if (next.error) return setError(next.error);
          if (isEmptyChange(next.change)) return setError("Nothing is different yet.");
          onNext(next.change);
        }}
      >
        {part === "firewall" && fw && !fw.complete && fw.features?.includes("rules") && (
          <Notice title="Orbit cannot see the present rules.">Only an administrator can. Rules that Orbit made earlier are replaced by the ones below; all others stay.</Notice>
        )}
        <SettingsFields
          parts={[part]}
          draft={draft}
          onChange={(d) => {
            setDraft(d);
            setError("");
          }}
          sshPorts={report.os !== "darwin"}
          features={fw?.features ?? []}
          interfaces={(device.metrics?.interfaces ?? []).filter((i) => i.up).map((i) => i.name)}
        />
        <FormError>{error}</FormError>
      </form>
    </Modal>
  );
}

function Ssh({ device, data, report, onEdit, isAdmin }: { device: Device; data: DeviceSecurity; report: SecurityReport; onEdit?: () => void; isAdmin: boolean }) {
  const { ssh } = report;
  const c = ssh?.config;
  const keys = report.keys ?? [];
  const platform = platformFor(device.os);
  return (
    <>
      <Section
        title="SSH server"
        action={
          onEdit &&
          c && (
            <Button variant="secondary" onClick={onEdit}>
              Change
            </Button>
          )
        }
      >
        {ssh && !ssh.installed ? (
          <p className="py-3 text-sm text-muted-foreground">No SSH server is installed, so nobody can sign in this way.</p>
        ) : (
          <Unknown report={report} part="ssh">
            <dl className="divide-y divide-border border-b border-border">
              <DataRow label="Server">{ssh?.running ? "Running" : "Off"}</DataRow>
              {c && (
                <>
                  <DataRow label="Password login">{yesNo(c.password_auth)}</DataRow>
                  <DataRow label="Key login">{yesNo(c.pubkey_auth)}</DataRow>
                  <DataRow label="Root login">{ROOT_LOGIN[c.root_login] ?? c.root_login}</DataRow>
                  <DataRow label="Who may sign in">
                    <span className="break-words">{c.allow_users?.length ? c.allow_users.join(", ") : "Everybody"}</span>
                  </DataRow>
                  <DataRow label="Port">{c.ports?.join(", ") || "22"}</DataRow>
                  <DataRow label="Attempts per connection">{c.max_auth_tries}</DataRow>
                  <DataRow label="X11 forwarding">{yesNo(c.x11_forwarding)}</DataRow>
                </>
              )}
            </dl>
          </Unknown>
        )}
      </Section>
      <Section
        title="Keys that open this device"
        description={`For the account ${report.user}.`}
        action={
          <Link href="/security#keys" className={cn("text-sm", LINK)}>
            Manage keys
          </Link>
        }
      >
        <Unknown report={report} part="keys">
          {keys.length === 0 && <p className="py-3 text-sm text-muted-foreground">None.</p>}
          {keys.map((k) => (
            <Row
              key={k.fingerprint}
              title={k.comment || "Key without a name"}
              description={<span className="font-mono text-xs break-all">{k.fingerprint}</span>}
              action={<Badge tone={k.managed ? "accent" : "neutral"}>{k.managed ? "From Orbit" : "Added on the device"}</Badge>}
            />
          ))}
        </Unknown>
        {!data.ssh_keys && isAdmin && (
          <div className="space-y-2 pt-4">
            <p className="text-sm text-muted-foreground">Orbit may not add keys here yet. To allow it, run this once on the device:</p>
            <CodeBlock value={configureCommand(platform, { sshKeys: true })} title={platform === "windows" ? "PowerShell on the device" : "Terminal on the device"} />
          </div>
        )}
      </Section>
    </>
  );
}

function Firewall({ report, onEdit }: { report: SecurityReport; onEdit?: () => void }) {
  const f = report.firewall;
  return (
    <>
      <Section
        title="Firewall"
        action={
          onEdit &&
          f && (
            <Button variant="secondary" onClick={onEdit}>
              Change
            </Button>
          )
        }
      >
        <Unknown report={report} part="firewall">
          {f && (
            <>
              <dl className="divide-y divide-border border-b border-border">
                <DataRow label="Kind">{FIREWALL_NAME[f.engine] ?? f.engine}</DataRow>
                <DataRow label="State">{yesNo(f.enabled)}</DataRow>
                {f.default_inbound && <DataRow label="Connections without a rule">{f.default_inbound === "deny" ? "Blocked" : "Let in"}</DataRow>}
                {f.stealth !== undefined && <DataRow label="Stealth mode">{yesNo(f.stealth)}</DataRow>}
              </dl>
              {f.note && <p className="pt-3 text-sm text-muted-foreground">{f.note}</p>}
            </>
          )}
        </Unknown>
      </Section>
      {f?.features?.includes("rules") && (
        <Section title="Rules made with Orbit">
          {(f.rules ?? []).map((r) => (
            <Row key={r.id} title={describeRule(r)} description={r.label} />
          ))}
          {!f.rules?.length && <p className="py-3 text-sm text-muted-foreground">{f.complete ? "None." : "Only an administrator of the device can see them. The helper makes them visible here."}</p>}
        </Section>
      )}
      {Boolean(f?.foreign?.length) && (
        <Section title="Other rules" description="Made on the device or by other programs. Orbit never changes them.">
          <ul className="divide-y divide-border border-b border-border font-mono text-xs">
            {f!.foreign!.map((r, i) => (
              <li key={i} className="py-2.5 break-words text-foreground">
                {r}
              </li>
            ))}
          </ul>
        </Section>
      )}
    </>
  );
}

function Network({ device, report }: { device: Device; report: SecurityReport }) {
  const [all, setAll] = useState(false);
  // One program often listens on several addresses; the widest one counts.
  const rank = ["public", "any", "lan", "tailnet", "loopback"];
  const ports = [...(report.ports ?? [])]
    .sort((a, b) => rank.indexOf(a.scope) - rank.indexOf(b.scope) || a.port - b.port)
    .filter((p, i, l) => l.findIndex((x) => x.port === p.port && x.process === p.process) === i);
  const open = ports.filter((p) => SCOPE[p.scope]?.open ?? true);
  const shown = all ? ports : open;
  const t = report.tailscale;
  const nets = (device.metrics?.interfaces ?? []).filter((i) => i.up);
  const online = (t?.peers ?? []).filter((p) => p.online);
  return (
    <>
      <Section
        title="Programs that accept connections"
        description={`${report.public_ip ? "This device has a public address, so the internet can reach it directly." : "This device has no public address; your router stands in front of it."} ${
          report.firewall?.enabled ? "Its firewall may still keep connections to these ports out." : ""
        }`.trim()}
      >
        <Unknown report={report} part="ports">
          {shown.map((p) => (
            <Row
              key={`${p.port}-${p.process}-${p.scope}`}
              title={
                <>
                  Port <span className="tabular-nums">{p.port}</span>
                </>
              }
              description={p.process}
              action={<Badge tone={p.scope === "public" || (p.scope === "any" && report.public_ip) ? "danger" : SCOPE[p.scope]?.open ? "warning" : "neutral"}>{SCOPE[p.scope]?.label ?? p.scope}</Badge>}
            />
          ))}
          {shown.length === 0 && <p className="py-3 text-sm text-muted-foreground">Nothing can be reached from the network.</p>}
          {ports.length > open.length && (
            <Button variant="ghost" className="mt-2 -ml-3" onClick={() => setAll((v) => !v)}>
              {all ? "Show open ports only" : `Show ${ports.length - open.length} private ${ports.length - open.length === 1 ? "port" : "ports"}`}
            </Button>
          )}
        </Unknown>
      </Section>

      {(report.opened ?? []).length > 0 && (
        <Section title="Apps open beyond the tailnet" description="An administrator opened these. Change it on the page of the app, under Details.">
          {report.opened!.map((o) => (
            <Row
              key={`${o.port}/${o.protocol}`}
              title={o.name}
              description={`Port ${o.port}, ${o.protocol.toUpperCase()}`}
              action={<Badge tone="warning">{o.reach === "public" ? "Everybody" : "Home network"}</Badge>}
            />
          ))}
        </Section>
      )}

      <Section title="Tailscale">
        <Unknown report={report} part="tailscale">
          {!t?.installed ? (
            <p className="py-3 text-sm text-muted-foreground">Not installed.</p>
          ) : (
            <>
              <dl className="divide-y divide-border border-b border-border">
                <DataRow label="Connection">{t.state === "Running" ? "Connected" : t.state || "Unknown"}</DataRow>
                {t.version && <DataRow label="Version">{t.version}</DataRow>}
                <DataRow label="Sign-in valid until">{t.key_expiry ? <span title={absoluteTime(t.key_expiry)}>{dateText(t.key_expiry)}</span> : "No end date"}</DataRow>
                {t.ssh !== undefined && <DataRow label="Tailscale SSH">{yesNo(t.ssh)}</DataRow>}
                <DataRow label="Open to the internet (Funnel)">
                  <span className={cn("break-all", t.funnel?.length && "text-warning")}>{t.funnel?.length ? t.funnel.join(", ") : "Nothing"}</span>
                </DataRow>
                <DataRow label="Shared in your network (Serve)">
                  <span className="break-all">{t.served?.length ? t.served.join(", ") : "Nothing"}</span>
                </DataRow>
                <DataRow label="Devices online now">
                  <span className="break-words">{online.length ? online.map((p) => (p.path ? `${p.name} (${p.path})` : p.name)).join(", ") : "None"}</span>
                </DataRow>
              </dl>
              {(t.health ?? []).map((h) => (
                <Notice key={h} className="pt-3" title="Tailscale says:">
                  {h}
                </Notice>
              ))}
            </>
          )}
        </Unknown>
      </Section>

      <Section title="Network adapters">
        {nets.length === 0 && <p className="py-3 text-sm text-muted-foreground">None reported.</p>}
        {nets.map((i) => (
          <Row
            key={i.name}
            title={i.name}
            description={i.ipv4?.length ? i.ipv4.map((a) => `${a.ip}/${a.prefix}`).join(", ") : "No address"}
            action={
              <span className="text-sm text-muted-foreground">
                {i.kind}
                {i.default_route && ", main connection"}
              </span>
            }
          />
        ))}
      </Section>
    </>
  );
}

function System({ report }: { report: SecurityReport }) {
  const { updates: u, logins: l, privileged: p, protection } = report;
  const names = {
    darwin: ["FileVault", "System Integrity Protection", "Gatekeeper"],
    windows: ["Disk encryption (BitLocker)", "User Account Control", "Real-time virus protection"],
  }[report.os] ?? ["Disk encryption", "AppArmor or SELinux", ""];
  const guards: [string, boolean | undefined][] = [
    [names[0], protection.disk_encryption],
    [names[1], protection.system_integrity],
    [names[2], protection.program_check],
    ["Secure Boot", protection.secure_boot],
  ];
  return (
    <>
      <Section title="Updates">
        <Unknown report={report} part="updates">
          {u && (
            <dl className="divide-y divide-border border-b border-border">
              <DataRow label="Waiting">{u.total === 0 ? "None" : u.security !== undefined ? `${u.total}, ${u.security} for security` : u.total}</DataRow>
              {Boolean(u.items?.length) && (
                <DataRow label="Among them">
                  <span className="break-words">{u.items!.slice(0, 5).join(", ")}</span>
                </DataRow>
              )}
              {u.automatic !== undefined && <DataRow label="Installed automatically">{u.automatic ? "Yes" : "No"}</DataRow>}
              <DataRow label="Restart needed">{u.reboot ? "Yes" : "No"}</DataRow>
              {u.checked_at && <DataRow label="Last search">{formatRelativeTime(u.checked_at)}</DataRow>}
            </dl>
          )}
        </Unknown>
      </Section>
      <Section title="Protection">
        <dl className="divide-y divide-border border-b border-border">
          {guards
            .filter(([name]) => name)
            .map(([name, on]) => (
              <DataRow key={name} label={name}>
                <span className={cn(on === false && "text-warning", on === undefined && "font-normal text-muted-foreground")}>{yesNo(on)}</span>
              </DataRow>
            ))}
        </dl>
      </Section>
      <Section title="Failed sign-ins" description="In the last 24 hours.">
        <Unknown report={report} part="logins">
          {l && l.failed === 0 && <p className="py-3 text-sm text-muted-foreground">None.</p>}
          {l && l.failed > 0 && !l.sources?.length && <p className="py-3 text-sm text-foreground">{l.failed}</p>}
          {(l?.sources ?? []).map((s) => (
            <Row key={`${s.address}-${s.user}`} title={s.address || "On the device itself"} description={s.user && `As ${s.user}`} action={<span className="text-sm tabular-nums">{s.count}</span>} />
          ))}
        </Unknown>
      </Section>
      <Section title="Signed in now">
        <Unknown report={report} part="sessions">
          {!report.sessions?.length && <p className="py-3 text-sm text-muted-foreground">Nobody.</p>}
          {(report.sessions ?? []).map((s, i) => (
            <Row key={i} title={s.user} description={s.from ? `From ${s.from}` : "On the device itself"} action={<span className="text-sm text-muted-foreground">{s.line}</span>} />
          ))}
        </Unknown>
      </Section>
      <Section title="Accounts">
        <Unknown report={report} part="accounts">
          {(report.accounts ?? []).map((a) => (
            <Row key={a.name} title={a.name} action={a.admin ? <Badge tone="accent">Administrator</Badge> : <span className="text-sm text-muted-foreground">Standard</span>} />
          ))}
        </Unknown>
      </Section>
      <Section title="Programs with full rights" description="Those that do not belong to the system.">
        <Unknown report={report} part="privileged">
          <p className="border-b border-border py-3 text-sm break-words text-foreground">{p?.other?.length ? p.other.join(", ") : "None."}</p>
          {p && <p className="pt-2 text-sm text-muted-foreground">{p.total} programs run with full rights in total.</p>}
        </Unknown>
      </Section>
    </>
  );
}

const AREA: Record<string, string> = { ssh: "SSH", firewall: "Firewall" };

function Helper({ device, data, report, ask, isAdmin, reload }: { device: Device; data: DeviceSecurity; report: SecurityReport; ask: (a: Ask) => void; isAdmin: boolean; reload: () => void }) {
  const { toast } = useApp();
  const [off, setOff] = useState(false);
  const [busy, setBusy] = useState(false);
  const h = report.helper;
  const st = h.status;
  const platform = platformFor(device.os);
  const place = platform === "windows" ? "PowerShell on the device" : "Terminal on the device";
  const sameKey = st?.key_id === data.key_id;

  const turnOff = async () => {
    setBusy(true);
    try {
      await api.turnHelperOff(device.id);
      toast("The helper refuses all changes now", "success");
      setOff(false);
    } catch (err) {
      toast(errorText(err, "The helper was not turned off"), "error");
    } finally {
      setBusy(false);
      reload();
    }
  };

  return (
    <>
      <Section
        title="The helper"
        description="An optional program with administrator rights that can change SSH and the firewall, and nothing else. The Orbit agent itself never gets such rights."
        action={
          isAdmin &&
          st?.enabled && (
            <Button variant="danger-ghost" onClick={() => setOff(true)}>
              Turn off
            </Button>
          )
        }
      >
        {!h.installed ? (
          <div className="space-y-3 pt-4">
            <p className="text-sm text-muted-foreground">
              Not installed. {platform === "windows" ? "Orbit shows everything without it, but changes need it." : "Without it you apply each change by hand, with one command on the device."}{" "}
              {data.helper_available ? "To install it, run this on the device; it asks for your administrator password:" : NO_HELPER}
            </p>
            {data.helper_available && <CodeBlock value={helperCommand(platform, "setup")} title={place} />}
            {data.helper_available && <p className="text-sm text-muted-foreground">
              Add <code className="font-mono text-foreground">--allow ssh</code> or <code className="font-mono text-foreground">--allow firewall</code> to permit only one of them. While installing, compare
              the server key with this one: <code className="font-mono text-foreground">{data.key_id}</code>
            </p>}
          </div>
        ) : !st ? (
          <p className="py-3 text-sm text-warning">It is installed but does not answer{h.error ? `: ${h.error}` : "."}</p>
        ) : (
          <>
            <dl className="divide-y divide-border border-b border-border">
              <DataRow label="State">{st.enabled ? "Accepts changes from this server" : "Turned off"}</DataRow>
              <DataRow label="May change">{st.allow.length ? st.allow.map((a) => AREA[a] ?? a).join(", ") : "Nothing"}</DataRow>
              <DataRow label="Less safe settings">{st.allow_weaken ? "Allowed" : "Refused"}</DataRow>
              <DataRow label="Server key" mono>
                <span className={cn("break-all", !sameKey && "text-danger")}>{st.key_id}</span>
              </DataRow>
              <DataRow label="Version">{st.version}</DataRow>
            </dl>
            {!sameKey && (
              <Notice tone="danger" className="pt-3" title="The helper trusts another server.">
                This server has the key {data.key_id}. Install the helper again on the device if you moved Orbit; otherwise find out who installed it.
              </Notice>
            )}
            <details className="pt-3 text-sm text-muted-foreground" open={!st.enabled}>
              <summary className="cursor-pointer hover:text-foreground">Change this on the device</summary>
              <div className="mt-3 space-y-3">
                <p>Only somebody at the device can give the helper more rights. Orbit can only turn it off.</p>
                <CodeBlock
                  title={place}
                  value={[
                    !st.enabled && helperLocalCommand(platform, "enable"),
                    helperLocalCommand(platform, "policy --allow ssh,firewall"),
                    helperLocalCommand(platform, `policy --allow-weaken=${st.allow_weaken ? "false" : "true"}`),
                    helperCommand(platform, "remove"),
                  ]
                    .filter(Boolean)
                    .join("\n")}
                />
              </div>
            </details>
          </>
        )}
      </Section>

      {st && (
        <Section title="Backups" description="The helper saves the settings before every change. They stay on the device.">
          {!st.backups?.length && <p className="py-3 text-sm text-muted-foreground">None yet.</p>}
          {(st.backups ?? []).map((b) => (
            <Row
              key={b.id}
              title={<time dateTime={b.created_at}>{absoluteTime(b.created_at)}</time>}
              description={`${b.areas.map((a) => AREA[a] ?? a).join(", ")}. ${b.summary}`}
              action={
                isAdmin &&
                st.enabled &&
                sameKey && (
                  <Button variant="secondary" onClick={() => ask({ backup: b })}>
                    Go back<span className="sr-only"> to {absoluteTime(b.created_at)}</span>
                  </Button>
                )
              }
            />
          ))}
        </Section>
      )}

      <ConfirmModal
        open={off}
        onClose={() => setOff(false)}
        onConfirm={() => void turnOff()}
        busy={busy}
        title={`Turn the helper off on ${device.name}?`}
        description="It then refuses every change. Only somebody at the device can turn it on again."
        confirmLabel="Turn off"
      />
    </>
  );
}

/** Everything about the security of one device: state, settings, and changes that undo themselves. */
export function DeviceSecurityPanel({ device }: { device: Device }) {
  const { user, toast, may } = useApp();
  const isAdmin = user?.role === "admin";
  const { data, error, load, setData } = useSecurityData(() => api.getDeviceSecurity(device.id), (p) => p.device_id === device.id || p.part === "policies");
  const [view, setView] = useState<View>("status");
  const [ask, setAsk] = useState<Ask | null>(null);
  const [edit, setEdit] = useState<"ssh" | "firewall" | null>(null);
  const [scanning, setScanning] = useState(false);

  if (!may("security", device.id)) return <EmptyState title="Not for you" description="An access rule in Orbit keeps the security settings of this device to others." />;
  if (error && !data) return <p className="text-sm text-warning">{error}</p>;
  if (!data) {
    return (
      <div className="space-y-3" role="status" aria-label="Loading">
        <Skeleton className="h-12 w-60" />
        <Skeleton className="h-40" />
      </div>
    );
  }
  if (!data.supported && !data.report) {
    return <EmptyState title="Update the agent first" description="The agent on this device is too old to describe its security. You find the update under Settings, Updates and backup." />;
  }

  const scan = async () => {
    setScanning(true);
    try {
      setData(await api.scanDevice(device.id));
    } catch (err) {
      toast(errorText(err, "The device could not be checked"), "error");
    } finally {
      setScanning(false);
    }
  };
  const online = device.status === "online";
  const { report, rating } = data;
  const open = data.changes.find((c) => changeOpen(c.status));
  const past = data.changes.filter((c) => !changeOpen(c.status));
  const start = (a: Ask) => (open ? toast("Finish the open change first", "info") : setAsk(a));
  const mayEdit = (part: "ssh" | "firewall") => (isAdmin ? () => (open ? toast("Finish the open change first", "info") : setEdit(part)) : undefined);

  return (
    <div className="space-y-8">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <Score score={rating?.score ?? 0} grade={rating?.grade ?? ""} size="lg" />
          <p className="text-sm text-muted-foreground">
            {report ? (
              <>
                Checked <span title={absoluteTime(report.collected_at)}>{ago(report.collected_at)}</span>
              </>
            ) : online ? (
              "The first check takes a moment."
            ) : (
              "The device is checked once it is online."
            )}
          </p>
        </div>
        {data.supported && (
          <Button variant="secondary" loading={scanning} disabled={!online} onClick={() => void scan()}>
            <RefreshCw className="h-3.5 w-3.5" /> Check now
          </Button>
        )}
      </div>

      {open && <ChangeCard change={open} onChanged={() => void load()} />}

      {report && (
        <>
          <SegmentedControl<View>
            label="Part"
            size="md"
            value={view}
            onChange={setView}
            options={[
              { value: "status", label: "Overview" },
              { value: "ssh", label: "SSH" },
              { value: "firewall", label: "Firewall" },
              { value: "network", label: "Network" },
              { value: "system", label: "System" },
              { value: "helper", label: "Helper" },
            ]}
          />
          <div className="space-y-10">
            {view === "status" && (
              <>
                <Status data={data} ask={start} isAdmin={isAdmin} canFix={!open} />
                <Profile device={device} data={data} ask={start} isAdmin={isAdmin} reload={() => void load()} />
                {past.length > 0 && (
                  <Section title="Past changes">
                    {past.map((c) => (
                      <Row
                        key={c.id}
                        title={c.steps.length ? c.steps.map((s) => `${s.setting}: ${s.to}`).join(", ") : c.kind === "restore" ? "Going back to a backup" : "Change"}
                        description={
                          <>
                            <time dateTime={c.created_at} title={absoluteTime(c.created_at)}>
                              {formatRelativeTime(c.created_at)}
                            </time>
                            , {c.requested_by}. {c.message}
                          </>
                        }
                        action={<Badge tone={CHANGE_STATUS[c.status].tone}>{CHANGE_STATUS[c.status].label}</Badge>}
                      />
                    ))}
                  </Section>
                )}
              </>
            )}
            {view === "ssh" && <Ssh device={device} data={data} report={report} onEdit={mayEdit("ssh")} isAdmin={isAdmin} />}
            {view === "firewall" && <Firewall report={report} onEdit={mayEdit("firewall")} />}
            {view === "network" && <Network device={device} report={report} />}
            {view === "system" && <System report={report} />}
            {view === "helper" && <Helper device={device} data={data} report={report} ask={start} isAdmin={isAdmin} reload={() => void load()} />}
          </div>
        </>
      )}

      {edit && report && (
        <EditModal
          device={device}
          report={report}
          part={edit}
          onClose={() => setEdit(null)}
          onNext={(change) => {
            setEdit(null);
            setAsk({ change });
          }}
        />
      )}
      {ask && (
        <ChangeModal
          device={device}
          {...ask}
          helperAvailable={data.helper_available}
          onClose={() => setAsk(null)}
          onStarted={() => {
            setAsk(null);
            void load();
          }}
        />
      )}
    </div>
  );
}
