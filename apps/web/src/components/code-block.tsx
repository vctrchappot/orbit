"use client";

import { useState } from "react";
import { Check, Copy } from "lucide-react";
import { Button } from "@compute-hub/ui";

/** A command to run elsewhere, with a copy button big enough to be the obvious next step. */
export function CodeBlock({ value, title }: { value: string; title: string }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1600);
    } catch {
      /* clipboard needs a secure context; the text stays selectable */
    }
  };
  return (
    <div className="overflow-hidden rounded-lg border border-border bg-muted/40">
      <div className="flex items-center justify-between gap-2 border-b border-border py-1 pr-1 pl-3">
        <span className="truncate text-xs text-muted-foreground">{title}</span>
        <Button variant="ghost" size="xs" onClick={copy} aria-label={copied ? "Copied" : `Copy ${title}`}>
          {copied ? <Check className="h-3.5 w-3.5 text-success" /> : <Copy className="h-3.5 w-3.5" />}
          {copied ? "Copied" : "Copy"}
        </Button>
      </div>
      <pre className="max-h-40 overflow-auto p-3 font-mono text-[11.5px] leading-relaxed break-all whitespace-pre-wrap text-foreground select-all">{value}</pre>
    </div>
  );
}
