import assert from "node:assert/strict";
import { test } from "node:test";
import type { Gap } from "@compute-hub/api-client";
import { gapLength, gapText } from "./gaps.ts";

const gap = (g: Partial<Gap>): Gap => ({ from: "2026-12-01T10:00:00Z", to: "2026-12-01T10:00:48Z", kind: "", ...g });

test("says who and what, if it is known", () => {
  assert.deepEqual(gapText(gap({ kind: "restart", cause: "command", by: "sam" })), { title: "Restarted", detail: "By sam, on the device" });
  assert.deepEqual(gapText(gap({ kind: "sleep", cause: "orbit", by: "a@b.c" })), { title: "Asleep", detail: "Through Orbit, by a@b.c" });
  assert.deepEqual(gapText(gap({ kind: "sleep" })), { title: "Asleep", detail: undefined });
});

test("does not guess", () => {
  assert.match(gapText(gap({})).detail ?? "", /not recorded/);
  assert.match(gapText(gap({ to: null })).detail ?? "", /once it is back/);
  assert.match(gapText(gap({ kind: "something new" })).detail ?? "", /not recorded/);
});

test("length", () => {
  assert.equal(gapLength(gap({}), 0), "48s");
  assert.equal(gapLength(gap({ to: null }), Date.parse("2026-12-01T10:12:00Z")), "12m");
});
