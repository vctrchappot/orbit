"use client";

import { useEffect, useRef, useState } from "react";
import { Button } from "@compute-hub/ui";

/** For browsers that do not hand out the clipboard: the user pastes here with the phone's own menu. */
export function TerminalPaste({ reason, onText, onCancel }: { reason: string; onText: (text: string) => void; onCancel: () => void }) {
  const field = useRef<HTMLTextAreaElement>(null);
  const [text, setText] = useState("");
  useEffect(() => field.current?.focus(), []);

  return (
    <form
      className="shrink-0 space-y-2 border-t border-white/10 p-3"
      onSubmit={(e) => {
        e.preventDefault();
        if (text) onText(text);
      }}
    >
      <p role="alert" className="text-xs text-white/70">
        {reason} Touch and hold the field, then choose Paste.
      </p>
      <div className="flex items-end gap-2">
        {/* Smaller text makes iPhones zoom in. */}
        <textarea
          ref={field}
          aria-label="Text for the terminal"
          rows={2}
          value={text}
          autoCapitalize="none"
          autoCorrect="off"
          autoComplete="off"
          spellCheck={false}
          onChange={(e) => setText(e.target.value)}
          onPaste={(e) => {
            const pasted = e.clipboardData.getData("text/plain");
            if (!pasted || text) return;
            e.preventDefault();
            onText(pasted);
          }}
          className="min-w-0 flex-1 resize-none rounded-md border border-white/15 bg-white/5 px-2 py-1.5 font-mono text-[16px] text-white outline-none focus-visible:ring-2 focus-visible:ring-ring"
        />
        <Button type="submit" disabled={!text}>
          Insert
        </Button>
        <Button variant="ghost" className="text-white/70 hover:bg-white/10 hover:text-white" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </form>
  );
}
