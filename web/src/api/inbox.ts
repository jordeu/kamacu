import { useIsCatchUpOpen } from "@/lib/useCatchUp";
import { useEffect, useRef } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { get, post } from "./client";

export interface NotificationTaskLink {
  task_id: number;
  project_id: number;
  title: string;
  status: string;
  role: string;
  source: string;
  evidence: string;
}
export interface FeedbackQuestion {
  automation_project_id?: number;
  assessment_reason?: string;
  automation?: {
    status: string;
    config_revision: number;
    rules: { id: string; text: string }[];
    reason: string;
    answer: string;
    option_id: string;
    error?: string;
  };
  attention_source_id?: string;
  linked_tasks?: NotificationTaskLink[];
  notification_id?: number;
  source_name?: string;
  source_url?: string;
  execution_result?: string;
  origin?: string;
  hidden?: boolean;
  delivery_mode?: string;
  delivery_status?: string;
  kind?: "question" | "completion";
  id: string;
  task_id: number;
  project_id: number;
  task_title: string;
  project_name: string;
  session_id: string;
  abstract: string;
  /** Short event headline; older messages may contain a longer summary. */
  summary: string;
  context: string;
  explanation?: string;
  question: string;
  options: {
    id: string;
    label: string;
    recommended?: boolean;
    action_summary?: string;
    action?: {
      version: number;
      actions: {
        id: string;
        kind: string;
        busy_policy?: string;
        project_id?: number;
        task_id?: number;
        task_ref?: string;
        session_id?: string;
        pr_numbers?: number[];
        instructions?: string;
        status?: string;
        task_name?: string;
        title?: string;
        description?: string;
        link_role?: string;
      }[];
      guards?: { review_seed?: string };
    };
  }[];
  status: "pending" | "answered" | "dismissed" | "unanswered";
  reason: string;
  answer: string;
  answer_source: string;
  answer_session_id?: string;
  revision: number;
  created_at: number;
  updated_at: number;
  acknowledged_at: number | null;
  snoozed_until?: number | null;
  snooze_archive_reason?: string;
  reviewing_snooze?: boolean;
}
interface InboxPage {
  items: FeedbackQuestion[];
  pending_count: number;
  has_more: boolean;
}
export interface FeedbackResult {
  outcome: string;
  question: FeedbackQuestion;
}
export type InboxView = "pending" | "snoozed" | "archived";

// Unlike the fixed Catch up pass, this is a live read of the whole visible
// queue. A question for a running session can be past the first Inbox page.
export function useSessionInbox() {
  return useQuery({
    queryKey: ["inbox", "active-sessions"],
    queryFn: ({ signal }) => get<FeedbackQuestion[]>("/api/inbox/catch-up", { signal }),
    refetchInterval: 5000,
  });
}

export function useInbox(
  view: InboxView = "pending",
  offset = 0,
  order: "newest" | "oldest" = view === "archived" ? "newest" : "oldest",
) {
  return useQuery({
    queryKey: ["inbox", view, offset, order],
    queryFn: ({ signal }) =>
      get<InboxPage>(`/api/inbox?view=${view}&offset=${offset}&order=${order}`, { signal }),
    refetchInterval: 3000,
    refetchIntervalInBackground: true,
  });
}
export function useInboxMessage(id: string | null) {
  return useQuery({
    queryKey: ["inbox", "message", id],
    queryFn: ({ signal }) =>
      get<FeedbackQuestion>(`/api/inbox/${encodeURIComponent(id!)}`, { signal }),
    enabled: !!id,
    refetchInterval: 3000,
  });
}
export function useFeedbackAction() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({
      question,
      action,
      answer,
      option_id,
    }: {
      question: FeedbackQuestion;
      action: "answer" | "dismiss" | "requeue";
      answer?: string;
      option_id?: string;
    }) =>
      post<FeedbackResult>(`/api/inbox/${question.id}/${action}`, {
        revision: question.revision,
        answer,
        option_id,
      }),
    onSuccess: (result) => {
      void client.invalidateQueries({ queryKey: ["inbox"] });
      if (
        result.outcome === "accepted" &&
        completionClosesSession(result.question)
      ) {
        for (const key of ["tasks", "task", "sessions", "agent-statuses"])
          void client.invalidateQueries({ queryKey: [key] });
      }
    },
  });
}
export function useSnoozeMessage(question: FeedbackQuestion) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (until: Date | null) =>
      post<FeedbackResult>(`/api/inbox/${encodeURIComponent(question.id)}/snooze`, {
        revision: question.revision,
        until: until?.toISOString() ?? null,
      }),
    onSuccess: async ({ outcome, question: updated }) => {
      if (outcome !== "snoozed" && outcome !== "reactivated" && outcome !== "reviewing_snooze") return;
      const key = ["inbox", "message", updated.id];
      await client.cancelQueries({ queryKey: key, exact: true });
      client.setQueryData<FeedbackQuestion>(key, (current) =>
        current?.revision === updated.revision && current.status === "pending"
          ? { ...current, snoozed_until: updated.snoozed_until, reviewing_snooze: updated.reviewing_snooze }
          : current,
      );
    },
    onSettled: () => {
      void client.invalidateQueries({ queryKey: ["inbox"] });
    },
  });
}

