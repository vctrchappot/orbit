"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { NO_MODIFIERS, activeModifiers, afterKey, modifyInput, specialKey, tapModifier, type Modifier, type ModifierStates, type SpecialKey } from "@/lib/terminal-keys";
import { readClipboard } from "@/lib/clipboard";
import { RemoteWindow } from "./remote-window";
import { TerminalKeys } from "./terminal-keys";
import { TerminalPaste } from "./terminal-paste";

const PASTE_PROBLEM = {
  empty: "There is no text in the clipboard.",
  denied: "The browser did not allow access to the clipboard.",
  unsupported: "This browser does not let Orbit read the clipboard.",
};

export interface TerminalOutput {
  cols: number;
  rows: number;
  write: (data: Uint8Array | string) => void;
  setStatus: (text: string) => void;
  /** The session is over. The window stays, so the last output can be read. */
  end: (reason: string) => void;
  /** The session is over and there is nothing left to read. */
  close: () => void;
}

export interface TerminalLink {
  send: (data: string) => void;
  resize: (cols: number, rows: number) => void;
  close: () => void;
}

/** Scrolls with one finger, which xterm does not do on its own. */
function scrollByTouch(term: Terminal, element: HTMLElement, send: (data: string) => void): () => void {
  let last: number | null = null;
  let rest = 0; // pixels that did not make a full line yet
  const start = (e: TouchEvent) => {
    last = e.touches.length === 1 ? e.touches[0].clientY : null;
    rest = 0;
  };
  const move = (e: TouchEvent) => {
    if (last === null || e.touches.length !== 1) return;
    const { clientX, clientY } = e.touches[0];
    if (e.cancelable) e.preventDefault();
    const deltaY = last - clientY;
    last = clientY;
    const screen = element.querySelector(".xterm-screen");
    if (!screen || deltaY === 0) return;
    if (term.modes.mouseTrackingMode !== "none") {
      // The program scrolls itself: xterm tells it about the wheel.
      screen.dispatchEvent(new WheelEvent("wheel", { deltaY, clientX, clientY, bubbles: true, cancelable: true }));
      return;
    }
    rest += deltaY;
    const line = screen.clientHeight / term.rows;
    const lines = Math.trunc(rest / line);
    if (lines === 0) return;
    rest -= lines * line;
    if (term.buffer.active.type === "normal") term.scrollLines(lines);
    // Programs that fill the screen, such as less, have nothing to scroll here but follow the arrows.
    else send(specialKey(lines > 0 ? "down" : "up", activeModifiers(NO_MODIFIERS), term.modes.applicationCursorKeysMode).repeat(Math.abs(lines)));
  };
  element.addEventListener("touchstart", start, { passive: true });
  element.addEventListener("touchmove", move, { passive: false });
  return () => {
    element.removeEventListener("touchstart", start);
    element.removeEventListener("touchmove", move);
  };
}

