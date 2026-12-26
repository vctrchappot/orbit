/** How the versions that agents report begin (PRETTY_NAME of /etc/os-release). */
const DISTROS = {
  ubuntu: /^ubuntu\b/i,
  debian: /^debian\b/i,
  fedora: /^fedora\b/i,
  arch: /^arch linux\b/i,
  mint: /^linux mint\b/i,
  opensuse: /^opensuse\b/i,
  nixos: /^nixos\b/i,
  manjaro: /^manjaro\b/i,
  pop: /^pop!_os\b/i,
  rocky: /^rocky linux\b/i,
  alpine: /^alpine linux\b/i,
} as const;

export type Distro = keyof typeof DISTROS;

/** The Linux distribution, or null if it is another one or not known yet. */
export function distroOf(os: string, version: string): Distro | null {
  if (os !== "linux") return null;
  const names = Object.keys(DISTROS) as Distro[];
  return names.find((n) => DISTROS[n].test(version.trim())) ?? null;
}
