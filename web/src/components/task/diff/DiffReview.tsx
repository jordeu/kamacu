import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  ArrowDown,
  ArrowUp,
  ChevronDown,
  Columns2,
  ExternalLink,
  History,
  Maximize,
  MessageSquare,
  Minimize,
  PanelLeft,
  PanelTop,
  RefreshCw,
  Search,
  WrapText,
  X,
} from "lucide-react";
import { Popover } from "radix-ui";
import type { DiffFile, DiffResponse } from "@/api/diffs";
import type { TermSession } from "@/api/sessions";
import { AudioButton } from "@/audio/AudioSharing";
import { useFullscreenPane } from "@/components/terminal/fullscreenViewport";
import { Button } from "@/components/ui/button";
import { useScrollSpy } from "@/hooks/use-scroll-spy";
import { findMatches } from "@/lib/diff-lines";
import {
  changesSinceFeedback,
  currentNote,
  defaultFilters,
  nextUnviewed,
  notesForFile,
  visibleDiff,
  type Draft,
} from "@/lib/diff-review";
import { DiffFileSection } from "../DiffFileSection";
import { FileTree } from "../FileTree";
import { FilterBar } from "./FilterBar";
import { GitHubAction } from "./GitHubAction";
import { NoteEditor, PreviousFeedback, ReviewPreview } from "./ReviewDialogs";
import { useOpenIDE } from "./useOpenIDE";
import { useReviewNotes } from "./use-review-notes";
import "./review.css";

interface Props {
  taskId: number;
  diff: DiffResponse;
  active: boolean;
  session?: TermSession;
  error?: string;
  refreshing: boolean;
  refresh: () => void;
}

