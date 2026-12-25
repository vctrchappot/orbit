import type { NotificationSettings } from "@compute-hub/api-client";
import { api } from "@/lib/api";

/** Remembers that messages were turned on in this browser, to repair a lost subscription. */
const WANTED = "orbit-push";

export type PushSupport = "ready" | "install" | "blocked" | "unsupported";

const isIOS = () => /iPhone|iPad|iPod/.test(navigator.userAgent) || (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1);

export function pushSupport(): PushSupport {
  if (!("serviceWorker" in navigator) || !("PushManager" in window) || !("Notification" in window)) {
    // iPhones offer push messages only to apps on the home screen.
    return isIOS() && !window.matchMedia("(display-mode: standalone)").matches ? "install" : "unsupported";
  }
  return Notification.permission === "denied" ? "blocked" : "ready";
}

export function browserLabel(): string {
  const ua = navigator.userAgent;
  if (/iPhone/.test(ua)) return "iPhone";
  if (isIOS()) return "iPad";
  const system = /Android/.test(ua) ? "Android" : /Mac/.test(ua) ? "Mac" : /Windows/.test(ua) ? "Windows" : /Linux/.test(ua) ? "Linux" : "";
  const browser = /Edg\//.test(ua) ? "Edge" : /Firefox\//.test(ua) ? "Firefox" : /Chrome\//.test(ua) ? "Chrome" : /Safari\//.test(ua) ? "Safari" : "Browser";
  return system ? `${browser} on ${system}` : browser;
}

function keyBytes(key: string): Uint8Array<ArrayBuffer> {
  const raw = atob(key.replace(/-/g, "+").replace(/_/g, "/"));
  return Uint8Array.from(raw, (c) => c.charCodeAt(0));
}

const sameKey = (sub: PushSubscription, key: string) => {
  const own = sub.options.applicationServerKey;
  const want = keyBytes(key);
  if (!own) return false;
  const bytes = new Uint8Array(own);
  return bytes.length === want.length && bytes.every((b, i) => b === want[i]);
};

/** The id the server gives this browser's subscription. */
async function idOf(sub: PushSubscription): Promise<string> {
  const hash = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(sub.endpoint));
  return Array.from(new Uint8Array(hash).slice(0, 16), (b) => b.toString(16).padStart(2, "0")).join("");
}

async function current(): Promise<PushSubscription | null> {
  if (!("serviceWorker" in navigator) || !("PushManager" in window)) return null;
  const reg = await navigator.serviceWorker.getRegistration();
  return (await reg?.pushManager.getSubscription()) ?? null;
}

/** The id of this browser among the subscriptions, or null when it is not one of them. */
export async function thisDevice(settings: NotificationSettings): Promise<string | null> {
  const sub = await current();
  if (!sub || !sameKey(sub, settings.public_key)) return null;
  const id = await idOf(sub);
  return settings.subscriptions.some((s) => s.id === id) ? id : null;
}

async function subscribe(publicKey: string): Promise<void> {
  const reg = await navigator.serviceWorker.ready;
  let sub = await reg.pushManager.getSubscription();
  if (sub && !sameKey(sub, publicKey)) {
    await sub.unsubscribe();
    sub = null;
  }
  sub ??= await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: keyBytes(publicKey) });
  await api.subscribePush(sub.toJSON(), browserLabel());
  window.localStorage.setItem(WANTED, "1");
}

/** Asks for permission and subscribes. Must run in answer to a click. */
export async function enablePush(publicKey: string): Promise<"on" | "refused"> {
  if ((await Notification.requestPermission()) !== "granted") return "refused";
  await subscribe(publicKey);
  return "on";
}

export async function disablePush(): Promise<void> {
  window.localStorage.removeItem(WANTED);
  const sub = await current();
  if (!sub) return;
  const id = await idOf(sub);
  await sub.unsubscribe();
  await api.unsubscribePush(id).catch(() => undefined);
}

/** Browsers drop subscriptions now and then, and the server may have a new key. */
export async function refreshPush(): Promise<void> {
  if (!window.localStorage.getItem(WANTED) || pushSupport() !== "ready" || Notification.permission !== "granted") return;
  const [settings, sub] = await Promise.all([api.getNotifications(), current()]);
  if (!settings.public_key) return;
  if (!sub || !sameKey(sub, settings.public_key)) {
    await subscribe(settings.public_key);
  } else if (!(await thisDevice(settings))) {
    // Removed from another device: that decision counts here too.
    await disablePush();
  }
}
