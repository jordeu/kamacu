import type { Task } from "@/api/types";
import { useTaskSnooze } from "@/api/snooze";
import { SnoozeControl } from "@/components/shared/SnoozeControl";

export function SnoozeTask({ task, compact = false }: { task: Task; compact?: boolean }) {
  const mutation = useTaskSnooze(task);
  if (
    task.source !== "manual" ||
    (!task.snoozed_until && task.status !== "in_progress" && task.status !== "in_review")
  ) return null;

  return <SnoozeControl
    label="Snooze task"
    description={`Choose when this task returns to ${task.status === "in_review" ? "In Review" : "In Progress"}.`}
    until={task.snoozed_until}
    compact={compact}
    onChange={mutation.mutateAsync}
  />;
}
