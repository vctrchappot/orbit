import { useMemo } from "react";
import { parseReleaseNotes, type Block, type Inline } from "@/lib/release-notes";

function Part({ part }: { part: Inline }) {
  switch (part.kind) {
    case "bold":
      return <strong className="font-medium text-foreground">{part.text}</strong>;
    case "code":
      return <code className="font-mono text-foreground">{part.text}</code>;
    case "link":
      return (
        <a
          href={part.href}
          target="_blank"
          rel="noreferrer"
          className="text-foreground underline decoration-border-strong underline-offset-4 hover:decoration-foreground"
        >
          {part.text}
        </a>
      );
    default:
      return part.text;
  }
}

const parts = (b: Block) => b.parts.map((p, i) => <Part key={i} part={p} />);

/** What is new in a version, as written on its release page. */
export function ReleaseNotes({ text }: { text: string }) {
  const groups = useMemo(() => {
    // Items that follow each other are one list.
    const out: Block[][] = [];
    for (const b of parseReleaseNotes(text)) {
      const last = out[out.length - 1];
      if (b.kind === "item" && last?.[0].kind === "item") last.push(b);
      else out.push([b]);
    }
    return out;
  }, [text]);
  return (
    <div className="mt-1.5 max-h-72 max-w-prose space-y-1.5 overflow-y-auto">
      {groups.map((g, i) =>
        g[0].kind === "item" ? (
          <ul key={i} className="list-disc space-y-1 pl-4">
            {g.map((b, j) => (
              <li key={j}>{parts(b)}</li>
            ))}
          </ul>
        ) : (
          <p key={i} className={g[0].kind === "heading" ? "font-medium text-foreground" : undefined}>
            {parts(g[0])}
          </p>
        )
      )}
    </div>
  );
}
