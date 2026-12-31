"use client";

import React, { useEffect, useMemo, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import { CornerDownLeft, FolderOpen, KeyRound, Monitor, Moon, Play, Plus, Power, Search, SquareTerminal, Sun, Zap } from "lucide-react";
import { Kbd, StatusDot, cn, statusLabel } from "@compute-hub/ui";
import type { DeviceAction, Role, Workflow } from "@compute-hub/api-client";
import { api } from "@/lib/api";
import { ACTION_ICONS } from "@/lib/jobs";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { ConfirmModal, useDialogBehavior } from "@/components/modal";
import { ALL_NAV_ITEMS } from "@/components/nav";
import { runQuestion } from "@/components/workflow-list";
import { deviceHref, wakeBlocker } from "@/lib/device";

const ASKS = "Asks first";

const DEVICE_VERB: Record<string, (name: string) => string> = {
  ping_agent: (n) => `Ping ${n}`,
  refresh_metrics: (n) => `Refresh measurements of ${n}`,
  lock_screen: (n) => `Lock ${n}`,
  wake_screen: (n) => `Wake the screen of ${n}`,
  sleep: (n) => `Put ${n} to sleep`,
  restart: (n) => `Restart ${n}`,
  shutdown: (n) => `Shut down ${n}`,
};

interface Question {
  title: string;
  description: string;
  confirmLabel: string;
  run: () => Promise<void>;
}

interface PaletteItem {
  id: string;
  label: string;
  group: "Devices" | "Actions" | "Pages";
  keywords?: string;
  hint?: string;
  icon: React.ReactNode;
  /** Only offered once something is typed, to keep the opening list short. */
  typed?: boolean;
  run: () => void;
}

const MAX_RESULTS = 30;

/** Every typed word has to appear; words in the label and at a word's start count more. */
function score(item: PaletteItem, words: string[]): number {
  const label = item.label.toLowerCase();
  const keywords = (item.keywords ?? "").toLowerCase();
  let total = 0;
  for (const w of words) {
    const at = label.indexOf(w);
    if (at === 0) total += 5;
    else if (at > 0) total += label[at - 1] === " " ? 4 : 2;
    else if (keywords.includes(w)) total += 1;
    else return -1;
  }
  return total;
}

export function CommandPalette({ open, onClose }: { open: boolean; onClose: () => void }) {
  const router = useRouter();
  const { devices, theme, toggleTheme, user, wakeDevice, capabilities, recentActions, toast, refreshData, may } = useApp();
  const [workflows, setWorkflows] = useState<Workflow[]>([]);
  const [question, setQuestion] = useState<Question | null>(null);
  const [busy, setBusy] = useState(false);
  /** Sent actions whose result is still open: action id to what was asked. */
  const waiting = useRef(new Map<string, string>());
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const panelRef = useRef<HTMLDivElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  useDialogBehavior(open, onClose, panelRef);

  useEffect(() => {
    if (open) {
      setQuery("");
      setActive(0);
      api
        .listWorkflows()
        .then((r) => setWorkflows(r.workflows))
        .catch(() => {});
    }
  }, [open]);

  // The agent answers later than the request, so report the result when it is in.
  useEffect(() => {
    for (const a of recentActions) {
      const label = waiting.current.get(a.id);
      if (!label || a.status === "queued" || a.status === "dispatched") continue;
      waiting.current.delete(a.id);
      toast(`${label}: ${a.message || a.status}`, a.status === "succeeded" ? "success" : "error");
    }
  }, [recentActions, toast]);

  const canOperate = user?.role === "admin" || user?.role === "operator";

  const items = useMemo<PaletteItem[]>(() => {
    const attempt = async (label: string, fn: () => Promise<DeviceAction | void>) => {
      setBusy(true);
      try {
        const action = await fn();
        if (action && (action.status === "queued" || action.status === "dispatched")) {
          waiting.current.set(action.id, label);
          toast(`${label}: sent`, "info");
          // The answer may have arrived before this did.
          void refreshData();
        } else if (action) {
          toast(`${label}: ${action.message || action.status}`, action.status === "succeeded" ? "success" : "error");
        } else {
          toast(`${label}: started`, "success");
        }
      } catch (err) {
        toast(errorText(err, `${label} failed`), "error");
      } finally {
        setBusy(false);
        setQuestion(null);
      }
    };
    /** Runs right away, or asks first when it interrupts something. */
    const start = (label: string, ask: Omit<Question, "run"> | null, fn: () => Promise<DeviceAction | void>) => () => {
      onClose();
      if (ask) setQuestion({ ...ask, run: () => attempt(label, fn) });
      else void attempt(label, fn);
    };
    const go = (href: string) => () => {
      onClose();
      const [path, hash] = href.split("#");
      // Already on this page: only the tab changes, which the page reads from the hash.
      if (hash && path === window.location.pathname) window.location.hash = hash;
      else router.push(href);
    };
    const deviceItems: PaletteItem[] = devices.map((d) => ({
      id: `dev-${d.id}`,
      label: d.name,
      group: "Devices",
      keywords: `${d.hostname} ${d.os} ${d.cpu_model} ${d.gpu_model}`,
      hint: d.is_demo ? "Demo" : statusLabel(d.status),
      icon: <StatusDot status={d.status} />,
      run: go(`/devices/${d.id}`),
    }));
    const wakeItems: PaletteItem[] = canOperate
      ? devices
          .filter((d) => wakeBlocker(d) === null && may("power", d.id))
          .map((d) => ({
            id: `wake-${d.id}`,
            label: `Wake ${d.name}`,
            group: "Actions",
            keywords: "wol wake on lan magic packet power on",
            hint: d.mac_address,
            icon: <Power className="h-4 w-4" />,
            run: () => {
              onClose();
              void wakeDevice(d);
            },
          }))
      : [];
    const online = devices.filter((d) => d.status === "online" && !d.is_demo);
    const deviceActions: PaletteItem[] = [
      ...online
        .filter((d) => user?.role === "admin" && d.capabilities.terminal && may("terminal", d.id))
        .map((d) => ({
          id: `term-${d.id}`,
          label: `Open terminal on ${d.name}`,
          group: "Actions" as const,
          keywords: "shell ssh console remote",
          icon: <SquareTerminal className="h-4 w-4" />,
          run: go(deviceHref(d.id, "terminal")),
        })),
      ...online
        .filter((d) => canOperate && may("files", d.id) && (d.capabilities.file_roots?.length ?? 0) > 0)
        .map((d) => ({
          id: `files-${d.id}`,
          label: `Browse files on ${d.name}`,
          group: "Actions" as const,
          keywords: "folder download upload",
          icon: <FolderOpen className="h-4 w-4" />,
          run: go(deviceHref(d.id, "files")),
        })),
    ];
    const mayUse = (role: Role) => role === "viewer" || user?.role === "admin" || (role === "operator" && canOperate);

    const workflowItems: PaletteItem[] = workflows
      .filter((w) => canOperate && mayUse(w.min_role))
      .map((w) => ({
        id: `wf-${w.id}`,
        label: `Run ${w.name}`,
        group: "Actions",
        keywords: `workflow session automation start ${w.description}`,
        hint: w.requires_confirm ? ASKS : undefined,
        icon: <Play className="h-4 w-4" />,
        run: start(w.name, w.requires_confirm ? runQuestion(w) : null, async () => {
          await api.runWorkflow(w.id, w.requires_confirm);
        }),
      }));

    const systemItems: PaletteItem[] = online.flatMap((d) =>
      (capabilities?.actions ?? [])
        .filter((def) => !def.service_action && !def.requires_password && def.id !== "update_agent" && mayUse(def.min_role))
        .filter((def) => def.id === "ping_agent" || (d.capabilities.actions?.includes(def.id) && (def.id === "refresh_metrics" || may("power", d.id))))
        .map((def) => {
          const Icon = ACTION_ICONS[def.id] ?? Zap;
          const label = `${DEVICE_VERB[def.id]?.(d.name) ?? `${def.label}: ${d.name}`}`;
          return {
            id: `do-${def.id}-${d.id}`,
            label,
            group: "Actions" as const,
            keywords: `${def.label} ${d.hostname}`,
            hint: def.requires_confirm ? ASKS : undefined,
            icon: <Icon className="h-4 w-4" />,
            typed: true,
            run: start(
              label,
              def.requires_confirm ? { title: `${label}?`, description: def.description, confirmLabel: def.label } : null,
              async () => (await api.runAction(d.id, def.id, def.requires_confirm)).action
            ),
          };
        })
    );

    const programItems: PaletteItem[] = !canOperate
      ? []
      : online
          .filter((d) => may("services", d.id))
          .flatMap((d) =>
          d.services.flatMap((s) => {
            const controls = s.controls ?? [];
            const programs =
              s.id === "app"
                ? (s.apps ?? []).filter((a) => a.state !== "not_installed").map((a) => ({ name: a.name, target: a.id as string | undefined, running: a.state === "running" }))
                : s.id === "docker"
                  ? (s.containers ?? []).map((c) => ({ name: c.name, target: c.id as string | undefined, running: c.state === "running" }))
                  : s.id === "ollama" && s.status !== "not_installed"
                    ? [{ name: "Ollama", target: undefined, running: s.status === "running" }]
                    : [];
            return programs.flatMap((p) =>
              (p.running ? (["restart", "stop"] as const) : (["start"] as const))
                .filter((op) => controls.includes(op))
                .map((op) => {
                  const type = `service_${op}` as const;
                  const Icon = ACTION_ICONS[type];
                  const label = `${op.charAt(0).toUpperCase()}${op.slice(1)} ${p.name} on ${d.name}`;
                  const ask =
                    op === "start"
                      ? null
                      : { title: `${label}?`, description: "Unsaved work in it may be lost, and anything using it is interrupted.", confirmLabel: op === "stop" ? "Stop" : "Restart" };
                  return {
                    id: `svc-${op}-${d.id}-${s.id}-${p.target ?? ""}`,
                    label,
                    group: "Actions" as const,
                    keywords: "app service program container",
                    hint: ask ? ASKS : undefined,
                    icon: <Icon className="h-4 w-4" />,
                    typed: true,
                    run: start(label, ask, async () => (await api.runServiceAction(d.id, type, { service: s.id, target: p.target }, ask !== null)).action),
                  };
                })
            );
          })
        );

    const actionItems: PaletteItem[] = [
      ...deviceActions,
      ...wakeItems,
      ...workflowItems,
      ...systemItems,
      ...programItems,
      ...(canOperate
        ? [
            {
              id: "act-workflow",
              label: "New workflow",
              group: "Actions" as const,
              keywords: "create automation schedule",
              icon: <Plus className="h-4 w-4" />,
              run: go("/automations#new"),
            },
          ]
        : []),
      ...(user?.role === "admin"
        ? [
            {
              id: "act-enroll",
              label: "Add a device",
              group: "Actions" as const,
              keywords: "agent token add new",
              icon: <KeyRound className="h-4 w-4" />,
              run: go("/devices?enroll=1"),
            },
          ]
        : []),
      {
        id: "act-theme",
        label: `Switch to ${theme === "dark" ? "light" : "dark"} theme`,
        group: "Actions",
        keywords: "appearance dark light mode",
        icon: theme === "dark" ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />,
        run: () => {
          toggleTheme();
          onClose();
        },
      },
    ];
    const pageItems: PaletteItem[] = ALL_NAV_ITEMS.map((n) => {
      const Icon = n.icon;
      return {
        id: `nav-${n.href}`,
        label: n.label,
        group: "Pages",
        icon: <Icon className="h-4 w-4" />,
        run: go(n.href),
      };
    });
    return [...deviceItems, ...actionItems, ...pageItems];
  }, [devices, workflows, capabilities, theme, toggleTheme, router, onClose, canOperate, user?.role, wakeDevice, toast, refreshData, may]);

  const filtered = useMemo(() => {
    const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
    if (words.length === 0) return items.filter((i) => !i.typed);
    return items
      .map((i) => ({ i, s: score(i, words) }))
      .filter((x) => x.s >= 0)
      .sort((a, b) => b.s - a.s)
      .slice(0, MAX_RESULTS)
      .map((x) => x.i);
  }, [items, query]);

  // Group in a stable order, keeping each group's ranked order.
  const grouped = useMemo(() => {
    const order: PaletteItem["group"][] = query.trim() ? [] : ["Devices", "Actions", "Pages"];
    if (query.trim()) {
      for (const i of filtered) if (!order.includes(i.group)) order.push(i.group);
    }
    return order
      .map((g) => ({ group: g, items: filtered.filter((i) => i.group === g) }))
      .filter((g) => g.items.length > 0);
  }, [filtered, query]);

  const flat = useMemo(() => grouped.flatMap((g) => g.items), [grouped]);

  useEffect(() => {
    setActive(0);
  }, [query]);

  useEffect(() => {
    listRef.current?.querySelector(`[data-index="${active}"]`)?.scrollIntoView({ block: "nearest" });
  }, [active]);

  if (!open) {
    return (
      <ConfirmModal
        open={question !== null}
        onClose={() => setQuestion(null)}
        onConfirm={() => void question?.run()}
        busy={busy}
        title={question?.title ?? ""}
        description={question?.description ?? ""}
        confirmLabel={question?.confirmLabel}
      />
    );
  }

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setActive((a) => (flat.length ? (a + 1) % flat.length : 0));
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setActive((a) => (flat.length ? (a - 1 + flat.length) % flat.length : 0));
    } else if (e.key === "Enter") {
      e.preventDefault();
      flat[active]?.run();
    } else if (e.key === "Home") {
      setActive(0);
    } else if (e.key === "End") {
      setActive(Math.max(0, flat.length - 1));
    }
  };

  let index = -1;
  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center bg-black/55 p-3 pt-[max(env(safe-area-inset-top),10vh)] backdrop-blur-[3px] motion-safe:animate-fade-in"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        aria-label="Command palette"
        className="w-full max-w-xl overflow-hidden rounded-2xl border border-border bg-elevated shadow-[var(--shadow-pop)] motion-safe:animate-scale-in"
      >
        <div className="flex items-center gap-2.5 border-b border-border px-4">
          <Search className="h-4 w-4 shrink-0 text-muted-foreground" />
          <input
            data-autofocus
            role="combobox"
            aria-expanded="true"
            aria-controls="palette-list"
            aria-activedescendant={flat[active] ? `palette-${flat[active].id}` : undefined}
            aria-autocomplete="list"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={onKeyDown}
            placeholder="Search or run"
            className="h-12 w-full bg-transparent text-[16px] text-foreground outline-none placeholder:text-subtle-foreground sm:text-base"
            autoComplete="off"
            spellCheck={false}
          />
          <Kbd className="hidden sm:inline-flex">Esc</Kbd>
        </div>
        <div ref={listRef} id="palette-list" role="listbox" aria-label="Results" className="max-h-[min(60vh,420px)] overflow-y-auto p-1.5">
          {grouped.length === 0 ? (
            <div className="flex flex-col items-center gap-1 px-3 py-10 text-center">
              <Monitor className="h-5 w-5 text-subtle-foreground" />
              <p className="text-sm text-foreground">No results for “{query}”</p>
              <p className="text-xs text-muted-foreground">Try a device, a program, a workflow or something to do, like “restart”.</p>
            </div>
          ) : (
            grouped.map((g) => (
              <div key={g.group} role="group" aria-label={g.group} className="pb-1">
                <p className="px-2.5 pt-2 pb-1 text-xs font-medium text-subtle-foreground">{g.group}</p>
                {g.items.map((item) => {
                  index += 1;
                  const i = index;
                  const selected = i === active;
                  return (
                    <div
                      key={item.id}
                      id={`palette-${item.id}`}
                      role="option"
                      aria-selected={selected}
                      data-index={i}
                      onMouseMove={() => setActive(i)}
                      onClick={item.run}
                      className={cn(
                        "flex h-10 cursor-pointer items-center justify-between gap-3 rounded-lg px-2.5 text-sm text-foreground",
                        selected && "bg-muted"
                      )}
                    >
                      <span className="flex min-w-0 items-center gap-2.5">
                        <span className="flex w-4 shrink-0 items-center justify-center text-muted-foreground">{item.icon}</span>
                        <span className="truncate">{item.label}</span>
                      </span>
                      <span className="flex shrink-0 items-center gap-2 text-xs text-muted-foreground">
                        {item.hint && <span className={cn(item.id.startsWith("wake-") && "font-mono tabular-nums")}>{item.hint}</span>}
                        {selected && <CornerDownLeft className="h-3.5 w-3.5 text-subtle-foreground" />}
                      </span>
                    </div>
                  );
                })}
              </div>
            ))
          )}
        </div>
        <div className="hidden items-center gap-4 border-t border-border px-4 py-2 text-xs text-subtle-foreground sm:flex">
          <span className="flex items-center gap-1.5"><Kbd>↑</Kbd><Kbd>↓</Kbd> navigate</span>
          <span className="flex items-center gap-1.5"><Kbd>↵</Kbd> open or run</span>
          <span className="flex items-center gap-1.5"><Kbd>/</Kbd> or <Kbd>⌘K</Kbd> toggle</span>
        </div>
      </div>
    </div>
  );
}
