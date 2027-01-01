"use client";

import { useEffect, useRef } from "react";
import { ClipboardPaste } from "lucide-react";
import { cn } from "@compute-hub/ui";
import type { Modifier, ModifierStates, SpecialKey } from "@/lib/terminal-keys";

const MODIFIERS: [Modifier, string][] = [
  ["ctrl", "Ctrl"],
  ["alt", "Alt"],
  ["shift", "Shift"],
];
const SPECIAL: [SpecialKey, string, string][] = [
  ["esc", "Esc", "Escape"],
  ["tab", "Tab", "Tab"],
  ["enter", "Enter", "Enter"],
  ["left", "←", "Left"],
  ["down", "↓", "Down"],
  ["up", "↑", "Up"],
  ["right", "→", "Right"],
];
const CHARS = ["|", "/", "~", "-", "_"];
const REPEATS = new Set<SpecialKey>(["left", "down", "up", "right"]);

/** A finger that moved further than this scrolls the bar instead of pressing a key. */
const SLOP = 10;
const REPEAT_AFTER_MS = 400;
const REPEAT_EVERY_MS = 70;

/** A key that never takes the focus, so the on-screen keyboard stays open. */
function Key({ label, name, icon, pressed, locked, repeat, onPress }: { label: string; name?: string; icon?: React.ReactNode; pressed?: boolean; locked?: boolean; repeat?: boolean; onPress: () => void }) {
  const press = useRef(onPress);
  press.current = onPress;
  const touch = useRef<{ x: number; y: number; timer: number; repeated: boolean } | null>(null);
  const drop = () => {
    window.clearTimeout(touch.current?.timer);
    touch.current = null;
  };
  useEffect(() => drop, []);

  const hold = (delay: number) =>
    window.setTimeout(() => {
      if (!touch.current) return;
      touch.current.repeated = true;
      press.current();
      touch.current.timer = hold(REPEAT_EVERY_MS);
    }, delay);

  return (
    <button
      type="button"
      tabIndex={-1}
      aria-label={name ?? label}
      aria-pressed={pressed}
      onTouchStart={(e) => {
        const t = e.touches[0];
        touch.current = { x: t.clientX, y: t.clientY, repeated: false, timer: repeat ? hold(REPEAT_AFTER_MS) : 0 };
      }}
      onTouchMove={(e) => {
        const t = e.touches[0];
        if (touch.current && Math.hypot(t.clientX - touch.current.x, t.clientY - touch.current.y) > SLOP) drop();
      }}
      onTouchCancel={drop}
      onTouchEnd={(e) => {
        const t = touch.current;
        drop();
        // Without this the browser goes on with a click, which moves the focus.
        if (e.cancelable) e.preventDefault();
        if (t && !t.repeated) onPress();
      }}
      onMouseDown={(e) => e.preventDefault()}
      onContextMenu={(e) => e.preventDefault()}
      onClick={onPress}
      className={cn(
        "relative flex h-10 min-w-10 shrink-0 touch-pan-x items-center justify-center gap-1.5 rounded-md px-2.5 font-mono text-sm select-none [-webkit-touch-callout:none]",
        pressed ? "bg-primary text-white" : "bg-white/10 text-white active:bg-white/25"
      )}
    >
      {icon}
      {label}
      {locked && <span aria-hidden="true" className="absolute inset-x-2 bottom-1 h-0.5 rounded-full bg-white" />}
    </button>
  );
}

/** The keys an on-screen keyboard lacks. Shown only where a finger is the pointer. */
export function TerminalKeys({
  modifiers,
  onModifier,
  onSpecial,
  onChar,
  onPaste,
}: {
  modifiers: ModifierStates;
  onModifier: (m: Modifier) => void;
  onSpecial: (k: SpecialKey) => void;
  onChar: (c: string) => void;
  onPaste: () => void;
}) {
  return (
    <div role="toolbar" aria-label="Terminal keys" className="hidden shrink-0 border-t border-white/10 [@media(pointer:coarse)]:flex">
      <div className="flex min-w-0 flex-1 gap-1.5 overflow-x-auto overscroll-x-contain px-2 py-1.5 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
      {MODIFIERS.map(([key, label]) => (
        <Key
          key={key}
          label={label}
          name={modifiers[key] === "lock" ? `${label}, locked` : label}
          pressed={modifiers[key] !== "off"}
          locked={modifiers[key] === "lock"}
          onPress={() => onModifier(key)}
        />
      ))}
      <span aria-hidden="true" className="my-1.5 w-px shrink-0 bg-white/15" />
      {SPECIAL.map(([key, label, name]) => (
        <Key key={key} label={label} name={name} repeat={REPEATS.has(key)} onPress={() => onSpecial(key)} />
      ))}
      <span aria-hidden="true" className="my-1.5 w-px shrink-0 bg-white/15" />
      {CHARS.map((c) => (
        <Key key={c} label={c} onPress={() => onChar(c)} />
      ))}
      </div>
      {/* Outside the scrolling part, so it is always within reach. */}
      <div className="flex shrink-0 border-l border-white/10 px-2 py-1.5">
        <Key label="Paste" icon={<ClipboardPaste aria-hidden="true" className="h-4 w-4" />} onPress={onPaste} />
      </div>
    </div>
  );
}
