import { useRef, useState } from "react";
import { BookOpen, ChevronRight, MessageSquare, MessageSquarePlus } from "lucide-react";
import { type Comparison, type DiffNote, useToggleViewed } from "@/api/diffs";
import { lineAnchor, numberHunk } from "@/lib/diff-lines";
import { type FileKind, typeLabels } from "@/lib/diff-review";
import { Checkbox } from "@/components/ui/checkbox";
import { CommitStateMarkers } from "./CommitStateMarkers";
import { MarkdownDiffDialog } from "./MarkdownDiffDialog";
import { KindIcon } from "./diff/FilterBar";
import { FullFileDialog, type SourcePosition } from "./diff/FullFileDialog";
import { InlineDraft, ReviewBody, type ReaderProps } from "./diff/ReviewBody";
import { OriginalNote } from "./diff/ReviewDialogs";

interface Props {
  taskId: number;
  comparison: Comparison;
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

  function readFile() {
    // Use the first line currently below the sticky header. A collapsed
    // file opens at its first change, even if it is far down the file.
    const top = section.current?.querySelector("header")?.getBoundingClientRect().bottom ?? 0;
    const elements = section.current?.querySelectorAll<HTMLElement>(".diff-code-cell");
    if (elements)
      for (const el of Array.from(elements)) {
        if (el.getBoundingClientRect().bottom <= top) continue;
        const side = el.dataset.newLine ? "new" : "old";
        setFull({ side, line: Number(el.dataset.newLine ?? el.dataset.oldLine) });
        return;
      }
    const first =
      file.hunks[0] && numberHunk(file.hunks[0]).lines.find((line) => line.kind !== "context");
    setFull({
      side: file.status === "deleted" || first?.kind === "del" ? "old" : "new",
      line: first?.new ?? first?.old ?? 1,
    });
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
            aria-label="Review draft notes"
            className="file-action text-blue-300"
            onClick={showNotes}
          >
            <MessageSquare />
            {drafts.length}
          </button>
        )}
        {doc && <MarkdownDiffDialog taskId={taskId} file={file} comparison={comparison} />}
        {!file.binary && (
          <button
            type="button"
            className="file-action"
            title="Open full file at this line"
            aria-label={`Open full file ${filename}`}
            onClick={readFile}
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
          taskId={taskId}
          onClose={() => setFull(undefined)}
          annotate={annotate}
        />
      )}
    </section>
  );
}
