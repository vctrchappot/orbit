import assert from "node:assert/strict";
import { test } from "node:test";
import { distroOf } from "./distro.ts";

test("recognises what os-release says", () => {
  const cases: [string, string | null][] = [
    ["Ubuntu 26.04 LTS", "ubuntu"],
    ["Debian GNU/Linux 13 (trixie)", "debian"],
    ["Fedora Linux 43 (Server Edition)", "fedora"],
    ["Arch Linux", "arch"],
    ["Linux Mint 22.1", "mint"],
    ["openSUSE Tumbleweed", "opensuse"],
    ["NixOS 25.11 (Xantusia)", "nixos"],
    ["Manjaro Linux", "manjaro"],
    ["Pop!_OS 24.04 LTS", "pop"],
    ["Rocky Linux 10.0 (Red Quartz)", "rocky"],
    ["Alpine Linux v3.22", "alpine"],
    ["Kali GNU/Linux Rolling", null],
    ["", null],
  ];
  for (const [version, want] of cases) assert.equal(distroOf("linux", version), want, version);
});

test("only for Linux", () => {
  assert.equal(distroOf("windows", "Ubuntu 26.04 LTS"), null);
});
