import type { Device } from "@compute-hub/api-client";

/**
 * How a locked screen can be opened: "session" asks the system (Linux with
 * --allow-unlock), "screen" types the device's password through its screen sharing.
 */
export function unlockWay(d: Pick<Device, "capabilities">): "session" | "screen" | null {
  if (d.capabilities.actions?.includes("unlock_screen")) return "session";
  return d.capabilities.tunnels && d.capabilities.screen_ready !== false ? "screen" : null;
}

export interface KeyStep {
  keysym: number;
  /** Missing means press and release. */
  down?: boolean;
}

const SHIFT = 0xffe1;
export const ENTER: KeyStep = { keysym: 0xff0d };
/** Any key brings up the password field; the second one leaves it empty. */
export const REVEAL: KeyStep[] = [{ keysym: 0x20 }, { keysym: 0xff08 }];

/** The keys for a text. Shift is only sure for capitals; other characters depend on the layout of the device. */
export function typingKeys(text: string): KeyStep[] {
  return [...text].flatMap<KeyStep>((ch) => {
    const code = ch.codePointAt(0) ?? 0;
    const key = { keysym: code <= 0xff ? code : 0x01000000 + code };
    const capital = ch !== ch.toLowerCase();
    return capital ? [{ keysym: SHIFT, down: true }, key, { keysym: SHIFT, down: false }] : [key];
  });
}

export type UnlockResult = "unlocked" | "not_locked" | "unknown" | "still_locked";

export interface UnlockIO {
  locked: () => Promise<boolean | null>;
  press: (key: KeyStep) => void;
  wait: (ms: number) => Promise<void>;
}

/**
 * Types the password once and looks whether it worked. It never types into a
 * screen that is not surely locked: the text would end up in an open window.
 * It never tries twice, so that no account gets blocked.
 */
export async function typeUnlock(password: string, { locked, press, wait }: UnlockIO): Promise<UnlockResult> {
  const check = async (): Promise<UnlockResult | null> => {
    const now = await locked();
    return now === true ? null : now === false ? "not_locked" : "unknown";
  };
  const type = async (keys: KeyStep[]) => {
    for (const key of keys) {
      press(key);
      await wait(30);
    }
  };
  await wait(1500); // the display is still waking up
  let stop = await check();
  if (stop) return stop;
  await type(REVEAL);
  await wait(1200);
  stop = await check();
  if (stop) return stop;
  await type([...typingKeys(password), ENTER]);
  for (let i = 0; i < 8; i++) {
    await wait(1000);
    if ((await locked()) === false) return "unlocked";
  }
  return "still_locked";
}
