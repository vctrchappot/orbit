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
  Zap,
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
  { label: "Energy", href: "/energy", icon: Zap },
  { label: "Security", href: "/security", icon: ShieldCheck },
  { label: "Activity", href: "/activity", icon: Activity },
];

/** The bar on phones has room for five; the others move to the account menu there. */
const inMenu = (s: NavItem) => s.href === "/energy" || s.href === "/activity";
export const PHONE_SECTIONS = NAV_SECTIONS.filter((s) => !inMenu(s));
export const PHONE_MENU = NAV_SECTIONS.filter(inMenu);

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
