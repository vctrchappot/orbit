import assert from "node:assert/strict";
import { test } from "node:test";
import type { ServiceInfo, SystemUnit } from "@compute-hub/api-client";
import { splitUnits, unitAddress, unitDetail } from "./units.ts";

const unit = (u: Partial<SystemUnit>): SystemUnit => ({ id: "panel.service", name: "Panel", state: "running", main: true, ...u });

test("main and watched units come first, and a watched one that is gone stays", () => {
  const service = { units: [unit({}), unit({ id: "cron.service", main: false }), unit({ id: "ntp.service", main: false })] } as ServiceInfo;
  const { main, rest } = splitUnits(service, ["cron.service", "user/notes.service"]);
  assert.deepEqual(main.map((u) => `${u.id} ${u.state}`), ["panel.service running", "cron.service running", "notes.service stopped"]);
  assert.equal(main[2].user, true);
  assert.deepEqual(rest.map((u) => u.id), ["ntp.service"]);
});

test("only a website that others can reach is opened", () => {
  const web = { port: 8090, web: true };
  assert.equal(unitAddress(unit({ ports: [{ port: 22 }, web] }), "100.64.0.1"), "http://100.64.0.1:8090");
  assert.equal(unitAddress(unit({ ports: [{ ...web, local: true }] }), "100.64.0.1"), "");
  assert.equal(unitAddress(unit({ ports: [web], state: "failed" }), "100.64.0.1"), "");
  assert.equal(unitAddress(unit({ ports: [web] }), ""), "");
});

test("the detail says only what is known", () => {
  assert.equal(unitDetail(unit({ state: "failed" })), "Failed");
  assert.equal(unitDetail(unit({ ports: [{ port: 1, local: true }, { port: 2, local: true }] })), "Running, ports 1, 2 on the device itself");
});
