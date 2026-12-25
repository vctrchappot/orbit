import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { createKey, isPrivateKey, keyFileName } from "./ssh-key.ts";

test("ssh-keygen reads a new key with its passphrase and with no other", async (t) => {
  if (spawnSync("ssh-keygen", ["-?"]).error) return t.skip("ssh-keygen is not installed");
  const dir = mkdtempSync(join(tmpdir(), "orbit-key-"));
  t.after(() => rmSync(dir, { recursive: true }));
  // Labels of different lengths need different padding.
  for (const label of ["a", "MacBook", "Schlüssel für das Büro"]) {
    const key = await createKey(label, "correct horse battery");
    const file = join(dir, keyFileName(label));
    writeFileSync(file, key.privateKey, { mode: 0o600 });
    const read = (pass: string) => spawnSync("ssh-keygen", ["-y", "-P", pass, "-f", file], { encoding: "utf8" });
    const ok = read("correct horse battery");
    assert.equal(ok.status, 0, ok.stderr);
    assert.equal(ok.stdout.trim(), `${key.publicKey} ${label}`);
    assert.notEqual(read("wrong horse battery").status, 0);
    assert.notEqual(read("").status, 0);
  }
});

test("a key signs what its public half verifies", async (t) => {
  if (spawnSync("ssh-keygen", ["-?"]).error) return t.skip("ssh-keygen is not installed");
  const dir = mkdtempSync(join(tmpdir(), "orbit-key-"));
  t.after(() => rmSync(dir, { recursive: true }));
  const key = await createKey("sign", "correct horse battery");
  // Signing needs the private half itself, not just the public part of the file.
  const file = join(dir, "key");
  writeFileSync(file, key.privateKey, { mode: 0o600 });
  assert.equal(spawnSync("ssh-keygen", ["-p", "-P", "correct horse battery", "-N", "", "-f", file]).status, 0);
  writeFileSync(join(dir, "text"), "hello");
  assert.equal(spawnSync("ssh-keygen", ["-Y", "sign", "-n", "file", "-f", file, join(dir, "text")]).status, 0);
  writeFileSync(join(dir, "allowed"), `me ${key.publicKey}\n`);
  const check = spawnSync("ssh-keygen", ["-Y", "verify", "-n", "file", "-I", "me", "-f", join(dir, "allowed"), "-s", join(dir, "text.sig")], { input: "hello" });
  assert.equal(check.status, 0, String(check.stderr));
});

test("no key without a real passphrase", async () => {
  await assert.rejects(createKey("x", ""), /at least/);
  await assert.rejects(createKey("x", "short"), /at least/);
});

test("two keys never match", async () => {
  const [a, b] = [await createKey("x", "correct horse battery"), await createKey("x", "correct horse battery")];
  assert.notEqual(a.publicKey, b.publicKey);
});

test("file names stay simple", () => {
  assert.equal(keyFileName("Vic's MacBook Pro"), "orbit-vic-s-macbook-pro");
  assert.equal(keyFileName("../../etc/passwd"), "orbit-etc-passwd");
  assert.equal(keyFileName("日本"), "orbit-key");
});

test("private keys are recognised before anything is sent", () => {
  assert.ok(isPrivateKey("-----BEGIN OPENSSH PRIVATE KEY-----\nabc"));
  assert.ok(isPrivateKey("PuTTY-User-Key-File-3: ssh-ed25519"));
  assert.ok(!isPrivateKey("ssh-ed25519 AAAAC3 me@mac"));
});
