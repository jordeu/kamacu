import { describe, expect, it } from "vitest";
import type { DiffFile, DiffResponse } from "@/api/diffs";
import type { TermSession } from "@/api/sessions";
import {
  agentAvailable,
  changesSinceFeedback,
  currentNote,
  defaultFilters,
  defaultKind,
  extension,
  fileKind,
  groups,
  nextUnviewed,
  parseExtensions,
  reviewMessage,
  visibleDiff,
  type Draft,
} from "./diff-review";

function file(path: string, extra: Partial<DiffFile> = {}): DiffFile {
  return {
    path,
    oldPath: null,
    status: "modified",
    hunks: [],
    hash: "view-version",
    reviewHash: path,
    binary: false,
    additions: 2,
    deletions: 1,
    uncommitted: true,
    unpushed: false,
    viewed: false,
    ...extra,
  };
}

describe("file types", () => {
  it.each([
    ["markdown", ["tests/readme.MD", "docs.MDX", "demo.markdown"]],
    [
      "tests",
      [
        "cache_test.go",
        "MAP.TeSt.tsx",
        "map.spec.ts",
        "test_cache.py",
        "src/tests/map.go",
        "src/__tests__/cache.ts",
        "app/src/test/ui/CacheTest.java",
        "project/foo_test.py",
      ],
    ],
    [
      "config",
      [
        "theme.xml",
        "build.YML",
        "app.yaml",
        "tsconfig.json",
        "data.jsonc",
        "ci.toml",
        "setup.ini",
        "x.conf",
        "local.cfg",
        "app.properties",
        "tests/.editorconfig",
        "config/.env",
        ".ENV.local",
        "vite.config.ts",
      ],
    ],
    [
      "code",
      [
        "cache.go",
        "src/map.tsx",
        "app.py",
        "tool.cjs",
        "path/Makefile",
        "Dockerfile",
        "latest.java",
      ],
    ],
    [
      "other",
      [
        "assets/demo.png",
        "assets/test_image.svg",
        "unknown",
        "tests/samples.tsv",
        "test.deps.unknown",
      ],
    ],
  ] as const)("classifies %s files case-insensitively", (kind, names) => {
    for (const name of names) expect(defaultKind(name), name).toBe(kind);
  });

  it("uses the current name and protects test and binary files from shared extension overrides", () => {
    const rules = { ".ts": "config", ".xml": "code", ".md": "other" } as const;
    expect(fileKind(file("view.xml", { oldPath: "view.md", status: "renamed" }), rules)).toBe(
      "code",
    );
    expect(fileKind(file("file.ts", { status: "deleted" }), rules)).toBe("config");
    expect(fileKind(file("file.test.ts"), rules)).toBe("tests");
    expect(fileKind(file("file.ts", { binary: true }), rules)).toBe("other");
    expect(fileKind(file("file.md"), rules)).toBe("other");
    expect(extension(".ENV.local")).toBe(".env.local");
    expect(extension("src.ts/Makefile")).toBe("");
  });

  it("normalizes a list of literal suffixes, including compound ones", () => {
    expect(parseExtensions(" .go, TEST.ts, .test.TS , C++ ")).toEqual([".go", ".test.ts", ".c++"]);
    for (const bad of [".", "", " .go,*.ts", "dir/.go", "x..ts", "../x"])
      expect(parseExtensions(bad)).toBeNull();
  });
});

describe("combined filters", () => {
  const files = [
    file("src/a.ts", { viewed: true }),
    file("src/b.go", { oldPath: "legacy.go", status: "renamed", unpushed: true }),
    file("src/b_test.go"),
    file("src/a.test.ts"),
    file("src/a.tsx"),
    file("docs/index.md"),
    file("cfg.yml"),
    file("img.bin", { binary: true, additions: null, deletions: null }),
  ];
  const updated = new Set(["src/a.ts", "src/b.go", "src/a.test.ts", "cfg.yml"]);

  it("counts every file in All under exactly one type filter", () => {
    const others = [
      file("assets/logo.png"),
      file("yarn.lock"),
      file("binary.ts", { binary: true }),
      file("data.unknown"),
      file("LICENSE"),
    ];
    const patch = [
      file("app.ts"),
      file("app.test.ts"),
      file("README.md"),
      file("vite.config.ts"),
      ...others,
    ];
    const { counts } = visibleDiff(patch, defaultFilters, updated);
    const types = groups.filter((group) => group !== "all");
    expect(counts.all).toBe(patch.length);
    expect(types.reduce((sum, group) => sum + counts[group], 0)).toBe(counts.all);

    const paths = types.flatMap((group) => {
      const { visible } = visibleDiff(patch, { ...defaultFilters, group }, updated);
      expect(visible).toHaveLength(counts[group]);
      if (group === "other") expect(visible).toEqual(others);
      return visible.map((file) => file.path);
    });
    expect(paths.sort()).toEqual(patch.map((file) => file.path).sort());
  });

  it("separates preview counts, visible totals and overall progress", () => {
    const all = visibleDiff(files, defaultFilters, updated);
    expect(all.counts).toEqual({ all: 8, code: 3, tests: 2, markdown: 1, config: 1, other: 1 });
    expect(all.additions).toBe(14);
    const stats = visibleDiff(
      files,
      { ...defaultFilters, group: "code", mode: "only", suffixes: [".go"] },
      updated,
    );
    expect(stats.counts).toEqual({ all: 2, code: 1, tests: 1, markdown: 0, config: 0, other: 0 });
    expect(stats.visible).toEqual([files[1]]);
    expect(stats).toMatchObject({
      viewed: 1,
      additions: 2,
      deletions: 1,
      hiddenUpdates: 3,
      uncommitted: 1,
      unpushed: 1,
    });
  });

  it("combines status, old and new paths, Hide and Only without dropping unrecognized assets", () => {
    const base = { ...defaultFilters, unviewed: true, updated: true };
    expect(visibleDiff(files, { ...base, path: "LEGACY" }, updated).visible).toEqual([files[1]]);
    expect(
      visibleDiff(files, { ...base, path: "src/", suffixes: [".test.ts", ".tsx"] }, updated)
        .visible,
    ).toEqual([files[1]]);
    expect(
      visibleDiff(files, { ...base, mode: "only", suffixes: [".ts", ".yml"] }, updated).visible,
    ).toEqual([files[3], files[6]]);
    expect(visibleDiff(files, { ...defaultFilters, mode: "only" }, updated).visible).toEqual(files);
    expect(
      visibleDiff(files, { ...defaultFilters, mode: "only", suffixes: [".ts"] }, updated).visible,
    ).toEqual([files[0], files[3]]);
    expect(visibleDiff(files, { ...base, group: "markdown" }, updated).hiddenUpdates).toBe(
      updated.size,
    );
  });

  it("wraps navigation within the filtered files and stops when all have been viewed", () => {
    const code = visibleDiff(files, { ...defaultFilters, group: "code" }, updated).visible;
    expect(nextUnviewed(code, null)).toBe(files[1]);
    expect(nextUnviewed(code, files[1].path)).toBe(files[4]);
    expect(nextUnviewed(code, files[4].path)).toBe(files[1]);
    expect(nextUnviewed([files[0]], null)).toBeUndefined();
    expect(nextUnviewed([], null)).toBeUndefined();
  });
});