const fileKey = (file: DiffFile) => file.path + ":" + file.reviewHash;
export default function DiffReview({
  taskId,
  diff,
  active,
  session,
  error,
  refreshing,
  refresh,
}: Props) {
  const { paneRef: panel, fullscreen, setFullscreen } = useFullscreenPane(active);
  const fullscreenLabel = fullscreen ? "Exit full screen" : "Full screen diff";
  const scroll = useRef<HTMLDivElement>(null);
  const searchInput = useRef<HTMLInputElement>(null);
  const [width, setWidth] = useState(0);
  const [tree, setTree] = useState(true);
  const [picker, setPicker] = useState(false);
  const [layout, setLayout] = useState<"unified" | "split">("unified");
  const [wrap, setWrap] = useState(true);
  const [filters, setFilters] = useState(defaultFilters);
  const [openFiles, setOpenFiles] = useState<Record<string, boolean>>({});
  const [find, setFind] = useState(false);
  const [query, setQuery] = useState("");
  const [result, setResult] = useState(0);
  const [jump, setJump] = useState<{ path: string }>();
  const lastJump = useRef<typeof jump>(undefined);
  const [history, setHistory] = useState(false);
  const ide = useOpenIDE(taskId, diff.worktreePath);
  const notes = useReviewNotes(taskId, diff, session, refresh);
  const { feedback, updated, removed, baseChanged } = useMemo(
    () => changesSinceFeedback(diff),
    [diff],
  );
  // A filter tied to a previous base must not hide a new comparison.
  if (!feedback && filters.updated) setFilters({ ...filters, updated: false });
  const stats = useMemo(
    () => visibleDiff(diff.files, filters, updated),
    [diff.files, filters, updated],
  );
  const files = stats.visible;
  const mobile = width < 720;
  const showTree = tree && !mobile;
  const canSplit = width - (showTree ? 260 : 0) >= 710;
  const split = canSplit && layout === "split";
  // Re-anchor to the current file when fullscreen or a responsive layout
  // change rewraps lines in earlier files.
  const key = [diff.mergeBase, fullscreen, showTree, split, ...files.map(fileKey)].join("\n");
  const current = useScrollSpy(scroll, key, active);
  const next = nextUnviewed(files, current);
  const matches = useMemo(() => findMatches(files, query), [files, query]);
  const index = result < matches.length ? result : 0;
  const hit = matches[index];
  const stale = notes.drafts.filter((note) => !currentNote(note, diff)).length;
  const filtered = files.length !== diff.files.length;
  const showStatus = !!(feedback || baseChanged || stale);
  const annotated = new Set(notes.drafts.map((n) => n.path));

  useLayoutEffect(() => {
    const el = panel.current;
    if (!el || !active) return;
    const observer = new ResizeObserver(([entry]) => {
      if (entry.contentRect.width) setWidth(entry.contentRect.width);
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [active, panel]);

  useEffect(() => {
    if (!fullscreen) return;
    // Clicking empty toolbar space can focus the enclosing tab panel. Listen
    // after the search field and any open Radix layer have handled Escape.
    function onKeyDown(event: KeyboardEvent) {
      if (event.key === "Escape" && !event.defaultPrevented && !event.isComposing) {
        setFullscreen(false);
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [fullscreen, setFullscreen]);

  useLayoutEffect(() => {
    if (!active || !jump || lastJump.current === jump) return;
    lastJump.current = jump;
    const root = scroll.current;
    const section = root?.querySelector<HTMLElement>(
      `[data-diff-anchor="${CSS.escape(jump.path)}"]`,
    );
    if (root && section) {
      root.scrollTop = section.offsetTop;
      root.focus({ preventScroll: true });
    }
  }, [jump, active]);

  useLayoutEffect(() => {
    if (!active || !hit) return;
    const target = scroll.current?.querySelector<HTMLElement>("[data-current-match]");
    target?.scrollIntoView({ block: "center", inline: "nearest" });
  }, [hit, active, split, fullscreen]);

  function openFile(file: DiffFile, value: boolean) {
    setOpenFiles((old) => ({ ...old, [fileKey(file)]: value }));
  }
  function navigate(path: string, expand = false) {
    const file = diff.files.find((f) => f.path === path);
    if (file && expand) openFile(file, true);
    setPicker(false);
    setJump({ path });
  }
  function showAll() {
    setFilters({ ...defaultFilters, rules: filters.rules });
  }
  function reattach(draft: Draft) {
    notes.reattach(draft);
    const file = diff.files.find((f) => f.path === draft.path || f.oldPath === draft.path);
    showAll();
    closeFind();
    if (file) navigate(file.path, true);
  }
  function changeMatch(delta: number) {
    if (matches.length) setResult((index + delta + matches.length) % matches.length);
  }
  function closeFind() {
    setFind(false);
    setQuery("");
    setResult(0);
    scroll.current?.focus({ preventScroll: true });
  }

  const filePicker = (
    <div className="diff-tree-panel">
      <div className="tree-search">
        <input
          type="search"
          value={filters.path}
          className="diff-input min-w-0 flex-1"
          aria-label="Filter paths"
          placeholder="Filter paths…"
          onChange={(e) => setFilters({ ...filters, path: e.target.value })}
          onKeyDown={(e) => {
            if (e.key === "Escape" && e.currentTarget.value) e.stopPropagation();
          }}
        />
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <FileTree
          files={files}
          activePath={current ?? files[0]?.path ?? null}
          onSelect={navigate}
          kinds={stats.kinds}
          annotated={annotated}
          updated={updated}
        />
        {!files.length && <p className="p-3 text-xs text-muted-foreground">No matching files</p>}
      </div>
      {files.length > 1 && (
        <button
          type="button"
          className="tree-next"
          onClick={() => {
            const i = files.findIndex((f) => f.path === current);
            navigate(files[(i + 1) % files.length].path);
          }}
        >
          Next file <ArrowDown />
        </button>
      )}
    </div>
  );

  return (
    <div
      ref={panel}
      className="diff-review"
      role={fullscreen ? "dialog" : undefined}
      aria-modal={fullscreen || undefined}
      aria-label={fullscreen ? "Diff" : undefined}
      data-state={fullscreen ? "open" : undefined}
      onKeyDown={(event) => {
        if (
          (event.ctrlKey || event.metaKey) &&
          event.key === "f" &&
          panel.current?.contains(event.target as Node)
        ) {
          event.preventDefault();
          setFind(true);
          searchInput.current?.select();
        }
      }}
    >
      <div className="diff-tools">
        <FilterBar
          files={diff.files}
          filters={filters}
          setFilters={setFilters}
          stats={stats}
          compact={width < 865}
          updateCount={feedback ? updated.size : undefined}
        />
        <div className="review-toolbar">
          {mobile ? (
            <Popover.Root open={active && picker} onOpenChange={setPicker}>
              <Popover.Trigger asChild>
                <button type="button" title="Browse files" aria-label="Browse files">
                  <PanelLeft />
                  <ChevronDown className="picker-caret" />
                </button>
              </Popover.Trigger>
              <Popover.Portal>
                <Popover.Content
                  aria-label="Changed files"
                  sideOffset={4}
                  align="start"
                  collisionPadding={8}
                  className="mobile-file-picker"
                >
                  {filePicker}
                </Popover.Content>
              </Popover.Portal>
            </Popover.Root>
          ) : (
            <button
              type="button"
              aria-label={tree ? "Hide file tree" : "Show file tree"}
              title={tree ? "Hide file tree" : "Show file tree"}
              aria-pressed={tree}
              onClick={() => setTree(!tree)}
            >
              <PanelLeft />
            </button>
          )}
          <div
            className="review-totals"
            role="status"
            title={`${stats.uncommitted} uncommitted · ${stats.unpushed} unpushed vs ${diff.base}`}
          >
            {filtered && !showStatus ? (
              <button
                type="button"
                className="clear-file-filters"
                title="Show all files"
                aria-label="Show all files"
                onClick={showAll}
              >
                {files.length} of {diff.files.length} files <X />
              </button>
            ) : (
              <strong>
                {filtered
                  ? `${files.length} of ${diff.files.length} files`
                  : `${files.length} ${files.length === 1 ? "file" : "files"}`}
              </strong>
            )}
            <span className="diff-counts">
              <span>+{stats.additions}</span>
              <span>−{stats.deletions}</span>
            </span>
            {stats.uncommitted > 0 && (
              <span className="review-git text-amber-300">{stats.uncommitted} uncommitted</span>
            )}
            {stats.unpushed > 0 && <span className="review-git">{stats.unpushed} unpushed</span>}
            <span className="review-base truncate">
              vs <span className="font-mono">{diff.base}</span>
            </span>
          </div>
          <button
            type="button"
            disabled={!next}
            title="Next unviewed file"
            aria-label="Next unviewed file"
            onClick={() => {
              if (next) navigate(next.path, true);
            }}
          >
            <span className="view-progress">
              {stats.viewed}/{diff.files.length} viewed
            </span>
            <ArrowDown />
          </button>
          <button
            type="button"
            title="Find in patch"
            aria-label="Find in patch"
            aria-pressed={find}
            onClick={() => {
              if (find) closeFind();
              else setFind(true);
            }}
          >
            <Search />
          </button>
          {width >= 620 && !split && (
            <button
              type="button"
              title="Wrap lines"
              aria-label="Wrap lines"
              aria-pressed={wrap}
              onClick={() => setWrap(!wrap)}
            >
              <WrapText />
            </button>
          )}
          {canSplit && (
            <div className="diff-segment" role="group" aria-label="Diff layout">
              <button
                type="button"
                aria-label="Unified view"
                title="Unified view"
                aria-pressed={!split}
                onClick={() => setLayout("unified")}
              >
                <PanelTop />
                <span>Unified</span>
              </button>
              <button
                type="button"
                aria-label="Split view"
                title="Split view"
                aria-pressed={split}
                onClick={() => setLayout("split")}
              >
                <Columns2 />
                <span>Split</span>
              </button>
            </div>
          )}
          {notes.drafts.length > 0 && (
            <button
              type="button"
              className={stale ? "draft-btn stale" : "draft-btn"}
              aria-label={`Review ${notes.drafts.length} draft ${notes.drafts.length === 1 ? "note" : "notes"}`}
              title="Preview feedback"
              onClick={notes.showPreview}
            >
              <MessageSquare />
              {notes.drafts.length}
              <span>draft{notes.drafts.length === 1 ? "" : "s"}</span>
            </button>
          )}
          <button
            type="button"
            className="open-ide"
            title="Open worktree in IDE"
            aria-label="Open in IDE"
            data-local-only=""
            disabled={ide.disabled}
            onClick={ide.openRoot}
          >
            <ExternalLink />
            <span>Open in IDE</span>
          </button>
          <GitHubAction diff={diff} />
          <button
            type="button"
            title="Refresh diff"
            aria-label="Refresh diff"
            disabled={refreshing}
            onClick={refresh}
          >
            <RefreshCw className={refreshing ? "animate-spin motion-reduce:animate-none" : ""} />
          </button>
          {fullscreen && <AudioButton compact />}
          <button
            type="button"
            title={fullscreenLabel}
            aria-label={fullscreenLabel}
            onClick={(event) => {
              event.currentTarget.focus();
              setFullscreen((expanded) => !expanded);
            }}
          >
            {fullscreen ? <Minimize /> : <Maximize />}
          </button>
        </div>
        {ide.notice}
        {showStatus && (
          <div className="review-status">
            {feedback && (
              <button
                type="button"
                title="View original notes and paths that left the patch"
                onClick={() => setHistory(true)}
              >
                <History />
                Last feedback · {updated.size} updated
                {removed.size > 0 ? ` · ${removed.size} left the patch` : ""}
              </button>
            )}
            {baseChanged && <span>Base changed. The previous comparison has been reset.</span>}
            {stats.hiddenUpdates > 0 && (
              <span className="text-amber-200">
                {stats.hiddenUpdates} updated {stats.hiddenUpdates === 1 ? "file" : "files"} hidden
              </span>
            )}
            {stale > 0 && (
              <button type="button" className="text-amber-200" onClick={notes.showPreview}>
                {stale} outdated {stale === 1 ? "note" : "notes"}
              </button>
            )}
            {filtered && (
              <button type="button" className="ml-auto" onClick={showAll}>
                Show all files
              </button>
            )}
          </div>
        )}
        {find && (
          <div className="review-find">
            <input
              ref={searchInput}
              className="diff-input min-w-0 flex-1"
              autoFocus
              aria-label="Find in patch"
              placeholder="Find in patch…"
              value={query}
              onChange={(e) => {
                setQuery(e.target.value);
                setResult(0);
              }}
              onKeyDown={(e) => {
                if (e.key === "Enter") changeMatch(e.shiftKey ? -1 : 1);
                if (e.key === "Escape") {
                  e.stopPropagation();
                  closeFind();
                }
              }}
            />
            {query && (
              <span role="status">
                {matches.length ? `${index + 1} of ${matches.length}` : "No matches"}
              </span>
            )}
            <button
              type="button"
              aria-label="Previous match"
              disabled={!matches.length}
              onClick={() => changeMatch(-1)}
            >
              <ArrowUp />
            </button>
            <button
              type="button"
              aria-label="Next match"
              disabled={!matches.length}
              onClick={() => changeMatch(1)}
            >
              <ArrowDown />
            </button>
            <button type="button" aria-label="Close search" onClick={closeFind}>
              <X />
            </button>
          </div>
        )}
        {notes.reattaching && (
          <div className="review-status" role="status">
            <span>
              Reattach · Choose a new line or file for “{notes.reattaching.text.slice(0, 100)}”
            </span>
            <button type="button" onClick={() => notes.reattach()}>
              Cancel
            </button>
          </div>
        )}
        {notes.notice && (
          <div className="review-status" role="status">
            {notes.notice}
            <button type="button" aria-label="Dismiss" onClick={notes.dismiss}>
              <X />
            </button>
          </div>
        )}
        {error && (
          <div role="alert" className="review-status text-amber-200">
            Couldn’t refresh. Showing the previous diff. {error}
          </div>
        )}
      </div>
      <div className="flex min-h-0 flex-1">
        {showTree && filePicker}
        <div
          ref={scroll}
          role="region"
          aria-label="File changes"
          tabIndex={0}
          className={`diff-scroll ${wrap || split || width < 620 ? "wrap" : ""}`}
          onFocus={({ target, currentTarget }) => {
            // Native focus scrolling can stop behind a sticky header. Its
            // height varies with the file path and how the actions wrap.
            if (!target.matches(".diff-gutter button:focus-visible")) return;
            const header = target.closest(".diff-section")?.querySelector(".diff-file-head");
            if (!header) return;
            const overlap =
              header.getBoundingClientRect().bottom - target.getBoundingClientRect().top;
            if (overlap > 0) currentTarget.scrollTop -= Math.ceil(overlap);
          }}
        >
          {!files.length && (
            <div className="flex h-full flex-col items-center justify-center gap-3 p-4 text-center text-sm text-muted-foreground">
              {diff.files.length ? (
                <>
                  <p>No files match these filters.</p>
                  <Button size="sm" variant="outline" onClick={showAll}>
                    Show all {diff.files.length} files
                  </Button>
                </>
              ) : (
                <p>
                  No changes yet. The worktree matches <code>{diff.base}</code>.
                </p>
              )}
            </div>
          )}
          {files.map((file) => {
            const selected = hit?.path === file.path;
            const normal = !file.viewed && (file.additions ?? 0) + (file.deletions ?? 0) <= 400;
            const open = selected || (openFiles[fileKey(file)] ?? normal);
            return (
              <DiffFileSection
                key={diff.mergeBase + ":" + fileKey(file)}
                taskId={taskId}
                comparison={diff}
                ide={ide}
                open={open}
                setOpen={(v) => {
                  if (!v && selected) closeFind();
                  openFile(file, v);
                }}
                kind={stats.kinds.get(file.path)!}
                updated={updated.has(file.path)}
                originalNotes={feedback ? notesForFile(feedback.notes, file.path) : []}
                showNotes={notes.showPreview}
                reader={{
                  file,
                  drafts: notes.drafts.filter((n) => n.path === file.path && currentNote(n, diff)),
                  split,
                  search: query,
                  match: selected ? hit : undefined,
                  annotate: notes.annotate,
                  edit: notes.edit,
                  remove: notes.remove,
                }}
              />
            );
          })}
        </div>
      </div>
      {active && notes.editor && (
        <NoteEditor
          taskId={taskId}
          diff={diff}
          state={notes.editor}
          save={notes.save}
          close={notes.closeEditor}
        />
      )}
      {active && notes.preview && !notes.editor && (
        <ReviewPreview
          target={notes.preview.target}
          session={session}
          diff={diff}
          drafts={notes.drafts}
          checking={refreshing}
          checkError={error}
          retry={refresh}
          error={notes.failure}
          sending={notes.sending}
          edit={notes.edit}
          remove={notes.remove}
          reattach={reattach}
          close={notes.closePreview}
          send={notes.send}
        />
      )}
      {active && history && feedback && (
        <PreviousFeedback saved={feedback} removed={removed} close={() => setHistory(false)} />
      )}
    </div>
  );
}
