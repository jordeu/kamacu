import { Link } from "react-router";
import {
  Activity, ArrowUpRight, Bot, Clock3, FileText, GitBranch, MessageCircleQuestion,
  Square, SquareTerminal, TriangleAlert,
} from "lucide-react";
import type { AgentStatusEntry } from "@/api/agents";
import type { FeedbackQuestion } from "@/api/inbox";
import { useTask } from "@/api/queries";
import { useStopSession, type TermSession } from "@/api/sessions";
import type { Project } from "@/api/types";
import { TaskPRLinks } from "@/components/task/TaskPRLinks";
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription,
  AlertDialogFooter, AlertDialogHeader, AlertDialogTitle, AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { ProjectAvatar } from "@/components/ui/ProjectAvatar";
import { dotMeta, statusLabels } from "@/lib/agentStatus";
import { formatDateTime, formatDuration } from "@/lib/time";
import { cn } from "@/lib/utils";

const tones = {
  error: "bg-red-400/10 text-red-300",
  waiting: "bg-amber-400/10 text-amber-300",
  working: "bg-green-400/10 text-green-300",
  idle: "bg-muted text-muted-foreground",
  exited: "bg-muted text-muted-foreground",
};

function age(iso: string | undefined, now: number) {
  // A monitor that hasn't classified the terminal yet can send Go's zero time.
  const timestamp = iso && Date.parse(iso);
  if (!timestamp || timestamp < 0) return null;
  return formatDuration(Math.max(0, now - timestamp) / 1000);
}

interface SessionCardProps {
  entry: AgentStatusEntry;
  session?: TermSession;
  project?: Project;
  question?: FeedbackQuestion;
  now: number;
}

const actionSize = "h-[2.4em] gap-[0.45em] px-[0.8em] text-[0.95em] [&_svg]:size-[1.1em]";

