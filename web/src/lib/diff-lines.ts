import { diffWordsWithSpace } from "diff";
import type { DiffContentResponse, DiffFile, DiffHunk, DiffLine } from "@/api/diffs";
import type { Anchor } from "./diff-review";

export type Side = "old" | "new";
export type Span = { start: number; end: number };
export interface SourceLine {
  kind: DiffLine["kind"];
  text: string;
  old?: number;
  new?: number;
  changes?: Span[];
}
export interface NumberedHunk {
  header: string;
  start: Record<Side, number>;
  after: Record<Side, number>;
  lines: SourceLine[];
}

export function numberHunk(hunk: DiffHunk): NumberedHunk {
  const match = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/.exec(hunk.header);
  // A zero-length range starts *after* the numbered line. Missing count = 1.
  const start = {
    old: match ? +match[1] + Number(match[2] === "0") : 1,
    new: match ? +match[3] + Number(match[4] === "0") : 1,
  };
  const after = { ...start };
  const lines = hunk.lines.map(({ kind, text }) => ({
    kind,
    text: text.slice(1).replace(/\r$/, ""),
    old: kind === "add" ? undefined : after.old++,
    new: kind === "del" ? undefined : after.new++,
  }));
  return { header: hunk.header, start, after, lines };
}

function wordChanges(before: SourceLine, after: SourceLine) {
  // Bound Myers work on generated/minified lines.
  if (before.text.length + after.text.length > 4096) return;
  const parts = diffWordsWithSpace(before.text, after.text, { maxEditLength: 100 });
  if (!parts?.some((p) => !p.added && !p.removed && p.value.trim())) return;
  let left = 0,
    right = 0;
  before.changes = [];
  after.changes = [];
  for (const part of parts) {
    const n = part.value.length;
    if (part.removed) before.changes.push({ start: left, end: left + n });
    if (part.added) after.changes.push({ start: right, end: right + n });
    if (!part.added) left += n;
    if (!part.removed) right += n;
  }
}

// A unified row has one line. A split row has two aligned cells, either
// of which can be empty. Never pair edits across a context boundary.
export type ReviewRow = [SourceLine | undefined, SourceLine?];
export function reviewRows(lines: SourceLine[], split: boolean): ReviewRow[] {
  const rows: ReviewRow[] = [];
  for (let i = 0; i < lines.length;) {
    if (lines[i].kind === "context") {
      const line = lines[i++];
      rows.push(split ? [line, line] : [line]);
      continue;
    }
    const removed: SourceLine[] = [],
      added: SourceLine[] = [];
    while (lines[i]?.kind === "del") removed.push({ ...lines[i++] });
    while (lines[i]?.kind === "add") added.push({ ...lines[i++] });
    for (let j = 0; j < Math.min(removed.length, added.length); j++)
      wordChanges(removed[j], added[j]);
    if (split) {
      for (let j = 0; j < Math.max(removed.length, added.length); j++)
        rows.push([removed[j], added[j]]);
    } else {
      for (const line of [...removed, ...added]) rows.push([line]);
    }
  }
  return rows;
}

export function fileLines(text: string | null) {
  if (!text) return [];
  const lines = text.split(/\r?\n/);
  if (text.endsWith("\n")) lines.pop();
  return lines;
}

// A gap can be opened from either adjoining hunk. Clamp both ends so the
// last reveal joins them without repeating lines.
export function gapLines(
  from: Record<Side, number>,
  to: Record<Side, number>,
  text: string[],
  above: number,
  below: number,
) {
  const count = Math.max(0, Math.min(to.new - from.new, to.old - from.old));
  const take = (a: number, b: number) => {
    const lines: SourceLine[] = [];
    for (let i = a; i < b; i++) {
      const index = from.new + i;
      lines.push({ kind: "context", old: from.old + i, new: index, text: text[index - 1] });
    }
    return lines;
  };
  const head = Math.min(count, above);
  const tail = Math.max(head, count - below);
  return { head: take(0, head), tail: take(tail, count), remaining: tail - head };
}

export interface SearchMatch {
  path: string;
  side: Side;
  line: number;
  column: number;
}

export function findMatches(files: DiffFile[], query: string) {
  const matches: SearchMatch[] = [];
  if (!query) return matches;
  const needle = query.toLowerCase();
  for (const f of files) {
    for (const hunk of f.hunks) {
      for (const line of numberHunk(hunk).lines) {
        const text = line.text.toLowerCase();
        for (let i = text.indexOf(needle); i >= 0; i = text.indexOf(needle, i + needle.length)) {
          matches.push({
            path: f.path,
            side: line.new == null ? "old" : "new",
            line: line.new ?? line.old!,
            column: i,
          });
        }
      }
    }
  }
  return matches;
}

export function lineAnchor(file: DiffFile, line?: SourceLine, side?: Side): Anchor {
  const pos = line && side ? line[side]! : 0;
  return {
    path: file.path,
    version: file.reviewHash,
    side: side ?? "file",
    start: pos,
    end: pos,
    quote: excerpt([line?.text ?? ""]),
  };
}

function excerpt(lines: string[]) {
  const sample = (lines.length > 5 ? [...lines.slice(0, 4), "…", lines.at(-1)!] : lines).join("\n");
  return sample.length > 500 ? sample.slice(0, 499) + "…" : sample;
}

// Undefined requests the full, version-checked side. Null signals an invalid
// range. A single patch line (including in a huge file) never needs a fetch.
export function rangeQuote(
  file: DiffFile,
  anchor: Anchor,
  content?: DiffContentResponse,
): string | null | undefined {
  const { start, end, side } = anchor;
  if (side === "file") return "";
  if (!Number.isSafeInteger(start) || !Number.isSafeInteger(end) || start < 1 || end < start)
    return null;
  if (content) {
    const lines = fileLines(side === "old" ? content.oldText : content.newText);
    return end > lines.length ? null : excerpt(lines.slice(start - 1, end));
  }
  for (const hunk of file.hunks) {
    const numbered = numberHunk(hunk);
    if (start < numbered.start[side] || end >= numbered.after[side]) continue;
    return excerpt(
      numbered.lines
        .filter((line) => line[side] != null && line[side]! >= start && line[side]! <= end)
        .map((line) => line.text),
    );
  }
  return undefined;
}
