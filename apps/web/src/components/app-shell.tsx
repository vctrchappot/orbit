"use client";

import React, { useEffect, useRef, useState } from "react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { LogOut, Moon, RefreshCw, Search, Settings, Sun, WifiOff } from "lucide-react";
import { Button, Kbd, cn } from "@compute-hub/ui";
import { useApp } from "@/components/app-provider";
import { AuthScreen } from "@/components/auth-screen";
import { CommandPalette } from "@/components/command-palette";
import { Logo } from "@/components/logo";
import { NAV_SECTIONS, SETTINGS_ITEM, currentSection, isActive } from "@/components/nav";

const MENU_ITEM =
  "flex h-9 w-full items-center gap-2.5 rounded-md px-2.5 text-sm text-foreground transition-colors hover:bg-muted max-lg:h-11";

function AccountMenu({ pathname }: { pathname: string }) {
  const { user, theme, toggleTheme, logout } = useApp();
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);

  useEffect(() => setOpen(false), [pathname]);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: PointerEvent) => {
      if (!rootRef.current?.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      setOpen(false);
      buttonRef.current?.focus();
    };
    window.addEventListener("pointerdown", onDown);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("pointerdown", onDown);
      window.removeEventListener("keydown", onKey);
    };
  }, [open]);

  if (!user) return null;
  const initials = user.name
    .split(/\s+/)
    .map((p) => p[0])
    .join("")
    .slice(0, 2)
    .toUpperCase();

  return (
    <div
      ref={rootRef}
      className="relative"
      onBlur={(e) => {
        if (e.relatedTarget && !e.currentTarget.contains(e.relatedTarget)) setOpen(false);
      }}
    >
      <button
        ref={buttonRef}
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
        aria-controls="account-menu"
        aria-label="Account and settings"
        className={cn(
          "flex h-8 w-8 items-center justify-center rounded-full bg-secondary text-xs font-medium text-foreground transition-colors hover:bg-border-strong/60 max-lg:h-9 max-lg:w-9",
          isActive(pathname, SETTINGS_ITEM.href) && "ring-2 ring-accent"
        )}
      >
        {initials || "U"}
      </button>
      {open && (
        <div
          id="account-menu"
          className="absolute top-full right-0 z-50 mt-2 w-56 rounded-xl border border-border bg-elevated p-1.5 shadow-[var(--shadow-pop)] motion-safe:animate-scale-in"
        >
          <div className="px-2.5 pt-1.5 pb-2.5">
            <p className="truncate text-sm font-medium text-foreground">{user.name}</p>
            <p className="truncate text-xs text-muted-foreground">{user.email}</p>
          </div>
          <Link href={SETTINGS_ITEM.href} onClick={() => setOpen(false)} className={MENU_ITEM}>
            <Settings className="h-4 w-4 text-muted-foreground" />
            Settings
          </Link>
          <button type="button" onClick={toggleTheme} className={MENU_ITEM}>
            {theme === "dark" ? <Sun className="h-4 w-4 text-muted-foreground" /> : <Moon className="h-4 w-4 text-muted-foreground" />}
            {theme === "dark" ? "Light theme" : "Dark theme"}
          </button>
          <button type="button" onClick={logout} className={MENU_ITEM}>
            <LogOut className="h-4 w-4 text-muted-foreground" />
            Sign out
          </button>
        </div>
      )}
    </div>
  );
}

const FRAME = "mx-auto w-full max-w-6xl px-4 sm:px-6 lg:px-10";

