export type ClipboardResult = { text: string } | { problem: "empty" | "denied" | "unsupported" };

/** Reads the clipboard. Has to start within a tap; the browser may ask first. */
export async function readClipboard(clipboard: Pick<Clipboard, "readText"> | undefined = globalThis.navigator?.clipboard): Promise<ClipboardResult> {
  // Missing on pages without HTTPS and in some browsers.
  if (typeof clipboard?.readText !== "function") return { problem: "unsupported" };
  try {
    const text = await clipboard.readText();
    return text ? { text } : { problem: "empty" };
  } catch {
    return { problem: "denied" };
  }
}
