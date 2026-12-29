"use client";

import React, { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { CheckCircle2, Info, X, XCircle } from "lucide-react";
import {
  ApiError,
  buildEventsWsUrl,
  type AuditLog,
  type AuthStatus,
  type CapabilitiesResponse,
  type Device,
  type DeviceAction,
  type LiveEvent,
  type MyPermissions,
  type OrbitNotification,
  type Permission,
  type User,
  type WakeRequest,
} from "@compute-hub/api-client";
import { cn } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { disablePush, refreshPush } from "@/lib/push";

type Theme = "light" | "dark";
export type ThemePreference = Theme | "system";
type WsState = "connected" | "connecting" | "offline";
type ToastTone = "info" | "success" | "error";

interface Toast {
  id: number;
  message: string;
  tone: ToastTone;
}

interface AppContextValue {
  loading: boolean;
  /** False while the devices could not be loaded even once, so no view claims there are none. */
  dataLoaded: boolean;
  authStatus: AuthStatus | null;
  user: User | null;
  theme: Theme;
  themePreference: ThemePreference;
  setThemePreference: (p: ThemePreference) => void;
  toggleTheme: () => void;
  wsState: WsState;
  devices: Device[];
  capabilities: CapabilitiesResponse | null;
  recentAudit: AuditLog[];
  recentWakes: WakeRequest[];
  recentActions: DeviceAction[];
  refreshAuth: () => Promise<void>;
  refreshData: () => Promise<void>;
  logout: () => Promise<void>;
  lastEvent: LiveEvent | null;
  toast: (message: string, tone?: ToastTone) => void;
  /** Whether the access rules leave this to the signed-in user. The server checks it again. */
  may: (permission: Permission, deviceId?: string) => boolean;
  /** Sends a real magic packet; returns true when the control plane accepted it. */
  wakeDevice: (device: Device) => Promise<boolean>;
  wakingIds: ReadonlySet<string>;
}

const AppContext = createContext<AppContextValue | null>(null);

export function useApp() {
  const ctx = useContext(AppContext);
  if (!ctx) throw new Error("useApp must be used inside AppProvider");
  return ctx;
}

function systemTheme(): Theme {
  return window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
}

function applyTheme(theme: Theme) {
  const root = document.documentElement;
  root.classList.add("theme-switching");
  root.classList.toggle("dark", theme === "dark");
  root.style.colorScheme = theme;
  document.querySelector('meta[name="theme-color"]:not([media])')?.setAttribute("content", theme === "dark" ? "#10151d" : "#f2f5f9");
  window.requestAnimationFrame(() => window.requestAnimationFrame(() => root.classList.remove("theme-switching")));
}

function upsert<T extends { id: string }>(list: T[], item: T, max: number): T[] {
  const idx = list.findIndex((x) => x.id === item.id);
  if (idx === -1) return [item, ...list].slice(0, max);
  const next = [...list];
  next[idx] = item;
  return next;
}

export function AppProvider({ children }: { children: React.ReactNode }) {
  const [loading, setLoading] = useState(true);
  const [dataLoaded, setDataLoaded] = useState(false);
  const [authStatus, setAuthStatus] = useState<AuthStatus | null>(null);
  const [user, setUser] = useState<User | null>(null);
  const [themePreference, setThemePreferenceState] = useState<ThemePreference>("system");
  const [theme, setTheme] = useState<Theme>("dark");
  const [wsState, setWsState] = useState<WsState>("offline");
  const [devices, setDevices] = useState<Device[]>([]);
  const [capabilities, setCapabilities] = useState<CapabilitiesResponse | null>(null);
  const [recentAudit, setRecentAudit] = useState<AuditLog[]>([]);
  const [recentWakes, setRecentWakes] = useState<WakeRequest[]>([]);
  const [recentActions, setRecentActions] = useState<DeviceAction[]>([]);
  const [lastEvent, setLastEvent] = useState<LiveEvent | null>(null);
  const [toasts, setToasts] = useState<Toast[]>([]);
  const [wakingIds, setWakingIds] = useState<ReadonlySet<string>>(new Set());
  const [withheld, setWithheld] = useState<MyPermissions>({ denied: [], denied_on: {} });
  const toastId = useRef(0);

  const dismissToast = useCallback((id: number) => {
    setToasts((prev) => prev.filter((t) => t.id !== id));
  }, []);

  const toast = useCallback(
    (message: string, tone: ToastTone = "info") => {
      const id = ++toastId.current;
      setToasts((prev) => [...prev.slice(-2), { id, message, tone }]);
      window.setTimeout(() => dismissToast(id), tone === "error" ? 7000 : 4200);
    },
    [dismissToast]
  );

  // Theme: explicit preference or follow the OS.
  useEffect(() => {
    const saved = window.localStorage.getItem("ch-theme");
    const pref: ThemePreference = saved === "light" || saved === "dark" ? saved : "system";
    setThemePreferenceState(pref);
  }, []);

  useEffect(() => {
    const resolve = () => {
      const t = themePreference === "system" ? systemTheme() : themePreference;
      setTheme(t);
      applyTheme(t);
    };
    resolve();
    if (themePreference !== "system") return;
    const mq = window.matchMedia("(prefers-color-scheme: dark)");
    mq.addEventListener("change", resolve);
    return () => mq.removeEventListener("change", resolve);
  }, [themePreference]);

  const setThemePreference = useCallback((p: ThemePreference) => {
    if (p === "system") window.localStorage.removeItem("ch-theme");
    else window.localStorage.setItem("ch-theme", p);
    setThemePreferenceState(p);
  }, []);

  const toggleTheme = useCallback(() => {
    setThemePreference(theme === "dark" ? "light" : "dark");
  }, [theme, setThemePreference]);

  // Register minimal service worker for PWA readiness
  useEffect(() => {
    if ("serviceWorker" in navigator) {
      navigator.serviceWorker.register("/sw.js").catch(() => {});
    }
  }, []);

  const refreshData = useCallback(async () => {
    // Each answer counts on its own: a failing log must not hide the devices.
    const [devRes, capRes, audRes, wakeRes, actRes] = await Promise.allSettled([
      api.listDevices(),
      api.getCapabilities(),
      api.listAuditLogs({ limit: 60 }),
      api.listWakeRequests(30),
      api.listActions(30),
    ]);
    if (devRes.status === "fulfilled") {
      setDevices(devRes.value.devices);
      setDataLoaded(true);
    }
    if (capRes.status === "fulfilled") setCapabilities(capRes.value);
    if (audRes.status === "fulfilled") setRecentAudit(audRes.value.audit_logs);
    if (wakeRes.status === "fulfilled") setRecentWakes(wakeRes.value.wake_requests);
    if (actRes.status === "fulfilled") setRecentActions(actRes.value.actions);
  }, []);

  const refreshAuth = useCallback(async () => {
    try {
      const status = await api.getAuthStatus();
      setAuthStatus(status);
      setUser(status.user);
      if (status.authenticated && status.user) {
        await refreshData();
      } else {
        setDataLoaded(false);
        setDevices([]);
        setRecentAudit([]);
        setRecentWakes([]);
        setRecentActions([]);
      }
    } catch {
      setAuthStatus(null);
      setUser(null);
    } finally {
      setLoading(false);
    }
  }, [refreshData]);

  useEffect(() => {
    refreshAuth();
  }, [refreshAuth]);

  const logout = useCallback(async () => {
    // Whoever signs out here should not go on receiving messages here.
    await disablePush().catch(() => undefined);
    try {
      await api.logout();
    } finally {
      await refreshAuth();
    }
  }, [refreshAuth]);

  const wakeDevice = useCallback(
    async (device: Device) => {
      setWakingIds((prev) => new Set(prev).add(device.id));
      try {
        const res = await api.wakeDevice(device.id);
        setRecentWakes((prev) => upsert(prev, res.wake_request, 30));
        toast(
          res.wake_request.status === "failed"
            ? res.message
            : `Wake signal sent to ${device.name}. Waiting for it to connect…`,
          res.wake_request.status === "failed" ? "error" : "success"
        );
        return res.wake_request.status !== "failed";
      } catch (err) {
        toast(err instanceof ApiError ? err.message : "Could not send the wake signal", "error");
        return false;
      } finally {
        setWakingIds((prev) => {
          const next = new Set(prev);
          next.delete(device.id);
          return next;
        });
      }
    },
    [toast]
  );

  const accessEvent = lastEvent?.type === "security.updated" && (lastEvent.payload as { part?: string }).part === "access" ? lastEvent : null;
  useEffect(() => {
    if (!user) return setWithheld({ denied: [], denied_on: {} });
    api
      .getMyPermissions()
      .then(setWithheld)
      .catch(() => undefined);
  }, [user, accessEvent]);
  const may = useCallback(
    (permission: Permission, deviceId?: string) => !withheld.denied.includes(permission) && !(deviceId && withheld.denied_on[deviceId]?.includes(permission)),
    [withheld]
  );

  useEffect(() => {
    if (user) void refreshPush().catch(() => undefined);
  }, [user]);

  // Live WebSocket subscription with exponential backoff + fallback polling.
  useEffect(() => {
    if (!user) {
      setWsState("offline");
      return;
    }

    let cancelled = false;
    let ws: WebSocket | null = null;
    let retryTimer: number | null = null;
    let attempt = 0;

    const connect = () => {
      if (cancelled) return;
      setWsState("connecting");
      const explicitWsBase = process.env.NEXT_PUBLIC_CORE_WS_URL;
      const url = buildEventsWsUrl(explicitWsBase || undefined);
      ws = new WebSocket(url);

      ws.onopen = () => {
        if (cancelled) return;
        attempt = 0;
        setWsState("connected");
      };

      ws.onmessage = (evt) => {
        try {
          const ev = JSON.parse(evt.data) as LiveEvent;
          // Each one by itself: of two that arrive together, React would only show the last.
          flushSync(() => setLastEvent(ev));
          if (ev.type === "device.updated") {
            const dev = ev.payload as Device;
            setDevices((prev) => {
              const idx = prev.findIndex((d) => d.id === dev.id);
              if (idx === -1) return [...prev, dev];
              const next = [...prev];
              next[idx] = dev;
              return next;
            });
          } else if (ev.type === "device.deleted") {
            const { id } = ev.payload as { id: string };
            setDevices((prev) => prev.filter((d) => d.id !== id));
          } else if (ev.type === "audit.created") {
            const rec = ev.payload as AuditLog;
            setRecentAudit((prev) => [rec, ...prev.filter((a) => a.id !== rec.id)].slice(0, 80));
          } else if (ev.type === "wake.updated") {
            setRecentWakes((prev) => upsert(prev, ev.payload as WakeRequest, 30));
          } else if (ev.type === "action.updated") {
            setRecentActions((prev) => upsert(prev, ev.payload as DeviceAction, 30));
          } else if (ev.type === "notification.created") {
            const n = ev.payload as OrbitNotification;
            toast([n.title, n.message].filter(Boolean).join(": "), "info");
          }
        } catch {
          // ignore malformed frames
        }
      };

      ws.onclose = () => {
        if (cancelled) return;
        setWsState("offline");
        attempt += 1;
        const delay = Math.min(30000, 1500 * Math.pow(1.6, attempt - 1));
        retryTimer = window.setTimeout(connect, delay);
      };

      ws.onerror = () => {
        ws?.close();
      };
    };

    connect();
    // Periodic safety poll keeps views fresh even behind proxies without WS upgrade support.
    const poll = window.setInterval(() => {
      if (!cancelled && document.visibilityState === "visible") {
        api.listDevices().then((r) => setDevices(r.devices)).catch(() => {});
      }
    }, 20000);

    return () => {
      cancelled = true;
      if (retryTimer != null) window.clearTimeout(retryTimer);
      window.clearInterval(poll);
      ws?.close();
    };
  }, [user]);

  const value = useMemo<AppContextValue>(
    () => ({
      loading,
      dataLoaded,
      authStatus,
      user,
      theme,
      themePreference,
      setThemePreference,
      toggleTheme,
      wsState,
      devices,
      capabilities,
      recentAudit,
      recentWakes,
      recentActions,
      refreshAuth,
      refreshData,
      logout,
      lastEvent,
      toast,
      may,
      wakeDevice,
      wakingIds,
    }),
    [
      loading,
      dataLoaded,
      authStatus,
      user,
      theme,
      themePreference,
      setThemePreference,
      toggleTheme,
      wsState,
      devices,
      capabilities,
      recentAudit,
      recentWakes,
      recentActions,
      refreshAuth,
      refreshData,
      logout,
      lastEvent,
      toast,
      may,
      wakeDevice,
      wakingIds,
    ]
  );

  return (
    <AppContext.Provider value={value}>
      {children}
      <div
        aria-live="polite"
        aria-relevant="additions"
        className="pointer-events-none fixed inset-x-0 bottom-[calc(env(safe-area-inset-bottom)+4.75rem)] z-[70] flex flex-col items-center gap-2 px-3 lg:inset-x-auto lg:right-5 lg:bottom-5 lg:items-end"
      >
        {toasts.map((t) => {
          const Icon = t.tone === "error" ? XCircle : t.tone === "success" ? CheckCircle2 : Info;
          return (
            <div
              key={t.id}
              role={t.tone === "error" ? "alert" : "status"}
              className="pointer-events-auto flex w-full max-w-sm items-start gap-2.5 rounded-xl border border-border bg-elevated px-3.5 py-3 text-sm text-foreground shadow-[var(--shadow-pop)] motion-safe:animate-toast-in"
            >
              <Icon
                className={cn(
                  "mt-px h-4 w-4 shrink-0",
                  t.tone === "error" ? "text-danger" : t.tone === "success" ? "text-success" : "text-info"
                )}
              />
              <p className="min-w-0 flex-1 leading-snug">{t.message}</p>
              <button
                type="button"
                onClick={() => dismissToast(t.id)}
                aria-label="Dismiss notification"
                className="-m-2.5 rounded-md p-2.5 text-subtle-foreground transition-colors hover:bg-muted hover:text-foreground"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
          );
        })}
      </div>
    </AppContext.Provider>
  );
}