export function AppShell({ children }: { children: React.ReactNode }) {
  const pathname = usePathname();
  const { loading, user, authStatus, wsState } = useApp();
  const [paletteOpen, setPaletteOpen] = useState(false);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPaletteOpen((v) => !v);
        return;
      }
      const target = e.target as HTMLElement | null;
      const typing = target && (target.tagName === "INPUT" || target.tagName === "TEXTAREA" || target.isContentEditable);
      if (e.key === "/" && !typing && !e.metaKey && !e.ctrlKey) {
        e.preventDefault();
        setPaletteOpen(true);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  if (loading) {
    return (
      <div className="flex min-h-dvh flex-col items-center justify-center gap-4 bg-background">
        <Logo className="h-9 w-9 motion-safe:animate-pulse" />
        <p className="text-xs text-muted-foreground">Connecting to control plane…</p>
      </div>
    );
  }

  if (!authStatus) {
    return (
      <div className="flex min-h-dvh flex-col items-center justify-center bg-background px-6 text-center">
        <div className="mb-4 flex h-11 w-11 items-center justify-center rounded-xl border border-border bg-card text-muted-foreground shadow-[var(--shadow-card)]">
          <WifiOff className="h-5 w-5" />
        </div>
        <h1 className="text-base font-semibold text-foreground">Control plane unreachable</h1>
        <p className="mt-1.5 max-w-sm text-sm leading-relaxed text-muted-foreground">
          The dashboard couldn&apos;t reach <code className="rounded bg-muted px-1 py-0.5 text-xs">services/core</code>. Check that it is
          running and that you&apos;re connected to your tailnet.
        </p>
        <Button className="mt-5" onClick={() => window.location.reload()}>
          <RefreshCw className="h-3.5 w-3.5" />
          Retry
        </Button>
      </div>
    );
  }

  if (!user) {
    return <AuthScreen />;
  }

  const section = currentSection(pathname);

  return (
    <div className="flex min-h-dvh flex-col bg-background text-foreground">
      <a
        href="#main"
        className="sr-only z-[80] rounded-md bg-primary px-3 py-2 text-sm text-primary-foreground focus:not-sr-only focus:fixed focus:top-3 focus:left-3"
      >
        Skip to content
      </a>

      <header className="pt-safe sticky top-0 z-30 bg-background">
        <div className={cn(FRAME, "flex h-14 items-center gap-3")}>
          <Link href="/" aria-label="Orbit home" className="shrink-0 rounded-md">
            <Logo className="h-6 w-6" />
          </Link>
          <nav aria-label="Main" className="ml-3 hidden items-center gap-1 lg:flex">
            {NAV_SECTIONS.map((s) => {
              const active = s === section;
              return (
                <Link
                  key={s.href}
                  href={s.href}
                  aria-current={active ? (pathname === s.href ? "page" : "true") : undefined}
                  className={cn(
                    "flex h-8 items-center rounded-md px-2.5 text-sm transition-colors",
                    active ? "font-medium text-foreground" : "text-muted-foreground hover:text-foreground"
                  )}
                >
                  {s.label}
                </Link>
              );
            })}
          </nav>

          <div className="ml-auto flex shrink-0 items-center gap-2.5">
            {/* Quiet while all is well; only a lost connection deserves attention. */}
            <span role="status" className="text-xs text-warning">
              {wsState === "offline" && "Reconnecting…"}
            </span>
            <button
              type="button"
              onClick={() => setPaletteOpen(true)}
              aria-label="Search or run"
              className="flex h-8 items-center gap-2 rounded-lg bg-card px-2.5 text-sm text-muted-foreground transition-colors hover:bg-secondary hover:text-foreground max-lg:h-9"
            >
              <Search className="h-4 w-4" />
              <span className="max-sm:hidden">Search or run</span>
              <Kbd className="max-lg:hidden">⌘K</Kbd>
            </button>
            <AccountMenu pathname={pathname} />
          </div>
        </div>

        {section?.pages && (
          <nav aria-label={section.label} className="border-b border-border">
            <div className={cn(FRAME, "flex gap-5 overflow-x-auto [scrollbar-width:none]")}>
              {section.pages.map((p) => {
                const active = isActive(pathname, p.href);
                return (
                  <Link
                    key={p.href}
                    href={p.href}
                    aria-current={active ? (pathname === p.href ? "page" : "true") : undefined}
                    className={cn(
                      "-mb-px flex h-10 shrink-0 items-center border-b-2 text-sm whitespace-nowrap transition-colors",
                      active
                        ? "border-accent font-medium text-foreground"
                        : "border-transparent text-muted-foreground hover:text-foreground"
                    )}
                  >
                    {p.label}
                  </Link>
                );
              })}
            </div>
          </nav>
        )}
      </header>

      <main
        id="main"
        key={pathname}
        className={cn(FRAME, "flex-1 pt-6 pb-[calc(6rem+env(safe-area-inset-bottom))] lg:pt-8 lg:pb-16")}
      >
        {children}
      </main>

      {/* Tab bar for phones and the installed app */}
      <nav aria-label="Main" className="pb-safe fixed inset-x-0 bottom-0 z-40 border-t border-border bg-background lg:hidden">
        <div className="mx-auto grid h-14 max-w-md grid-cols-5">
          {NAV_SECTIONS.map((s) => {
            const active = s === section;
            const Icon = s.icon;
            return (
              <Link
                key={s.href}
                href={s.href}
                aria-current={active ? (pathname === s.href ? "page" : "true") : undefined}
                className={cn(
                  "flex flex-col items-center justify-center gap-0.5 text-xs transition-colors",
                  active ? "font-medium text-foreground" : "text-muted-foreground"
                )}
              >
                <Icon className="h-5 w-5" strokeWidth={active ? 2.1 : 1.8} />
                {s.label}
              </Link>
            );
          })}
        </div>
      </nav>

      <CommandPalette open={paletteOpen} onClose={() => setPaletteOpen(false)} />
    </div>
  );
}
