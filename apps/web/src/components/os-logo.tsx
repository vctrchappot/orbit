import type { Device } from "@compute-hub/api-client";
import { cn } from "@compute-hub/ui";
import { osLabel } from "@/lib/device";

/** One colour, 24 by 24. Apple is from Simple Icons (CC0); the penguin is drawn full, to stay readable when small. */
const PATHS: Record<string, string> = {
  darwin:
    "M12.152 6.896c-.948 0-2.415-1.078-3.96-1.04-2.04.027-3.91 1.183-4.961 3.014-2.117 3.675-.546 9.103 1.519 12.09 1.013 1.454 2.208 3.09 3.792 3.039 1.52-.065 2.09-.987 3.935-.987 1.831 0 2.35.987 3.96.948 1.637-.026 2.676-1.48 3.676-2.948 1.156-1.688 1.636-3.325 1.662-3.415-.039-.013-3.182-1.221-3.22-4.857-.026-3.04 2.48-4.494 2.597-4.559-1.429-2.09-3.623-2.324-4.39-2.376-2-.156-3.675 1.09-4.61 1.09zM15.53 3.83c.843-1.012 1.4-2.427 1.245-3.83-1.207.052-2.662.805-3.532 1.818-.78.896-1.454 2.338-1.273 3.714 1.338.104 2.715-.688 3.559-1.701",
  windows: "M2 2h9.5v9.5H2zM12.5 2H22v9.5h-9.5zM2 12.5h9.5V22H2zM12.5 12.5H22V22h-9.5z",
  linux:
    "M12 1C9.1 1 7.3 3 7.3 5.9c0 2.3-.5 3.4-1.9 5.4-1.3 1.8-2.1 3.4-2.1 5.3 0 .8.1 1.5.4 2.1h16.6c.3-.6.4-1.3.4-2.1 0-1.9-.8-3.5-2.1-5.3-1.4-2-1.9-3.1-1.9-5.4C16.7 3 14.9 1 12 1zM12 9.6c1.5 0 2.3.8 3 2.3.8 1.6 1.5 2.9 1.5 4.6 0 .8-.2 1.5-.5 2.2H8c-.3-.7-.5-1.4-.5-2.2 0-1.7.7-3 1.5-4.6.7-1.5 1.5-2.3 3-2.3zM10.2 4.4a1 1.2 0 100 2.4 1 1.2 0 000-2.4zM13.8 4.4a1 1.2 0 100 2.4 1 1.2 0 000-2.4zM6.4 19.7c-2 0-3.6.6-3.6 1.7S4.4 23 6.6 23s3.9-.6 3.9-1.7-1.9-1.6-4.1-1.6zM17.6 19.7c2 0 3.6.6 3.6 1.7S19.6 23 17.4 23s-3.9-.6-3.9-1.7 1.9-1.6 4.1-1.6z",
};

/** The logo of a device's system, quiet beside its name. Nothing if the system is not known. */
export function OsLogo({ device, className }: { device: Device; className?: string }) {
  const path = PATHS[device.os];
  if (!path) return null;
  const name = device.os_version || osLabel(device.os);
  return (
    <span title={name} className={cn("inline-flex h-4 w-4 shrink-0 text-muted-foreground", className)}>
      <svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" className="h-full w-full">
        <path d={path} fillRule="evenodd" />
      </svg>
      <span className="sr-only">{name}</span>
    </span>
  );
}
