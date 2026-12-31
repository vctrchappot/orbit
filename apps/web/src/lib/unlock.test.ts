import assert from "node:assert/strict";
import test from "node:test";
import { ENTER, REVEAL, typeUnlock, typingKeys, unlockWay, type KeyStep } from "./unlock.ts";

const device = (caps: object) => ({ capabilities: { actions: [], power_actions_enabled: false, metrics: [], ...caps } });

/** Answers the lock question from a list, the last answer repeats. */
function screen(answers: (boolean | null)[]) {
  const pressed: KeyStep[] = [];
  return {
    pressed,
    io: {
      locked: async () => (answers.length > 1 ? answers.shift()! : answers[0]),
      press: (k: KeyStep) => void pressed.push(k),
      wait: async () => {},
    },
  };
}

test("the way to unlock follows what the device offers", () => {
  assert.equal(unlockWay(device({ actions: ["unlock_screen"], tunnels: true })), "session");
  assert.equal(unlockWay(device({ tunnels: true, screen_ready: true })), "screen");
  assert.equal(unlockWay(device({ tunnels: true, screen_ready: false })), null);
  assert.equal(unlockWay(device({})), null);
});

test("capitals hold shift, other characters are sent as they are", () => {
  assert.deepEqual(typingKeys("aB!ü€"), [
    { keysym: 0x61 },
    { keysym: 0xffe1, down: true },
    { keysym: 0x42 },
    { keysym: 0xffe1, down: false },
    { keysym: 0x21 },
    { keysym: 0xfc },
    { keysym: 0x010020ac },
  ]);
});

test("nothing is typed into a screen that is open or does not say", async () => {
  for (const [answer, result] of [[false, "not_locked"], [null, "unknown"]] as const) {
    const s = screen([answer]);
    assert.equal(await typeUnlock("secret", s.io), result);
    assert.deepEqual(s.pressed, []);
  }
});

test("the password stays back when somebody unlocks in between", async () => {
  const s = screen([true, false]);
  assert.equal(await typeUnlock("secret", s.io), "not_locked");
  assert.deepEqual(s.pressed, REVEAL);
});

test("the password is typed once and the result is checked", async () => {
  const good = screen([true, true, true, false]);
  assert.equal(await typeUnlock("ab", good.io), "unlocked");
  const wrong = screen([true]);
  assert.equal(await typeUnlock("ab", wrong.io), "still_locked");
  for (const s of [good, wrong]) assert.deepEqual(s.pressed, [...REVEAL, ...typingKeys("ab"), ENTER]);
});
