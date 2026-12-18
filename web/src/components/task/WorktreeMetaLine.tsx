import { useEffect, useState } from "react";
import { Check, Copy, GitBranch } from "lucide-react";
import type { Task } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";

function CopyPath({ path }: { path: string }) {
  const [state, setState] = useState<"idle" | "copied" | "manual">("idle");
  useEffect(() => {
    if (state !== "copied") return;
    const reset = window.setTimeout(() => setState("idle"), 2000);
    return () => window.clearTimeout(reset);
  }, [state]);

  if (state === "manual") {
    return (
      <input
        readOnly
        autoFocus
        value={path}
        aria-label="Worktree path"
        className="w-40 min-w-0 rounded border bg-card p-1 font-mono text-xs"
        onFocus={(event) => event.currentTarget.select()}
        onBlur={() => setState("idle")}
      />
    );
  }
  return (
    <Button
      variant="ghost"
      size="xs"
      className="text-muted-foreground"
      aria-label={state === "copied" ? "Copied" : "Copy path to worktree"}
      title="Copy worktree path"
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(path);
          setState("copied");
        } catch {
          setState("manual");
        }
      }}
    >
      {state === "copied" ? <Check /> : <Copy />}
      <span role="status" className={state === "copied" ? undefined : "max-md:sr-only"}>
        {state === "copied" ? "Copied" : "Copy path"}
      </span>
    </Button>
  );
}

/**
 * Worktree presence meta line (D-25/D-26) — single dense row between the
 * header and the tab strip. Three states derived from task fields:
 * worktree_path set -> active branch line; worktree_error set -> failed with
 * Retry; both null -> absent with Create worktree. Copy is the verbatim
 * UI-SPEC contract.
 */
export function WorktreeMetaLine({
  task,
  onCreate,
  creating,
}: {
  task: Task;
  onCreate: () => void;
  creating: boolean;
}) {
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
