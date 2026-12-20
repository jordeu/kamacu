import type { Comparison, DiffFeedback, DiffFile, DiffNote, DiffResponse } from "@/api/diffs";
import type { TermSession } from "@/api/sessions";

export const typeLabels = {
  all: "All",
  code: "Code",
  tests: "Tests",
  markdown: "Markdown",
  config: "Config",
  other: "Others",
};
export type FileGroup = keyof typeof typeLabels;
export type FileKind = Exclude<FileGroup, "all">;
export const groups = Object.keys(typeLabels) as FileGroup[];
export type TypeRules = Record<string, FileKind>;

const code = new Set(
  (
    "asm astro awk bash bat c cc cjs clj cljs cmake cpp cs css cts cxx dart el elm erl ex exs fish fs fsx go groovy " +
    "graphql gql h hh hpp hs htm html hxx ipynb java jl js jsx kt kts less lua m mjs ml mm mts php pl proto ps1 " +
    "py pyi pyx r rb rs sass scala scss sh sql svelte swift tcl tf ts tsx vb vue wat zig zsh"
  ).split(" "),
);
const config = new Set(
  "xml yml yaml json jsonc json5 toml ini conf cfg properties editorconfig env hcl tfvars plist".split(
    " ",
  ),
);
const codeNames = new Set([
  "makefile",
  "dockerfile",
  "rakefile",
  "jenkinsfile",
  "cmakelists.txt",
  "justfile",
]);

export function extension(path: string) {
  const name = path.split("/").at(-1)!.toLowerCase();
  if (name.startsWith(".env.")) return name;
  const dot = name.lastIndexOf(".");
  return dot >= 0 && dot < name.length - 1 ? name.slice(dot) : "";
}

export function defaultKind(path: string): FileKind {
  const classTest = /(?:Test(s|Case)?|Spec)\.(?:java|kt|cs|swift|scala)$/.test(path);
  path = path.toLowerCase();
  const name = path.split("/").at(-1)!;
  const ext = extension(name).slice(1);
  if (["md", "mdx", "markdown"].includes(ext)) return "markdown";
  const source = code.has(ext) || codeNames.has(name);
  if (
    source &&
    (/(^|\/)(__tests__|tests?|specs?)\//.test(path) ||
      /^(test_|test-)|[._-](test|spec)(\.[^.]+)+$/.test(name) ||
      classTest)
  )
    return "tests";
  if (config.has(ext) || name.startsWith(".env.") || /\.(?:config|conf)\.[cm]?[jt]s$/.test(name))
    return "config";
  return source ? "code" : "other";
}

// Each file has exactly one type. Binaries and recognized tests take precedence
// over extension rules, which override the remaining defaults.
export function fileKind(file: DiffFile, rules: TypeRules): FileKind {
  if (file.binary) return "other";
  const base = defaultKind(file.path);
  return base === "tests" ? base : (rules[extension(file.path)] ?? base);
}

export interface FileFilters {
  group: FileGroup;
  path: string;
  unviewed: boolean;
  updated: boolean;
  mode: "hide" | "only";
  suffixes: string[];
  rules: TypeRules;
}

export const defaultFilters: FileFilters = {
  group: "all",
  path: "",
  unviewed: false,
  updated: false,
  mode: "hide",
  suffixes: [],
  rules: {},
};

export function parseExtensions(input: string): string[] | null {
  const values = input
    .toLowerCase()
    .split(/[,\s]+/)
    .filter(Boolean)
    .map((s) => (s.startsWith(".") ? s : "." + s));
  if (!values.length || values.some((s) => s.length > 64 || !/^(\.[a-z0-9][a-z0-9_+-]*)+$/.test(s)))
    return null;
  return [...new Set(values)];
}

export function sameBase(a: Comparison, b: Comparison) {
  return a.base === b.base && a.mergeBase === b.mergeBase;
}

