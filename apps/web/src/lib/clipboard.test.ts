import assert from "node:assert/strict";
import test from "node:test";
import { readClipboard } from "./clipboard.ts";

test("the clipboard gives its text or says why not", async () => {
  assert.deepEqual(await readClipboard({ readText: async () => "ls\n" }), { text: "ls\n" });
  assert.deepEqual(await readClipboard({ readText: async () => "" }), { problem: "empty" });
  assert.deepEqual(await readClipboard({ readText: () => Promise.reject(new Error("NotAllowedError")) }), { problem: "denied" });
  assert.deepEqual(await readClipboard({} as Clipboard), { problem: "unsupported" });
});
