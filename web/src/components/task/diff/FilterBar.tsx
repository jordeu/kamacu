import { useMemo, useState } from "react";
import {
  ArrowRight,
  Check,
  ChevronDown,
  CodeXml,
  File,
  FileText,
  FlaskConical,
  Funnel,
  SlidersHorizontal,
  X,
} from "lucide-react";
import { Popover } from "radix-ui";
import type { DiffFile } from "@/api/diffs";
import { Button } from "@/components/ui/button";
import {
  defaultFilters,
  defaultKind,
  extension,
  groups,
  parseExtensions,
  typeLabels,
  type FileFilters,
  type FileKind,
  type visibleDiff,
} from "@/lib/diff-review";

const icons = {
  code: CodeXml,
  tests: FlaskConical,
  markdown: FileText,
  config: SlidersHorizontal,
  other: File,
};
export function KindIcon({ kind }: { kind: FileKind }) {
  const Icon = icons[kind];
  return <Icon className={`diff-kind ${kind}`} aria-hidden />;
}

export function FilterBar({
  files,
  filters,
  setFilters,
  stats,
  compact,
  updateCount,
}: {
  files: DiffFile[];
  filters: FileFilters;
  setFilters: (next: FileFilters) => void;
  stats: ReturnType<typeof visibleDiff>;
  compact: boolean;
  updateCount?: number;
}) {
  const [open, setOpen] = useState(false);
  const [entry, setEntry] = useState("");
  const [invalid, setInvalid] = useState(false);
  const [selected, setSelected] = useState("");
  const { group, rules, mode, suffixes } = filters;
  const { extensions, defaults } = useMemo(() => {
    const all = new Set<string>();
    const types = new Map<string, FileKind>();
    for (const file of files) {
      const ext = extension(file.path);
      if (!ext) continue;
      all.add(ext);
      const base = defaultKind(file.path);
      if (!file.binary && base !== "tests" && !types.has(ext)) types.set(ext, base);
    }
    return { extensions: [...all].sort(), defaults: types };
  }, [files]);
  const options = [...defaults.keys()].sort();
  const ext = defaults.has(selected)
    ? selected
    : (options.find((v) => rules[v]) ??
      options.find((v) => defaults.get(v) === "config") ??
      options[0]);
  const ruleList = Object.entries(rules);
  const change = (patch: Partial<FileFilters>) => setFilters({ ...filters, ...patch });
  const clear = () => {
    setFilters(defaultFilters);
    setEntry("");
    setInvalid(false);
  };
  function assign(name: string, kind?: FileKind) {
    const next = { ...rules };
    if (kind && defaults.get(name) !== kind) next[name] = kind;
    else delete next[name];
    change({ rules: next });
  }
  function toggle(value: string) {
    change({
      suffixes: suffixes.includes(value)
        ? suffixes.filter((s) => s !== value)
        : [...suffixes, value],
    });
  }
  function add() {
    const parsed = parseExtensions(entry);
    setInvalid(!parsed);
    if (!parsed) return false;
    change({ suffixes: [...new Set([...suffixes, ...parsed])] });
    setEntry("");
    return true;
  }
  const flags = (
    <div className="review-flags">
      <label>
        <input
          type="checkbox"
          checked={filters.unviewed}
          onChange={() => change({ unviewed: !filters.unviewed })}
        />
        Unviewed
      </label>
      {updateCount != null && (
        <label title="Updated since feedback">
          <input
            type="checkbox"
            checked={filters.updated}
            onChange={() => change({ updated: !filters.updated })}
            aria-label="Updated since feedback"
          />
          <span className="update-dot" />
          Updated <span>{updateCount}</span>
        </label>
      )}
    </div>
  );
  const badgeCount =
    Number(suffixes.length > 0) +
    ruleList.length +
    (compact ? Number(filters.unviewed) + Number(filters.updated) : 0);
  const customizeLabel = badgeCount
    ? `Customize ${badgeCount} active ${badgeCount === 1 ? "filter" : "filters"}`
    : "Customize filters";
  const joined = suffixes.join(", ");
  function ruleButton([suffix, kind]: [string, FileKind]) {
    const rule = `${suffix} → ${typeLabels[kind]}`;
    return (
      <button
        key={suffix}
        type="button"
        aria-label={`${rule} — Restore default type`}
        onClick={() => assign(suffix)}
      >
        {rule}
        <X />
      </button>
    );
  }
  return (
    <>
      <div className="diff-filter-row">
        <div className="diff-types" role="group" aria-label="File type">
          {groups.map((key) => (
            <button
              type="button"
              key={key}
              aria-pressed={key === group}
              aria-label={`${typeLabels[key]}, ${stats.counts[key]} ${stats.counts[key] === 1 ? "file" : "files"}`}
              onClick={() => change({ group: key })}
            >
              {key !== "all" && <KindIcon kind={key} />}
              {typeLabels[key]}{" "}
              <span>{stats.counts[key]}</span>
            </button>
          ))}
        </div>
        {!compact && flags}
        <Popover.Root
          open={open}
          onOpenChange={(v) => {
            setOpen(v);
            setInvalid(false);
          }}
        >
          <Popover.Trigger asChild>
            <button
              type="button"
              className="diff-customize"
              aria-label={customizeLabel}
              title="Customize filters"
            >
              <Funnel />
              <span>Customize</span>{" "}
              {badgeCount > 0 ? <b>{badgeCount}</b> : <ChevronDown />}
            </button>
          </Popover.Trigger>
          <Popover.Portal>
            <Popover.Content
              className="diff-custom-menu"
              align="end"
              sideOffset={6}
              collisionPadding={8}
              aria-label="Customize filters"
            >
              {compact && flags}
              <div className="ext-filter">
                <div className="flex items-center justify-between gap-2">
                  <strong>Extensions</strong>
                  <div className="diff-segment" role="group" aria-label="Extension filter mode">
                    {(["hide", "only"] as const).map((m) => (
                      <button
                        type="button"
                        key={m}
                        aria-pressed={mode === m}
                        onClick={() => change({ mode: m })}
                      >
                        {m === "hide" ? "Hide" : "Only"}
                      </button>
                    ))}
                  </div>
                </div>
                <div className="extension-options">
                  {[...new Set([...extensions, ...suffixes])].map((value) => {
                    const checked = suffixes.includes(value);
                    return (
                      <button
                        type="button"
                        key={value}
                        aria-pressed={checked}
                        title={value}
                        onClick={() => toggle(value)}
                      >
                        {checked && <Check />}
                        {value}
                      </button>
                    );
                  })}
                </div>
                <form
                  className="flex"
                  onSubmit={(e) => {
                    e.preventDefault();
                    add();
                  }}
                >
                  <input
                    className="diff-input min-w-0 flex-1 rounded-r-none"
                    placeholder=".test.ts, .spec.ts"
                    aria-label="Add extensions separated by commas"
                    autoCapitalize="off"
                    autoComplete="off"
                    spellCheck={false}
                    aria-invalid={invalid}
                    value={entry}
                    maxLength={256}
                    onChange={(e) => {
                      setEntry(e.target.value);
                      setInvalid(false);
                    }}
                  />
                  <Button
                    type="submit"
                    className="h-auto rounded-l-none"
                    variant="secondary"
                    size="sm"
                    disabled={!entry.trim()}
                  >
                    Add
                  </Button>
                </form>
                {invalid && (
                  <p role="alert" className="text-amber-200">
                    Enter extensions like .go or .test.ts without paths or wildcards.
                  </p>
                )}
              </div>
              {ext && (
                <div className="ext-rule">
                  <strong>File type for this task</strong>
                  <div className="grid grid-cols-[2fr_auto_3fr] items-center gap-2">
                    <select
                      className="diff-input min-w-0"
                      value={ext}
                      aria-label="Extension to classify"
                      onChange={(e) => setSelected(e.target.value)}
                    >
                      {options.map((s) => (
                        <option key={s}>{s}</option>
                      ))}
                    </select>
                    <ArrowRight className="size-4 text-muted-foreground" />
                    <select
                      className="diff-input min-w-0"
                      value={rules[ext] ?? defaults.get(ext)}
                      aria-label="File type for this extension"
                      onChange={(e) => assign(ext, e.target.value as FileKind)}
                    >
                      {(Object.keys(icons) as FileKind[]).map((kind) => (
                        <option value={kind} key={kind}>
                          {typeLabels[kind]}
                          {rules[ext] && defaults.get(ext) === kind ? " (default)" : ""}
                        </option>
                      ))}
                    </select>
                  </div>
                  {files.some(
                    (f) => extension(f.path) === ext && defaultKind(f.path) === "tests",
                  ) && <p className="text-muted-foreground">Recognized tests stay in Tests.</p>}
                  {ruleList.length > 0 && (
                    <div className="diff-filter-tags">{ruleList.map(ruleButton)}</div>
                  )}
                </div>
              )}
              <div className="filter-foot">
                <span className="mr-auto text-muted-foreground" role="status">
                  {stats.visible.length} of {files.length} files
                </span>
                <Button variant="ghost" size="sm" onClick={clear}>
                  Reset
                </Button>
                <Button
                  size="sm"
                  onClick={() => {
                    if (!entry.trim() || add()) setOpen(false);
                  }}
                >
                  Done
                </Button>
              </div>
            </Popover.Content>
          </Popover.Portal>
        </Popover.Root>
      </div>
      {(badgeCount > 0 || filters.path) && (
        <div className="diff-filter-tags active">
          {filters.path && (
            <button type="button" onClick={() => change({ path: "" })} title="Remove path filter">
              Path · {filters.path}
              <X />
            </button>
          )}
          {suffixes.length > 0 && (
            <button type="button" title={joined} onClick={() => change({ suffixes: [] })}>
              {mode === "hide" ? "Hide" : "Only"}{" "}
              {joined.length > 24
                ? `${suffixes.length} extension${suffixes.length === 1 ? "" : "s"}`
                : joined}
              <X />
            </button>
          )}
          {compact && filters.unviewed && (
            <button type="button" onClick={() => change({ unviewed: false })}>
              Unviewed
              <X />
            </button>
          )}
          {compact && filters.updated && (
            <button type="button" onClick={() => change({ updated: false })}>
              Updated
              <X />
            </button>
          )}
          {ruleList.length === 1 && ruleButton(ruleList[0])}
          {ruleList.length > 1 && (
            <button type="button" onClick={() => setOpen(true)}>
              {ruleList.length} file type rules
              <ChevronDown />
            </button>
          )}
          <button type="button" className="ml-auto" onClick={clear}>
            Reset
          </button>
        </div>
      )}
    </>
  );
}
