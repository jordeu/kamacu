import { useMemo, useRef, useState, type ComponentProps } from "react";
import { Copy, Pencil, Send, Trash2 } from "lucide-react";
import {
  useTaskDiffContent,
  type DiffFeedback,
  type DiffFile,
  type DiffNote,
  type DiffResponse,
} from "@/api/diffs";
import type { TermSession } from "@/api/sessions";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { rangeQuote } from "@/lib/diff-lines";
import { GitHubAction } from "./GitHubAction";
import {
  agentAvailable,
  currentNote,
  locationLabel,
  reviewMessage,
  type Draft,
} from "@/lib/diff-review";

export interface EditorState {
  draft: Draft;
  file: DiffFile;
  previous?: Draft;
}

// These dialogs can open from any line, so they don't have a single Radix
// trigger. Restore that exact control or the reader if a refresh removed it.
export function ReviewDialogContent(props: ComponentProps<typeof DialogContent>) {
  const [opener] = useState(() => document.activeElement);
  return (
    <DialogContent
      {...props}
      onCloseAutoFocus={(event) => {
        event.preventDefault();
        // A follow-up dialog (e.g. editing a note from the preview) owns focus.
        if (document.activeElement !== document.body) return;
        if (opener instanceof HTMLElement && opener.isConnected && opener.closest(".diff-review")) {
          opener.focus({ preventScroll: true });
        }
        if (document.activeElement === document.body) {
          document
            .querySelector<HTMLElement>(".diff-review .diff-scroll")
            ?.focus({ preventScroll: true });
        }
      }}
    />
  );
}

export function NoteEditor({
  taskId,
  diff,
  state,
  save,
  close,
}: {
  taskId: number;
  diff: DiffResponse;
  state: EditorState;
  save: (note: Draft) => void;
  close: () => void;
}) {
  const { draft, file, previous } = state;
  const [text, setText] = useState(draft.text);
  const [intent, setIntent] = useState(draft.intent);
  const [start, setStart] = useState(draft.start);
  const [end, setEnd] = useState(draft.end);
  const anchor = useMemo(() => ({ ...draft, start, end }), [draft, start, end]);
  const patchQuote = useMemo(
    () => (start === draft.start && end === draft.end ? draft.quote : rangeQuote(file, anchor)),
    [file, anchor, draft, start, end],
  );
  const full = useTaskDiffContent(taskId, file, draft, patchQuote === undefined);
  const quote = useMemo(
    () =>
      patchQuote === undefined && full.data ? rangeQuote(file, anchor, full.data) : patchQuote,
    [anchor, file, full.data, patchQuote],
  );
  const ready = !!text.trim() && typeof quote === "string";
  function submit() {
    if (ready) save({ ...anchor, text: text.trim(), intent, quote: quote! });
  }
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v) close();
      }}
    >
      <ReviewDialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>
            {previous ? "Reattach note" : draft.text ? "Edit review note" : "Add review note"}
          </DialogTitle>
          <DialogDescription className="break-all font-mono">
            {draft.path} · {draft.side === "file" ? "whole file" : draft.side + " side"}
          </DialogDescription>
        </DialogHeader>
        {previous && (
          <div className="text-xs text-amber-200">
            Previous location · {previous.path} · {locationLabel(previous)}
            {previous.quote && <pre className="diff-quote">{previous.quote}</pre>}
          </div>
        )}
        {draft.side !== "file" && (
          <div>
            <div className="flex flex-wrap items-center gap-2 text-sm">
              <label>
                From line{" "}
                <input
                  className="diff-input w-20"
                  type="number"
                  min={1}
                  value={start || ""}
                  onChange={(event) => {
                    const n = Number(event.target.value);
                    setStart(n);
                    if (n > end) setEnd(n);
                  }}
                />
              </label>
              <label>
                to line{" "}
                <input
                  className="diff-input w-20"
                  type="number"
                  min={start || 1}
                  value={end || ""}
                  onChange={(event) => setEnd(Number(event.target.value))}
                />
              </label>
              {typeof quote === "string" && (
                <GitHubAction diff={diff} file={file} side={draft.side} start={start} end={end} />
              )}
            </div>
            {quote === null ? (
              <p role="alert" className="mt-2 text-sm text-amber-200">
                Choose a valid range on this side of the file.
              </p>
            ) : quote === undefined ? (
              <p role="status" className="mt-2 text-sm text-amber-200">
                {full.error?.message ?? "Loading the selected lines…"}
              </p>
            ) : (
              <pre className="diff-quote">{quote || "(blank line)"}</pre>
            )}
          </div>
        )}
        <div className="flex gap-1" role="group" aria-label="Note type">
          {(["question", "change"] as const).map((type) => (
            <Button
              key={type}
              size="sm"
              variant={intent === type ? "secondary" : "ghost"}
              aria-pressed={intent === type}
              onClick={() => setIntent(type)}
            >
              {type === "question" ? "Ask a question" : "Request a change"}
            </Button>
          ))}
        </div>
        <Textarea
          autoFocus
          aria-label="Review note"
          rows={4}
          maxLength={8000}
          value={text}
          className="max-h-60 resize-y"
          placeholder={
            intent === "question"
              ? "What would you like the agent to explain?"
              : "What should the agent change or verify?"
          }
          onChange={(event) => setText(event.target.value)}
          onKeyDown={(event) => {
            if (
              (event.metaKey || event.ctrlKey) &&
              event.key === "Enter" &&
              !event.nativeEvent.isComposing
            ) {
              event.preventDefault();
              submit();
            }
          }}
        />
        <DialogFooter>
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
          <Button disabled={!ready} onClick={submit}>
            {previous ? "Reattach note" : draft.text ? "Save changes" : "Save draft"}
          </Button>
        </DialogFooter>
      </ReviewDialogContent>
    </Dialog>
  );
}

