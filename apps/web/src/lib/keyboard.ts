import { useEffect, useState } from "react";

/** Anything smaller is a browser bar, not a keyboard. */
const KEYBOARD_MIN = 120;

export interface VisibleArea {
  top: number;
  height: number;
}

type View = Pick<VisualViewport, "height" | "offsetTop" | "scale">;

/**
 * The part of the page above the on-screen keyboard, null while there is none.
 * "keep" means that the page is zoomed in by hand, where its position follows
 * the fingers and not the keyboard.
 */
export function areaAboveKeyboard(view: View, pageHeight: number, typing: boolean): VisibleArea | null | "keep" {
  // Zooming makes the visible part smaller too, so compare without it.
  if (!typing || pageHeight - view.height * view.scale <= KEYBOARD_MIN) return null;
  return view.scale > 1.05 ? "keep" : { top: view.offsetTop, height: view.height };
}

function isTyping(): boolean {
  const el = document.activeElement;
  return el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement || (el instanceof HTMLElement && el.isContentEditable);
}

/**
 * Follows the part of the screen above the on-screen keyboard. Phones lay the
 * keyboard over the page without making the page smaller, and move the page to
 * show the field. For windows that cover the page: it puts the page behind them
 * back where it was once the keyboard is gone.
 */
export function useAboveKeyboard(active = true): VisibleArea | null {
  const [area, setArea] = useState<VisibleArea | null>(null);
  useEffect(() => {
    const view = window.visualViewport;
    if (!active || !view) return;
    const page = { left: window.scrollX, top: window.scrollY };
    const timers = new Set<number>();
    let open = false;

    const close = () => {
      if (!open) return;
      open = false;
      // Safari leaves the page where it moved it for the keyboard.
      window.scrollTo({ ...page, behavior: "instant" });
    };
    const update = () => {
      const next = areaAboveKeyboard(view, document.documentElement.clientHeight, isTyping());
      if (next === "keep") return;
      if (next) open = true;
      else close();
      setArea((old) => (old?.top === next?.top && old?.height === next?.height ? old : next));
    };
    // The last event can come before the keyboard has settled, and some are
    // missing altogether, so look again after the focus has moved.
    const later = () => {
      for (const ms of [50, 350, 700]) {
        const timer = window.setTimeout(() => {
          timers.delete(timer);
          update();
        }, ms);
        timers.add(timer);
      }
    };

    update();
    view.addEventListener("resize", update);
    view.addEventListener("scroll", update);
    document.addEventListener("focusin", later);
    document.addEventListener("focusout", later);
    window.addEventListener("orientationchange", later);
    return () => {
      view.removeEventListener("resize", update);
      view.removeEventListener("scroll", update);
      document.removeEventListener("focusin", later);
      document.removeEventListener("focusout", later);
      window.removeEventListener("orientationchange", later);
      timers.forEach((t) => window.clearTimeout(t));
      close();
      setArea(null);
    };
  }, [active]);
  return area;
}
