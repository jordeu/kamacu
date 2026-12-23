import { replyExample } from "@/api/automations";
import { RuleShortcut } from "@/components/automations/RuleEditor";
import { useEffect, useId, useRef, useState } from "react";
import { Link, useNavigate } from "react-router";
import { ArrowUpRight } from "lucide-react";
import { Button } from "@/components/ui/button";
import { buttonVariants } from "@/components/ui/button-variants";
import {
  completionActions,
  feedbackOutcomeMessage,
  feedbackTaskURL,
  keepPendingOnOpen,
  useFeedbackAction,
  type FeedbackQuestion,
} from "@/api/inbox";
import { SnoozeMessage } from "@/components/inbox/SnoozeMessage";
import { InboxText, InboxTextAction } from "@/components/inbox/InboxText";

function MessagePreview({ text, queued = false }: { text: string; queued?: boolean }) {
  const id = useId();
  const preview = useRef<HTMLDivElement>(null);
  const [expanded, setExpanded] = useState(false);
  const [clipped, setClipped] = useState(false);

  useEffect(() => {
    const element = preview.current;
    if (!element || expanded) return;
    const observer = new ResizeObserver(() => {
      setClipped(element.scrollHeight > element.clientHeight);
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, [text, expanded]);

  return (
    <div className="space-y-1">
      <div
        ref={preview}
        id={id}
        className={`${expanded ? "" : queued ? "line-clamp-6" : "line-clamp-3"} ${queued ? "[&_ol]:list-decimal [&_ol]:pl-5" : "whitespace-pre-wrap"} break-words text-xs leading-relaxed text-muted-foreground`}
      >
        <InboxText text={text} />
      </div>
      {(clipped || expanded) && (
        <button
          type="button"
          aria-expanded={expanded}
          aria-controls={id}
          onClick={() => setExpanded(!expanded)}
          className="rounded-sm text-xs font-medium text-muted-foreground underline underline-offset-4 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          {expanded ? "Show less" : "Show more"}
        </button>
      )}
    </div>
  );
}

export default function CompactMessage({
  question: q,
  onOpenTask,
  onResult,
}: {
  question: FeedbackQuestion;
  onOpenTask: () => void;
  onResult: (message: string) => void;
}) {
  const action = useFeedbackAction();
  const navigate = useNavigate();
  const notification = q.origin === "notification";
  const completion = q.kind === "completion";
  const codex = q.origin === "codex";
  const openTerminal = keepPendingOnOpen(q);
  async function submit(kind: "answer" | "dismiss" | "requeue", option_id?: string, openTask = false) {
    try {
      // Await the mutation directly: polling can unmount this card before it finishes.
      const result = await action.mutateAsync({ question: q, action: kind, option_id });
      onResult(feedbackOutcomeMessage(result));
      if (openTask && result.outcome !== "stale_revision" && result.question.status !== "pending") {
        onOpenTask();
        navigate(feedbackTaskURL(q));
      }
    } catch {
      // The mutation exposes its error to the inline alert.
    }
  }
  return (
    <article
      className="mx-3 mb-3 space-y-3 rounded-xl border border-border bg-background/60 p-3 shadow-sm"
      aria-label={`Message from ${notification ? q.source_name || "Notification" : q.task_id === 0 ? "Scratchpad" : q.task_title}`}
    >
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0 space-y-1 text-xs text-muted-foreground">
          {!notification && q.task_id !== 0 && <p className="break-words">{q.project_name}</p>}
          <p className="break-words font-medium">
            {notification
              ? q.source_name || "Notification"
              : q.task_id === 0
                ? "Scratchpad"
                : q.task_title}
          </p>
        </div>
        {!codex && <RuleShortcut kind="reply" example={replyExample(q)} />}
        <span
          className={`shrink-0 rounded-full px-2 py-0.5 text-[10px] font-medium ${completion ? "bg-emerald-500/10 text-emerald-400" : "bg-orange-500/10 text-orange-400"}`}
        >
          {completion ? "Completed" : "Needs reply"}
        </span>
      </div>
      <h2 className="whitespace-pre-wrap break-words text-sm font-semibold leading-snug">
        <InboxText text={q.question} />
      </h2>
      <MessagePreview text={codex ? q.context : q.summary || q.abstract} queued={codex} />
      {!completion && q.delivery_mode !== "terminal" && q.options.length > 0 && (
        <div
          className="flex flex-col gap-2"
          role="group"
          aria-label="Choose an answer to send immediately"
        >
          {q.options.map((option) => (
            <InboxTextAction
              text={option.label}
              key={option.id}
              className={`${buttonVariants({ variant: "outline", size: "sm" })} h-auto min-h-9 max-w-full justify-start whitespace-normal break-words text-left`}
              disabled={action.isPending}
              onClick={() => submit("answer", option.id)}
            />
          ))}
        </div>
      )}
      <div className="flex flex-wrap items-center gap-2 border-t border-border/60 pt-2">
        {notification ? (
          <a
            href={q.source_url}
            target="_blank"
            rel="noopener noreferrer"
            className="inline-flex items-center gap-1 text-xs text-blue-400"
          >
            Open notification <ArrowUpRight className="size-3" />
          </a>
        ) : (
          <Button
            variant="outline"
            size="sm"
            disabled={action.isPending}
            title={
              openTerminal
                ? "Open its agent terminal"
                : "Archive this message and open its agent terminal"
            }
            onClick={() => {
              if (openTerminal) {
                onOpenTask();
                navigate(feedbackTaskURL(q));
              } else void submit("dismiss", undefined, true);
            }}
          >
            {q.task_id === 0 ? "Open Scratchpad" : "Open task"}
            <ArrowUpRight className="size-3" />
          </Button>
        )}
        {completion &&
          completionActions(q).map((option) => (
            <InboxTextAction
              text={option.label}
              key={option.id}
              className={`${buttonVariants({ variant: "outline", size: "sm" })} h-auto min-h-7 max-w-full whitespace-normal text-left`}
              disabled={action.isPending}
              onClick={() => submit("answer", option.id)}
            />
          ))}
        <Button variant="ghost" size="sm" disabled={action.isPending} onClick={() => submit("dismiss")}>
          Dismiss
        </Button>
        <Button variant="ghost" size="sm" disabled={action.isPending} onClick={() => submit("requeue")}>
          Move to end
        </Button>
        <SnoozeMessage
          question={q}
          disabled={action.isPending}
          onResult={() => onResult("Message snoozed.")}
        />
      </div>
      {!completion && (
        <Link
          to={`/inbox?message=${encodeURIComponent(q.id)}#message-${q.id}`}
          className="inline-flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground"
        >
          {q.delivery_mode === "terminal"
            ? "Full context"
            : q.delivery_mode === "claude_question"
              ? "Full context / choices"
              : "Full context / custom reply"}
          <ArrowUpRight className="size-3" />
        </Link>
      )}
      {action.isPending && (
        <p role="status" className="text-xs text-muted-foreground">
          Updating message…
        </p>
      )}
      {action.isError && (
        <p role="alert" className="break-words text-xs text-destructive">
          {action.error.message} Try again.
        </p>
      )}
    </article>
  );
}