export function OriginalNote({ note }: { note: DiffNote }) {
  return (
    <div className="text-sm [overflow-wrap:anywhere]">
      <span className="text-xs text-blue-200">
        {note.intent === "question" ? "Question" : "Change requested"} · {locationLabel(note)}
      </span>
      {note.quote && <pre className="diff-quote">{note.quote}</pre>}
      <p className="mt-1 whitespace-pre-wrap">{note.text}</p>
    </div>
  );
}

export function PreviousFeedback({
  saved,
  removed,
  close,
}: {
  saved: DiffFeedback;
  removed: Set<string>;
  close: () => void;
}) {
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v) close();
      }}
    >
      <ReviewDialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>Last feedback</DialogTitle>
          <DialogDescription>
            Submitted {new Date(saved.sentAt).toLocaleString()} · {saved.base} ·{" "}
            {Object.keys(saved.files).length} files in the patch. Line numbers refer to the version
            reviewed.
          </DialogDescription>
        </DialogHeader>
        {!!removed.size && (
          <div className="rounded-md border p-3 text-sm">
            <h4 className="font-medium">No longer in the patch ({removed.size})</h4>
            <ul className="mt-1 break-all font-mono text-xs text-muted-foreground">
              {[...removed].map((path) => (
                <li key={path}>{path}</li>
              ))}
            </ul>
          </div>
        )}
        {saved.notes.map((note, i) => (
          <div key={i} className="min-w-0 border-t pt-3">
            <p className="mb-1 break-all font-mono text-xs">{note.path}</p>
            <OriginalNote note={note} />
          </div>
        ))}
      </ReviewDialogContent>
    </Dialog>
  );
}

function sessionName(session?: TermSession) {
  if (!session?.id) return "No agent connected";
  return [session.label, session.engine, session.id.slice(0, 8)].filter(Boolean).join(" · ");
}

function OutdatedNote({ note, diff }: { note: Draft; diff: DiffResponse }) {
  const file = diff.files.find((f) => f.path === note.path);
  const current = file && !file.binary && note.side !== "file" ? rangeQuote(file, note) : undefined;
  return (
    <div className="w-full text-amber-200">
      Outdated · The file changed, moved or left this comparison. Reattach or remove this note.
      {note.side !== "file" && (
        <div className="mt-2 text-muted-foreground">
          Original {locationLabel(note)}
          <pre className="diff-quote">{note.quote || "(blank line)"}</pre>
        </div>
      )}
      {typeof current === "string" && current !== note.quote && (
        <div className="mt-2 text-muted-foreground">
          At the same line numbers now
          <pre className="diff-quote">{current || "(blank line)"}</pre>
        </div>
      )}
    </div>
  );
}

