"use client";

import React, { useEffect, useId, useRef, useState } from "react";
import { cn } from "@compute-hub/ui";

export const MENU_ITEM =
  "flex min-h-9 w-full items-center gap-2.5 rounded-md px-2.5 py-1.5 text-left text-sm text-foreground transition-colors hover:bg-muted disabled:pointer-events-none disabled:text-muted-foreground max-lg:min-h-11 [&>svg]:h-4 [&>svg]:w-4 [&>svg]:shrink-0 [&>svg]:text-muted-foreground";

/** A button that opens a small panel. Closes on Escape, outside clicks and choices. */
export function Menu({
  label,
  trigger,
  triggerClassName,
  className,
  children,
}: {
  label?: string;
  trigger: React.ReactNode;
  triggerClassName?: string;
  className?: string;
  children: React.ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const id = useId();

  useEffect(() => {
    if (!open) return;
    const onDown = (e: PointerEvent) => {
      if (!rootRef.current?.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      setOpen(false);
      buttonRef.current?.focus();
    };
    window.addEventListener("pointerdown", onDown);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("pointerdown", onDown);
      window.removeEventListener("keydown", onKey);
    };
  }, [open]);

  return (
    <div
      ref={rootRef}
      className="relative"
      onBlur={(e) => {
        if (e.relatedTarget && !e.currentTarget.contains(e.relatedTarget)) setOpen(false);
      }}
    >
      <button
        ref={buttonRef}
        type="button"
        aria-label={label}
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        onClick={() => setOpen((v) => !v)}
        className={triggerClassName}
      >
        {trigger}
      </button>
      {open && (
        <div
          id={id}
          onClick={(e) => {
            if ((e.target as HTMLElement).closest("a,button")) setOpen(false);
          }}
          className={cn(
            "absolute top-full right-0 z-50 mt-2 max-h-[70dvh] w-56 overflow-y-auto rounded-xl border border-border bg-elevated p-1.5 shadow-[var(--shadow-pop)] motion-safe:animate-scale-in",
            className
          )}
        >
          {children}
        </div>
      )}
    </div>
  );
}
