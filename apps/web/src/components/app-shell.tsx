"use client";

import React, { useEffect, useRef, useState } from "react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import {
  Activity,
  LayoutDashboard,
  Laptop,
  LogOut,
  Menu,
  Moon,
  PanelLeftClose,
  PanelLeftOpen,
  RefreshCw,
  Search,
  Sun,
  WifiOff,
  X,
} from "lucide-react";
import { Button, Kbd, cn } from "@compute-hub/ui";
import { useApp } from "@/components/app-provider";
import { AuthScreen } from "@/components/auth-screen";
import { CommandPalette } from "@/components/command-palette";
import { Logo } from "@/components/logo";
import { useDialogBehavior } from "@/components/modal";
import { NAV_GROUPS, SETTINGS_ITEM, currentNavItem, isActive, type NavItem } from "@/components/nav";

function NavLink({
  item,
  pathname,
  collapsed = false,
  onNavigate,
}: {
  item: NavItem;
  pathname: string;
  collapsed?: boolean;
  onNavigate?: () => void;
}) {
  const active = isActive(pathname, item.href);
  const Icon = item.icon;
  return (
    <Link
      href={item.href}
      onClick={onNavigate}
      aria-current={active ? "page" : undefined}
      title={collapsed ? item.label : undefined}
      className={cn(
        "flex h-8 items-center gap-2.5 rounded-lg text-[13px] transition-colors",
        collapsed ? "w-8 justify-center" : "px-2.5",
        active ? "bg-muted font-medium text-foreground" : "text-muted-foreground hover:bg-muted/60 hover:text-foreground"
      )}
    >
      <Icon className={cn("h-4 w-4 shrink-0", active && "text-foreground")} strokeWidth={1.75} />
      <span className={cn("flex-1 truncate", collapsed && "sr-only")}>{item.label}</span>
    </Link>
  );
}

/** Slash separator for the breadcrumb trail. */
function Slash({ className }: { className?: string }) {
  return (
    <span aria-hidden="true" className={cn("text-base font-light text-border-strong select-none", className)}>
      /
    </span>
  );
}

function LiveIndicator({ state, compact = false }: { state: "connected" | "connecting" | "offline"; compact?: boolean }) {
  const label = state === "connected" ? "Live" : state === "connecting" ? "Connecting" : "Reconnecting";
  return (
    <div
      role="status"
      aria-label={`Live updates: ${label}`}
      title={
        state === "connected"
          ? "Receiving live updates over WebSocket"
          : "Live stream unavailable. Falling back to polling every 20s"
      }
      className="flex h-6 items-center gap-1.5 rounded-full border border-border px-2 text-[11px] text-muted-foreground"
    >
      <span
        className={cn(
          "h-1.5 w-1.5 rounded-full",
          state === "connected" ? "bg-success" : state === "connecting" ? "animate-pulse bg-warning" : "bg-subtle-foreground"
        )}
      />
      <span className={cn(compact ? "sr-only" : "max-sm:sr-only")}>{label}</span>
    </div>
  );
}

