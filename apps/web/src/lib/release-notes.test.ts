import assert from "node:assert/strict";
import test from "node:test";
import { parseReleaseNotes } from "./release-notes.ts";

test("GitHub's own notes become a short list", () => {
  const blocks = parseReleaseNotes(
    [
      "## What's Changed",
      "* Release 1.2.0: faster by @someone in https://github.com/o/r/pull/12",
      "",
      "## New Contributors",
      "* @someone made their first contribution in https://github.com/o/r/pull/12",
      "",
      "**Full Changelog**: https://github.com/o/r/compare/v1.1.0...v1.2.0",
    ].join("\r\n")
  );
  assert.deepEqual(blocks, [
    { kind: "heading", parts: [{ kind: "text", text: "What's Changed" }] },
    {
      kind: "item",
      parts: [
        { kind: "text", text: "Release 1.2.0: faster " },
        { kind: "link", text: "#12", href: "https://github.com/o/r/pull/12" },
      ],
    },
    {
      kind: "text",
      parts: [
        { kind: "bold", text: "Full Changelog" },
        { kind: "text", text: ": " },
        { kind: "link", text: "v1.1.0 to v1.2.0", href: "https://github.com/o/r/compare/v1.1.0...v1.2.0" },
      ],
    },
  ]);
});

test("only web addresses become links, and markup stays text", () => {
  assert.deepEqual(parseReleaseNotes('[x](javascript:alert(1)) <img src=x onerror="a">')[0].parts, [
    { kind: "text", text: '[x](javascript:alert(1)) <img src=x onerror="a">' },
  ]);
  assert.deepEqual(parseReleaseNotes("- Run `orbit` and see [the docs](https://example.com/a), or https://example.com/b.")[0].parts, [
    { kind: "text", text: "Run " },
    { kind: "code", text: "orbit" },
    { kind: "text", text: " and see " },
    { kind: "link", text: "the docs", href: "https://example.com/a" },
    { kind: "text", text: ", or " },
    { kind: "link", text: "example.com/b", href: "https://example.com/b" },
    { kind: "text", text: "." },
  ]);
  assert.deepEqual(parseReleaseNotes(" \n<!-- hidden -->\n"), []);
});
