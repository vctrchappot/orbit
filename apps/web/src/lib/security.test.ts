import assert from "node:assert/strict";
import test from "node:test";
import type { SecurityReport, SSHKey } from "@compute-hub/api-client";
import { EMPTY_DRAFT, TAILNET, countdown, describeRule, draftChange, isEmptyChange, keyState, looksLikeNetwork, reportDraft, settingsDraft } from "./security.ts";

const report = {
  ssh: {
    installed: true,
    running: true,
    config: { password_auth: true, root_login: "prohibit-password", pubkey_auth: true, ports: [22], allow_users: ["me"], max_auth_tries: 6, x11_forwarding: false },
  },
  firewall: { engine: "ufw", enabled: false, rules: [], foreign: [], complete: true, features: [] },
} as unknown as SecurityReport;

test("a form nobody touched changes nothing", () => {
  const base = reportDraft(report);
  const { change, error } = draftChange(base, { ...base });
  assert.equal(error, "");
  assert.ok(isEmptyChange(change));
});

test("only what was touched is sent", () => {
  const base = reportDraft(report);
  assert.deepEqual(draftChange(base, { ...base, password: "off", ports: "22,  2222" }).change, { ssh: { password_auth: false, ports: [22, 2222] } });
  assert.deepEqual(draftChange(base, { ...base, users: "" }).change, { ssh: { allow_users: [] } });
  assert.deepEqual(draftChange(base, { ...base, firewall: "on" }).change, { firewall: { enabled: true } });
});

test("mistakes are named instead of sent", () => {
  const base = reportDraft(report);
  assert.match(draftChange(base, { ...base, ports: "" }).error, /at least one port/);
  assert.match(draftChange(base, { ...base, ports: "ssh" }).error, /number from 1/);
  assert.match(draftChange(base, { ...base, ports: "70000" }).error, /number from 1/);
  assert.match(draftChange(base, { ...base, tries: "0" }).error, /between 1 and 20/);
  assert.match(draftChange(base, { ...base, password: "off", pubkey: "off" }).error, /both be off/);
});

test("a profile comes back from the form as it was", () => {
  const settings = {
    ssh: { password_auth: false, root_login: "no" as const, max_auth_tries: 3 },
    firewall: { enabled: true, default_inbound: "deny" as const, rules: [{ id: "a", action: "allow" as const, protocol: "tcp" as const, port: 22, source: TAILNET }] },
  };
  assert.deepEqual(draftChange(EMPTY_DRAFT, settingsDraft(settings)).change, settings);
});

test("rules read like sentences", () => {
  assert.equal(describeRule({ id: "a", action: "allow", protocol: "tcp", port: 22, source: TAILNET }), "Let in TCP 22 from Tailscale");
  assert.equal(describeRule({ id: "a", action: "deny", protocol: "udp", port: 1, port_end: 9 }), "Block UDP 1–9 from everywhere");
  assert.equal(describeRule({ id: "a", action: "allow", protocol: "tcp", port: 80, interface: "eth0" }), "Let in TCP 80 on eth0");
});

test("the state of a key", () => {
  const now = Date.parse("2026-01-01T00:00:00Z");
  const key = (k: Partial<SSHKey>) => keyState(k as SSHKey, now);
  assert.equal(key({}), "active");
  assert.equal(key({ expires_at: "2026-01-05T00:00:00Z" }), "expiring");
  assert.equal(key({ expires_at: "2026-03-05T00:00:00Z" }), "active");
  assert.equal(key({ expires_at: "2025-12-31T00:00:00Z" }), "expired");
  assert.equal(key({ expires_at: "2025-12-31T00:00:00Z", revoked_at: "2025-12-01T00:00:00Z" }), "revoked");
});

test("networks and countdowns", () => {
  assert.ok(looksLikeNetwork("192.168.1.0/24") && looksLikeNetwork("fd7a::/48"));
  assert.ok(!looksLikeNetwork("192.168.1.4") && !looksLikeNetwork("home"));
  assert.equal(countdown("2026-01-01T00:04:07Z", Date.parse("2026-01-01T00:00:00Z")), "4:07");
  assert.equal(countdown("2025-01-01T00:00:00Z", Date.parse("2026-01-01T00:00:00Z")), "0:00");
});
