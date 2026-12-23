import {
  Activity,
  Boxes,
  FolderOpen,
  GitBranch,
  Laptop,
  LayoutDashboard,
  ListChecks,
  Network,
  Server,
  Settings,
  Terminal,
  type LucideIcon,
} from "lucide-react";

export interface NavItem {
  label: string;
  href: string;
  icon: LucideIcon;
  phase?: string;
}

export interface NavGroup {
  label: string;
  items: NavItem[];
}

export const NAV_GROUPS: NavGroup[] = [
  {
    label: "Fleet",
    items: [
      { label: "Overview", href: "/", icon: LayoutDashboard },
      { label: "Devices", href: "/devices", icon: Laptop },
      { label: "Network", href: "/network", icon: Network },
    ],
  },
  {
    label: "Operations",
    items: [
      { label: "Services", href: "/services", icon: Server },
      { label: "Workflows", href: "/workflows", icon: GitBranch },
      { label: "Sessions", href: "/sessions", icon: Terminal },
      { label: "Files", href: "/files", icon: FolderOpen },
      { label: "CI/CD", href: "/ci", icon: Boxes },
      { label: "Jobs", href: "/jobs", icon: ListChecks },
      { label: "Activity", href: "/activity", icon: Activity },
    ],
  },
];

export const SETTINGS_ITEM: NavItem = { label: "Settings", href: "/settings", icon: Settings };

export const ALL_NAV_ITEMS: NavItem[] = [...NAV_GROUPS.flatMap((g) => g.items), SETTINGS_ITEM];

export function isActive(pathname: string, href: string): boolean {
  return href === "/" ? pathname === "/" : pathname === href || pathname.startsWith(`${href}/`);
}

export function currentNavItem(pathname: string): NavItem | undefined {
  return ALL_NAV_ITEMS.find((i) => isActive(pathname, i.href));
}
