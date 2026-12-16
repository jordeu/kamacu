import { useState } from "react";
import { CircleAlert, Search, X } from "lucide-react";
import { useAgentStatuses } from "@/api/agents";
import { STATUS_LABELS, type Task } from "@/api/types";
import { Button } from "@/components/ui/button";
import { GuideLink } from "@/components/shared/GuideLink";
import { Input } from "@/components/ui/input";
import { Board } from "./Board";
import { TaskCard, TaskCardProvider } from "./TaskCard";

interface Props {
  projectId: number;
  tasks: Task[];
  onCreate: () => void;
}

export function ProjectTasks({ projectId, tasks, onCreate }: Props) {
  const [search, setSearch] = useState("");
  const [attentionOnly, setAttentionOnly] = useState(false);
  const statuses = useAgentStatuses();
  const attention = new Set(
    statuses.data
      ?.filter(
        (entry) =>
          entry.projectId === projectId && (entry.status === "waiting" || entry.status === "error"),
      )
      .map((entry) => entry.taskId),
  );
  const query = search.trim().toLowerCase();
  const matches = tasks.filter(
    (task) =>
      (!attentionOnly || attention.has(task.id)) &&
      (!query ||
        [task.title, task.branch, "#" + task.id].some((value) => value?.toLowerCase().includes(query))),
  );
  const count = tasks.filter((task) => attention.has(task.id)).length;

  return (
    <TaskCardProvider>
      {tasks.length === 0 ? (
        <div className="mx-3 mb-4 flex flex-wrap items-center justify-between gap-3 rounded-xl border bg-card p-4 md:mx-6">
          <div>
            <h2 className="font-semibold">Start with a small task</h2>
            <p className="mt-1 text-muted-foreground">
              Describe the outcome and how to check it. Save it in To Do or start an agent right away.
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-x-4">
            <Button variant="outline" onClick={onCreate}>
              Create your first task
            </Button>
            <GuideLink guide="task" />
          </div>
        </div>
      ) : (
        <div className="mb-4 flex shrink-0 items-center gap-2 px-3 md:px-6">
          <div className="relative min-w-0 flex-1 md:max-w-xs">
            <Search
              aria-hidden="true"
              className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground"
            />
            <Input
              type="search"
              aria-label="Search tasks by title, branch or ID"
              placeholder="Search tasks…"
              className="h-11 pl-9 md:h-9"
              value={search}
              onChange={(event) => setSearch(event.target.value)}
            />
          </div>
          <Button
            variant="outline"
            disabled={!statuses.data && !attentionOnly}
            aria-pressed={attentionOnly}
            className="h-9 aria-pressed:border-amber-400/50 aria-pressed:bg-amber-400/10 aria-pressed:text-amber-300"
            onClick={() => setAttentionOnly(!attentionOnly)}
          >
            <CircleAlert className={count ? "text-amber-400" : "text-muted-foreground"} />
            Needs input <span className="tabular-nums">{statuses.data ? count : "–"}</span>
          </Button>
        </div>
      )}
      {statuses.isError && !statuses.data && (
        <p role="status" className="mb-3 px-3 text-sm text-muted-foreground md:px-6">
          Agent statuses are unavailable.{" "}
          <button type="button" className="underline" onClick={() => statuses.refetch()}>
            Retry
          </button>
        </p>
      )}
      {/* A separate results list avoids reordering against hidden siblings. */}
      {tasks.length > 0 && (query || attentionOnly) ? (
        <section className="min-h-0 flex-1 overflow-y-auto px-3 pb-4 md:px-6">
          <div className="mb-3 flex items-center justify-between">
            <p role="status" className="text-muted-foreground">
              {matches.length === 0
                ? "No matching tasks"
                : matches.length + (matches.length === 1 ? " task" : " tasks")}
            </p>
            <Button
              variant="ghost"
              size="sm"
              onClick={() => {
                setSearch("");
                setAttentionOnly(false);
              }}
            >
              <X /> Clear filters
            </Button>
          </div>
          <div className="grid gap-3 lg:grid-cols-2">
            {matches.map((task) => (
              <TaskCard
                key={task.id}
                task={task}
                sortable={false}
                footer={
                  <span className="text-xs text-muted-foreground">{STATUS_LABELS[task.status]}</span>
                }
              />
            ))}
          </div>
        </section>
      ) : (
        <Board tasks={tasks} projectId={projectId} />
      )}
    </TaskCardProvider>
  );
}
