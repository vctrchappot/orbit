"use client";

import { useEffect } from "react";
import { createPortal } from "react-dom";
import { X } from "lucide-react";

/** Full-screen surface for a terminal or screen. Escape belongs to the remote side. */
export function RemoteWindow({ title, status, actions, onClose, children }: { title: string; status: string; actions?: React.ReactNode; onClose: () => void; children: React.ReactNode }) {
  useEffect(() => {
    const previous = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    return () => {
      document.body.style.overflow = previous;
    };
  }, []);

  return createPortal(
    <div role="dialog" aria-modal="true" aria-label={title} className="fixed inset-0 z-50 flex h-dvh flex-col bg-[#0a0a0a] pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)]">
      <header className="flex h-11 shrink-0 items-center gap-3 border-b border-white/10 px-3">
        <p className="min-w-0 truncate text-[13px] font-medium text-white">{title}</p>
        <p role="status" className="min-w-0 flex-1 truncate text-xs text-white/60">{status}</p>
        {actions}
        <button type="button" onClick={onClose} aria-label="Close" className="flex h-9 w-9 items-center justify-center rounded-md text-white/70 hover:bg-white/10 hover:text-white">
          <X className="h-4 w-4" />
        </button>
      </header>
      {children}
    </div>,
    document.body
  );
}
