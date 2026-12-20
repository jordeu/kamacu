import { CircleDashed, CircleCheck, CircleDot, GitPullRequest } from "lucide-react";
import type { ReactNode } from "react";
import { useDroppable } from "@dnd-kit/core";
import { SortableContext, verticalListSortingStrategy } from "@dnd-kit/sortable";
import { cn } from "@/lib/utils";
import { STATUS_LABELS, type Status, type Task } from "@/api/types";
import { TaskCard } from "./TaskCard";

const stages = {
  todo: { Icon: CircleDashed, color: "text-slate-400", empty: "Planned tasks go here" },
  in_progress: { Icon: CircleDot, color: "text-sky-400", empty: "Move tasks here as you start work" },
  in_review: { Icon: GitPullRequest, color: "text-violet-400", empty: "Move changes here for review" },
  done: { Icon: CircleCheck, color: "text-emerald-400", empty: "No tasks completed in this period. Search to find older tasks." },
};

interface ColumnProps {
  status: Status;
  tasks: Task[];
  headerAction?: ReactNode;
  /** Optional content rendered above the cards. */
  topSlot?: ReactNode;
}

export function Column({ status, tasks, headerAction, topSlot }: ColumnProps) {
  const { Icon, color, empty } = stages[status];
  // Namespaced droppable id: empty columns accept drops and column ids never
  // collide with task ids.
  const { setNodeRef, isOver } = useDroppable({ id: `column:${status}` });

  const recurrent = status === "todo" ? tasks.filter((t) => t.recurrent && !t.snoozed_until) : [];
  const ordinary = status === "todo" ? tasks.filter((t) => !t.recurrent && !t.snoozed_until) : tasks;

  const snoozed = status === "todo" ? tasks.filter((t) => t.snoozed_until) : [];

  return (
    <div data-slot="board-column" className="flex min-h-0 w-[calc(100vw-3rem)] min-w-0 shrink-0 snap-start md:w-auto md:min-w-[220px] md:flex-1 flex-col">
      <div className="flex items-center gap-2 px-2 pb-3">
        <Icon aria-hidden="true" className={cn("size-4", color)} />
        <span className="text-sm font-semibold">{STATUS_LABELS[status]}</span>
        <span className="rounded-md bg-muted px-1.5 text-xs leading-5 text-muted-foreground tabular-nums">
          {ordinary.length}
        </span>
        {headerAction}
      </div>
      <SortableContext
        items={[...ordinary, ...recurrent, ...snoozed].map((t) => t.id)}
        strategy={verticalListSortingStrategy}
      >
        <div
          ref={setNodeRef}
          className={cn(
            "flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto rounded-xl border border-white/5 bg-sidebar p-2",
            isOver && "ring-1 ring-blue-500",
          )}
        >
          {topSlot}
          {tasks.length === 0 && !isOver && (
            <p className="rounded-lg border border-dashed px-3 py-6 text-center text-xs leading-relaxed text-muted-foreground">
              {empty}
            </p>
          )}
          {ordinary.map((task) => (
            <TaskCard key={task.id} task={task} />
          ))}
          {recurrent.length > 0 && (
            <>
              <div className="mt-2 flex items-baseline gap-2 border-t border-border pt-2">
                <span className="text-xs font-medium uppercase tracking-wide text-muted-foreground">
                  Recurrent tasks
                </span>
                <span className="text-xs font-medium text-muted-foreground">{recurrent.length}</span>
              </div>
              {recurrent.map((task) => (
                <TaskCard key={task.id} task={task} />
              ))}
            </>
          )}
          {snoozed.length > 0 && (
            <>
              <div className="mt-2 flex items-baseline gap-2 border-t border-border pt-2">
                <span className="text-xs font-medium uppercase tracking-wide text-muted-foreground">
                  Snoozed
                </span>
                <span className="text-xs font-medium text-muted-foreground">{snoozed.length}</span>
              </div>
              {snoozed.map((task) => (
                <TaskCard key={task.id} task={task} />
              ))}
            </>
          )}
        </div>
      </SortableContext>
    </div>
  );
}
