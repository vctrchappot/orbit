import assert from "node:assert/strict";
import test from "node:test";
import { formatShare, uptimeText } from "./uptime.ts";

const from = "2026-12-25T00:00:00Z";
const share = (online_seconds: number, total_seconds: number) => formatShare({ from, online_seconds, total_seconds });

test("the share is rounded down and never hides an outage", () => {
  assert.equal(share(3600, 3600), "100%");
  assert.equal(share(3599, 3600), "100%");
  assert.equal(share(604_700, 604_800), "99.9%");
  assert.equal(share(3570, 3600), "99.1%");
  assert.equal(share(969, 1000), "96%");
  assert.equal(share(5, 3600), "<1%");
  assert.equal(share(0, 3600), "0%");
  assert.equal(share(0, 0), "0%");
});

test("the text says when a device was not there for the whole period", () => {
  const u = { from, online_seconds: 5400, total_seconds: 7200 };
  assert.equal(uptimeText(u, Date.parse(from)), "1h 30m of 2h 0m");
  assert.equal(uptimeText(u, Date.parse(from) - 3_600_000), "1h 30m of 2h 0m since first seen");
});
