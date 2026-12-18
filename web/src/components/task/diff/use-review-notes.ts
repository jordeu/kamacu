import { useCallback, useRef, useState } from "react";
import { useSendDiffFeedback, type DiffResponse } from "@/api/diffs";
import { ApiError } from "@/api/client";
import type { TermSession } from "@/api/sessions";
import { agentAvailable, currentNote, type Anchor, type Draft } from "@/lib/diff-review";
import type { EditorState } from "./ReviewDialogs";

export function useReviewNotes(
  taskId: number,
  diff: DiffResponse,
  session: TermSession | undefined,
  refresh: () => void,
) {
  const [drafts, setDrafts] = useState<Draft[]>([]);
  const [editor, setEditor] = useState<EditorState>();
  const [reattaching, setReattaching] = useState<Draft>();
  const [preview, setPreview] = useState<{ target?: TermSession }>();
  const [notice, setNotice] = useState("");
  const [failure, setFailure] = useState("");
  const mutation = useSendDiffFeedback(taskId);
  const submitting = useRef(false);
  const counter = useRef(0);

  function showPreview() {
    setReattaching(undefined);
    setFailure("");
    setPreview({ target: session });
    refresh();
  }
  const annotate = useCallback(
    (anchor: Anchor) => {
      const file = diff.files.find((f) => f.path === anchor.path);
      if (!file || file.reviewHash !== anchor.version) return;
      const draft: Draft = {
        ...anchor,
        base: diff.base,
        mergeBase: diff.mergeBase,
        id: reattaching?.id ?? String(++counter.current),
        intent: reattaching?.intent ?? "change",
        text: reattaching?.text ?? "",
      };
      setEditor({ draft, file, previous: reattaching });
    },
    [diff, reattaching],
  );
  function edit(draft: Draft) {
    const file = diff.files.find((f) => f.path === draft.path);
    if (!file || !currentNote(draft, diff)) {
      showPreview();
      return;
    }
    setReattaching(undefined);
    setEditor({ file, draft });
  }
  function save(draft: Draft) {
    setDrafts((old) =>
      old.some((n) => n.id === draft.id)
        ? old.map((n) => (n.id === draft.id ? draft : n))
        : [...old, draft],
    );
    setEditor(undefined);
    setReattaching(undefined);
    setNotice("");
    if (preview) refresh();
  }
  function remove(draft: Draft) {
    if (drafts.length === 1) setPreview(undefined);
    if (reattaching?.id === draft.id) setReattaching(undefined);
    setDrafts((old) => old.filter((n) => n.id !== draft.id));
  }
  async function send(message: string) {
    const target = preview?.target;
    if (
      !target ||
      target.id !== session?.id ||
      !agentAvailable(session) ||
      submitting.current ||
      !drafts.length ||
      drafts.some((n) => !currentNote(n, diff))
    )
      return;
    submitting.current = true;
    setFailure("");
    try {
      const result = await mutation.mutateAsync({
        base: diff.base,
        mergeBase: diff.mergeBase,
        sessionId: target.id,
        notes: drafts,
        message,
      });
      setNotice(
        result.warning ??
          `Submitted ${drafts.length} ${drafts.length === 1 ? "note" : "notes"} to ${target.label}. Refresh after the agent responds.`,
      );
      setPreview(undefined);
      setDrafts([]);
      setReattaching(undefined);
    } catch (e) {
      // A network failure might be a lost response after a successful write.
      setFailure(
        e instanceof ApiError && e.status < 500
          ? e.message
          : "Delivery could not be confirmed. Check the agent terminal before sending again. Your drafts are still here.",
      );
    } finally {
      submitting.current = false;
    }
  }

  return {
    drafts,
    editor,
    preview,
    reattaching,
    failure,
    notice,
    sending: mutation.isPending,
    annotate,
    edit,
    remove,
    save,
    showPreview,
    send,
    closeEditor: () => setEditor(undefined),
    closePreview: () => setPreview(undefined),
    reattach: (draft?: Draft) => {
      setReattaching(draft);
      setPreview(undefined);
    },
    dismiss: () => setNotice(""),
  };
}
