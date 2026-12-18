import { memo, useMemo, type ReactNode } from "react";
import { common, createLowlight } from "lowlight";
import dockerfile from "highlight.js/lib/languages/dockerfile";
import scala from "highlight.js/lib/languages/scala";
import type { RootContent, ElementContent } from "hast";
import type { Span } from "@/lib/diff-lines";

const highlighter = createLowlight({ ...common, dockerfile, scala });
highlighter.registerAlias({
  typescript: ["tsx", "mts", "cts"],
  javascript: ["jsx", "mjs", "cjs"],
  markdown: ["mdx"],
  json: ["jsonc"],
  xml: ["vue", "svelte"],
  ini: ["toml", "cfg", "conf", "properties", "env"],
});

function tokensFor(path: string, text: string) {
  const language = path.split("/").at(-1)!.split(".").at(-1)!.toLowerCase();
  const tokens: (Span & { style: string })[] = [];
  if (text.length > 3000 || !highlighter.registered(language)) return tokens;
  let offset = 0;
  // Render only the token boundaries and CSS classes. Source always stays
  // a React text node, even for HTML with tags or Git conflict markers.
  function visit(node: RootContent | ElementContent, style = "") {
    if (node.type === "text") {
      const start = offset;
      offset += node.value.length;
      tokens.push({ start, end: offset, style });
    } else if (node.type === "element") {
      const classes = node.properties.className;
      const childStyle = Array.isArray(classes) ? classes.join(" ") : style;
      for (const child of node.children) visit(child, childStyle);
    }
  }
  try {
    for (const node of highlighter.highlight(language, text).children) visit(node);
  } catch {
    return [];
  }
  return tokens;
}

export const CodeText = memo(function CodeText({
  path,
  text,
  changes,
  search = "",
  current,
}: {
  path: string;
  text: string;
  changes?: Span[];
  search?: string;
  current?: number;
}) {
  const tokens = useMemo(() => tokensFor(path, text), [path, text]);
  const hits: Span[] = [];
  // Avoid one DOM element per character when searching minified output.
  // Every occurrence is still navigable in the patch search index.
  if (search && text.length > 8192) {
    if (current !== undefined) hits.push({ start: current, end: current + search.length });
  } else if (search) {
    const lower = text.toLowerCase(),
      needle = search.toLowerCase();
    for (let i = lower.indexOf(needle); i >= 0; i = lower.indexOf(needle, i + needle.length))
      hits.push({ start: i, end: i + needle.length });
  }
  if (!tokens.length && !changes?.length && !hits.length) return text;
  // Split at syntax, word and search boundaries so matches can span tokens.
  const breaks = new Set([0, text.length]);
  for (const list of [tokens, changes ?? [], hits])
    for (const part of list) {
      breaks.add(part.start);
      breaks.add(part.end);
    }
  const ends = Array.from(breaks).sort((a, b) => a - b);
  const fragments: ReactNode[] = [];
  let token = 0,
    edit = 0,
    match = 0;
  for (let i = 1; i < ends.length; i++) {
    const start = ends[i - 1];
    while (tokens[token]?.end <= start) token++;
    while (changes && changes[edit]?.end <= start) edit++;
    while (hits[match]?.end <= start) match++;
    const changed = changes && changes[edit]?.start <= start;
    const hit = hits[match]?.start <= start;
    const selected = hit && hits[match].start === current;
    fragments.push(
      <span
        key={start}
        className={[
          tokens[token]?.style,
          changed && "word-edit",
          hit && "search-hit",
          selected && "current-hit",
        ]
          .filter(Boolean)
          .join(" ")}
        data-current-match={(selected && hits[match].start === start) || undefined}
      >
        {text.slice(start, ends[i])}
      </span>,
    );
  }
  return fragments;
});
