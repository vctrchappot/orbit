"use client";

import React, { useCallback, useEffect, useRef, useState } from "react";
import { ChevronDown, Plus, X } from "lucide-react";
import type { Device, WorkloadAccount } from "@compute-hub/api-client";
import { Button, Field, FormError, Input, Section, Select, cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import {
  allFolders, STOP_SIGNALS, emptyContainer, freeName, imageName, looksSecret, newId, opening, openingName, slug, toRequest, withImage,
  type AppDraft, type ContainerDraft, type Setting,
} from "@/lib/own-app";
import { errorText } from "@/lib/use-automations";
import { SaveTemplate } from "@/components/apps/own-templates";
import { Placement } from "@/components/apps/placement";
import { PasswordInput, SecretInput } from "@/components/secret-fields";

const plain = { autoCapitalize: "none", autoCorrect: "off", spellCheck: false, autoComplete: "off" } as const;
const mb = (n: number) => (n >= 1024 ? `${Math.round((n / 1024) * 10) / 10} GB` : `${n} MB`);

type Look = { busy: true } | { error: string } | { found: string };

function RemoveButton({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <Button variant="ghost" size="icon-sm" aria-label={label} title={label} onClick={onClick} className="shrink-0">
      <X className="h-4 w-4" />
    </Button>
  );
}

function AddButton({ children, onClick }: { children: React.ReactNode; onClick: () => void }) {
  return (
    <Button variant="ghost" size="xs" onClick={onClick} className="-ml-2">
      <Plus className="h-3.5 w-3.5" /> {children}
    </Button>
  );
}

function Group({ title, hint, children }: { title: string; hint?: string; children: React.ReactNode }) {
  return (
    <fieldset className="space-y-2">
      <legend className="text-sm font-medium text-foreground">{title}</legend>
      {hint && <p className="max-w-prose text-xs leading-relaxed text-muted-foreground">{hint}</p>}
      {children}
    </fieldset>
  );
}

function SettingRow({ s, secrets, onChange, onRemove }: { s: Setting; secrets: { id: string; label: string }[]; onChange: (s: Setting) => void; onRemove: () => void }) {
  const kind = s.kind === "shared" ? `from:${s.from}` : s.kind;
  const others = secrets.filter((x) => x.id !== s.id);
  return (
    <li className="grid grid-cols-[1fr_auto] items-center gap-2 sm:grid-cols-[minmax(0,5fr)_minmax(0,3fr)_minmax(0,6fr)_auto]">
      <Input
        {...plain}
        aria-label="Name of the setting"
        placeholder="NAME"
        value={s.env}
        className="font-mono"
        onChange={(e) => onChange({ ...s, env: e.target.value.trim(), kind: s.kind === "text" && !s.value && looksSecret(e.target.value) ? "secret" : s.kind })}
      />
      <Select
        aria-label={`Kind of ${s.env || "setting"}`}
        value={kind}
        className="max-sm:col-start-1"
        onChange={(e) => {
          const v = e.target.value;
          onChange(v.startsWith("from:") ? { ...s, kind: "shared", from: v.slice(5), value: "", saved: undefined } : { ...s, kind: v as "text" | "secret", from: undefined, value: s.kind === "secret" ? "" : s.value, saved: v === "secret" ? s.saved : undefined });
        }}
      >
        <option value="text">Text</option>
        <option value="secret">Secret</option>
        {others.map((o) => (
          <option key={o.id} value={`from:${o.id}`}>
            Same as {o.label}
          </option>
        ))}
      </Select>
      <div className="max-sm:col-start-1">
        {s.kind === "text" && <Input {...plain} aria-label={`Value of ${s.env || "setting"}`} placeholder="Value" value={s.value} onChange={(e) => onChange({ ...s, value: e.target.value })} />}
        {s.kind === "secret" && (
          <SecretInput
            aria-label={`Secret value of ${s.env || "setting"}`}
            placeholder={s.saved ? "Saved. Fill in to replace it." : "Empty: Orbit makes one up"}
            value={s.value}
            onChange={(e) => onChange({ ...s, value: e.target.value })}
          />
        )}
      </div>
      <div className="max-sm:col-start-2 max-sm:row-start-1">
        <RemoveButton label={`Remove ${s.env || "setting"}`} onClick={onRemove} />
      </div>
    </li>
  );
}

function ContainerFields({
  c, draft, look, lifecycle, onChange, onLookUp, onRemove,
}: {
  /** The agent knows restart policies and stop signals. */
  lifecycle: boolean;
  c: ContainerDraft;
  draft: AppDraft;
  look?: Look;
  onChange: (change: Partial<ContainerDraft>) => void;
  onLookUp: () => void;
  onRemove?: () => void;
}) {
  const several = draft.containers.length > 1;
  const first = draft.containers[0].id === c.id;
  const hint = (text: string) => (first ? text : undefined); // once is enough
  const [more, setMore] = useState(false);
  const id = (part: string) => `${c.id}-${part}`;
  const secrets = draft.containers.flatMap((x) => x.settings.filter((s) => s.kind === "secret" && s.env).map((s) => ({ id: s.id, label: x.id === c.id ? s.env : `${x.name}: ${s.env}` })));
  const replace = <T,>(list: T[], i: number, item: T) => list.map((x, n) => (n === i ? item : x));
  const without = <T,>(list: T[], i: number) => list.filter((_, n) => n !== i);

  // Next to the reason when there is one, otherwise with the other limits.
  const prominent = c.root || c.asRoot;
  const rootChoice = (
    <label className="flex max-w-prose cursor-pointer items-start gap-2 text-sm text-foreground">
      <input type="checkbox" className="mt-0.5" checked={c.asRoot} onChange={(e) => onChange({ asRoot: e.target.checked, user: !e.target.checked && c.root && !c.user ? "1000" : c.user })} />
      <span>
        Let it run as root inside its container
        <span className="block text-muted-foreground">
          Only for images that do not work otherwise. It is not root on your device, but the protection is weaker: if it breaks out of its container, it can reach the data of all your apps.
        </span>
      </span>
    </label>
  );

  const body = (
    <div className="space-y-6 pt-4 pb-6">
      <Field
        label="Image"
        htmlFor={id("image")}
        hint={
          look && "busy" in look ? (
            "Asking the registry…"
          ) : look && "error" in look ? (
            <span className="text-danger">{look.error}</span>
          ) : look && "found" in look ? (
            look.found
          ) : c.image ? (
            "This exact version is installed. To change it, enter a name with a version, such as grafana/grafana:13."
          ) : (
            "The name from its website or from Docker Hub, such as grafana/grafana:12."
          )
        }
      >
        <Input
          id={id("image")}
          {...plain}
          required
          className="font-mono"
          placeholder="grafana/grafana"
          value={c.typed}
          onChange={(e) => onChange({ typed: e.target.value, image: "" })}
          onBlur={onLookUp}
          onKeyDown={(e) => {
            if (e.key !== "Enter") return;
            e.preventDefault();
            onLookUp();
          }}
        />
      </Field>
      {prominent && (
        <div className="space-y-3">
          {c.root && !c.asRoot && (
            <p className="flex max-w-prose items-start gap-3 text-sm text-foreground">
              <span aria-hidden className="mt-1.5 h-2 w-2 shrink-0 rounded-[2px] bg-warning" />
              This image wants to run as root. Orbit starts it as user {c.user || "1000"} instead. Many apps accept that, some do not start. If it does not, its log often names a folder that has to be kept below.
            </p>
          )}
          {rootChoice}
        </div>
      )}

      <Group title="Who can reach it" hint={hint("Open ports are for your own devices on Tailscale only. Once the app runs, you can open single ones to your home network or everybody on its page. Game and voice servers often need UDP; their instructions say so.")}>
        <ul className="space-y-2">
          {c.openings.map((o, i) => (
            <li key={i} className="flex flex-wrap items-center gap-x-2 gap-y-2 text-sm text-foreground">
              <span className="text-muted-foreground">Port</span>
              <Input aria-label="Port in the container" inputMode="numeric" className="w-20" value={o.container} onChange={(e) => onChange({ openings: replace(c.openings, i, { ...o, container: e.target.value }) })} />
              <span className="text-muted-foreground">as</span>
              <Input aria-label="Port on the device" inputMode="numeric" className="w-20" value={o.port} onChange={(e) => onChange({ openings: replace(c.openings, i, { ...o, port: e.target.value }) })} />
              <Select
                aria-label={`What port ${o.container} is for`}
                className="w-40"
                value={o.udp ? "udp" : o.web ? "web" : "tcp"}
                onChange={(e) => {
                  const [web, udp] = [e.target.value === "web", e.target.value === "udp"];
                  onChange({ openings: replace(c.openings, i, { ...o, web, udp, name: openingName(o.container, web, udp) }) });
                }}
              >
                <option value="web">Web page</option>
                <option value="tcp">Other, TCP</option>
                <option value="udp">Other, UDP</option>
              </Select>
              <span className="ml-auto">
                <RemoveButton label={`Close port ${o.container}`} onClick={() => onChange({ openings: without(c.openings, i) })} />
              </span>
            </li>
          ))}
        </ul>
        {c.openings.length === 0 && <p className="text-sm text-muted-foreground">{several ? "Only the other containers of this app." : "Nobody."}</p>}
        <AddButton onClick={() => onChange({ openings: [...c.openings, { ...opening(8080), container: "", port: "" }] })}>Open a port</AddButton>
      </Group>

      <Group title="Settings" hint={hint("Its environment variables. The website of the app says which it knows. Secrets go straight to the device and are never shown again.")}>
        <ul className="space-y-3 sm:space-y-2">
          {c.settings.map((s, i) => (
            <SettingRow
              key={s.id}
              s={s}
              secrets={secrets}
              onChange={(x) => onChange({ settings: replace(c.settings, i, x) })}
              onRemove={() => onChange({ settings: without(c.settings, i) })}
            />
          ))}
        </ul>
        <AddButton onClick={() => onChange({ settings: [...c.settings, { id: newId(), env: "", kind: "text", value: "" }] })}>Add a setting</AddButton>
      </Group>

      <Group title="Folders to keep" hint={hint("Everything else is lost when the app stops. Folders start empty.")}>
        <ul className="space-y-2">
          {c.folders.map((f, i) => (
            <li key={i} className="flex items-center gap-2">
              <Input {...plain} aria-label="Folder in the container" placeholder="/data" className="font-mono" value={f.path} onChange={(e) => onChange({ folders: replace(c.folders, i, { ...f, path: e.target.value }) })} />
              <RemoveButton label={`Do not keep ${f.path || "this folder"}`} onClick={() => onChange({ folders: without(c.folders, i) })} />
            </li>
          ))}
        </ul>
        {c.image && c.folders.length === 0 && (
          <p className="max-w-prose text-sm text-warning">Nothing is kept. If the app stores something, add the folder that its instructions name under volumes.</p>
        )}
        <AddButton onClick={() => onChange({ folders: [...c.folders, { name: freeName("data", allFolders(draft)), path: "" }] })}>Add a folder</AddButton>
      </Group>

      <div>
        <button type="button" aria-expanded={more} onClick={() => setMore(!more)} className="-ml-1 inline-flex items-center gap-1.5 rounded-md px-1 py-1 text-sm text-muted-foreground hover:text-foreground">
          <ChevronDown className={cn("h-3.5 w-3.5 transition-transform", !more && "-rotate-90")} /> Limits and more
        </button>
        {more && (
          <div className="mt-3 space-y-4">
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
              <Field label="Memory in MB" htmlFor={id("memory")}>
                <Input id={id("memory")} inputMode="numeric" value={c.memory} onChange={(e) => onChange({ memory: e.target.value })} />
              </Field>
              <Field label="Processor cores" htmlFor={id("cpus")}>
                <Input id={id("cpus")} inputMode="decimal" value={c.cpus} onChange={(e) => onChange({ cpus: e.target.value })} />
              </Field>
              <Field label="User number" htmlFor={id("user")}>
                <Input id={id("user")} inputMode="numeric" disabled={c.asRoot} placeholder={c.asRoot ? "root" : "From the image"} value={c.asRoot ? "" : c.user} onChange={(e) => onChange({ user: e.target.value })} />
              </Field>
              <Field label="Name" htmlFor={id("name")}>
                <Input id={id("name")} {...plain} value={c.name} onChange={(e) => onChange({ name: e.target.value })} onBlur={() => onChange({ name: slug(c.name) || "app" })} />
              </Field>
            </div>
            {several && <p className="text-xs text-muted-foreground">The other containers reach it under its name.</p>}
            <Field label="Command" htmlFor={id("args")} hint="Only if the instructions of the app ask for one.">
              <Input id={id("args")} {...plain} className="font-mono" value={c.args} onChange={(e) => onChange({ args: e.target.value })} />
            </Field>
            <Field label="Health check" htmlFor={id("health")} hint="A program inside the container that ends well while the app works. Without one, it counts as running as soon as it has started.">
              <Input id={id("health")} {...plain} className="font-mono" value={c.health} onChange={(e) => onChange({ health: e.target.value })} />
            </Field>
            {c.health.trim() && (
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                <Field label="Check every, seconds" htmlFor={id("interval")}>
                  <Input id={id("interval")} inputMode="numeric" placeholder="30" value={c.healthInterval} onChange={(e) => onChange({ healthInterval: e.target.value })} />
                </Field>
                <Field label="Time to start, seconds" htmlFor={id("start")}>
                  <Input id={id("start")} inputMode="numeric" placeholder="300" value={c.healthStart} onChange={(e) => onChange({ healthStart: e.target.value })} />
                </Field>
              </div>
            )}
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
              {lifecycle && (
                <>
                  <Field label="When it ends by itself" htmlFor={id("restart")} className="col-span-2">
                    <Select id={id("restart")} value={c.restart} onChange={(e) => onChange({ restart: e.target.value as ContainerDraft["restart"] })}>
                      <option value="always">Start it again</option>
                      <option value="on-failure">Start it again after an error</option>
                      <option value="no">Leave it off</option>
                    </Select>
                  </Field>
                  <Field label="Stop with" htmlFor={id("signal")}>
                    <Select id={id("signal")} value={c.stopSignal} onChange={(e) => onChange({ stopSignal: e.target.value })}>
                      <option value="">From the image</option>
                      {STOP_SIGNALS.map((s) => (
                        <option key={s}>{s}</option>
                      ))}
                    </Select>
                  </Field>
                </>
              )}
              <Field label="Time to stop, seconds" htmlFor={id("stop")}>
                <Input id={id("stop")} inputMode="numeric" value={c.stopSeconds} onChange={(e) => onChange({ stopSeconds: e.target.value })} />
              </Field>
              <Field label="Most processes" htmlFor={id("pids")}>
                <Input id={id("pids")} inputMode="numeric" value={c.pids} onChange={(e) => onChange({ pids: e.target.value })} />
              </Field>
            </div>
            <p className="max-w-prose text-xs text-muted-foreground">A server that saves when it stops, such as a game world, needs enough time for that. After it, the program is ended by force.</p>
            <label className="flex cursor-pointer items-center gap-2 text-sm text-foreground">
              <input type="checkbox" checked={!c.writable} onChange={(e) => onChange({ writable: !e.target.checked })} />
              It may not change its own program files
            </label>
            {!prominent && rootChoice}
          </div>
        )}
      </div>
    </div>
  );

  return several ? (
    <Section title={c.name || "New container"} action={onRemove && <RemoveButton label={`Remove ${c.name || "container"}`} onClick={onRemove} />}>
      {body}
    </Section>
  ) : (
    <div className="border-t border-border">{body}</div>
  );
}

/** The whole description of an app, for a new one and for changing it. */
export function AppForm({
  device,
  account,
  freeMB,
  start,
  fromFile,
  change,
  onDevice,
  onSaved,
}: {
  device: Device;
  account: WorkloadAccount;
  /** Memory that no running app has reserved. */
  freeMB: number;
  start: AppDraft;
  /** From a Compose file, which says by itself what to open. */
  fromFile?: boolean;
  /** Id of the app that is being changed. */
  change?: string;
  /** Set when there are other devices to choose from. */
  onDevice?: (id: string) => void;
  onSaved: (id: string) => void;
}) {
  const [draft, setDraft] = useState(start);
  const [looks, setLooks] = useState<Record<string, Look>>({});
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const newest = useRef<Record<string, string>>({});
  const current = useRef(draft);
  current.current = draft;

  const lookUp = useCallback(
    async (id: string, typed: string) => {
      typed = typed.trim();
      if (!typed || newest.current[id] === typed) return;
      newest.current[id] = typed;
      setLooks((p) => ({ ...p, [id]: { busy: true } }));
      try {
        const { image } = await api.lookUpWorkloadImage(device.id, typed);
        if (newest.current[id] !== typed) return; // something else was typed meanwhile
        setDraft((d) => {
          const named = d.containers.map((c) => (c.id === id && !c.name ? { ...c, name: slug(imageName(typed)) || "app" } : c));
          const title = imageName(typed);
          return withImage({ name: d.name || title.charAt(0).toUpperCase() + title.slice(1), containers: named }, id, image, !fromFile);
        });
        setLooks((p) => ({ ...p, [id]: { found: `Found. ${mb(image.download_mb)} to download. Orbit always runs exactly this version.` } }));
      } catch (err) {
        if (newest.current[id] !== typed) return;
        newest.current[id] = "";
        setLooks((p) => ({ ...p, [id]: { error: errorText(err, "The image could not be looked up") } }));
      }
    },
    [device.id, fromFile]
  );

  useEffect(() => {
    // Images that are known already, such as those of an installed app, stay as they are.
    for (const c of start.containers) if (c.image) newest.current[c.id] = c.typed;
  }, [start]);
  useEffect(() => {
    // Another device may need another build, or not be able to get it. Its answers replace the old ones.
    if (!change) newest.current = {};
    for (const c of current.current.containers) if (!c.image || !change) void lookUp(c.id, c.typed);
  }, [device.id, change, lookUp]);

  const setContainer = (id: string, part: Partial<ContainerDraft>) => {
    if (part.typed !== undefined) {
      newest.current[id] = "";
      setLooks(({ [id]: _, ...rest }) => rest);
    }
    setDraft((d) => ({ ...d, containers: d.containers.map((c) => (c.id === id ? { ...c, ...part } : c)) }));
  };
  const addContainer = () => setDraft((d) => ({ ...d, containers: [...d.containers, emptyContainer()] }));

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    setError("");
    setBusy(true);
    try {
      const request = toRequest(draft, password);
      const { workload } = change ? await api.changeOwnApplication(device.id, change, request) : await api.installOwnApplication(device.id, request);
      onSaved(workload.id);
    } catch (err) {
      setError(errorText(err, err instanceof Error ? err.message : "It could not be saved"));
      setBusy(false);
    }
  };

  const needs = draft.containers.reduce((sum, c) => sum + (Number(c.memory) || 0), 0);
  return (
    <form onSubmit={save} className="max-w-3xl space-y-6">
      <Field label="Name" htmlFor="app-name" className="max-w-sm">
        <Input id="app-name" required maxLength={60} value={draft.name} placeholder="Fills in by itself" onChange={(e) => setDraft((d) => ({ ...d, name: e.target.value }))} />
      </Field>
      {draft.containers.map((c) => (
        <ContainerFields
          key={c.id}
          c={c}
          draft={draft}
          look={looks[c.id]}
          lifecycle={account.features.includes("lifecycle")}
          onChange={(part) => setContainer(c.id, part)}
          onLookUp={() => void lookUp(c.id, c.typed)}
          onRemove={draft.containers.length > 1 ? () => setDraft((d) => ({ ...d, containers: d.containers.filter((x) => x.id !== c.id) })) : undefined}
        />
      ))}
      <div className="border-t border-border pt-4">
        <Button variant="secondary" onClick={addContainer}>
          <Plus className="h-3.5 w-3.5" /> Add another container
        </Button>
        <p className="mt-2 max-w-prose text-sm text-muted-foreground">For apps that need a second program, such as a database. They start in this order and share a private network.</p>
      </div>
      <div className="space-y-4 border-t border-border pt-6">
        <p className={cn("text-sm", needs > freeMB ? "text-warning" : "text-muted-foreground")}>
          Reserves {mb(needs)} of memory. {device.name} has {mb(Math.max(0, freeMB))} of {mb(account.memory_mb ?? 0)} left for apps.
        </p>
        {onDevice && <Placement device={device} demand={() => ({ containers: toRequest(draft, "").containers })} onChoose={onDevice} />}
        {change && <p className="text-sm text-muted-foreground">The app starts again with the new settings. Its data stays.</p>}
        <Field label="Your Orbit password" htmlFor="app-password" className="max-w-sm">
          <PasswordInput id="app-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
        </Field>
        <FormError>{error}</FormError>
        <div className="flex flex-wrap items-center gap-2">
          <Button type="submit" loading={busy} disabled={draft.containers.some((c) => !c.image)}>
            {change ? "Save and restart" : "Install"}
          </Button>
          <SaveTemplate draft={draft} disabled={draft.containers.some((c) => !c.image)} />
        </div>
      </div>
    </form>
  );
}
