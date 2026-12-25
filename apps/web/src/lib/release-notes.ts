export type Inline = { kind: "text" | "bold" | "code"; text: string } | { kind: "link"; text: string; href: string };
export type Block = { kind: "heading" | "text" | "item"; parts: Inline[] };

const TOKEN = /\*\*(.+?)\*\*|`([^`]+)`|\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)|(https?:\/\/[^\s<>)]+)/g;

/** "#12" for a pull request or issue, "v1…v2" for a comparison, otherwise the address. */
function linkText(url: string): string {
  const number = /\/(?:pull|issues)\/(\d+)$/.exec(url);
  if (number) return `#${number[1]}`;
  const compare = /\/compare\/([^/]+)\.\.\.([^/]+)$/.exec(url);
  if (compare) return `${compare[1]} to ${compare[2]}`;
  return url.replace(/^https?:\/\//, "");
}

function inline(line: string): Inline[] {
  const out: Inline[] = [];
  let end = 0;
  for (const m of line.matchAll(TOKEN)) {
    if (m.index > end) out.push({ kind: "text", text: line.slice(end, m.index) });
    end = m.index + m[0].length;
    if (m[1] !== undefined) out.push({ kind: "bold", text: m[1] });
    else if (m[2] !== undefined) out.push({ kind: "code", text: m[2] });
    else if (m[3] !== undefined) out.push({ kind: "link", text: m[3], href: m[4] });
    else {
      // The full stop after an address belongs to the sentence.
      const href = m[5].replace(/[.,;:!?]+$/, "");
      end -= m[5].length - href.length;
      out.push({ kind: "link", text: linkText(href), href });
    }
  }
  if (end < line.length) out.push({ kind: "text", text: line.slice(end) });
  return out;
}

/**
 * Reads the part of Markdown that release notes use. The result is plain data,
 * so nothing in the notes can become markup, and only web addresses become links.
 */
export function parseReleaseNotes(text: string): Block[] {
  const blocks: Block[] = [];
  let skipping = false;
  for (const raw of text.replace(/<!--[\s\S]*?-->/g, "").split(/\r?\n/)) {
    const line = raw.trim();
    if (!line) continue;
    const heading = /^#{1,6}\s+(.+)$/.exec(line);
    if (heading) {
      // GitHub adds this list on its own; it says nothing about the version.
      skipping = heading[1] === "New Contributors";
      if (!skipping) blocks.push({ kind: "heading", parts: inline(heading[1]) });
      continue;
    }
    const item = /^[*+-]\s+(.+)$/.exec(line);
    if (skipping && item) continue;
    skipping = false;
    // GitHub's "… by @user in <address>": the number is enough.
    if (item) blocks.push({ kind: "item", parts: inline(item[1].replace(/ by @[\w[\]-]+ in (https?:\/\/\S+)$/, " $1")) });
    else blocks.push({ kind: "text", parts: inline(line) });
  }
  return blocks;
}
