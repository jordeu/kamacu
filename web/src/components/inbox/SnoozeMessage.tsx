import { useSnoozeMessage, type FeedbackQuestion } from "@/api/inbox";
import { SnoozeControl } from "@/components/shared/SnoozeControl";

export function SnoozeMessage({ question, disabled, onResult }: {
  question: FeedbackQuestion;
  disabled?: boolean;
  onResult?: (outcome: "snoozed" | "reactivated" | "reviewing_snooze") => void;
}) {
  const mutation = useSnoozeMessage(question);
  if (question.status !== "pending" || (question.hidden && !question.snoozed_until)) return null;

  if (question.reviewing_snooze) {
    return <p role="status" className="text-sm text-muted-foreground">Checking whether this message still needs attention…</p>;
  }

  return <SnoozeControl
    label="Snooze message"
    description="Choose when to bring this message back if it still needs your attention."
    until={question.snoozed_until}
    disabled={disabled}
    onChange={async (until) => {
      const result = await mutation.mutateAsync(until);
      if (result.outcome === "stale_revision") throw new Error("This message changed. Review the current version and try again.");
      if (result.outcome === "already_resolved") throw new Error("This message has been resolved.");
      if (result.outcome === "snoozed" || result.outcome === "reactivated" || result.outcome === "reviewing_snooze") onResult?.(result.outcome);
    }}
  />;
}
