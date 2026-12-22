import { cn } from "@compute-hub/ui";

/** Orbit mark: a ring whose upper-left quarter swings outward. */
export function Logo({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 400 400" className={cn("h-6 w-6", className)} fill="#007dfc" aria-hidden="true">
      <path d="M200 0A200 200 0 1 1 0 200H100A100 100 0 1 0 200 100Z" />
      <path d="M200 0A200 200 0 0 1 0 200V100A100 100 0 0 0 100 0Z" />
    </svg>
  );
}
