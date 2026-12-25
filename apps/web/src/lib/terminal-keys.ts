export interface Modifiers {
  ctrl: boolean;
  alt: boolean;
  shift: boolean;
}

export type Modifier = keyof Modifiers;
/** Off, for the next key only, or until it is tapped again. */
export type ModifierState = "off" | "once" | "lock";
export type ModifierStates = Record<Modifier, ModifierState>;

export const NO_MODIFIERS: ModifierStates = { ctrl: "off", alt: "off", shift: "off" };

/** Taps this close together lock a modifier. */
export const DOUBLE_TAP_MS = 350;

export function tapModifier(state: ModifierState, sinceLastTap: number): ModifierState {
  if (state === "off") return "once";
  return state === "once" && sinceLastTap <= DOUBLE_TAP_MS ? "lock" : "off";
}

/** After a key, only locked modifiers stay. */
export function afterKey(states: ModifierStates): ModifierStates {
  const keep = (s: ModifierState): ModifierState => (s === "lock" ? "lock" : "off");
  return { ctrl: keep(states.ctrl), alt: keep(states.alt), shift: keep(states.shift) };
}

export const activeModifiers = (s: ModifierStates): Modifiers => ({ ctrl: s.ctrl !== "off", alt: s.alt !== "off", shift: s.shift !== "off" });

export type SpecialKey = "esc" | "tab" | "enter" | "up" | "down" | "left" | "right";

const ARROWS: Partial<Record<SpecialKey, string>> = { up: "A", down: "B", right: "C", left: "D" };

/** What a special key sends, the way xterm encodes it. */
export function specialKey(key: SpecialKey, m: Modifiers, applicationCursor = false): string {
  const arrow = ARROWS[key];
  if (arrow) {
    const code = 1 + (m.shift ? 1 : 0) + (m.alt ? 2 : 0) + (m.ctrl ? 4 : 0);
    if (code > 1) return `\x1b[1;${code}${arrow}`;
    return `\x1b${applicationCursor ? "O" : "["}${arrow}`;
  }
  const alt = m.alt ? "\x1b" : "";
  if (key === "tab") return m.shift ? "\x1b[Z" : `${alt}\t`;
  return alt + (key === "esc" ? "\x1b" : "\r");
}

/**
 * Applies modifiers to a typed character. Anything longer, such as pasted text
 * or a word from a suggestion, is no key press: it stays as it is, and null says
 * that the modifiers were not used.
 */
export function modifyInput(data: string, m: Modifiers): string | null {
  if ([...data].length !== 1) return null;
  let out = m.shift ? data.toUpperCase() : data;
  if (m.ctrl) out = control(out);
  return m.alt ? `\x1b${out}` : out;
}

function control(char: string): string {
  const upper = char.toUpperCase();
  const code = upper.charCodeAt(0);
  // @ A-Z [ \ ] ^ _ sit exactly 64 above their control characters.
  if (upper.length === 1 && code >= 64 && code <= 95) return String.fromCharCode(code - 64);
  if (char === " ") return "\0";
  if (char === "/" || char === "-") return "\x1f";
  if (char === "?") return "\x7f";
  return char;
}