export function SessionCard({ entry, session, project, question, now }: SessionCardProps) {
  // Only the task detail includes monitor summaries and PR-review tasks.
  // Refresh those less often than the shared live status and session lists.
  const { data: task } = useTask(entry.taskId, 60_000);
  const stop = useStopSession();
  const stopping = entry.stopRequested || session?.stopRequested || stop.isPending || stop.isSuccess;
  const taskUrl = `/projects/${entry.projectId}/tasks/${entry.taskId}`;
  const runningFor = age(session?.createdAt, now);
  const work = !question && task?.observed_work?.find((item) => item.session_id === entry.sessionId && item.summary.trim());
  const monitor = entry.monitor;
  const unavailable = monitor?.health === "unavailable";
  const observed = age(monitor?.observed_at, now);
  const summaryAge = work && age(work.observed_at, now);
  const notes = [];
  if (work) {
    notes.push(`${work.stale ? "Older" : "Monitor"} summary${summaryAge ? ` · ${summaryAge} ago` : ""}`);
  } else if (observed && !unavailable) {
    const state = monitor?.state && monitor.state !== "unknown" ? ` ${monitor.state}` : "";
    notes.push(`Last observed${state} ${observed} ago`);
  }
  if (unavailable) notes.push("Monitoring unavailable");
  if (monitor?.detail) notes.push(monitor.detail);
  const agent = session?.agentName || session?.engine;
  const model = task?.model === "" ? "Agent default" : task?.model;
  const folder = task?.worktree_path || task?.project_folder;
  const { className: dot, tooltip } = dotMeta(entry);

  return (
    <article
      aria-label={`${entry.projectName} · ${entry.taskTitle}`}
      className={cn(
        "flex min-w-0 flex-col gap-[0.85em] rounded-xl border bg-card p-[1.2em] max-sm:p-3",
        entry.status === "waiting" && "border-amber-400/40",
        entry.status === "error" && "border-red-400/50",
      )}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-[0.5em] text-muted-foreground">
          {project && <ProjectAvatar size="rail" letters={project.icon_letters} color={project.icon_color}
            aria-hidden="true" className="size-[2.1em] text-[0.8em]" />}
          <span className="truncate font-medium" title={entry.projectName}>{entry.projectName}</span>
          <span className="shrink-0 text-[0.9em] tabular-nums">
            {entry.source === "github_pr" && entry.prNumber ? `PR #${entry.prNumber}` : `#${entry.taskId}`}
          </span>
        </div>
        <span title={tooltip} className={cn(
          "inline-flex shrink-0 items-center gap-[0.5em] rounded-full px-[0.75em] py-[0.3em] text-[0.9em] font-semibold",
          tones[entry.status],
        )}>
          <span className={cn("size-[0.6em] rounded-full", dot)} />
          {statusLabels[entry.status]}
        </span>
      </div>
      <h2 className="line-clamp-2 text-[1.35em] leading-tight font-semibold tracking-tight [overflow-wrap:anywhere]" title={entry.taskTitle}>
        {entry.taskTitle}
      </h2>
      <div className="grid grid-cols-1 gap-[0.5em] text-muted-foreground">
        <div className="flex items-center gap-[0.55em]">
          <Bot aria-hidden="true" className="size-[1.1em] shrink-0" />
          <span className="truncate" title={[session?.agentName, session?.engine, model].filter(Boolean).join(" · ")}>
            <span className="font-medium text-foreground">{agent || "Agent"}</span>
            {model && <> · {model}</>}
          </span>
          {runningFor && (
            <time dateTime={session?.createdAt} title={`Started ${formatDateTime(session?.createdAt)}`}
              className="ml-auto flex shrink-0 items-center gap-[0.4em] tabular-nums">
              <Clock3 aria-hidden="true" className="size-[1em]" />
              <span className="sr-only">Running for </span>{runningFor}
            </time>
          )}
        </div>
        {(task?.branch || folder) && (
          <div className="flex min-w-0 items-center gap-[0.55em]">
            <GitBranch aria-hidden="true" className="size-[1.1em] shrink-0" />
            <span className="truncate font-mono text-[0.92em]" title={[task?.branch, folder].filter(Boolean).join("\n")}>
              {task?.branch || folder}
            </span>
          </div>
        )}
        {task?.source === "manual" && <TaskPRLinks task={task} compact activeOnly className="text-[0.95em]" />}
      </div>

      {question ? (
        <Link to={`/inbox?message=${encodeURIComponent(question.id)}`}
          className="flex items-start gap-[0.6em] rounded-lg bg-amber-400/10 p-[0.75em] text-amber-200 hover:bg-amber-400/15 focus-visible:outline-2 focus-visible:outline-ring">
          <MessageCircleQuestion aria-hidden="true" className="mt-[0.15em] size-[1.2em] shrink-0" />
          <span className="line-clamp-2 [overflow-wrap:anywhere]">
            <span className="sr-only">Open Inbox question. </span>
            {question.question || question.summary || "View question in Inbox"}
          </span>
          <ArrowUpRight aria-hidden="true" className="ml-auto size-[1em] shrink-0" />
        </Link>
      ) : work && (
        <p title={work.summary} className="line-clamp-2 leading-snug text-zinc-300 [overflow-wrap:anywhere]">
          {work.summary}
        </p>
      )}

      <div className="mt-auto grid grid-cols-1 gap-[0.8em]">
        {notes.length > 0 && (
          <div className={cn("flex items-start gap-[0.5em] text-[0.9em] text-muted-foreground", unavailable && "text-amber-300")}>
            {unavailable ? <TriangleAlert className="mt-[0.15em] size-[1.1em] shrink-0" /> : <Activity className="mt-[0.15em] size-[1.1em] shrink-0" />}
            <span className="line-clamp-2 [overflow-wrap:anywhere]" title={notes.join(" · ")}>
              {notes.join(" · ")}
            </span>
          </div>
        )}
        <div className="flex flex-wrap items-center gap-1 border-t pt-[0.8em]">
          <Button asChild variant="outline" className={actionSize}>
            <Link to={taskUrl} aria-label={`Open terminal for ${entry.taskTitle}`}>
              <SquareTerminal /> Terminal
            </Link>
          </Button>
          <Button asChild variant="ghost" className={actionSize}>
            <Link to={taskUrl} state={{ openDescription: true }} aria-label={`Open task ${entry.taskTitle}`}>
              <FileText /> Task
            </Link>
          </Button>
          <AlertDialog>
            <AlertDialogTrigger asChild>
              <Button variant="ghost" disabled={stopping} aria-label={`${stopping ? "Stopping" : "Stop"} session for ${entry.taskTitle}`}
                className={cn(actionSize, "ml-auto text-red-300 hover:bg-destructive/10 hover:text-red-200")}>
                <Square /> {stopping ? "Stopping…" : "Stop"}
              </Button>
            </AlertDialogTrigger>
            <AlertDialogContent>
              <AlertDialogHeader>
                <AlertDialogTitle>Stop this agent?</AlertDialogTitle>
                <AlertDialogDescription className="[overflow-wrap:anywhere]">
                  This ends the terminal session for “{entry.taskTitle}” in {entry.projectName}. The task and its files will stay in place.
                </AlertDialogDescription>
              </AlertDialogHeader>
              <AlertDialogFooter>
                <AlertDialogCancel>Cancel</AlertDialogCancel>
                <AlertDialogAction variant="destructive" disabled={stopping} onClick={() => stop.mutate(entry.sessionId)}>
                  Stop session
                </AlertDialogAction>
              </AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>
        </div>
        {stop.isError && <p role="alert" className="text-red-300 [overflow-wrap:anywhere]">Couldn’t stop the session. {stop.error.message}</p>}
      </div>
    </article>
  );
}
