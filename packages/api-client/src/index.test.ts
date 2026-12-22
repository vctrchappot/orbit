import assert from "node:assert/strict";
import test from "node:test";
import { formatBytes, formatUptime } from "./index.js";

test("formatBytes formats common sizes cleanly", () => {
  assert.equal(formatBytes(undefined), "—");
  assert.equal(formatBytes(512), "512 B");
  assert.equal(formatBytes(24 * 1024 * 1024 * 1024), "24 GB");
});

test("formatUptime formats minutes, hours, and days", () => {
  assert.equal(formatUptime(undefined), "—");
  assert.equal(formatUptime(125), "2m");
  assert.equal(formatUptime(3600 * 3 + 120), "3h 2m");
  assert.equal(formatUptime(86400 * 2 + 3600 * 5), "2d 5h");
});
