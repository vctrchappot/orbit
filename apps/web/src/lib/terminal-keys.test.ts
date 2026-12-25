import assert from "node:assert/strict";
import test from "node:test";
import { NO_MODIFIERS, activeModifiers, afterKey, modifyInput, specialKey, tapModifier } from "./terminal-keys.ts";

const none = { ctrl: false, alt: false, shift: false };
const ctrl = { ...none, ctrl: true };

test("ctrl turns letters into control characters, whatever their case", () => {
  for (const [key, code] of [["c", 3], ["C", 3], ["d", 4], ["z", 26], ["l", 12], ["[", 27], ["_", 31], ["/", 31], [" ", 0]] as const) {
    assert.equal(modifyInput(key, ctrl), String.fromCharCode(code), key);
  }
  assert.equal(modifyInput("ö", ctrl), "ö");
  assert.equal(modifyInput("1", ctrl), "1");
});

test("alt and shift combine with typed characters", () => {
  assert.equal(modifyInput("b", { ...none, alt: true }), "\x1bb");
  assert.equal(modifyInput("b", { ...none, shift: true }), "B");
  assert.equal(modifyInput("c", { ...ctrl, alt: true }), "\x1b\x03");
  assert.equal(modifyInput("x", none), "x");
});

test("pasted text and terminal answers are left alone", () => {
  assert.equal(modifyInput("cd /tmp", ctrl), null);
  assert.equal(modifyInput("\x1b[1;1R", ctrl), null);
});

test("special keys", () => {
  assert.equal(specialKey("up", none), "\x1b[A");
  assert.equal(specialKey("up", none, true), "\x1bOA");
  assert.equal(specialKey("left", ctrl, true), "\x1b[1;5D");
  assert.equal(specialKey("right", { ctrl: true, alt: true, shift: true }), "\x1b[1;8C");
  assert.equal(specialKey("tab", { ...none, shift: true }), "\x1b[Z");
  assert.equal(specialKey("enter", none), "\r");
  assert.equal(specialKey("enter", { ...none, alt: true }), "\x1b\r");
  assert.equal(specialKey("esc", none), "\x1b");
});

test("one tap is for one key, two quick taps lock", () => {
  assert.equal(tapModifier("off", Infinity), "once");
  assert.equal(tapModifier("once", 200), "lock");
  assert.equal(tapModifier("once", 900), "off");
  assert.equal(tapModifier("lock", 100), "off");
  assert.deepEqual(afterKey({ ctrl: "once", alt: "lock", shift: "off" }), { ctrl: "off", alt: "lock", shift: "off" });
  assert.deepEqual(activeModifiers({ ...NO_MODIFIERS, alt: "lock" }), { ctrl: false, alt: true, shift: false });
});
