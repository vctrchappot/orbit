import assert from "node:assert/strict";
import test from "node:test";
import { areaAboveKeyboard } from "./keyboard.ts";

const PAGE = 800;

test("the area above the keyboard follows the visible part", () => {
  assert.deepEqual(areaAboveKeyboard({ height: 450, offsetTop: 0, scale: 1 }, PAGE, true), { top: 0, height: 450 });
  assert.deepEqual(areaAboveKeyboard({ height: 450, offsetTop: 120, scale: 1 }, PAGE, true), { top: 120, height: 450 });
});

test("a browser bar is no keyboard", () => {
  assert.equal(areaAboveKeyboard({ height: 720, offsetTop: 0, scale: 1 }, PAGE, true), null);
});

test("a closed keyboard gives the whole screen back, even when Safari still reports an offset", () => {
  assert.equal(areaAboveKeyboard({ height: 800, offsetTop: 120, scale: 1 }, PAGE, true), null);
  assert.equal(areaAboveKeyboard({ height: 450, offsetTop: 120, scale: 1 }, PAGE, false), null);
});

test("zooming in neither looks like a keyboard nor hides that it closed", () => {
  assert.equal(areaAboveKeyboard({ height: 400, offsetTop: 50, scale: 2 }, PAGE, true), null);
  assert.equal(areaAboveKeyboard({ height: 225, offsetTop: 50, scale: 2 }, PAGE, true), "keep");
});
