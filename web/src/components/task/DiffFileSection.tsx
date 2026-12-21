import { useRef, useState } from "react";
import { BookOpen, ChevronRight, ExternalLink, MessageSquare, MessageSquarePlus } from "lucide-react";
import { type DiffResponse, type DiffNote, useToggleViewed } from "@/api/diffs";
import { lineAnchor, numberHunk } from "@/lib/diff-lines";
import { type FileKind, typeLabels } from "@/lib/diff-review";
import { Checkbox } from "@/components/ui/checkbox";
import { CommitStateMarkers } from "./CommitStateMarkers";
import { MarkdownDiffDialog } from "./MarkdownDiffDialog";
import { KindIcon } from "./diff/FilterBar";
import { FullFileDialog, type SourcePosition } from "./diff/FullFileDialog";
import { GitHubAction } from "./diff/GitHubAction";
import { InlineDraft, ReviewBody, type ReaderProps } from "./diff/ReviewBody";
import type { IDEActions } from "./diff/useOpenIDE";
import { OriginalNote } from "./diff/ReviewDialogs";

interface Props {
  taskId: number;
  comparison: DiffResponse;
  ide: IDEActions;
  reader: ReaderProps;
  open: boolean;
  setOpen: (value: boolean) => void;
  kind: FileKind;
  updated: boolean;
  originalNotes: DiffNote[];
  showNotes: () => void;
}

export function DiffFileSection({
  taskId,
  comparison,
  ide,
  reader,
  open,
  setOpen,
  kind,
  updated,
  originalNotes,
  showNotes,
}: Props) {
  const { file, drafts, annotate } = reader;
  const toggle = useToggleViewed(taskId);
  const [full, setFull] = useState<SourcePosition>();
  const section = useRef<HTMLElement>(null);
  const filename = file.path.split("/").at(-1)!;
  const path = file.oldPath ? `${file.oldPath} → ${file.path}` : file.path;
  const doc = !file.binary && /\.(md|markdown|mdx)$/i.test(file.path);

  function readingPosition(newOnly = false): SourcePosition {
    // Use the first line currently below the sticky header. A collapsed
    // file opens at its first change, even if it is far down the file.
    const top = section.current?.querySelector("header")?.getBoundingClientRect().bottom ?? 0;
    const elements = section.current?.querySelectorAll<HTMLElement>(
      newOnly ? ".diff-code-cell[data-new-line]" : ".diff-code-cell",
    );
    if (elements)
      for (const el of Array.from(elements)) {
        if (el.getBoundingClientRect().bottom <= top) continue;
        const side = el.dataset.newLine ? "new" : "old";
        return { side, line: Number(el.dataset.newLine ?? el.dataset.oldLine) };
      }
    const hunk = file.hunks[0] && numberHunk(file.hunks[0]);
    const change = hunk?.lines.findIndex((line) => line.kind !== "context") ?? -1;
    const first = hunk?.lines[change];
    if (newOnly && hunk && first?.kind === "del") {
      // Only context precedes the first deletion. Its new-side position
      // is the replacement or, at EOF, the last surviving line.
      const line = Math.min(hunk.start.new + change, hunk.after.new - 1);
      return { side: "new", line: Math.max(1, line) };
    }
    return {
      side: file.status === "deleted" || first?.kind === "del" ? "old" : "new",
      line: first?.new ?? first?.old ?? 1,
    };
  }

  return (
    <section ref={section} data-diff-anchor={file.path} className="diff-section">
      <header data-diff-path={file.path} className="diff-file-head" data-viewed={file.viewed}>
        <button
          type="button"
          className="file-collapse"
          aria-expanded={file.binary ? undefined : open}
          title={path}
          disabled={file.binary}
          onClick={() => setOpen(!open)}
        >
          {!file.binary && <ChevronRight className={open ? "rotate-90" : ""} />}
          <CommitStateMarkers uncommitted={file.uncommitted} unpushed={file.unpushed} />
          <KindIcon kind={kind} />
          <span className="min-w-0 truncate font-mono">{path}</span>
          {(file.status === "new" || file.status === "deleted") && (
            <span className="text-xs text-muted-foreground">{file.status}</span>
          )}
        </button>
        {updated && (
          <span className="diff-updated" title="Updated since feedback">
            Updated
          </span>
        )}
        <span className="file-kind-name">{typeLabels[kind]}</span>
        {file.binary ? (
          <span className="text-xs text-muted-foreground">Binary file changed</span>
        ) : (
          <span className="diff-counts">
            <span>+{file.additions}</span>
            <span>−{file.deletions}</span>
          </span>
        )}
        {drafts.length > 0 && (
          <button
            type="button"
            title="Review draft notes"
            aria-label={`Review draft notes for ${filename} — ${drafts.length}`}
            className="file-action text-blue-300"
            onClick={showNotes}
          >
            <MessageSquare />
            {drafts.length}
          </button>
        )}
        {doc && <MarkdownDiffDialog taskId={taskId} file={file} comparison={comparison} />}
        {ide.openFile && !file.binary && file.status !== "deleted" && (
          <button
            type="button"
            className="file-action"
            data-local-only=""
            title="Open in IDE at this line"
            aria-label={`Open ${file.path} in IDE`}
            disabled={ide.disabled}
            onClick={() => ide.openFile?.(file.path, readingPosition(true).line)}
          >
            <ExternalLink />
          </button>
        )}
        <GitHubAction
          diff={comparison}
          file={file}
          readingLine={() => readingPosition(file.status !== "deleted").line}
        />
        {!file.binary && (
          <button
            type="button"
            className="file-action"
            title="Open full file at this line"
            aria-label={`Open full file ${filename}`}
            onClick={() => setFull(readingPosition())}
          >
            <BookOpen />
          </button>
        )}
        <button
          type="button"
          className="file-action"
          title="Add a file note"
          aria-label={`Add file note on ${filename}`}
          onClick={() => annotate(lineAnchor(file))}
        >
          <MessageSquarePlus />
        </button>
        <label className="file-viewed">
          <Checkbox
            checked={file.viewed}
            disabled={toggle.isPending}
            aria-label={`Mark ${filename} as ${file.viewed ? "not " : ""}viewed`}
            onCheckedChange={(value) => {
              const viewed = value === true;
              toggle.mutate({ path: file.path, hash: file.hash, viewed });
              setOpen(!viewed);
            }}
          />
          <span>Viewed</span>
        </label>
      </header>
      {toggle.isError && (
        <p role="alert" className="p-2 text-xs text-amber-200">
          Couldn’t update Viewed. {toggle.error.message}
        </p>
      )}
      {drafts
        .filter((n) => n.side === "file")
        .map((draft) => (
          <InlineDraft key={draft.id} draft={draft} edit={reader.edit} remove={reader.remove} />
        ))}
      {originalNotes.length > 0 && (
        <details className="diff-original" open={updated && (file.binary || open)}>
          <summary>
            Original {originalNotes.length === 1 ? "note" : "notes"} ·{" "}
            {updated ? "previous version" : "last feedback"}
          </summary>
          {originalNotes.map((note, i) => (
            <OriginalNote key={i} note={note} />
          ))}
        </details>
      )}
      {!file.binary && open && (
        <ReviewBody reader={reader} taskId={taskId} comparison={comparison} />
      )}
      {full && (
        <FullFileDialog
          initial={full}
          file={file}
          comparison={comparison}
          ide={ide}
          taskId={taskId}
          onClose={() => setFull(undefined)}
          annotate={annotate}
        />
      )}
    </section>
  );
}