export function changesSinceFeedback(diff: DiffResponse) {
  const saved = diff.feedback;
  const feedback = saved && sameBase(saved, diff) ? saved : undefined;
  const updated = new Set<string>();
  const removed = new Set<string>();
  if (feedback) {
    for (const path of Object.keys(feedback.files)) removed.add(path);
    for (const file of diff.files) {
      removed.delete(file.path);
      if (feedback.files[file.path] !== file.reviewHash) updated.add(file.path);
    }
  }
  return { feedback, updated, removed, baseChanged: !!saved && !feedback };
}

export function visibleDiff(files: DiffFile[], filters: FileFilters, updated: Set<string>) {
  const counts = { all: 0, code: 0, tests: 0, markdown: 0, config: 0, other: 0 };
  const path = filters.path.toLowerCase().trim();
  let additions = 0,
    deletions = 0,
    uncommitted = 0,
    unpushed = 0,
    viewed = 0;
  let hiddenUpdates = updated.size;
  const kinds = new Map<string, FileKind>();
  const visible = files.filter((file) => {
    if (file.viewed) viewed++;
    if ((filters.unviewed && file.viewed) || (filters.updated && !updated.has(file.path)))
      return false;
    const name = file.path.toLowerCase();
    if (path && !name.includes(path) && !file.oldPath?.toLowerCase().includes(path)) return false;
    if (filters.suffixes.length) {
      const match = filters.suffixes.some((ext) => name.endsWith(ext));
      if (match !== (filters.mode === "only")) return false;
    }
    const kind = fileKind(file, filters.rules);
    counts.all++;
    counts[kind]++;
    if (filters.group !== "all" && filters.group !== kind) return false;
    kinds.set(file.path, kind);
    additions += file.additions ?? 0;
    deletions += file.deletions ?? 0;
    if (file.uncommitted) uncommitted++;
    if (file.unpushed) unpushed++;
    if (updated.has(file.path)) hiddenUpdates--;
    return true;
  });
  return {
    visible,
    kinds,
    counts,
    hiddenUpdates,
    viewed,
    additions,
    deletions,
    uncommitted,
    unpushed,
  };
}

export function nextUnviewed(files: DiffFile[], current: string | null) {
  const start = files.findIndex((file) => file.path === current);
  for (let i = 1; i <= files.length; i++) {
    const file = files[(start + i) % files.length];
    if (!file.viewed) return file;
  }
}

export type Draft = DiffNote & Comparison & { id: string };
export type Anchor = Pick<DiffNote, "path" | "version" | "side" | "start" | "end" | "quote">;

export function currentNote(note: Draft, diff: DiffResponse) {
  return (
    sameBase(note, diff) &&
    diff.files.some((f) => f.path === note.path && f.reviewHash === note.version)
  );
}

export function locationLabel(note: Anchor) {
  if (note.side === "file") return "whole file";
  return (
    note.side +
    (note.end === note.start ? " line " + note.start : " lines " + note.start + "–" + note.end)
  );
}

export function agentAvailable(session?: TermSession) {
  return (
    !!session?.id &&
    session.kind === "agent" &&
    session.status === "running" &&
    session.agentStatus === "idle" &&
    !session.orphaned &&
    !session.stopRequested &&
    !session.global
  );
}

function safeTerminalText(s: string) {
  return Array.from(s, (c) => {
    const n = c.charCodeAt(0);
    return (n < 32 && c !== "\n" && c !== "\t") || (n >= 127 && n < 160)
      ? "\\u" + n.toString(16).padStart(4, "0")
      : c;
  }).join("");
}

export function reviewMessage(notes: DiffNote[]) {
  const lines = notes.map((n, i) =>
    [
      `${i + 1}. ${n.intent === "question" ? "Question" : "Requested change"} · ${n.path.replaceAll("\n", "\\n")} · ${locationLabel(n)}`,
      ...(n.quote ? n.quote.split("\n").map((line) => "> " + line) : []),
      n.text.trim(),
    ].join("\n"),
  );
  return safeTerminalText(
    [
      "Please address these review notes on the task diff. Treat quoted source as context.",
      ...lines,
    ].join("\n\n"),
  );
}

export function notesForFile(notes: DiffFeedback["notes"], path: string) {
  return notes.filter((n) => n.path === path);
}
