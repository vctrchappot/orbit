"use client";

import React, { useEffect, useState } from "react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { LogOut, Moon, Search, Settings, Sun } from "lucide-react";
import { Button, Kbd, SteadyLabel, cn } from "@compute-hub/ui";
import { useApp } from "@/components/app-provider";
import { AuthScreen } from "@/components/auth-screen";
import { CommandPalette } from "@/components/command-palette";
import { Logo } from "@/components/logo";
import { MENU_ITEM, Menu } from "@/components/menu";
import { NAV_SECTIONS, PHONE_MENU, PHONE_SECTIONS, SETTINGS_ITEM, currentSection, isActive } from "@/components/nav";

function AccountMenu({ pathname }: { pathname: string }) {
  const { user, theme, toggleTheme, logout } = useApp();
  if (!user) return null;
  const initials = user.name
    .split(/\s+/)
    .map((p) => p[0])
    .join("")
    .slice(0, 2)
    .toUpperCase();
  return (
    <Menu
      label="Account and settings"
      trigger={initials || "U"}
      triggerClassName={cn(
        "flex h-8 w-8 items-center justify-center rounded-full bg-secondary text-xs font-medium text-foreground transition-colors hover:bg-border-strong/60 max-lg:h-10 max-lg:w-10",
        isActive(pathname, SETTINGS_ITEM.href) && "ring-2 ring-accent"
      )}
    >
      <div className="px-2.5 pt-1.5 pb-2.5">
        <p className="truncate text-sm font-medium text-foreground">{user.name}</p>
        <p className="truncate text-xs text-muted-foreground">{user.email}</p>
      </div>
      {PHONE_MENU.map((s) => (
        <Link key={s.href} href={s.href} className={cn(MENU_ITEM, "lg:hidden")}>
          <s.icon />
          {s.label}
        </Link>
      ))}
      <Link href={SETTINGS_ITEM.href} className={MENU_ITEM}>
        <Settings />
        Settings
      </Link>
      <button type="button" onClick={toggleTheme} className={MENU_ITEM}>
        {theme === "dark" ? <Sun /> : <Moon />}
        {theme === "dark" ? "Light theme" : "Dark theme"}
      </button>
      <button type="button" onClick={logout} className={MENU_ITEM}>
        <LogOut />
        Sign out
      </button>
    </Menu>
  );
}

/** A page without navigation: just the logo and what is going on. */
function Plain({ children }: { children: React.ReactNode }) {
  return (
    <main className="pt-safe mx-auto flex min-h-dvh w-full max-w-sm flex-col justify-center gap-6 bg-background px-6 pb-[12dvh]">
      <Logo className="h-9 w-9" />
      {children}
    </main>
  );
}

const RETRY_MS = 5000;

function Unreachable() {
  const { refreshAuth } = useApp();
  const [trying, setTrying] = useState(false);

  useEffect(() => {
    const timer = window.setInterval(() => void refreshAuth(), RETRY_MS);
    return () => window.clearInterval(timer);
  }, [refreshAuth]);

  const retry = async () => {
    setTrying(true);
    await refreshAuth();
    setTrying(false);
  };

  return (
    <Plain>
      <div role="alert">
        <h1 className="text-xl font-semibold text-foreground">Orbit does not answer</h1>
        <p className="mt-2 text-sm text-muted-foreground">
          Check that Tailscale is connected on this device and that the Orbit server is on. This page keeps trying on its own.
        </p>
      </div>
      <Button className="self-start" loading={trying} onClick={() => void retry()}>
        Try again
      </Button>
    </Plain>
  );
}

const FRAME = "mx-auto w-full max-w-6xl px-4 sm:px-6 lg:px-10";

export function AppShell({ children }: { children: React.ReactNode }) {
  const pathname = usePathname();
  const { loading, dataLoaded, user, authStatus, wsState, devices } = useApp();
  const [paletteOpen, setPaletteOpen] = useState(false);

  // Tabs and history entries say where they lead.
  const page = [...NAV_SECTIONS, SETTINGS_ITEM].find((i) => isActive(pathname, i.href));
  const place = devices.find((d) => pathname === `/devices/${d.id}`)?.name ?? (page?.href === "/" ? "" : page?.label);
  useEffect(() => {
    document.title = user && place ? `${place} – Orbit` : "Orbit";
  }, [user, place]);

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
      <Plain>
        <p role="status" className="text-sm text-muted-foreground">
          Connecting…
        </p>
      </Plain>
    );
  }

  if (!authStatus || (user && !dataLoaded)) return <Unreachable />;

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
          <Link href="/" aria-label="Orbit home" className="-m-2 shrink-0 rounded-md p-2">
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
                  <SteadyLabel>{s.label}</SteadyLabel>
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
              className="flex h-8 items-center gap-2 rounded-lg bg-card px-2.5 text-sm text-muted-foreground transition-colors hover:bg-secondary hover:text-foreground max-lg:h-10"
            >
              <Search className="h-4 w-4" />
              <span className="max-sm:hidden">Search or run</span>
              <Kbd className="max-lg:hidden">⌘K</Kbd>
            </button>
            <AccountMenu pathname={pathname} />
          </div>
        </div>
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
          {PHONE_SECTIONS.map((s) => {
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
