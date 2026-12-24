"use client";

import React, { useEffect, useMemo, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import { CornerDownLeft, FolderOpen, KeyRound, Monitor, Moon, Power, Search, SquareTerminal, Sun } from "lucide-react";
import { Kbd, StatusDot, cn, statusLabel } from "@compute-hub/ui";
import { useApp } from "@/components/app-provider";
import { useDialogBehavior } from "@/components/modal";
import { ALL_NAV_ITEMS } from "@/components/nav";
import { deviceHref, wakeBlocker } from "@/lib/device";

interface PaletteItem {
  id: string;
  label: string;
  group: "Devices" | "Actions" | "Pages";
  keywords?: string;
  hint?: string;
  icon: React.ReactNode;
  run: () => void;
}

/** Subsequence match with a bonus for word-start and contiguous hits. Returns -1 if no match. */
function score(text: string, query: string): number {
  const t = text.toLowerCase();
  const q = query.toLowerCase();
  if (t.includes(q)) return 100 - t.indexOf(q);
  let ti = 0;
  let s = 0;
  for (const ch of q) {
    const found = t.indexOf(ch, ti);
    if (found === -1) return -1;
    s += found === ti ? 3 : 1;
    if (found === 0 || t[found - 1] === " ") s += 2;
    ti = found + 1;
  }
  return s;
}

export function CommandPalette({ open, onClose }: { open: boolean; onClose: () => void }) {
  const router = useRouter();
  const { devices, theme, toggleTheme, user, wakeDevice } = useApp();
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const panelRef = useRef<HTMLDivElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  useDialogBehavior(open, onClose, panelRef);

  useEffect(() => {
    if (open) {
      setQuery("");
      setActive(0);
    }
  }, [open]);

  const canOperate = user?.role === "admin" || user?.role === "operator";

  const items = useMemo<PaletteItem[]>(() => {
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
          .filter((d) => wakeBlocker(d) === null)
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
        .filter((d) => user?.role === "admin" && d.capabilities.terminal)
        .map((d) => ({
          id: `term-${d.id}`,
          label: `Open terminal on ${d.name}`,
          group: "Actions" as const,
          keywords: "shell ssh console remote",
          icon: <SquareTerminal className="h-4 w-4" />,
          run: go(deviceHref(d.id, "terminal")),
        })),
      ...online
        .filter((d) => canOperate && (d.capabilities.file_roots?.length ?? 0) > 0)
        .map((d) => ({
          id: `files-${d.id}`,
          label: `Browse files on ${d.name}`,
          group: "Actions" as const,
          keywords: "folder download upload",
          icon: <FolderOpen className="h-4 w-4" />,
          run: go(deviceHref(d.id, "files")),
        })),
    ];
    const actionItems: PaletteItem[] = [
      ...deviceActions,
      ...wakeItems,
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
        hint: n.phase ? `Planned · ${n.phase}` : undefined,
        icon: <Icon className="h-4 w-4" />,
        run: go(n.href),
      };
    });
    return [...deviceItems, ...actionItems, ...pageItems];
  }, [devices, theme, toggleTheme, router, onClose, canOperate, user?.role, wakeDevice]);

  const filtered = useMemo(() => {
    const q = query.trim();
    if (!q) return items;
    return items
      .map((i) => ({ i, s: Math.max(score(i.label, q), i.keywords ? score(i.keywords, q) - 20 : -1) }))
      .filter((x) => x.s >= 0)
      .sort((a, b) => b.s - a.s)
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

  if (!open) return null;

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
              <p className="text-xs text-muted-foreground">Try a device name, hostname, or page.</p>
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
          <span className="flex items-center gap-1.5"><Kbd>↵</Kbd> open</span>
          <span className="flex items-center gap-1.5"><Kbd>/</Kbd> or <Kbd>⌘K</Kbd> toggle</span>
        </div>
      </div>
    </div>
  );
}
