import { createContext, useContext, useId, type ComponentProps, type ReactNode } from "react";
import { useSortable } from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { useNavigate } from "react-router";
import { cn } from "@/lib/utils";
import { useAgentStatuses, type AgentStatusEntry } from "@/api/agents";
import { useAgents, useProjects } from "@/api/queries";
import { StatusDot } from "@/components/StatusDot";
import { TaskPRLinks } from "@/components/task/TaskPRLinks";
import { SnoozeTask } from "@/components/task/SnoozeTask";
import type { Task } from "@/api/types";
import { statusLabels } from "@/lib/agentStatus";

type CardInfo = { agentName?: string; entry?: AgentStatusEntry };
const CardContext = createContext<(task: Task) => CardInfo>(() => ({}));

// One status subscription and one set of lookups for the entire board, including
// the drag overlay. Task-specific agents take precedence over project defaults.
export function TaskCardProvider({ children }: { children: ReactNode }) {
  const { data: agents } = useAgents();
  const { data: projects } = useProjects();
  const { data: statuses } = useAgentStatuses();
  const names = new Map(agents?.map((agent) => [agent.id, agent.name]));
  const byProject = new Map(projects?.map((project) => [project.id, project]));
  const byTask = new Map(statuses?.map((entry) => [entry.taskId, entry]));
  function getInfo(task: Task): CardInfo {
    const project = byProject.get(task.project_id);
    const agentId =
      task.agent_id ?? project?.agent_id ?? task.workspace_agent_id ?? project?.workspace_agent_id;
    return { agentName: agentId != null ? names.get(agentId) : undefined, entry: byTask.get(task.id) };
  }
  return <CardContext.Provider value={getInfo}>{children}</CardContext.Provider>;
}

interface TaskCardProps {
  task: Task;
  footer?: ReactNode;
  sortable?: boolean;
  activePRsOnly?: boolean;
  "aria-label"?: string;
}

/** Shared appearance for project cards, overview cards and the drag overlay. */
function CardShell({
  task,
  footer,
  activePRsOnly = false,
  overlay = false,
  className,
  activator,
  "aria-label": label,
  ...props
}: Omit<ComponentProps<"div">, "children"> & {
  task: Task;
  footer?: ReactNode;
  activePRsOnly?: boolean;
  overlay?: boolean;
  activator?: ComponentProps<"button">;
}) {
  const { agentName, entry } = useContext(CardContext)(task);
  const navigate = useNavigate();
  const summaryId = useId();
  const titleClass = "line-clamp-2 w-full text-left text-sm font-medium [overflow-wrap:anywhere]";
  return (
    <div
      {...props}
      role="article"
      aria-label={`Task #${task.id}`}
      className={cn(
        "relative shrink-0 rounded-lg border bg-card p-3 shadow-sm hover:border-white/25",
        entry?.status === "waiting"
          ? "border-amber-400/40 bg-amber-400/5"
          : entry?.status === "error"
            ? "border-red-400/50"
            : "border-border",
        className,
      )}
    >
      <div
        id={summaryId}
        className="mb-2 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground"
      >
        <span className="font-mono">#{task.id}</span>
        {agentName && (
          <span className="min-w-10 flex-1 truncate" title={agentName}>
            {agentName}
          </span>
        )}
        {entry && (
          <span
            className={cn(
              "ml-auto inline-flex items-center gap-1.5",
              entry.status === "waiting" && "text-amber-300",
              entry.status === "working" && "text-green-400",
              entry.status === "error" && "text-red-400",
            )}
          >
            <StatusDot entry={entry} /> {statusLabels[entry.status]}
          </span>
        )}
      </div>
      {/* Stretch the title button across the card. Links, snooze and the
          footer stay independent controls above that hit area. */}
      {overlay ? (
        <span className={titleClass}>{task.title}</span>
      ) : (
        <button
          {...activator}
          type="button"
          aria-label={label ?? task.title}
          aria-describedby={[activator?.["aria-describedby"], summaryId].filter(Boolean).join(" ")}
          className={cn(
            titleClass,
            "cursor-[inherit] after:absolute after:inset-0 after:rounded-lg focus-visible:outline-none focus-visible:after:ring-2 focus-visible:after:ring-ring",
          )}
          onClick={() => navigate(`/projects/${task.project_id}/tasks/${task.id}`)}
        >
          {task.title}
        </button>
      )}
      <TaskPRLinks task={task} className="relative mt-1" compact activeOnly={activePRsOnly} />
      {!overlay && task.snoozed_until && (
        <div className="relative">
          <SnoozeTask task={task} compact />
        </div>
      )}
      {footer && <div className="relative mt-2">{footer}</div>}
    </div>
  );
}

export function TaskCardOverlay({ task }: { task: Task }) {
  return <CardShell task={task} overlay className="scale-[1.02] cursor-grabbing shadow-lg" />;
}

/** Overview cards open existing tasks; project boards retain their drag sensors. */
export function TaskCard({ sortable = true, ...props }: TaskCardProps) {
  return sortable ? (
    <SortableTaskCard {...props} />
  ) : (
    <CardShell {...props} className="cursor-pointer hover:bg-accent" />
  );
}

function SortableTaskCard(props: TaskCardProps) {
  const { attributes, listeners, setNodeRef, setActivatorNodeRef, transform, transition, isDragging } =
    useSortable({
      id: props.task.id,
    });
  return (
    <CardShell
      {...props}
      ref={setNodeRef}
      style={{ transform: CSS.Transform.toString(transform), transition }}
      activator={{
        ref: setActivatorNodeRef,
        ...attributes,
        ...listeners,
        // Enter opens a task. Space picks it up for keyboard reordering.
        onKeyDown: (event) => {
          if (isDragging || event.key !== "Enter") listeners?.onKeyDown?.(event);
        },
      }}
      className={cn("cursor-grab hover:bg-accent", isDragging && "opacity-40")}
    />
  );
}
