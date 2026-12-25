import {
  Activity,
  Boxes,
  GitBranch,
  House,
  KeyRound,
  Laptop,
  ListChecks,
  Server,
  Settings,
  ShieldCheck,
  type LucideIcon,
} from "lucide-react";

export interface NavItem {
  label: string;
  href: string;
  icon: LucideIcon;
}

export const NAV_SECTIONS: NavItem[] = [
  { label: "Home", href: "/", icon: House },
  { label: "Devices", href: "/devices", icon: Laptop },
  { label: "Services", href: "/services", icon: Server },
  { label: "Automations", href: "/automations", icon: GitBranch },
  { label: "Security", href: "/security", icon: ShieldCheck },
  { label: "Activity", href: "/activity", icon: Activity },
];

/** The bar on phones has room for five; Activity moves to the account menu there. */
export const PHONE_SECTIONS = NAV_SECTIONS.filter((s) => s.href !== "/activity");
export const ACTIVITY_ITEM = NAV_SECTIONS[NAV_SECTIONS.length - 1];

export const SETTINGS_ITEM: NavItem = { label: "Settings", href: "/settings", icon: Settings };

/** Every place the command palette can jump to, tabs included. */
export const ALL_NAV_ITEMS: NavItem[] = [
  ...NAV_SECTIONS,
  { label: "Runs", href: "/automations#runs", icon: ListChecks },
  { label: "CI", href: "/automations#ci", icon: Boxes },
  { label: "SSH keys", href: "/security#keys", icon: KeyRound },
  SETTINGS_ITEM,
];

export function isActive(pathname: string, href: string): boolean {
  return href === "/" ? pathname === "/" : pathname === href || pathname.startsWith(`${href}/`);
}

export function currentSection(pathname: string): NavItem | undefined {
  return NAV_SECTIONS.find((s) => isActive(pathname, s.href));
}