/** A full-screen terminal over any connection. `connect` runs once per window. */
export function TerminalWindow({ title, connect, onClose }: { title: string; connect: (out: TerminalOutput) => TerminalLink; onClose: () => void }) {
  const host = useRef<HTMLDivElement>(null);
  const input = useRef<(data: string) => void>(() => {});
  const terminal = useRef<Terminal | null>(null);
  const callbacks = useRef({ connect, onClose });
  callbacks.current.onClose = onClose;
  const [status, setStatus] = useState("Connecting…");
  /** Why the text has to be pasted by hand, while the field for it is open. */
  const [pasteHint, setPasteHint] = useState("");
  const pasting = useRef(false);

  const [modifiers, showModifiers] = useState<ModifierStates>(NO_MODIFIERS);
  const current = useRef<ModifierStates>(NO_MODIFIERS);
  const lastTap = useRef<{ key: Modifier; at: number } | null>(null);
  const setModifiers = useCallback((next: ModifierStates) => {
    current.current = next;
    showModifiers(next);
  }, []);

  useEffect(() => {
    if (!host.current) return;
    const element = host.current;
    const start = () => {
      const term = new Terminal({
        cursorBlink: true,
        fontSize: window.innerWidth < 640 ? 12 : 13,
        fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace",
        scrollback: 5000,
        theme: { background: "#0a0a0a" },
      });
      terminal.current = term;
      const fit = new FitAddon();
      term.loadAddon(fit);
      term.open(element);
      fit.fit();
      term.focus();

      let over = false;
      const close = () => {
        over = true;
        callbacks.current.onClose();
      };
      const link = callbacks.current.connect({
        cols: term.cols,
        rows: term.rows,
        write: (data) => term.write(data),
        setStatus: (text) => !over && setStatus(text),
        end: (reason) => {
          if (over) return;
          over = true;
          setStatus(reason);
          term.options.cursorBlink = false;
          term.write(`\r\n\x1b[0m\x1b[2m[${reason}. Press Enter to close.]\x1b[0m\x1b[?25l`);
        },
        close,
      });
      input.current = (data) => {
        if (!over) link.send(data);
        else if (data === "\r" || data === "\x04") callbacks.current.onClose();
      };
      const onData = term.onData((data) => {
        // Pasted text is no key press, not even a single character.
        const changed = pasting.current ? null : modifyInput(data, activeModifiers(current.current));
        input.current(changed ?? data);
        if (changed !== null) setModifiers(afterKey(current.current));
      });
      const onResize = term.onResize(({ cols, rows }) => link.resize(cols, rows));
      const observer = new ResizeObserver(() => fit.fit());
      observer.observe(element);
      const stopTouch = scrollByTouch(term, element, (data) => input.current(data));

      return () => {
        over = true;
        terminal.current = null;
        observer.disconnect();
        stopTouch();
        onData.dispose();
        onResize.dispose();
        link.close();
        term.dispose();
      };
    };
    // The ticket works once. React mounts twice in development, so only the
    // mount that stays may spend it.
    let stop: (() => void) | undefined;
    const timer = window.setTimeout(() => (stop = start()), 0);
    return () => {
      window.clearTimeout(timer);
      stop?.();
    };
  }, [setModifiers]);

  const press = (data: string) => {
    input.current(data);
    terminal.current?.scrollToBottom();
    setModifiers(afterKey(current.current));
  };

  const insert = (text: string) => {
    const term = terminal.current;
    setPasteHint("");
    if (!term) return;
    pasting.current = true;
    // Marks the text as pasted for programs that ask for it, so a shell does not run it line by line.
    term.paste(text);
    pasting.current = false;
    term.scrollToBottom();
    term.focus();
  };

  const paste = async () => {
    const result = await readClipboard();
    if ("text" in result) insert(result.text);
    else setPasteHint(PASTE_PROBLEM[result.problem]);
  };

  return (
    <RemoteWindow title={title} status={status} onClose={onClose}>
      {/* A phone zooms in on a focused field with small text, also on the invisible one of the terminal. */}
      <div ref={host} className="min-h-0 flex-1 overflow-hidden p-2 [&_.xterm-helper-textarea]:!text-[16px]" />
      {pasteHint && (
        <TerminalPaste
          reason={pasteHint}
          onText={insert}
          onCancel={() => {
            setPasteHint("");
            terminal.current?.focus();
          }}
        />
      )}
      <TerminalKeys
        modifiers={modifiers}
        onModifier={(key) => {
          const now = Date.now();
          const since = lastTap.current?.key === key ? now - lastTap.current.at : Infinity;
          lastTap.current = { key, at: now };
          setModifiers({ ...current.current, [key]: tapModifier(current.current[key], since) });
          // A modifier waits for a key, so bring up the keyboard.
          terminal.current?.focus();
        }}
        onSpecial={(key: SpecialKey) => press(specialKey(key, activeModifiers(current.current), terminal.current?.modes.applicationCursorKeysMode))}
        onChar={(c) => press(modifyInput(c, activeModifiers(current.current)) ?? c)}
        onPaste={() => void paste()}
      />
    </RemoteWindow>
  );
}