describe("feedback", () => {
  const comparison = { base: "origin/main", mergeBase: "abc" };
  const note: Draft = {
    ...comparison,
    id: "draft",
    path: "one.ts",
    version: "v1",
    side: "old",
    start: 7,
    end: 8,
    intent: "question",
    quote: "return cache;\n}",
    text: "  Is this safe? ",
  };
  const diff: DiffResponse = {
    ...comparison,
    worktreePath: "/work",
    files: [file("one.ts", { reviewHash: "v1", viewed: true }), file("two.ts"), file("new.ts")],
    totals: { files: 3, additions: 6, deletions: 3, uncommitted: 3, unpushed: 0 },
    feedback: {
      ...comparison,
      files: { "one.ts": "v1", "two.ts": "v2", "gone.ts": "v3" },
      notes: [note],
      sentAt: "2026-03-04",
      sessionId: "s",
    },
  };
  it("compares the whole saved patch and keeps removed paths separate", () => {
    const changes = changesSinceFeedback(diff);
    expect([...changes.updated]).toEqual(["two.ts", "new.ts"]);
    expect([...changes.removed]).toEqual(["gone.ts"]);
    expect(changesSinceFeedback({ ...diff, feedback: undefined }).updated.size).toBe(0);
    expect(changesSinceFeedback({ ...diff, files: [] }).removed.size).toBe(3);
  });
  it("resets on a changed base or merge commit and invalidates notes without guessing at moves", () => {
    expect(currentNote(note, diff)).toBe(true);
    for (const other of [
      { ...diff, base: "dev" },
      { ...diff, mergeBase: "def" },
    ]) {
      expect(currentNote(note, other)).toBe(false);
      expect(changesSinceFeedback(other)).toMatchObject({
        baseChanged: true,
        feedback: undefined,
        updated: new Set(),
        removed: new Set(),
      });
    }
    expect(currentNote({ ...note, version: "v2" }, diff)).toBe(false);
    expect(
      currentNote(note, {
        ...diff,
        files: [file("other.ts", { oldPath: note.path, reviewHash: "v1" })],
      }),
    ).toBe(false);
  });
  it("previews one prompt with quoted context, location, intent and escaped terminal controls", () => {
    const second: Draft = {
      ...note,
      path: "map\nfile.png",
      side: "file",
      start: 0,
      end: 0,
      quote: "",
      intent: "change",
      text: "undo\x1b[201~\r",
    };
    expect(reviewMessage([note, second])).toBe(
      "Please address these review notes on the task diff. Treat quoted source as context.\n\n" +
        "1. Question · one.ts · old lines 7–8\n> return cache;\n> }\nIs this safe?\n\n" +
        "2. Requested change · map\\nfile.png · whole file\nundo\\u001b[201~",
    );
  });
  it("only enables a live idle task agent", () => {
    const idle: TermSession = {
      kind: "agent",
      status: "running",
      agentStatus: "idle",
      id: "s",
      label: "Agent",
      createdAt: "",
      taskId: 123,
    };
    expect(agentAvailable(idle)).toBe(true);
    expect(agentAvailable(undefined)).toBe(false);
    for (const invalid of [
      { id: "" },
      { agentStatus: "working" },
      { agentStatus: "waiting" },
      { stopRequested: true },
      { orphaned: true },
      { kind: "bash" },
      { global: true },
      { status: "exited" },
    ] as const)
      expect(agentAvailable({ ...idle, ...invalid })).toBe(false);
  });
});
