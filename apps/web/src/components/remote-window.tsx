"use client";

import { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { X } from "lucide-react";
import { lockScroll } from "@/lib/scroll-lock";

/** Anything smaller is a browser bar, not a keyboard. */
const KEYBOARD_MIN = 120;

/**
 * The part of the screen above the on-screen keyboard, or null while there is
 * none. Phones lay the keyboard over the page without making the page smaller.
 */
function useAboveKeyboard(): { top: number; height: number } | null {
  const [area, setArea] = useState<{ top: number; height: number } | null>(null);
  useEffect(() => {
    const view = window.visualViewport;
    if (!view) return;
    const update = () => {
      if (view.scale > 1.05) return; // zoomed in by hand
      const open = document.documentElement.clientHeight - view.height > KEYBOARD_MIN;
      setArea(open ? { top: view.offsetTop, height: view.height } : null);
    };
    update();
    view.addEventListener("resize", update);
    view.addEventListener("scroll", update);
    return () => {
      view.removeEventListener("resize", update);
      view.removeEventListener("scroll", update);
    };
  }, []);
  return area;
}

/** Full-screen surface for a terminal or screen. Escape belongs to the remote side. */
export function RemoteWindow({ title, status, actions, onClose, children }: { title: string; status: string; actions?: React.ReactNode; onClose: () => void; children: React.ReactNode }) {
  const area = useAboveKeyboard();
  useEffect(lockScroll, []);

  return createPortal(
    // The surface stays full-size: keyboards of phones are translucent.
    <div role="dialog" aria-modal="true" aria-label={title} className="fixed inset-0 z-50 bg-[#0a0a0a]">
      <div
        style={area ? { top: area.top, height: area.height, paddingBottom: 0 } : undefined}
        className="absolute inset-x-0 top-0 flex h-dvh flex-col pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)]"
      >
        <header className="flex h-11 shrink-0 items-center gap-3 border-b border-white/10 px-3">
          <p className="min-w-0 truncate text-sm font-medium text-white">{title}</p>
          <p role="status" className="min-w-0 flex-1 truncate text-xs text-white/60">{status}</p>
          {actions}
          <button type="button" onClick={onClose} aria-label="Close" className="flex h-9 w-9 items-center justify-center rounded-md text-white/70 hover:bg-white/10 hover:text-white">
            <X className="h-4 w-4" />
          </button>
        </header>
        {children}
      </div>
    </div>,
    document.body
  );
}
