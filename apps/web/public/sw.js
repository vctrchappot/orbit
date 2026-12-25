// Minimal service worker: caches only static app assets, never API responses or credentials.
const CACHE_NAME = "orbit-shell-v2";
const STATIC_ASSETS = ["/manifest.webmanifest", "/icon.svg"];

self.addEventListener("install", (event) => {
  event.waitUntil(
    caches.open(CACHE_NAME).then((cache) => cache.addAll(STATIC_ASSETS)).then(() => self.skipWaiting())
  );
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE_NAME).map((k) => caches.delete(k))))
      .then(() => self.clients.claim())
  );
});

self.addEventListener("fetch", (event) => {
  const req = event.request;
  const url = new URL(req.url);
  if (req.method !== "GET" || url.origin !== self.location.origin) return;
  if (url.pathname.startsWith("/api/") || url.pathname.startsWith("/healthz") || url.pathname.startsWith("/readyz")) return;

  if (STATIC_ASSETS.includes(url.pathname)) {
    event.respondWith(
      caches.match(req).then((cached) => cached || fetch(req))
    );
  }
});

// Push messages. The browser requires that every one is shown.
self.addEventListener("push", (event) => {
  let msg = {};
  try {
    msg = event.data ? event.data.json() : {};
  } catch {
    // Shown without its text.
  }
  const options = { body: msg.body || "", icon: "/icon-192.png", badge: "/icon-192.png", timestamp: msg.at, data: { url: msg.url || "/" } };
  // A newer message about the same thing replaces the older one.
  if (msg.tag) Object.assign(options, { tag: msg.tag, renotify: true });
  event.waitUntil(self.registration.showNotification(msg.title || "Orbit", options));
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const url = new URL((event.notification.data && event.notification.data.url) || "/", self.location.origin);
  if (url.origin !== self.location.origin) return;
  event.waitUntil(
    (async () => {
      const open = await self.clients.matchAll({ type: "window" });
      if (open.length > 0) {
        const client = await open[0].focus();
        try {
          await client.navigate(url.href);
          return;
        } catch {
          // Not controlled by this worker yet: open a window instead.
        }
      }
      await self.clients.openWindow(url.href);
    })()
  );
});
