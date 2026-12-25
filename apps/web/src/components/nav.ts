import {
  Activity,
  Boxes,
  GitBranch,
  House,
  Laptop,
  ListChecks,
  Server,
  Settings,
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
  { label: "Activity", href: "/activity", icon: Activity },
];

export const SETTINGS_ITEM: NavItem = { label: "Settings", href: "/settings", icon: Settings };

/** Every place the command palette can jump to, tabs included. */
export const ALL_NAV_ITEMS: NavItem[] = [
  ...NAV_SECTIONS,
  { label: "Runs", href: "/automations#runs", icon: ListChecks },
  { label: "CI", href: "/automations#ci", icon: Boxes },
  SETTINGS_ITEM,
];

export function isActive(pathname: string, href: string): boolean {
  return href === "/" ? pathname === "/" : pathname === href || pathname.startsWith(`${href}/`);
}

export function currentSection(pathname: string): NavItem | undefined {
  return NAV_SECTIONS.find((s) => isActive(pathname, s.href));
}