const completionLabels: Record<string, string> = {
  move_to_review: "Move to review and close session",
  move_to_done: "Move to done and close session",
  exit: "Close session",
};
export function completionActions(q: FeedbackQuestion) {
  if (q.kind !== "completion") return [];
  return Object.entries(completionLabels)
    .filter(
      ([id]) =>
        (id === "exit" || q.task_id !== 0) &&
        q.options.some((option) => option.id === id),
    )
    .map(([id, label]) => ({
      id,
      label: q.options.some((option) => option.id === id && option.recommended)
        ? `${label} (Recommended)`
        : label,
    }));
}
export function completionClosesSession(q: FeedbackQuestion) {
  return (
    q.kind === "completion" &&
    (q.reason === "exit" || Object.hasOwn(completionLabels, q.reason))
  );
}
export function feedbackTaskURL(q: FeedbackQuestion) {
  if (q.origin === "notification")
    return `/inbox?message=${encodeURIComponent(q.id)}`;
  const path =
    q.task_id === 0
      ? "/global"
      : `/projects/${q.project_id}/tasks/${q.task_id}`;
  return `${path}?feedback_session=${encodeURIComponent(q.session_id)}`;
}
// Opening a live terminal question must leave it available until the agent
// receives a response, even if the user switches back to the Inbox.
export function keepPendingOnOpen(q: FeedbackQuestion) {
  return q.kind !== "completion" && (q.origin === "observer" || q.origin === "codex");
}
export function feedbackOutcomeMessage(result: FeedbackResult) {
  if (result.outcome === "requeued")
    return "Message moved to the end of the queue.";
  if (result.outcome === "stale_revision")
    return "This question was reopened. Review its current version before answering.";
  if (result.outcome === "already_snoozed")
    return "This message is snoozed. Reactivate it to respond.";
  if (result.outcome === "already_resolved") {
    if (result.question.status === "answered" && result.question.origin === "codex")
      return "This question was already answered in Codex.";
    if (result.question.status === "answered")
      return `This question was already answered: ${result.question.answer}`;
    return "This question is no longer waiting for an answer. You can find it in Archived.";
  }
  if (result.question.origin === "notification")
    return result.question.status === "dismissed"
      ? "Notification dismissed. GitHub read state is unchanged."
      : "Answer saved. Notification action queued; its result will appear in Archived.";
  if (
    result.question.kind === "completion" &&
    result.question.status === "answered"
  ) {
    if (result.question.reason === "move_to_review")
      return "Task moved to review. Message archived and agent session is closing.";
    if (result.question.reason === "move_to_done")
      return "Task moved to done. Message archived and agent session is closing.";
    if (result.question.reason === "exit")
      return "Message archived. Agent session is closing.";
    if (result.question.reason === "seen")
      return "Marked as seen. Agent session stays open.";
    return "Next prompt sent.";
  }
  return result.question.status === "dismissed"
    ? "Message dismissed and archived."
    : "Answer sent. The question has been archived.";
}

// The server snapshots all pending completions for this task in one read.
// The server also checks the revision and snooze state when dismissing each one.
export async function dismissTaskCompletions(
  taskId: number,
  signal: AbortSignal,
) {
  const completions = await get<FeedbackQuestion[]>(
    `/api/inbox/tasks/${taskId}/completions`,
    { signal },
  );
  for (const question of completions) {
    signal.throwIfAborted();
    await post<FeedbackResult>(
      `/api/inbox/${question.id}/dismiss`,
      { revision: question.revision },
      { signal },
    );
  }
}

export function useDismissTaskCompletions(taskId: number | undefined) {
  // A mounted task underneath Catch up is not a visit to its completion reports.
  // Abort its in-flight scan, then start a fresh visit when the overlay closes.
  const catchUpOpen = useIsCatchUpOpen();
  const visibleTaskId = catchUpOpen ? undefined : taskId;
  const client = useQueryClient();
  const visit = useRef<AbortController | null>(null);
  const action = useMutation({
    mutationFn: ({ taskId, signal }: { taskId: number; signal: AbortSignal }) =>
      dismissTaskCompletions(taskId, signal),
    onSettled: () => {
      void client.invalidateQueries({ queryKey: ["inbox"] });
    },
  });
  const { mutate } = action;
  useEffect(() => {
    const controller = new AbortController();
    visit.current = controller;
    if (visibleTaskId !== undefined) mutate({ taskId: visibleTaskId, signal: controller.signal });
    // A delayed snapshot must never dismiss reports after leaving this task.
    return () => controller.abort();
  }, [visibleTaskId, mutate]);
  return {
    ...action,
    retry: () => {
      if (
        visibleTaskId !== undefined &&
        visit.current &&
        !visit.current.signal.aborted
      ) {
        mutate({ taskId: visibleTaskId, signal: visit.current.signal });
      }
    },
  };
}

export function useContinueNotification() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      post<FeedbackQuestion>(`/api/notifications/messages/${id}/continue`),
    onSuccess: () => client.invalidateQueries({ queryKey: ["inbox"] }),
  });
}
