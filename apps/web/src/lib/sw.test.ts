import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import vm from "node:vm";

type Handler = (event: Record<string, unknown>) => void;

/** Runs the service worker outside a browser and records what it does. */
function worker(windows: { focus: () => Promise<unknown> }[] = []) {
  const handlers: Record<string, Handler> = {};
  const shown: [string, Record<string, unknown>][] = [];
  const opened: string[] = [];
  const self = {
    location: { origin: "https://orbit.test" },
    addEventListener: (type: string, handler: Handler) => (handlers[type] = handler),
    registration: { showNotification: async (title: string, options: Record<string, unknown>) => void shown.push([title, options]) },
    clients: { matchAll: async () => windows, openWindow: async (url: string) => void opened.push(url) },
  };
  vm.runInNewContext(readFileSync(new URL("../../public/sw.js", import.meta.url), "utf8"), { self, URL });
  const fire = async (type: string, event: Record<string, unknown>) => {
    let done: unknown;
    handlers[type]({ ...event, waitUntil: (p: unknown) => (done = p) });
    await done;
  };
  return { fire, shown, opened };
}

test("a push message is shown, also when it cannot be read", async () => {
  const w = worker();
  await w.fire("push", { data: { json: () => ({ title: "Disk", body: "93%", url: "/devices/1", tag: "disk:1" }) } });
  await w.fire("push", { data: { json: () => JSON.parse("{") } });
  await w.fire("push", { data: null });
  assert.equal(w.shown[0][0], "Disk");
  assert.equal(w.shown[0][1].body, "93%");
  assert.equal(w.shown[0][1].tag, "disk:1");
  assert.deepEqual([w.shown[1][0], w.shown[2][0]], ["Orbit", "Orbit"]);
});

test("a tap opens the page of the message, but never another site", async () => {
  const tap = (url: string) => ({ notification: { close: () => {}, data: { url } } });
  const w = worker();
  await w.fire("notificationclick", tap("/devices/1"));
  await w.fire("notificationclick", tap("https://elsewhere.test/"));
  assert.deepEqual(w.opened, ["https://orbit.test/devices/1"]);

  const visited: string[] = [];
  const open = { focus: async () => ({ navigate: async (url: string) => void visited.push(url) }) };
  const running = worker([open]);
  await running.fire("notificationclick", tap("/activity"));
  assert.deepEqual([visited, running.opened], [["https://orbit.test/activity"], []]);
});
