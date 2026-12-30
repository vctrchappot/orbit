import assert from "node:assert/strict";
import { test } from "node:test";
import type { ServiceBlueprint, ServiceBlueprintSpec } from "@compute-hub/api-client";
import { containerFacts, plainAddress, sortBlueprints, splitList } from "./service-accounts.ts";

const spec: ServiceBlueprintSpec = {
  name: "Game",
  version: "1",
  containers: [
    {
      name: "server",
      image: "r.example.com/game@sha256:1",
      tag: "1",
      args: ["--world", "a"],
      env: { MODE: "live" },
      secrets: [{ env: "PASSWORD", name: "p" }],
      user: 0,
      root: true,
      writable: true,
      resources: { memory_mb: 512, cpus: 1, pids: 64 },
      health: { command: ["/check"], interval_seconds: 5, start_seconds: 5 },
      volumes: [{ name: "data", path: "/data" }],
      ports: [{ port: 1, protocol: "udp" }],
      stop_seconds: 30,
      stop_signal: "SIGINT",
      restart: "on-failure",
    },
  ],
  endpoints: [{ name: "Game", container: "server", container_port: 1, port: 27015, protocol: "udp", web: false }],
  parameters: [{ key: "title", container: "server", env: "TITLE", type: "string", pattern: "[a-z]+", required: true }],
};

test("leaves out nothing that an administrator approves", () => {
  const text = containerFacts(spec.containers[0], spec).flat().join("\n");
  for (const part of ["r.example.com/game@sha256:1", "root inside", "512 MB", "--world\na", "MODE=live", "PASSWORD", "/data", "until it ends", "/check", "after an error", "SIGINT", "TITLE: text that matches [a-z]+", "UDP 27015"]) {
    assert.ok(text.includes(part), part);
  }
});

test("says little about a plain container", () => {
  const plain = { name: "a", image: "x@sha256:1", user: 0, root: false, writable: false, resources: { memory_mb: 64, cpus: 2, pids: 16 }, stop_seconds: 30, restart: "always" as const };
  assert.deepEqual(containerFacts(plain, { name: "A", version: "1", containers: [plain] }), [
    ["Image", "x@sha256:1"],
    ["Runs as", "the image's own user, never root"],
    ["Limits", "64 MB of memory, 2 cores, 16 processes"],
  ]);
});

test("shows what waits for a decision first", () => {
  const b = (id: string, status: ServiceBlueprint["status"], created_at: string) => ({ id, status, created_at }) as ServiceBlueprint;
  assert.deepEqual(sortBlueprints([b("a", "approved", "3"), b("b", "pending", "1"), b("c", "pending", "2")]).map((x) => x.id), ["c", "b", "a"]);
});

test("reads addresses separated by anything", () => {
  assert.deepEqual(splitList(" 100.64.0.1,\n127.0.0.1  ::1 "), ["100.64.0.1", "127.0.0.1", "::1"]);
});

test("shows a single address without its length", () => {
  assert.deepEqual(["100.64.0.1/32", "fd7a:115c:a1e0::1/128", "100.64.0.0/10"].map(plainAddress), ["100.64.0.1", "fd7a:115c:a1e0::1", "100.64.0.0/10"]);
});
