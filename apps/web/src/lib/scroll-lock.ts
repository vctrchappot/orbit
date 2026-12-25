let locks = 0;

/**
 * Keeps the page behind a window from scrolling. The room of the scrollbar goes
 * to the window, and the page is padded instead, so that it does not move.
 */
export function lockScroll(): () => void {
  const { documentElement: root, body } = document;
  if (locks++ === 0) {
    const width = window.innerWidth - body.getBoundingClientRect().width;
    root.style.overflowY = "hidden";
    body.style.paddingRight = width > 0 ? `${width}px` : "";
  }
  let held = true;
  return () => {
    if (!held) return;
    held = false;
    if (--locks > 0) return;
    root.style.overflowY = "";
    body.style.paddingRight = "";
  };
}