export function AppShell({ children }: { children: React.ReactNode }) {
  const pathname = usePathname();
  const { loading, user, authStatus, theme, toggleTheme, wsState, logout, devices } = useApp();
  const [mobileOpen, setMobileOpen] = useState(false);
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [collapsed, setCollapsed] = useState(false);
  const drawerRef = useRef<HTMLDivElement>(null);
  useDialogBehavior(mobileOpen, () => setMobileOpen(false), drawerRef);

  useEffect(() => {
    setCollapsed(localStorage.getItem("ch-sidebar") === "collapsed");
  }, []);

  const toggleSidebar = () =>
    setCollapsed((v) => {
      localStorage.setItem("ch-sidebar", v ? "expanded" : "collapsed");
      return !v;
    });

  useEffect(() => {
    setMobileOpen(false);
  }, [pathname]);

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
        <p className="mt-1.5 max-w-sm text-[13px] leading-relaxed text-muted-foreground">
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

  const current = currentNavItem(pathname);
  const isDeviceDetail = pathname.startsWith("/devices/");
  const onlineCount = devices.filter((d) => d.status === "online" && !d.is_demo).length;
  const initials = user.name
    .split(/\s+/)
    .map((p) => p[0])
    .join("")
    .slice(0, 2)
    .toUpperCase();

  const sidebar = (onNavigate?: () => void, mini = false) => (
    <div className="flex h-full flex-col">
      <div className={cn("flex h-12 shrink-0 items-center border-b border-border", mini ? "justify-center" : "justify-between px-4")}>
        <Link href="/" onClick={onNavigate} className="flex items-center gap-2.5 rounded-md" aria-label="Compute Hub home">
          <Logo className="h-5 w-5" />
          {!mini && <span className="text-[13px] font-semibold tracking-tight text-foreground">Compute Hub</span>}
        </Link>
        {onNavigate && (
          <Button variant="ghost" size="icon-sm" onClick={onNavigate} aria-label="Close navigation">
            <X className="h-4 w-4" />
          </Button>
        )}
      </div>

      <nav className={cn("flex-1 space-y-4 overflow-y-auto py-3", mini ? "px-3" : "px-2.5")} aria-label="Main navigation">
        {NAV_GROUPS.map((group, i) => (
          <div key={group.label} className="space-y-px">
            {mini ? (
              i > 0 && <div className="mb-3 border-t border-border" aria-hidden="true" />
            ) : (
              <p className="px-2.5 pb-1.5 text-[10.5px] font-medium tracking-wider text-subtle-foreground uppercase">{group.label}</p>
            )}
            {group.items.map((item) => (
              <NavLink key={item.href} item={item} pathname={pathname} collapsed={mini} onNavigate={onNavigate} />
            ))}
          </div>
        ))}
      </nav>

      <div className={cn("space-y-px border-t border-border py-2", mini ? "px-3" : "px-2.5")}>
        <NavLink item={SETTINGS_ITEM} pathname={pathname} collapsed={mini} onNavigate={onNavigate} />
        {!onNavigate && (
          <button
            type="button"
            onClick={toggleSidebar}
            aria-label={mini ? "Expand sidebar" : "Collapse sidebar"}
            aria-expanded={!mini}
            title={mini ? "Expand sidebar" : undefined}
            className={cn(
              "flex h-8 items-center gap-2.5 rounded-lg text-[13px] text-muted-foreground transition-colors hover:bg-muted/60 hover:text-foreground",
              mini ? "w-8 justify-center" : "w-full px-2.5"
            )}
          >
            {mini ? <PanelLeftOpen className="h-4 w-4" strokeWidth={1.75} /> : <PanelLeftClose className="h-4 w-4" strokeWidth={1.75} />}
            {!mini && "Collapse"}
          </button>
        )}
      </div>

      <div className={cn("flex items-center border-t border-border py-2.5", mini ? "flex-col gap-1.5 px-3" : "gap-2.5 px-4")}>
        <span
          title={mini ? `${user.name} · ${user.role}` : undefined}
          className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full border border-border bg-muted text-[10px] font-medium text-foreground"
        >
          {initials || "U"}
        </span>
        {!mini && (
          <div className="min-w-0 flex-1">
            <p className="truncate text-xs font-medium text-foreground">{user.name}</p>
            <p className="truncate text-[11px] text-muted-foreground capitalize">{user.role}</p>
          </div>
        )}
        <Button variant="ghost" size="icon-sm" className="h-7 w-7" onClick={logout} aria-label="Sign out" title="Sign out">
          <LogOut className="h-3.5 w-3.5" />
        </Button>
      </div>
    </div>
  );

  const tabs: Array<{ label: string; href: string; icon: typeof Laptop }> = [
    { label: "Overview", href: "/", icon: LayoutDashboard },
    { label: "Devices", href: "/devices", icon: Laptop },
    { label: "Activity", href: "/activity", icon: Activity },
  ];

  return (
    <div className="flex min-h-dvh bg-background text-foreground">
      <a
        href="#main"
        className="sr-only z-[80] rounded-md bg-primary px-3 py-2 text-sm text-primary-foreground focus:not-sr-only focus:fixed focus:top-3 focus:left-3"
      >
        Skip to content
      </a>

      {/* Desktop sidebar */}
      <aside
        className={cn(
          "hidden shrink-0 border-r border-border bg-card transition-[width] duration-150 lg:sticky lg:top-0 lg:block lg:h-dvh",
          collapsed ? "w-14" : "w-56"
        )}
      >
        {sidebar(undefined, collapsed)}
      </aside>

      {/* Mobile drawer */}
      {mobileOpen && (
        <div
          className="fixed inset-0 z-50 bg-black/55 backdrop-blur-[3px] motion-safe:animate-fade-in lg:hidden"
          onMouseDown={(e) => {
            if (e.target === e.currentTarget) setMobileOpen(false);
          }}
        >
          <div
            ref={drawerRef}
            role="dialog"
            aria-modal="true"
            aria-label="Navigation"
            className="pt-safe pb-safe h-full w-[17rem] max-w-[85vw] border-r border-border bg-card shadow-[var(--shadow-pop)] motion-safe:animate-drawer-in"
          >
            {sidebar(() => setMobileOpen(false))}
          </div>
        </div>
      )}

      <div className="flex min-w-0 flex-1 flex-col">
        <header className="pt-safe sticky top-0 z-30 border-b border-border bg-background/85 backdrop-blur-md">
          <div className="flex h-12 items-center justify-between gap-3 px-4 sm:px-6">
            <div className="flex min-w-0 items-center gap-2">
              <Button
                variant="ghost"
                size="icon-sm"
                className="-ml-1.5 lg:hidden"
                onClick={() => setMobileOpen(true)}
                aria-label="Open navigation"
              >
                <Menu className="h-[18px] w-[18px]" />
              </Button>
              <nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-2 text-[13px]">
                <Link href="/" className="hidden shrink-0 text-muted-foreground hover:text-foreground sm:block">
                  Compute Hub
                </Link>
                {current && (
                  <>
                    <Slash className="hidden sm:inline" />
                    {isDeviceDetail ? (
                      <Link href="/devices" className="shrink-0 text-muted-foreground hover:text-foreground">
                        {current.label}
                      </Link>
                    ) : (
                      <span aria-current="page" className="truncate font-medium text-foreground">
                        {current.label}
                      </span>
                    )}
                  </>
                )}
                {isDeviceDetail && (
                  <>
                    <Slash />
                    <span aria-current="page" className="truncate font-medium text-foreground">
                      {devices.find((d) => pathname === `/devices/${d.id}`)?.name ?? "Device"}
                    </span>
                  </>
                )}
              </nav>
            </div>

            <div className="flex shrink-0 items-center gap-2">
              <button
                type="button"
                onClick={() => setPaletteOpen(true)}
                className="hidden h-8 w-56 items-center gap-2 rounded-lg border border-border bg-card pr-1.5 pl-2.5 text-xs text-subtle-foreground transition-colors hover:border-border-strong hover:text-muted-foreground md:flex"
              >
                <Search className="h-3.5 w-3.5" />
                <span className="flex-1 text-left">Search…</span>
                <Kbd>⌘K</Kbd>
              </button>
              <Button variant="ghost" size="icon-sm" onClick={() => setPaletteOpen(true)} aria-label="Search" className="md:hidden">
                <Search className="h-4 w-4" />
              </Button>
              {onlineCount > 0 && (
                <span className="hidden text-[11px] text-muted-foreground tabular-nums xl:inline">{onlineCount} online</span>
              )}
              <LiveIndicator state={wsState} />
              <Button
                variant="ghost"
                size="icon-sm"
                onClick={toggleTheme}
                aria-label={theme === "dark" ? "Switch to light theme" : "Switch to dark theme"}
                title="Toggle theme"
              >
                {theme === "dark" ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
              </Button>
            </div>
          </div>
        </header>

        <main
          id="main"
          key={pathname}
          className="mx-auto w-full max-w-6xl flex-1 px-4 pt-6 pb-[calc(6rem+env(safe-area-inset-bottom))] motion-safe:animate-rise-in sm:px-6 lg:px-10 lg:pt-8 lg:pb-16"
        >
          {children}
        </main>
      </div>

      {/* Mobile tab bar (iPhone PWA) */}
      <nav
        aria-label="Primary"
        className="pb-safe fixed inset-x-0 bottom-0 z-40 border-t border-border bg-background/85 backdrop-blur-xl backdrop-saturate-150 lg:hidden"
      >
        <div className="mx-auto grid h-14 max-w-md grid-cols-4">
          {tabs.map((t) => {
            const active = isActive(pathname, t.href);
            const Icon = t.icon;
            return (
              <Link
                key={t.href}
                href={t.href}
                aria-current={active ? "page" : undefined}
                className={cn(
                  "flex flex-col items-center justify-center gap-0.5 text-[10.5px] font-medium transition-colors",
                  active ? "text-foreground" : "text-subtle-foreground"
                )}
              >
                <Icon className="h-5 w-5" strokeWidth={active ? 2.1 : 1.8} />
                {t.label}
              </Link>
            );
          })}
          <button
            type="button"
            onClick={() => setMobileOpen(true)}
            className="flex flex-col items-center justify-center gap-0.5 text-[10.5px] font-medium text-subtle-foreground"
          >
            <Menu className="h-5 w-5" strokeWidth={1.8} />
            More
          </button>
        </div>
      </nav>

      <CommandPalette open={paletteOpen} onClose={() => setPaletteOpen(false)} />
    </div>
  );
}
