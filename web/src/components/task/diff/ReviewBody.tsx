import { memo, useMemo, useState, type CSSProperties } from "react";
import {
  ArrowDownToLine,
  ArrowUpToLine,
  ChevronsDownUp,
  MessageSquarePlus,
  Pencil,
  Trash2,
} from "lucide-react";
import { useTaskDiffContent, type Comparison, type DiffFile } from "@/api/diffs";
import {
  fileLines,
  gapLines,
  lineAnchor,
  numberHunk,
  reviewRows,
  type SearchMatch,
  type Side,
  type SourceLine,
} from "@/lib/diff-lines";
import { locationLabel, type Anchor, type Draft } from "@/lib/diff-review";
import { CodeText } from "./CodeText";

export interface ReaderActions {
  annotate: (anchor: Anchor) => void;
  edit: (draft: Draft) => void;
  remove: (draft: Draft) => void;
}

export interface ReaderProps extends ReaderActions {
  file: DiffFile;
  drafts: Draft[];
  search: string;
  match?: SearchMatch;
  split: boolean;
}

export function InlineDraft({
  draft,
  edit,
  remove,
}: Pick<ReaderActions, "edit" | "remove"> & { draft: Draft }) {
  return (
    <div className="diff-inline-note">
      <div className="flex items-center gap-2 text-xs text-blue-200">
        <span className="mr-auto">
          Draft · {draft.intent === "question" ? "Question" : "Change"} · {locationLabel(draft)}
        </span>
        <button title="Edit draft" aria-label="Edit draft" onClick={() => edit(draft)}>
          <Pencil />
        </button>
        <button title="Remove draft" aria-label="Remove draft" onClick={() => remove(draft)}>
          <Trash2 />
        </button>
      </div>
      <p className="whitespace-pre-wrap [overflow-wrap:anywhere]">{draft.text}</p>
    </div>
  );
}

const CodeCell = memo(function CodeCell({
  line,
  side,
  file,
  annotate,
  match,
  search,
}: {
  line?: SourceLine;
  side?: Side;
} & Pick<ReaderProps, "file" | "annotate" | "match" | "search">) {
  if (!line) return <div className="diff-blank" aria-hidden />;
  const preferred = side ?? (line.new === undefined ? "old" : "new");
  const add = (which: Side) => annotate(lineAnchor(file, line, which));
  function number(which: Side) {
    const n = line![which];
    if (n === undefined) return <span aria-hidden />;
    return (
      <button
        type="button"
        className="diff-number"
        title={`Add note on ${which} line ${n}`}
        aria-label={`Note on ${which} line ${n} of ${file.path}`}
        onClick={() => add(which)}
      >
        {n}
      </button>
    );
  }
  const current =
    match && (!side || match.side === side) && line[match.side] === match.line
      ? match.column
      : undefined;
  return (
    <div
      className={`diff-code-cell ${line.kind}`}
      data-old-line={line.old}
      data-new-line={line.new}
    >
      <div className="diff-gutter">
        <button
          type="button"
          className="line-note"
          title="Add a review note"
          aria-label={`Add note on ${preferred} line ${line[preferred]} of ${file.path}`}
          onClick={() => add(preferred)}
        >
          <MessageSquarePlus />
        </button>
        {side ? (
          number(side)
        ) : (
          <>
            {number("old")}
            {number("new")}
          </>
        )}
        <span className="diff-sign" aria-hidden>
          {line.kind === "del" ? "−" : line.kind === "add" ? "+" : ""}
        </span>
      </div>
      <code>
        <CodeText
          path={file.path}
          text={line.text}
          changes={line.changes}
          search={search}
          current={current}
        />
      </code>
    </div>
  );
});

// A search can jump straight to the end of a large generated file. Mount a
// bounded group of rows around the hit and let the reader extend either end.
const rowBatch = 400;
function Lines({ lines, reader }: { lines: SourceLine[]; reader: ReaderProps }) {
  const { split, drafts, match, file, annotate, search } = reader;
  const rows = useMemo(() => reviewRows(lines, split), [lines, split]);
  const [range, setRange] = useState({ start: 0, end: rowBatch });
  const index = useMemo(
    () =>
      match && rows.length > rowBatch
        ? rows.findIndex(
            ([left, right]) =>
              (split && match.side === "new" ? right : left)?.[match.side] === match.line,
          )
        : -1,
    [rows, match, split],
  );
  let start = Math.min(range.start, Math.max(0, rows.length - rowBatch));
  let end = Math.min(range.end, rows.length);
  if (index >= 0 && (index < start || index >= end)) {
    start = Math.max(0, Math.min(rows.length - rowBatch, index - rowBatch / 2));
    end = start + rowBatch;
  }
  const cell = { file, annotate, search, match };
  return (
    <>
      {start > 0 && (
        <div className="diff-gap">
          <button
            type="button"
            onClick={() => setRange({ start: Math.max(0, start - rowBatch), end })}
          >
            <ArrowUpToLine />
            Show earlier rows ({start} hidden)
          </button>
        </div>
      )}
      {rows.slice(start, end).map(([first, second], i) => {
        const notes = drafts.filter(
          (n) =>
            n.side !== "file" && (split && n.side === "new" ? second : first)?.[n.side] === n.start,
        );
        return (
          <div key={start + i}>
            <div className="diff-code-row">
              <CodeCell line={first} side={split ? "old" : undefined} {...cell} />
              {split && <CodeCell line={second} side="new" {...cell} />}
            </div>
            {notes.map((n) => (
              <InlineDraft key={n.id} draft={n} edit={reader.edit} remove={reader.remove} />
            ))}
          </div>
        );
      })}
      {end < rows.length && (
        <div className="diff-gap">
          <button
            type="button"
            onClick={() => setRange({ start, end: Math.min(rows.length, end + rowBatch) })}
          >
            <ArrowDownToLine />
            Show more rows ({rows.length - end} hidden)
          </button>
        </div>
      )}
    </>
  );
}

