"use client";

import React, { useEffect, useId, useRef } from "react";
import { createPortal } from "react-dom";
import { X } from "lucide-react";
import { Button, cn } from "@compute-hub/ui";
import { useAboveKeyboard } from "@/lib/keyboard";
import { lockScroll } from "@/lib/scroll-lock";

const FOCUSABLE =
  'a[href],button:not([disabled]),input:not([disabled]),select:not([disabled]),textarea:not([disabled]),[tabindex]:not([tabindex="-1"])';

/** Traps focus inside `ref`, restores it on close, locks page scroll, and closes on Escape. */
export function useDialogBehavior(open: boolean, onClose: () => void, ref: React.RefObject<HTMLElement | null>) {
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  useEffect(() => {
    if (!open) return;
    const previouslyFocused = document.activeElement as HTMLElement | null;
    const unlock = lockScroll();

    const node = ref.current;
    const first = node?.querySelector<HTMLElement>("[data-autofocus]") ?? node?.querySelector<HTMLElement>(FOCUSABLE);
    window.requestAnimationFrame(() => first?.focus());

    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.stopPropagation();
        onCloseRef.current();
        return;
      }
      if (e.key !== "Tab" || !node) return;
      const items = Array.from(node.querySelectorAll<HTMLElement>(FOCUSABLE)).filter((el) => el.offsetParent !== null);
      if (items.length === 0) return;
      const firstEl = items[0];
      const lastEl = items[items.length - 1];
      if (e.shiftKey && document.activeElement === firstEl) {
        e.preventDefault();
        lastEl.focus();
      } else if (!e.shiftKey && document.activeElement === lastEl) {
        e.preventDefault();
        firstEl.focus();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("keydown", onKey);
      unlock();
      previouslyFocused?.focus?.();
    };
  }, [open, ref]);
}

export function Modal({
  open,
  onClose,
  title,
  description,
  children,
  footer,
  className,
  plainFooter = false,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  description?: React.ReactNode;
  children?: React.ReactNode;
  footer?: React.ReactNode;
  className?: string;
  /** For short questions: the buttons belong to the text, with no dividing bar. */
  plainFooter?: boolean;
}) {
  const panelRef = useRef<HTMLDivElement>(null);
  const titleId = useId();
  const descId = useId();
  useDialogBehavior(open, onClose, panelRef);
  const area = useAboveKeyboard(open);

  // A long dialog just got shorter: keep the field in sight.
  useEffect(() => {
    const field = document.activeElement;
    if (area && field && panelRef.current?.contains(field)) field.scrollIntoView({ block: "nearest" });
  }, [area]);

  if (!open) return null;

  // Portalled so no animated ancestor can trap the sheet below the mobile navigation.
  return createPortal(
    <div className="fixed inset-0 z-50 bg-black/55 backdrop-blur-[3px] motion-safe:animate-fade-in">
      <div
        style={area ? { top: area.top, height: area.height } : undefined}
        className="absolute inset-x-0 top-0 flex h-full items-end justify-center sm:items-center sm:p-4"
        onMouseDown={(e) => {
          if (e.target === e.currentTarget) onClose();
        }}
      >
        <div
          ref={panelRef}
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
          aria-describedby={description ? descId : undefined}
          className={cn(
            "relative flex max-h-[92%] w-full max-w-lg flex-col overflow-hidden rounded-t-2xl border border-border bg-elevated shadow-[var(--shadow-pop)] motion-safe:animate-sheet-in sm:rounded-2xl sm:motion-safe:animate-scale-in",
            className
          )}
        >
          <div className="mx-auto mt-2 h-1 w-9 rounded-full bg-border-strong sm:hidden" aria-hidden="true" />
          <div className={cn("flex items-start justify-between gap-4 px-6 pt-4 sm:pt-6", !children && !plainFooter && "pb-5")}>
            <div className="flex min-w-0 items-start gap-4">
              <div className="min-w-0 space-y-1.5">
                <h2 id={titleId} className="text-base leading-6 font-semibold tracking-tight text-balance text-foreground">
                  {title}
                </h2>
                {description && (
                  <p id={descId} className="text-sm leading-5 text-pretty text-muted-foreground">
                    {description}
                  </p>
                )}
              </div>
            </div>
            <Button variant="ghost" size="icon-sm" onClick={onClose} aria-label="Close dialog" className="-mt-1.5 max-sm:-mt-2.5 -mr-2 shrink-0">
              <X className="h-4 w-4" />
            </Button>
          </div>
          {children && <div className="min-h-0 flex-1 overflow-y-auto px-6 pt-4 pb-5">{children}</div>}
          {footer && (
            <div
              className={cn(
                "flex flex-col-reverse gap-2 px-6 pb-[calc(1rem+env(safe-area-inset-bottom))] sm:flex-row sm:justify-end",
                plainFooter ? "pt-6 sm:pb-6" : "border-t border-border pt-4 sm:pb-4"
              )}
            >
              {footer}
            </div>
          )}
        </div>
      </div>
    </div>,
    document.body
  );
}

export function ConfirmModal({
  open,
  onClose,
  onConfirm,
  title,
  description,
  confirmLabel = "Confirm",
  destructive = true,
  busy = false,
  children,
}: {
  open: boolean;
  onClose: () => void;
  onConfirm: () => void;
  title: string;
  description: React.ReactNode;
  confirmLabel?: string;
  destructive?: boolean;
  busy?: boolean;
  children?: React.ReactNode;
}) {
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={title}
      description={description}
      className="sm:max-w-md"
      plainFooter={!children}
      footer={
        <>
          <Button data-autofocus variant="outline" onClick={onClose} disabled={busy} className="w-full sm:w-auto">
            Cancel
          </Button>
          <Button
            variant={destructive ? "destructive" : "default"}
            onClick={onConfirm}
            loading={busy}
            className="w-full sm:w-auto"
          >
            {confirmLabel}
          </Button>
        </>
      }
    >
      {children}
    </Modal>
  );
}
