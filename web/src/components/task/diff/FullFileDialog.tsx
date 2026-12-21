import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { ArrowLeft, ChevronDown, ChevronUp, ExternalLink } from "lucide-react";
import { useTaskDiffContent, type DiffResponse, type DiffFile } from "@/api/diffs";
import { fileLines, lineAnchor, numberHunk, type Side } from "@/lib/diff-lines";
import type { Anchor } from "@/lib/diff-review";
import { Dialog, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { ReviewDialogContent } from "./ReviewDialogs";
import { Button } from "@/components/ui/button";
import type { IDEActions } from "./useOpenIDE";
import { CodeText } from "./CodeText";
import { GitHubAction } from "./GitHubAction";

export type SourcePosition = { side: Side; line: number };
const pageSize = 300;

// Keep the patch mounted behind the reader. A bounded window on either side
// of the target avoids creating tens of thousands of DOM rows for large files.
export function FullFileDialog({
  file,
  taskId,
  comparison,
  ide,
  initial,
  onClose,
  annotate,
}: {
  file: DiffFile;
  taskId: number;
  comparison: DiffResponse;
  ide: IDEActions;
  initial: SourcePosition;
  onClose: () => void;
  annotate: (anchor: Anchor) => void;
}) {
  const { data, error, isFetching, refetch } = useTaskDiffContent(taskId, file, comparison, true);
  const [position, setPosition] = useState(initial);
  const selected = useRef<HTMLButtonElement>(null);
  const { side } = position;
  const lines = useMemo(
    () => fileLines((side === "old" ? data?.oldText : data?.newText) ?? null),
    [side, data],
  );
  const changed = useMemo(() => {
    const nums = new Set<number>();
    for (const h of file.hunks)
      for (const l of numberHunk(h).lines)
        if (l.kind !== "context" && l[side] != null) nums.add(l[side]!);
    return nums;
  }, [file, side]);
  const current = Math.min(position.line, lines.length);
  const first = Math.max(0, current - 1 - pageSize),
    last = Math.min(lines.length, current + pageSize);
  useLayoutEffect(() => {
    if (!data) return;
    const frame = requestAnimationFrame(() =>
      selected.current?.scrollIntoView({ block: "center" }),
    );
    return () => cancelAnimationFrame(frame);
  }, [data, position]);
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v) onClose();
      }}
    >
      <ReviewDialogContent className="flex h-[88dvh] flex-col gap-0 overflow-hidden p-0 sm:max-w-5xl">
        <div className="flex flex-wrap items-center gap-2 border-b px-3 py-2 pr-12">
          <Button size="sm" variant="ghost" onClick={onClose}>
            <ArrowLeft />
            Back to diff
          </Button>
          <DialogTitle className="min-w-0 flex-1 truncate font-mono text-sm">
            {(side === "old" && file.oldPath) || file.path}
          </DialogTitle>
        </div>
        <DialogDescription className="sr-only">
          Full file. Select a line number to add a note.
        </DialogDescription>
        {data && (
          <div className="flex flex-wrap items-center gap-2 border-b px-3 py-1.5 text-xs">
            {(["old", "new"] as const).map((s) => (
              <Button
                key={s}
                size="sm"
                variant={side === s ? "secondary" : "ghost"}
                aria-pressed={side === s}
                disabled={(s === "old" ? data.oldText : data.newText) === null}
                onClick={() => setPosition({ ...position, side: s })}
              >
                {s === "old" ? "Old" : "New"}
              </Button>
            ))}
            {current > 0 && (
              <form
                className="flex items-center gap-1"
                onSubmit={(event) => {
                  event.preventDefault();
                  setPosition({
                    side,
                    line: Number(new FormData(event.currentTarget).get("line")),
                  });
                }}
              >
                <label>
                  Line{" "}
                  <input
                    key={current}
                    name="line"
                    aria-label="Go to line"
                    className="w-16 rounded border px-1.5 py-1"
                    type="number"
                    defaultValue={current}
                    min={1}
                    max={lines.length}
                    required
                  />
                </label>
                <span>of {lines.length}</span>
                <Button variant="outline" size="sm">
                  Go
                </Button>
              </form>
            )}
            <span className="text-muted-foreground">Select a number to add a note</span>
            {ide.openFile && side === "new" && current > 0 && (
              <Button
                size="sm"
                variant="ghost"
                data-local-only=""
                disabled={ide.disabled}
                onClick={() => ide.openFile?.(file.path, current)}
              >
                <ExternalLink /> Open line {current} in IDE
              </Button>
            )}
            <GitHubAction diff={comparison} file={file} side={side} start={current} />
          </div>
        )}
        {ide.notice}
        <div className="diff-full-source min-h-0 flex-1 overflow-auto">
          {error && (
            <div className="flex flex-wrap items-center gap-3 p-4 text-sm">
              <span role="alert">
                {error.status === 404
                  ? "File moved or left the patch. Refresh the diff."
                  : error.message}
              </span>
              <Button size="sm" variant="outline" onClick={() => refetch()}>
                Retry
              </Button>
            </div>
          )}
          {isFetching && (
            <p role="status" className="p-3 text-sm">
              Loading file…
            </p>
          )}
          {data && !lines.length && <p className="p-3 text-sm text-muted-foreground">Empty file</p>}
          {first > 0 && (
            <Button
              variant="ghost"
              className="w-full"
              onClick={() => setPosition({ side, line: first })}
            >
              <ChevronUp />
              Earlier lines
            </Button>
          )}
          {lines.slice(first, last).map((text, index) => {
            const n = first + index + 1;
            return (
              <div
                key={n}
                className={`full-source-row ${changed.has(n) ? side : ""} ${n === current ? "target" : ""}`}
              >
                <button
                  type="button"
                  ref={n === current ? selected : null}
                  aria-label={`Note on ${side} line ${n}`}
                  onClick={() => {
                    onClose();
                    annotate(lineAnchor(file, { kind: "context", text, [side]: n }, side));
                  }}
                >
                  {n}
                </button>
                <code>
                  <CodeText path={file.path} text={text} />
                </code>
              </div>
            );
          })}
          {last < lines.length && (
            <Button
              variant="ghost"
              className="w-full"
              onClick={() => setPosition({ side, line: last + 1 })}
            >
              Later lines
              <ChevronDown />
            </Button>
          )}
        </div>
      </ReviewDialogContent>
    </Dialog>
  );
}
