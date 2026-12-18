import { describe, expect, it } from "vitest";
import type { DiffFile, DiffHunk } from "@/api/diffs";
import {
  fileLines,
  findMatches,
  gapLines,
  lineAnchor,
  numberHunk,
  rangeQuote,
  reviewRows,
} from "./diff-lines";

function hunk(header: string, ...lines: string[]): DiffHunk {
  return {
    header,
    lines: lines.map((text) => ({
      kind: text.startsWith("+") ? "add" : text.startsWith("-") ? "del" : "context",
      text,
    })),
  };
}
const change = hunk(
  "@@ -7,4 +10,3 @@ function x",
  " input",
  "-save(1);",
  "-  trim();",
  "+save(2);",
  " end\r",
);
const file: DiffFile = {
  path: "src/cache.ts",
  status: "modified",
  oldPath: null,
  hash: "old",
  reviewHash: "version",
  hunks: [change],
  viewed: true,
  uncommitted: true,
  unpushed: false,
  additions: 1,
  deletions: 2,
  binary: false,
};

describe("numbered hunks", () => {
  it("removes exactly the Git marker and advances the matching side only", () => {
    const result = numberHunk(change);
    expect(result.lines.map((l) => [l.old, l.new, l.text])).toEqual([
      [7, 10, "input"],
      [8, undefined, "save(1);"],
      [9, undefined, "  trim();"],
      [undefined, 11, "save(2);"],
      [10, 12, "end"],
    ]);
    expect(result.after).toEqual({ old: 11, new: 13 });
  });
  it("handles omitted counts and uses the line after a zero-count range", () => {
    expect(numberHunk(hunk("@@ -0,0 +1 @@", "+first")).start).toEqual({ old: 1, new: 1 });
    expect(numberHunk(hunk("@@ -9 +15,0 @@", "-only")).after).toEqual({ old: 10, new: 16 });
    expect(numberHunk(hunk("@@ -14,0 +15,2 @@", "+one", "+two")).after).toEqual({
      old: 15,
      new: 17,
    });
  });
  it("aligns unequal replacements in split view and keeps patch order in unified view", () => {
    const { lines } = numberHunk(change);
    const split = reviewRows(lines, true);
    expect(split.map(([a, b]) => [a?.old, b?.new])).toEqual([
      [7, 10],
      [8, 11],
      [9, undefined],
      [10, 12],
    ]);
    expect(split[1][0]?.changes).toEqual([{ start: 5, end: 6 }]);
    expect(split[1][1]?.changes).toEqual([{ start: 5, end: 6 }]);
    expect(reviewRows(lines, false).map(([row]) => row?.text)).toEqual(lines.map((l) => l.text));
    expect(lines[1].changes).toBeUndefined();
  });
  it("avoids word diff work on very long lines", () => {
    const long = "x".repeat(3000);
    const lines = numberHunk(hunk("@@ -1 +1 @@", "-abc " + long, "+def " + long)).lines;
    expect(reviewRows(lines, true)[0][0]?.changes).toBeUndefined();
  });
});

describe("reading context", () => {
  it("preserves empty lines, without inventing a line after a final newline", () => {
    expect(fileLines("one\r\n\r\nlast\n")).toEqual(["one", "", "last"]);
    expect(fileLines("last")).toEqual(["last"]);
    expect(fileLines("\n")).toEqual([""]);
    expect(fileLines(null)).toEqual([]);
  });
  it("merges context from both ends of a gap once and keeps both coordinates", () => {
    const text = Array.from({ length: 10 }, (_, i) => String(i + 1));
    const from = { old: 2, new: 4 },
      to = { old: 8, new: 10 };
    const initial = gapLines(from, to, text, 2, 1);
    expect(initial.remaining).toBe(3);
    expect(initial.tail[0]).toMatchObject({ old: 7, new: 9, text: "9" });
    const result = gapLines(from, to, text, 4, 4);
    expect(result.remaining).toBe(0);
    expect([...result.head, ...result.tail].map((l) => l.text)).toEqual([
      "4",
      "5",
      "6",
      "7",
      "8",
      "9",
    ]);
  });
  it("finds every occurrence in patch order, including deleted lines and viewed files", () => {
    const second = {
      ...file,
      path: "big.ts",
      additions: 500,
      hunks: [hunk("@@ -0,0 +1 @@", "+Save save")],
    };
    expect(findMatches([file, second], "SAVE")).toEqual([
      { path: file.path, side: "old", line: 8, column: 0 },
      { path: file.path, side: "new", line: 11, column: 0 },
      { path: second.path, side: "new", line: 1, column: 0 },
      { path: second.path, side: "new", line: 1, column: 5 },
    ]);
    expect(findMatches([file], "")).toEqual([]);
  });
});

describe("line notes", () => {
  const { lines } = numberHunk(change);
  it("quotes the intended side and excludes interleaved opposite-side lines", () => {
    const anchor = lineAnchor(file, lines[0], "new");
    expect(anchor).toMatchObject({
      start: 10,
      end: 10,
      side: "new",
      quote: "input",
      version: "version",
    });
    expect(rangeQuote(file, { ...anchor, end: 12 })).toBe("input\nsave(2);\nend");
    expect(rangeQuote(file, { ...anchor, side: "old", start: 7, end: 10 })).toBe(
      "input\nsave(1);\n  trim();\nend",
    );
    expect(lineAnchor(file)).toMatchObject({ side: "file", start: 0, end: 0, quote: "" });
  });
  it("requests versioned text outside the patch, rejects impossible ranges and bounds excerpts", () => {
    const anchor = { ...lineAnchor(file, lines[1], "old"), start: 1, end: 7 };
    const content = {
      reviewHash: "version",
      mergeBase: "base",
      status: file.status,
      newText: null,
      oldText: "1\n2\n3\n4\n5\n6\n7\n",
    };
    expect(rangeQuote(file, anchor)).toBeUndefined();
    expect(rangeQuote(file, anchor, content)).toBe("1\n2\n3\n4\n…\n7");
    expect(rangeQuote(file, { ...anchor, end: 8 }, content)).toBeNull();
    expect(rangeQuote(file, { ...anchor, side: "new" }, content)).toBeNull();
    for (const start of [-1, 0, 1.3, 8]) expect(rangeQuote(file, { ...anchor, start })).toBeNull();
    expect(
      lineAnchor(file, { kind: "add", new: 1, text: "a".repeat(600) }, "new").quote,
    ).toHaveLength(500);
  });
});
