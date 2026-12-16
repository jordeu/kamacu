import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ApiError, post } from "@/api/client";
import type { FeedbackQuestion } from "@/api/inbox";
import { Button } from "@/components/ui/button";
import { InboxText } from "./InboxText";

interface Suggestion {
  outcome: string;
  answer: string;
  option_id: string;
  reason: string;
}

interface ReplyProps {
  question: FeedbackQuestion;
  canUse?: (suggestion: Suggestion) => boolean;
  onUse?: (suggestion: Suggestion) => void;
}

function CheckRules({ question, canUse, onUse }: ReplyProps) {
  const client = useQueryClient();
  const preview = useMutation({
    mutationFn: async () => {
      const result = await post<{ revision: number; decision: Suggestion }>("/api/inbox-agent/preview", {
        question_id: question.id, revision: question.revision,
      });
      if (result.revision !== question.revision) {
        throw new Error("This message changed. Review the latest version before trying again.");
      }
      return result.decision;
    },
    onError: error => {
      if (error instanceof ApiError && error.status === 409) {
        void client.invalidateQueries({ queryKey: ["inbox"] });
      }
    },
  });
  const suggestion = preview.data;
  return <div className="space-y-2">
    <p>You can respond below or check your current rules for a suggestion. You decide what to send.</p>
    <Button size="sm" variant="outline" disabled={preview.isPending} onClick={() => preview.mutate()}>
      {preview.isPending ? "Checking rules…" : "Check rules again"}
    </Button>
    {preview.error && <p role="alert">Couldn’t check rules. {preview.error.message}</p>}
    {suggestion && <div role="status" className="space-y-2">
      {suggestion.outcome === "reply" ? <>
        <p className="font-medium">Suggested response</p>
        <InboxText text={suggestion.answer} />
      </> : <p>No automatic reply suggested.</p>}
      <InboxText text={suggestion.reason} />
      {suggestion.outcome === "reply" && onUse && canUse?.(suggestion) &&
        <Button size="sm" variant="outline" onClick={() => onUse(suggestion)}>Use suggestion for review</Button>}
    </div>}
  </div>;
}

export function AutomaticReply(props: ReplyProps) {
  const { question } = props;
  const a = question.automation;
  if (!a) return question.assessment_reason ? <details className="my-3 text-xs"><summary className="cursor-pointer">Why this was left for you</summary><InboxText text={question.assessment_reason} /></details> : null;
  const legacy = a.error === "reply requires a rule, evidence and exactly one response";
  const failed = a.status === "failed";
  const uncertain = question.delivery_status === "uncertain";
  const canCheck = failed && !uncertain && question.answer_source !== "inbox_agent" &&
    question.status === "pending" && !question.hidden && question.snoozed_until == null &&
    question.reason !== "operational_failure";
  const heading = a.status === "answered" ? "Automatically answered by an Inbox rule"
    : uncertain ? "Automatic response needs attention"
    : legacy ? "No automatic reply was sent" : "Automatic reply failed";
  return <section aria-label="Automatic reply" className="my-4 space-y-2 rounded border border-border bg-muted/30 p-3 text-sm">
    <p className="font-medium">{heading}</p>
    {a.answer && <div><span className="text-xs text-muted-foreground">{a.status === "answered" ? "Response" : "Attempted response"}</span><InboxText text={a.answer} /></div>}
    {a.reason && <InboxText text={a.reason} />}
    {a.rules?.length > 0 && <details><summary className="cursor-pointer text-xs">{a.rules.length === 1 ? "Triggering rule" : "Triggering rules"} · {a.rules.map(r => r.id).join(", ")} · revision {a.config_revision}</summary>{a.rules.map(r => <div key={r.id} className="mt-2"><p className="text-xs text-muted-foreground">{r.id}</p><InboxText text={r.text} /></div>)}</details>}
    {a.error && <p role="alert" className="whitespace-pre-wrap break-words text-destructive">{legacy
      ? "The Inbox agent couldn’t verify a single response authorized by your rules. This earlier check didn’t record which requirement failed."
      : a.error === "skip cannot authorize a reply"
        ? "The Inbox agent chose to skip this message but also included reply details."
        : a.error}</p>}
    {canCheck && <CheckRules key={question.id + ":" + question.revision} {...props} />}
    {question.delivery_status === "uncertain" && <p>Delivery is uncertain. Inspect the terminal and saved response before sending new instructions. The response will not be sent again automatically.</p>}
  </section>;
}