const step = 20;
export function ReviewBody({
  reader,
  taskId,
  comparison,
}: {
  reader: ReaderProps;
  taskId: number;
  comparison: Comparison;
}) {
  const { file } = reader;
  const hunks = useMemo(() => file.hunks.map(numberHunk), [file.hunks]);
  const [reveals, setReveals] = useState<Record<number, { head: number; tail: number }>>({});
  const content = useTaskDiffContent(taskId, file, comparison, Object.keys(reveals).length > 0);
  const texts = useMemo(
    () =>
      content.data && {
        old: fileLines(content.data.oldText),
        new: fileLines(content.data.newText),
      },
    [content.data],
  );
  function gap(i: number) {
    const first = i === 0,
      last = i === hunks.length;
    const from = hunks[i - 1]?.after ?? { old: 1, new: 1 };
    const to =
      hunks[i]?.start ?? (texts ? { old: texts.old.length + 1, new: texts.new.length + 1 } : null);
    if (last && (file.status === "new" || file.status === "deleted")) return null;
    const open = reveals[i];
    const visible =
      texts && to && open ? gapLines(from, to, texts.new, open.head, open.tail) : undefined;
    const count =
      visible?.remaining ?? (to ? Math.min(to.old - from.old, to.new - from.new) : null);
    if (!open && count !== null && count <= 0) return null;
    const busy = open && content.isFetching;
    function reveal(edge: "head" | "tail") {
      const next = { head: open?.head ?? 0, tail: open?.tail ?? 0 };
      next[edge] += step;
      setReveals({ ...reveals, [i]: next });
    }
    const size = count === null ? "" : Math.min(step, count) + " ";
    return (
      <>
        {visible && (
          <Lines lines={visible.head} reader={{ ...reader, search: "", match: undefined }} />
        )}
        <div className="diff-gap">
          {open && content.isError ? (
            <>
              <span role="alert">
                {content.error.status === 413
                  ? "File too large for extra context."
                  : content.error.status === 404
                    ? "File moved or left the patch. Refresh the diff."
                    : content.error.message}
              </span>
              <button onClick={() => content.refetch()}>Retry</button>
            </>
          ) : busy ? (
            <span role="status">Loading context…</span>
          ) : (
            <>
              {count !== 0 && !first && (
                <button onClick={() => reveal("head")}>
                  <ArrowDownToLine />
                  Show {size}
                  {count === 1 ? "line" : "lines"} below
                </button>
              )}
              {count !== 0 && !last && (
                <button onClick={() => reveal("tail")}>
                  <ArrowUpToLine />
                  Show {size}earlier {count === 1 ? "line" : "lines"}
                </button>
              )}
              {last && open && count === 0 && !visible?.head.length && <span>End of file</span>}
            </>
          )}
          {open && (
            <button
              onClick={() => {
                const next = { ...reveals };
                delete next[i];
                setReveals(next);
              }}
            >
              <ChevronsDownUp />
              Hide context
            </button>
          )}
          {!last && <span className="hunk-range">{hunks[i].header}</span>}
        </div>
        {visible && (
          <Lines lines={visible.tail} reader={{ ...reader, search: "", match: undefined }} />
        )}
      </>
    );
  }
  if (!hunks.length)
    return <p className="p-3 text-xs text-muted-foreground">No textual changes.</p>;
  const end = hunks[hunks.length - 1].after;
  const digits = String(
    Math.max(end.old - 1, end.new - 1, texts?.old.length ?? 0, texts?.new.length ?? 0),
  ).length;
  return (
    <div
      className={reader.split ? "diff-source split" : "diff-source"}
      style={{ "--line-width": `${digits + 0.7}ch` } as CSSProperties}
    >
      {hunks.map((h, i) => (
        <div key={i}>
          {gap(i)}
          <Lines lines={h.lines} reader={reader} />
        </div>
      ))}
      {gap(hunks.length)}
    </div>
  );
}
