import { ChevronDown, ExternalLink, Plus } from "lucide-react";
import { useSettings } from "@/api/settings";
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
} from "@/components/ui/dropdown-menu";
import { ImportGithubIssueDialog } from "@/components/board/ImportGithubIssueDialog";
import { useEffect, useRef, useState } from "react";
import { useLocation, useNavigate, useParams } from "react-router";
import { AgentExitDialog } from "@/components/task/AgentExitDialog";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { useAgents, useProjects, useTasks } from "@/api/queries";
import { STATUSES } from "@/api/types";
import { ProjectTasks } from "@/components/board/ProjectTasks";
import { NewTaskDialog } from "@/components/board/NewTaskDialog";
import { QuotaIndicator } from "@/components/quota/QuotaIndicator";

export default function BoardPage() {
  const params = useParams();
  const projectId = Number(params.projectId);
  const location = useLocation();
  const navigate = useNavigate();
  const [exitedAgentTaskId, setExitedAgentTaskId] = useState<number | null>(() => {
    const id = location.state?.exitedAgentTaskId;
    return typeof id === "number" ? id : null;
  });
  // Consume the navigation event so refresh/back cannot reopen the prompt.
  useEffect(() => {
    if (location.state?.exitedAgentTaskId !== undefined) {
      navigate(location.pathname, { replace: true, state: null });
    }
  }, [location.state, location.pathname, navigate]);

  const { data: tasks, isLoading, isError, refetch } = useTasks(projectId);
  const { data: projects } = useProjects();
  const project = projects?.find((p) => p.id === projectId);
  // M001: hide the Claude-only QuotaIndicator when this board's project runs a
  // non-claude agent. Mirrors the TaskPage engine-awareness.
  const { data: allAgents } = useAgents();
  const projectEngine = allAgents?.find(
    (a) => a.id === (project?.agent_id ?? project?.workspace_agent_id),
  )?.engine;
  const isClaudeAgent = projectEngine === "claude";

  const [dialogOpen, setDialogOpen] = useState(false);
  const [importOpen, setImportOpen] = useState(false);
  const importTrigger = useRef<HTMLButtonElement>(null);
  const { data: settings } = useSettings();
  const githubEnabled = settings?.github_integration?.value === "on";

  // "n" opens the New Task dialog — board page only, never while typing in an
  // input/textarea/contenteditable or while any dialog is open.
  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      if (e.key !== "n" || e.metaKey || e.ctrlKey || e.altKey || e.shiftKey) {
        return;
      }
      const target = e.target;
      if (
        target instanceof HTMLElement &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.isContentEditable)
      ) {
        return;
      }
      if (document.querySelector('[role="dialog"], [role="menu"]') !== null)
        return;
      e.preventDefault();
      setDialogOpen(true);
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  return (
    <div className="flex h-full flex-col">
      <header className="flex flex-wrap items-center justify-between gap-2 px-3 py-3 md:px-6 md:py-4">
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <h1 className="truncate text-lg font-semibold tracking-tight md:text-xl">{project?.name ?? ""}</h1>
          {project?.github_repo && (
            <Button
              asChild
              variant="ghost"
              size="icon"
              className="text-muted-foreground"
            >
              <a
                href={`https://github.com/${project.github_repo}`}
                target="_blank"
                rel="noopener noreferrer"
                aria-label={`Open ${project.github_repo} on GitHub (opens in a new tab)`}
                title={`Open ${project.github_repo} on GitHub`}
              >
                <ExternalLink className="size-4" aria-hidden="true" />
              </a>
            </Button>
          )}
        </div>
        <div className="flex shrink-0 flex-wrap items-center justify-end gap-2 md:gap-3">
          {isClaudeAgent ? <QuotaIndicator /> : null}
          <div className="flex">
            <Button
              className={githubEnabled ? "rounded-r-none" : undefined}
              aria-keyshortcuts="n"
              onClick={() => setDialogOpen(true)}
            >
              <Plus /> New task <kbd aria-hidden="true" className="ml-1 hidden rounded border border-current/25 px-1 text-xs lg:inline">N</kbd>
            </Button>
            {githubEnabled && (
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    ref={importTrigger}
                    aria-label="More ways to create a task"
                    size="icon"
                    className="rounded-l-none border-l border-primary-foreground/20"
                  >
                    <ChevronDown className="size-4" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent
                  align="end"
                  className="w-64"
                  onCloseAutoFocus={(event) => {
                    if (importOpen) event.preventDefault();
                  }}
                >
                  <DropdownMenuItem
                    disabled={!project?.github_repo}
                    onSelect={() => setImportOpen(true)}
                  >
                    Import from GitHub
                  </DropdownMenuItem>
                  {!project?.github_repo && (
                    <p className="px-2 py-1 text-xs text-muted-foreground">
                      Link a GitHub repository in project settings first.
                    </p>
                  )}
                </DropdownMenuContent>
              </DropdownMenu>
            )}
          </div>
        </div>
      </header>
      {isLoading ? (
        <div className="flex min-h-0 flex-1 gap-4 overflow-x-auto px-3 pb-3 md:px-6 md:pb-6">
          {STATUSES.map((status) => (
            <div
              key={status}
              className="flex w-[calc(100vw-3rem)] min-w-0 shrink-0 flex-col gap-2 md:w-auto md:min-w-[260px] md:flex-1 rounded-xl border border-white/5 bg-sidebar p-2"
            >
              <Skeleton className="h-14 w-full" />
              <Skeleton className="h-14 w-full" />
              <Skeleton className="h-14 w-full" />
            </div>
          ))}
        </div>
      ) : isError ? (
        <div className="flex flex-1 flex-col items-center justify-center gap-3">
          <p className="text-muted-foreground">Couldn't load tasks.</p>
          <Button variant="outline" onClick={() => refetch()}>
            Retry loading
          </Button>
        </div>
      ) : (
        <ProjectTasks key={projectId} tasks={tasks ?? []} projectId={projectId} onCreate={() => setDialogOpen(true)} />
      )}
      {importOpen && githubEnabled && project?.github_repo && (
        <ImportGithubIssueDialog
          key={`${projectId}:${project.github_repo}`}
          projectId={projectId}
          repo={project.github_repo}
          restoreFocus={() => importTrigger.current?.focus()}
          onClose={() => setImportOpen(false)}
        />
      )}
      {exitedAgentTaskId !== null && (
        <AgentExitDialog
          key={`${projectId}:${exitedAgentTaskId}`}
          taskId={exitedAgentTaskId}
          projectId={projectId}
          onClose={() => setExitedAgentTaskId(null)}
        />
      )}
      <NewTaskDialog
        key={projectId}
        projectId={projectId}
        open={dialogOpen}
        onOpenChange={setDialogOpen}
      />
    </div>
  );
}
