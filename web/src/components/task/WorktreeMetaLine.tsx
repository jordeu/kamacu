import { Folder, GitBranch } from "lucide-react";
import type { Task } from "@/api/types";
import { CopyPath } from "@/components/CopyPath";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";

/** Show the task's working directory or the action to create a worktree. */
export function WorktreeMetaLine({
  task,
  onCreate,
  creating,
}: {
  task: Task;
  onCreate: () => void;
  creating: boolean;
}) {
  if (task.project_folder) {
    return (
      <div className="flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground">
        <Folder className="size-3.5 shrink-0" />
        <span className="shrink-0">Shared folder</span>
        <span className="truncate font-mono" title={task.project_folder}>{task.project_folder}</span>
        <CopyPath key={task.project_folder} path={task.project_folder} target="project folder" />
      </div>
    );
  }
  // Active: branch in mono muted, git-branch icon, tooltip = absolute path.
  if (task.worktree_path) {
    return (
      <div className="flex min-w-0 items-center gap-1">
        {task.adopted && (
          <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground" title="This task uses your original folder. Kamacu keeps it when you delete the task.">
            Original folder
          </span>
        )}
        <GitBranch className="size-3 shrink-0 text-zinc-400" />
        <Tooltip>
          <TooltipTrigger asChild>
            <span className="truncate text-xs font-mono text-muted-foreground">{task.branch || "Detached HEAD"}</span>
          </TooltipTrigger>
          <TooltipContent className="max-w-[85vw] break-all font-mono">
            {task.worktree_path}
          </TooltipContent>
        </Tooltip>
        <CopyPath key={task.worktree_path} path={task.worktree_path} />
      </div>
    );
  }

  // Failed: destructive message (the message carries the color — the button
  // is standard outline, never red).
  if (task.worktree_error) {
    return (
      <div className="flex min-w-0 items-center gap-2">
        <span
          role="alert"
          className="line-clamp-3 text-xs text-red-400 [overflow-wrap:anywhere]"
          title={task.worktree_error}
        >
          Couldn't create a worktree: {task.worktree_error}
        </span>
        <Button variant="outline" size="sm" disabled={creating} onClick={onCreate}>
          {creating ? "Creating…" : "Retry creation"}
        </Button>
      </div>
    );
  }

  // Absent (D-26): neutral — absence is not an error.
  return (
    <div className="flex min-w-0 items-center gap-2">
      <span className="text-xs text-muted-foreground">No worktree yet.</span>
      <Button variant="outline" size="sm" disabled={creating} onClick={onCreate}>
        {creating ? "Creating…" : "Create worktree"}
      </Button>
    </div>
  );
}