export function ReviewPreview({
  session,
  target,
  diff,
  drafts,
  checking,
  checkError,
  retry,
  error,
  sending,
  edit,
  remove,
  reattach,
  close,
  send,
}: {
  session?: TermSession;
  target?: TermSession;
  diff: DiffResponse;
  drafts: Draft[];
  checking: boolean;
  checkError?: string;
  retry: () => void;
  error?: string;
  sending: boolean;
  edit: (draft: Draft) => void;
  remove: (draft: Draft) => void;
  reattach: (draft: Draft) => void;
  close: () => void;
  send: (message: string) => void;
}) {
  const [copied, setCopied] = useState("");
  const message = reviewMessage(drafts);
  const preview = useRef<HTMLPreElement>(null);
  const available = agentAvailable(session) && session?.id === target?.id;
  const outdated = drafts.some((n) => !currentNote(n, diff));
  async function copy() {
    try {
      await navigator.clipboard.writeText(message);
      setCopied("Copied");
    } catch {
      if (preview.current) window.getSelection()?.selectAllChildren(preview.current);
      setCopied("Select and copy the preview manually");
    }
  }
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v && !sending) close();
      }}
    >
      <ReviewDialogContent
        className="flex max-h-[90dvh] flex-col gap-3 overflow-hidden sm:max-w-2xl"
        showCloseButton={!sending}
      >
        <DialogHeader className="pr-6">
          <DialogTitle>
            Review feedback · {drafts.length} {drafts.length === 1 ? "note" : "notes"}
          </DialogTitle>
          <DialogDescription>
            One prompt for {sessionName(target)} · {diff.base}
          </DialogDescription>
        </DialogHeader>
        <div className="min-h-0 overflow-y-auto overscroll-contain pr-1">
          {drafts.map((n) => {
            const stale = !currentNote(n, diff);
            return (
              <div key={n.id} className="flex flex-wrap items-center gap-2 border-b py-2 text-xs">
                <div className="mr-auto min-w-0 flex-1 basis-44">
                  <p className="break-all font-mono">{n.path}</p>
                  <p className="text-muted-foreground">{locationLabel(n)}</p>
                </div>
                {stale ? (
                  <Button
                    disabled={sending}
                    variant="outline"
                    size="sm"
                    onClick={() => reattach(n)}
                  >
                    Reattach
                  </Button>
                ) : (
                  <Button disabled={sending} variant="ghost" size="sm" onClick={() => edit(n)}>
                    <Pencil />
                    Edit
                  </Button>
                )}
                <Button
                  disabled={sending}
                  variant="ghost"
                  size="sm"
                  onClick={() => {
                    setCopied("");
                    remove(n);
                  }}
                >
                  <Trash2 />
                  Remove
                </Button>
                {stale && <OutdatedNote note={n} diff={diff} />}
              </div>
            );
          })}
          <h4 className="mt-3 text-xs font-medium text-muted-foreground">Prompt preview</h4>
          <pre ref={preview} className="diff-quote select-text">
            {message}
          </pre>
        </div>
        <div className="space-y-1 text-xs text-muted-foreground" aria-live="polite">
          {error && (
            <p role="alert" className="text-amber-200">
              {error}
            </p>
          )}
          {checkError && (
            <div role="alert" className="text-amber-200">
              Couldn’t verify the latest patch. {checkError}
              <Button size="sm" variant="ghost" disabled={checking} onClick={retry}>
                Retry
              </Button>
            </div>
          )}
          {!available && (
            <p>
              {session?.id !== target?.id
                ? "Agent session changed. Reopen this preview to select the new session."
                : "The agent is busy, disconnected or stopped. Copy the prompt or wait for an idle session."}
            </p>
          )}
          {checking && <p>Checking the latest patch…</p>}
          {copied && <p>{copied}</p>}
        </div>
        <DialogFooter className="flex-row flex-wrap justify-end">
          <Button data-local-only="" size="sm" variant="outline" onClick={copy}>
            <Copy />
            Copy
          </Button>
          <Button
            size="sm"
            disabled={
              !available || outdated || checking || !!checkError || sending || !drafts.length
            }
            onClick={() => send(message)}
          >
            <Send />
            {sending ? "Sending…" : "Send to agent"}
          </Button>
        </DialogFooter>
      </ReviewDialogContent>
    </Dialog>
  );
}
