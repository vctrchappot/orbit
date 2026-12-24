import {
  Activity,
  Boxes,
  FolderOpen,
  GitBranch,
  House,
  Laptop,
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

/** A top-level destination. Its pages share one row of tabs below the header. */
export interface NavSection extends NavItem {
  pages?: NavItem[];
}

const DEVICES: NavItem = { label: "Devices", href: "/devices", icon: Laptop };
const WORKFLOWS: NavItem = { label: "Workflows", href: "/workflows", icon: GitBranch };

export const NAV_SECTIONS: NavSection[] = [
  { label: "Home", href: "/", icon: House },
  {
    ...DEVICES,
    pages: [
      { ...DEVICES, label: "All devices" },
      { label: "Files", href: "/files", icon: FolderOpen },
      { label: "Sessions", href: "/sessions", icon: Terminal },
      { label: "Network", href: "/network", icon: Network },
    ],
  },
  { label: "Services", href: "/services", icon: Server },
  {
    ...WORKFLOWS,
    label: "Automations",
    pages: [WORKFLOWS, { label: "Jobs", href: "/jobs", icon: ListChecks }, { label: "CI/CD", href: "/ci", icon: Boxes }],
  },
  { label: "Activity", href: "/activity", icon: Activity },
];

export const SETTINGS_ITEM: NavItem = { label: "Settings", href: "/settings", icon: Settings };

export const ALL_NAV_ITEMS: NavItem[] = [...NAV_SECTIONS.flatMap((s) => s.pages ?? [s]), SETTINGS_ITEM];

export function isActive(pathname: string, href: string): boolean {
  return href === "/" ? pathname === "/" : pathname === href || pathname.startsWith(`${href}/`);
}

export function currentSection(pathname: string): NavSection | undefined {
  return NAV_SECTIONS.find((s) => (s.pages ?? [s]).some((p) => isActive(pathname, p.href)));
}
