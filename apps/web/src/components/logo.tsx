import { cn } from "@compute-hub/ui";

/** Compute Hub mark: a 2×2 node grid with one live (green) node. */
export function Logo({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 128 128" className={cn("h-6 w-6", className)} fill="none" aria-hidden="true">
      <rect width="128" height="128" rx="30" className="fill-foreground" />
      <circle cx="46" cy="46" r="11" className="fill-emerald-500" />
      <circle cx="82" cy="46" r="11" className="fill-background" />
      <circle cx="46" cy="82" r="11" className="fill-background" />
      <circle cx="82" cy="82" r="11" className="fill-background opacity-40" />
    </svg>
  );
}
