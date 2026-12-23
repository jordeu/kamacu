import { SnoozeTask } from "@/components/task/SnoozeTask";
import { useDismissTaskCompletions } from "@/api/inbox";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Link, Navigate, useLocation, useNavigate, useParams, useSearchParams } from "react-router";
import { ArrowLeft, Ellipsis, Plus } from "lucide-react";
import { ApiError } from "@/api/client";
import { useArtifacts, useRenameArtifact, type Artifact } from "@/api/artifacts";
import { ArtifactTab } from "@/components/task/ArtifactTab";
import { RemoveArtifactDialog } from "@/components/task/RemoveArtifactDialog";
import { usePullRequestDetail } from "@/api/pullRequests";
import { useAgents, useProjects, useTask } from "@/api/queries";
import type { Task } from "@/api/types";
import { useUpdateTask } from "@/api/mutations";
import { useMoveWorkspaceTask } from "@/api/workspaceTaskMove";
import { TaskStatusDropdown } from "@/components/overview/TaskStatusDropdown";
import { useCreateWorktree } from "@/api/worktrees";
import { useAgentStatuses } from "@/api/agents";
import { useSettings } from "@/api/settings";
import {
  useDeleteSession,
  useReattachTmux,
  useRenameSession,
  useSessions,
  useSpawnSession,
  useSpawnAgent,
  useFirstPromptDelivery,
  useStopSession,
} from "@/api/sessions";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { StatusDot } from "@/components/StatusDot";
import { setActiveSession } from "@/presence/activeSessionStore";
import { WorkspaceQuota } from "@/components/quota/QuotaIndicator";
import { useTaskVM } from "@/api/isolation";
import { TaskIsolation } from "@/components/task/TaskIsolation";
import { AgentTab } from "@/components/task/AgentTab";
import { FirstPromptNotice } from "@/components/task/FirstPromptNotice";
import { AgentCommandWarning } from "@/components/AgentCommandWarning";
import { CleanupWorktreeDialog } from "@/components/task/CleanupWorktreeDialog";
import { DeleteTaskDialog } from "@/components/task/DeleteTaskDialog";
import { DescriptionTab } from "@/components/task/DescriptionTab";
import { DiffTab } from "@/components/task/DiffTab";
import { ContextTab } from "@/components/task/ContextTab";
import { TaskTabs, type TabDef } from "@/components/task/TaskTabs";
import { TaskPRLinks } from "@/components/task/TaskPRLinks";
import { WorktreeMetaLine } from "@/components/task/WorktreeMetaLine";
import { hasViewedAgentExited, type ViewedAgent } from "@/components/task/agentExit";
import { TerminalPane } from "@/components/terminal/TerminalPane";

function isTypingTarget(el: Element | null): boolean {
  if (!(el instanceof HTMLElement)) return false;
  // Covers the xterm helper textarea too — focused terminals keep Esc.
  return (
    el.tagName === "INPUT" || el.tagName === "TEXTAREA" || el.isContentEditable
  );
}

export default function TaskPage() {
  const { projectId: projectIdParam, taskId: taskIdParam } = useParams();
  const projectId = Number(projectIdParam);
  const taskId = Number(taskIdParam);
  const location = useLocation();
  const { data: task, isPending, error } = useTask(taskId);
  if (isPending) {
    return (
      <div className="mx-auto w-full max-w-[860px] space-y-4 p-4">
        <Skeleton className="h-7 w-2/3" />
        <Skeleton className="h-8 w-48" />
        <Skeleton className="h-4 w-full" />
        <Skeleton className="h-4 w-5/6" />
        <Skeleton className="h-4 w-3/4" />
      </div>
    );
  }

  // Keep the terminal mounted during a server restart. A failed background
  // refresh can still have a valid cached task. Respect explicit client errors.
  if (!task || task.id !== taskId || (error instanceof ApiError && error.status < 500)) {
    return (
      <div className="mx-auto w-full max-w-[860px] space-y-3 p-4">
        <p className="text-muted-foreground">Task not found.</p>
        <Link
          to={`/projects/${projectId}`}
          className="text-sm underline underline-offset-4 hover:text-foreground"
        >
          Back to board
        </Link>
      </div>
    );
  }

  // A task id is global, while PR details, agent settings and board links are
  // project-scoped. Resolve its owner before mounting any of those consumers.
  if (task.project_id !== projectId) {
    return (
      <Navigate
        to={`/projects/${task.project_id}/tasks/${task.id}${location.search}${location.hash}`}
        replace
        state={location.state}
      />
    );
  }
  return <TaskPageContent task={task} />;
}

function TaskPageContent({ task }: { task: Task }) {
  const projectId = task.project_id;
  const taskId = task.id;
  // Task overrides determine agent-specific controls.
  const { data: allProjects } = useProjects();
  const { data: allAgents } = useAgents();
  const project = allProjects?.find((p) => p.id === projectId);
  const activeAgentId = task.agent_id ?? project?.agent_id ?? task.workspace_agent_id ?? project?.workspace_agent_id;
  const activeAgent = allAgents?.find((agent) => agent.id === activeAgentId);
  const navigate = useNavigate();
  const location = useLocation();
  const startAgent = useSpawnAgent(taskId);
  const autoStartAttempt = useRef<number | null>(null);
  const [searchParams] = useSearchParams();
  const feedbackSession = searchParams.get("feedback_session");
  const queryClient = useQueryClient();

  const seenCompletions = useDismissTaskCompletions(task?.id);
  const artifactQuery = useArtifacts(taskId);
  const artifacts = artifactQuery.data;
  const renameArtifact = useRenameArtifact(taskId);
  const [removingArtifact, setRemovingArtifact] = useState<Artifact | null>(null);
  const updateTask = useUpdateTask(projectId);
  const updateRecurrence = useUpdateTask(projectId);
  const createWorktree = useCreateWorktree(taskId, projectId);

  // Consume the create-and-start navigation once, including under StrictMode.
  useEffect(() => {
    if (!location.state?.startAgent || !task || task.id !== taskId || autoStartAttempt.current === taskId) return;
    autoStartAttempt.current = taskId;
    navigate(location.pathname + location.search + location.hash, { replace: true, state: null });
    // Provisioning failures are already explained by the worktree banner.
    if (task.worktree_path || task.project_folder) {
      startAgent.mutate(location.state.sendDescription === true ? { sendDescription: true } : undefined);
    }
  }, [location, task, taskId, navigate, startAgent]);

  // Bash session lifecycle (D-27..D-30) — the server is tab truth (D-28).
  const {
    data: sessions,
    isFetchedAfterMount: sessionsFetched,
    isError: sessionsError,
  } = useSessions(taskId);
  const { data: vm } = useTaskVM(taskId);
  const oldMode = sessions?.find((session) =>
    vm && session.status === "running" && !!session.isolationId !== vm.enabled,
  );
  const spawn = useSpawnSession(taskId);
  const stopSession = useStopSession();
  const deleteSession = useDeleteSession();
  // Tab rename (TABS-01/02, D-03): PATCHes the session label; wired per-bash-tab
  // below (offered on every bash tab regardless of shell mode — the backend
  // handles the plain-bash/tmux persistence distinction).
  const renameSession = useRenameSession(taskId);
  // Restored tmux survivors auto-reattach invisibly (TMUX-05, D-88).
  const reattach = useReattachTmux(taskId);

  // Agent tab dot (D-50) — same query/component as the board card dot.
  const agentEntry = (useAgentStatuses().data ?? []).find(
    (e) => e.taskId === taskId,
  );

  // Global settings (shared cache) — drives the configurable PR-review seed
  // (pr_review_seed, 12-06). Unconditional hook (rules-of-hooks); read below.
  const { data: settings } = useSettings();

  // Live PR detail (12-07): re-hydrate on mount so a hard reload (cache wiped)
  // still renders the header link/author/from-branch + the seed's live title.
  // Unconditional hook (rules-of-hooks) called BEFORE the early returns; shares
  // prDetailKey with useOpenReview's open-time seed (no flicker on a normal
  // open). Enabled only for a github_pr task with a pr_number; errors leave
  // data undefined → header degrades to its task-field fallback, never breaks.
  const { data: prDetail } = usePullRequestDetail(
    projectId,
    task?.pr_number,
    taskId,
    task?.source === "github_pr",
  );

  // Newest agent session (server list is newest-first).
  const agentSession = (sessions ?? []).find((s) => s.kind === "agent");
  const delivery = useFirstPromptDelivery(taskId, agentSession?.id);

  const [activeTab, setActiveTab] = useState(
    location.state?.openDescription ? "description" : "agent",
  );
  const observedAgent = useRef<ViewedAgent | null>(null);
  useEffect(() => {
    const updateViewedAgent = () => {
      if (activeTab !== "agent" || document.visibilityState !== "visible" || !document.hasFocus()) {
        // Do not defer an exit prompt until the user returns to this window.
        observedAgent.current = null;
      } else if (sessionsFetched && task && agentSession?.status === "running") {
        // Returning to a quiet terminal may not change any query data. Restore
        // the observation on focus too, so its next exit is still handled.
        observedAgent.current = { taskId, sessionId: agentSession.id };
      }
    };
    window.addEventListener("blur", updateViewedAgent);
    window.addEventListener("focus", updateViewedAgent);
    document.addEventListener("visibilitychange", updateViewedAgent);
    return () => {
      window.removeEventListener("blur", updateViewedAgent);
      window.removeEventListener("focus", updateViewedAgent);
      document.removeEventListener("visibilitychange", updateViewedAgent);
    };
  }, [activeTab, sessionsFetched, task, taskId, agentSession]);
  useEffect(() => {
    // Ignore cached exits on revisit: only a process observed running during
    // this visit can take the user back to the board.
    if (!sessionsFetched || !task || !agentSession) return;
    const previous = observedAgent.current;
    const activelyViewing = activeTab === "agent" && document.visibilityState === "visible" && document.hasFocus();
    if (!activelyViewing) {
      observedAgent.current = null;
      return;
    }
    if (agentSession.status === "running") {
      observedAgent.current = { taskId, sessionId: agentSession.id };
      return;
    }
    observedAgent.current = null;
    if (!hasViewedAgentExited(previous, taskId, agentSession, activelyViewing)) return;
    navigate(`/projects/${projectId}`, {
      state: { exitedAgentTaskId: task.source === "manual" ? taskId : undefined },
    });
  }, [agentSession, sessionsFetched, task, taskId, projectId, navigate, activeTab]);

  // Opening a feedback link selects the Agent tab.
  useEffect(() => {
    if (!feedbackSession) return;
    const frame = requestAnimationFrame(() => setActiveTab("agent"));
    return () => cancelAnimationFrame(frame);
  }, [feedbackSession, taskId]);

  // Presence (get_user_activity / MCP): report the focused terminal session —
  // the Agent tab maps to the agent session, a session-id tab to itself, and
  // Description/Diff to none. Cleared on unmount so navigating away never
  // leaves a stale focus in the snapshot.
  const presenceSessionId =
    activeTab === "agent"
      ? agentSession?.id
      : (sessions ?? []).some((s) => s.id === activeTab)
        ? activeTab
        : undefined;
  useEffect(() => {
    setActiveSession(presenceSessionId ?? null);
  }, [presenceSessionId]);
  useEffect(() => () => setActiveSession(null), []);
  // Sessions the user × -closed: muted, removed once they leave running.
  const [closingIds, setClosingIds] = useState<Set<string>>(new Set());
  // Ids seen RUNNING during this mount (RESEARCH OQ2): a session that exits
  // on its own keeps a muted tab until banner-Close within this visit; a
  // later revisit shows running sessions only.
  const [keepExitedIds, setKeepExitedIds] = useState<Set<string>>(new Set());
  const [observedSessions, setObservedSessions] = useState<typeof sessions>();

  const [titleDraft, setTitleDraft] = useState<string | null>(null);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [cleanup, setCleanup] = useState<"menu" | "done" | null>(null);
  const moveTask = useMoveWorkspaceTask(project?.workspace_id ?? 0);
  const cancelTitleEditRef = useRef(false);
  // tmux names already reattached this mount (TMUX-05): the 5s poll keeps
  // surfacing an orphaned ghost until the live session replaces it, and
  // StrictMode double-mounts, so this ref makes the reattach spawn fire exactly
  // once per name. The backend is attach-or-create idempotent — this only
  // avoids redundant POSTs.
  const reattachedRef = useRef<Set<string>>(new Set());

  // Record running sessions as query results arrive so their tabs can
  // remain visible when a later result reports that they have exited.
  if (observedSessions !== sessions) {
    setObservedSessions(sessions);
    const newlyRunningIds = (sessions ?? [])
      .filter((s) => s.status === "running" && !keepExitedIds.has(s.id))
      .map((s) => s.id);
    if (newlyRunningIds.length > 0) {
      setKeepExitedIds(new Set([...keepExitedIds, ...newlyRunningIds]));
    }
  }

  // Auto-reattach restored tmux survivors (TMUX-05, D-88): each orphaned bash
  // ghost fires ONE reattach spawn against its persisted tmux name. The ghost
  // never renders as its own tab (filtered out of visibleSessions below); once
  // the reattach succeeds the real session appears and connects via the normal
  // WS path — indistinguishable from a tab that was always there (D-77). No
  // Resume button, no banner: the reattach is automatic and invisible.
  useEffect(() => {
    if (!sessions) return;
    for (const s of sessions) {
      if (!s.orphaned || s.kind === "agent" || !s.tmuxName) continue;
      if (reattachedRef.current.has(s.tmuxName)) continue;
      reattachedRef.current.add(s.tmuxName);
      reattach.mutate(s.tmuxName);
    }
  }, [sessions, reattach]);

  // Visible bash tabs: running sessions, plus self-exited ones kept muted
  // within this visit. User-initiated closes (closingIds) drop on exit.
  // Spawn order left-to-right: createdAt ascending, label tiebreak (the
  // server list is newest-first).
  const visibleSessions = useMemo(() => {
    return (sessions ?? [])
      .filter(
        (s) =>
          // Agents never render as closable bash tabs (D-38) — the Agent
          // tab owns them.
          s.kind !== "agent" &&
          // Restored tmux ghosts (TMUX-05) are transient reattach triggers, not
          // tabs: the real session replaces them on the next poll (D-88).
          !s.orphaned &&
          (s.status === "running" ||
            (s.status === "exited" &&
              keepExitedIds.has(s.id) &&
              !closingIds.has(s.id))),
      )
      .sort((a, b) =>
        a.createdAt === b.createdAt
          ? a.label.localeCompare(b.label)
          : a.createdAt.localeCompare(b.createdAt),
      );
  }, [sessions, keepExitedIds, closingIds]);

  // "diff" joins tabIds ONLY when a worktree exists. The disabled Diff tab
  // stays OUT of tabIds so the existing Pitfall-7 layout effect handles a
  // mid-view worktree removal for free — "diff" drops out, the effect
  // reactivates the Agent tab (the universal fallback) before paint.
  const tabIds = useMemo(
    () => [
      "agent",
      "description",
      ...(task.worktree_path ? ["diff"] : []),
      "context",
      ...(artifacts ?? []).map((artifact) => `artifact:${artifact.id}`),
      ...visibleSessions.map((s) => s.id),
    ],
    [task.worktree_path, visibleSessions, artifacts],
  );

  // Pitfall 7: a Radix Tabs value pointing at a removed tab renders blank.
  // When the active tab disappears (closing session exited via poll or 'x'
  // frame), activate its left neighbor from the previous order, else the
  // Agent tab (which can never disappear) — before paint, no blank frame.
  const prevTabIdsRef = useRef<string[]>(tabIds);
  useLayoutEffect(() => {
    const prev = prevTabIdsRef.current;
    prevTabIdsRef.current = tabIds;
    if (tabIds.includes(activeTab)) return;
    let next = "agent";
    for (let i = prev.indexOf(activeTab) - 1; i >= 0; i--) {
      if (tabIds.includes(prev[i])) {
        next = prev[i];
        break;
      }
    }
    setActiveTab(next);
  }, [tabIds, activeTab]);

  // Esc returns to the board (D-07) — always the explicit board route, never
  // history-back, because deep-linked tabs have no history. Suppressed while
  // typing in inputs/textareas/contenteditable (the xterm helper textarea IS
  // a textarea, so focused terminals keep Esc) or while any Radix
  // dialog/menu is open.
  //
  // CAPTURE phase is load-bearing: Radix's DismissableLayer closes the dialog
  // from its own document keydown listener, and in a real browser React
  // flushes that state flip (data-state → "closed") in a microtask that runs
  // before the event bubbles up to window — so a bubble-phase listener here
  // always sees the dialog already closed and navigates anyway. Capture runs
  // before Radix, while data-state is still "open". We only observe; Radix
  // still handles closing the dialog itself.
  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      if (e.key !== "Escape") return;
      if (isTypingTarget(document.activeElement)) return;
      if (e.target instanceof Element && isTypingTarget(e.target)) return;
      if (
        document.querySelector(
          '[role="dialog"][data-state="open"], [role="alertdialog"][data-state="open"], [role="menu"][data-state="open"]',
        )
      ) {
        return;
      }
      navigate(`/projects/${projectId}`);
    }
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [navigate, projectId]);

  // PR review branch (Phase 12): a source='github_pr' task renders the
  // read-only review identity. The live PR detail (title/body/author/url/
  // headRefName/commits) is seeded by useOpenReview at open time and re-fetched
  // by usePullRequestDetail on mount (12-07) so a hard reload re-hydrates it;
  // fall back to the task's own pr_* fields if absent (e.g. while the re-fetch
  // is in flight, or it errors — the header degrades, never breaks).
  const isPR = task.source === "github_pr";
  // prDetail comes from usePullRequestDetail (above) — seeded by useOpenReview
  // at open time, re-fetched on a hard reload so the header never stays blank.
  const prTitle = prDetail?.title ?? task.title;
  // D-07 seed: prefilled-not-sent on agent Start, sourced from the configurable
  // pr_review_seed setting (12-06) with <n>/<title> interpolated to the live PR.
  // A blank/whitespace-only setting → seed is undefined → AgentTab does a plain
  // Start with no injection (acceptance: empty setting = no injection).
  const seedTemplate = settings?.pr_review_seed?.value ?? "";
  const seed =
    isPR && seedTemplate.trim() !== ""
      ? seedTemplate
          .replaceAll("<n>", String(task.pr_number ?? ""))
          .replaceAll("<title>", prTitle)
      : undefined;

  function commitTitle(value: string) {
    const cancelled = cancelTitleEditRef.current;
    cancelTitleEditRef.current = false;
    setTitleDraft(null);
    if (cancelled || !task) return;
    const trimmed = value.trim();
    // Trimmed-empty reverts without saving (TASK-04).
    if (!trimmed || trimmed === task.title) return;
    updateTask.mutate({ id: task.id, title: trimmed });
  }

  // Removes a tab NOW (banner-Close on an exited session) — next active tab
  // is computed in the same update (Pitfall 7).
  function removeTab(id: string, opts?: { deleteServerSide?: boolean }) {
    setActiveTab((current) => {
      if (current !== id) return current;
      const ids = prevTabIdsRef.current;
      const idx = ids.indexOf(id);
      return idx > 0 ? ids[idx - 1] : "agent";
    });
    setKeepExitedIds((prev) => {
      const next = new Set(prev);
      next.delete(id);
      return next;
    });
    setClosingIds((prev) => {
      if (!prev.has(id)) return prev;
      const next = new Set(prev);
      next.delete(id);
      return next;
    });
    // Banner-Close frees the server-side ring buffer (mirrors TerminalPage).
    if (opts?.deleteServerSide) deleteSession.mutate(id);
  }

  // × on a running tab (D-29): stop fires immediately, tab enters the
  // closing state (muted); removal happens when the session leaves running.
  function handleCloseTab(id: string) {
    setClosingIds((prev) => new Set(prev).add(id));
    stopSession.mutate(id);
  }

  // Spawning happens ONLY from click handlers — never from effects
  // (StrictMode double-mount would double-spawn). The hook's setQueryData
  // makes the tab render immediately; activate it in the same success.
  function handleSpawn() {
    spawn.mutate(undefined, {
      onSuccess: (s) => {
        setKeepExitedIds((prev) => new Set(prev).add(s.id));
        setActiveTab(s.id);
      },
    });
  }

  const tabs: TabDef[] = [
    {
      id: "agent",
      label: "Agent",
      // D-50: same StatusDot/state source as the board card; no dot pre-start.
      leading: agentEntry ? <StatusDot entry={agentEntry} /> : undefined,
      // Switching tabs never detaches the agent WS.
      keepMounted: true,
      // NO onClose — permanent tab (D-38): stopped, never closed.
      content: (
        <div className="flex h-full min-h-0 w-full flex-col">
          {feedbackSession && agentSession?.id !== feedbackSession && <p role="status" className="mb-3 text-sm text-muted-foreground">The agent session that asked this question is no longer available. Resume the task’s agent to continue.</p>}
          {delivery && <FirstPromptNotice key={`${taskId}-${agentSession?.id}-${delivery}`} delivery={delivery} />}
          {agentSession?.status !== "running" && activeAgent?.command_available === false && (
            <AgentCommandWarning agent={activeAgent} />
          )}
          <AgentTab
            vm={vm}
            scope={{ kind: "task", taskId: task.id, workspaceId: project?.workspace_id }}
            agentSession={agentSession}
            taskSpawnMutation={startAgent}
            sendingDescription={delivery === "pending"}
            description={task.description}
            seed={seed}
            autoFocus={feedbackSession === agentSession?.id}
          />
        </div>
      ),
    },
    {
      id: "description",
      label: "Description",
      content: (
        <div className="h-full max-w-[860px] overflow-y-auto">
          <DescriptionTab
            task={task}
            projectId={projectId}
            readOnlySource={isPR ? (prDetail?.body ?? "") : undefined}
          />
        </div>
      ),
    },
    // D-64: Agent, Description, Diff, Context, Bash 1..N. Disabled (zinc-600 label +
    // tooltip) when the task has no worktree. Keep drafts and filters alive,
    // but only enable the query on activation. Task changes reset the editor.
    {
      id: "diff",
      label: vm?.enabled ? "Host diff" : "Diff",
      keepMounted: true,
      disabled: !task.worktree_path,
      disabledTooltip: task.project_folder ? "Diff is available for tasks in Git worktrees" : "The diff needs a worktree",
      content: (
        <div className="flex h-full min-h-0 w-full flex-col">
          <DiffTab
            key={task.id}
            taskId={task.id}
            active={activeTab === "diff" && !!task.worktree_path}
            session={sessionsError || !sessionsFetched ? undefined : agentSession}
          />
        </div>
      ),
    },
    {
      id: "context",
      label: "Context",
      content: <ContextTab key={task.id} taskId={task.id} projectId={task.project_id} agent={activeAgent} />,
    },
    ...(artifacts ?? []).map((artifact): TabDef => ({
      id: `artifact:${artifact.id}`,
      label: artifact.title,
      keepMounted: true,
      allowEmptyRename: false,
      renameMaxLength: 100,
      onRename: (title) => renameArtifact.mutate({ id: artifact.id, title }),
      onClose: () => setRemovingArtifact(artifact),
      closeLabel: `Remove ${artifact.title}`,
      content: <ArtifactTab artifact={artifact} active={activeTab === `artifact:${artifact.id}`} />,
    })),
    ...visibleSessions.map((s): TabDef => {
      const closing = closingIds.has(s.id);
      return {
        id: s.id,
        label: s.label,
        muted: closing || s.status === "exited",
        onClose:
          s.status === "running" && !closing
            ? () => handleCloseTab(s.id)
            : undefined,
        // Rename affordance on EVERY bash tab (D-03), but only while running:
        // an exited/closing session is gone, so a rename can't persist
        // meaningfully — mirror the onClose gate (Claude's discretion, D-02).
        onRename:
          s.status === "running" && !closing
            ? (label: string) => renameSession.mutate({ id: s.id, label })
            : undefined,
        keepMounted: true,
        // Bash content is exempt from the 860px constraint — terminal real
        // estate fills the main area below the strip (min 320px).
        content: (
          <div className="flex h-full min-h-0 w-full flex-col">
            <TerminalPane
              key={s.id}
              sessionId={s.id}
              label={s.label}
              status={s.status}
              exitCode={s.exitCode}
              onSessionExit={() =>
                queryClient.invalidateQueries({
                  queryKey: ["sessions", taskId],
                })
              }
              onClosed={() => removeTab(s.id, { deleteServerSide: true })}
              onNewTerminal={handleSpawn}
            />
          </div>
        ),
      };
    }),
  ];

  const hasDirectory = Boolean(task.worktree_path || task.project_folder);
  const canSpawn = hasDirectory && !spawn.isPending;

  const trailing = (
    <div className="flex items-center gap-2">
      <Tooltip>
        <TooltipTrigger asChild>
          {/* Disabled buttons swallow pointer events — the span keeps the
              explanation tooltip firing (D-30). */}
          <span className="inline-flex">
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label="New bash session"
              disabled={!canSpawn}
              onClick={handleSpawn}
            >
              <Plus className="size-4" />
            </Button>
          </span>
        </TooltipTrigger>
        <TooltipContent>
          {hasDirectory
            ? "New bash session"
            : "Bash sessions need a worktree"}
        </TooltipContent>
      </Tooltip>
      {spawn.isError && !spawn.isPending && (
        <span className="text-xs whitespace-nowrap text-red-500">
          {/* 409s are deliberate, human-readable conflict copy from the
              server (D-84 et al.) — render verbatim; 500s stay generic. */}
          {spawn.error instanceof ApiError && spawn.error.status === 409
            ? spawn.error.message
            : "Couldn't start a session. Try again."}
        </span>
      )}
    </div>
  );

  return (
    // Full-width working surface (Layout Contract): terminals get the whole
    // main area; header/meta span full width (UI-01) while Description prose
    // keeps its 860px island.
    <div className="flex h-full min-h-0 min-w-0 w-full flex-col gap-3 p-3 md:gap-6 md:p-4">
      <div className="w-full shrink-0 space-y-2">
        <header className="@container flex flex-wrap items-center gap-2">
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label="Back to board"
                onClick={() => navigate(`/projects/${projectId}`)}
              >
                <ArrowLeft className="size-4" />
              </Button>
            </TooltipTrigger>
            <TooltipContent>Back to board (Esc)</TooltipContent>
          </Tooltip>

          {isPR ? (
            // Read-only PR title (D-08): same box/typography as the editable
            // title so there is zero layout shift, but NOT a button — no hover
            // surface, no onClick, no Edit affordance. Reads as a label.
            <h1
              className="min-w-0 flex-1 truncate px-1 py-0.5 text-left text-base font-medium"
              title={prTitle}
            >
              {prTitle}
            </h1>
          ) : titleDraft === null ? (
            <h1 className="min-w-0 flex-1">
              <button
                type="button"
                className="block w-full truncate rounded-md px-1 py-0.5 text-left text-base font-medium hover:bg-muted/50"
                title="Edit title"
                onClick={() => setTitleDraft(task.title)}
              >
                {task.title}
              </button>
            </h1>
          ) : (
            <Input
              autoFocus
              value={titleDraft}
              className="h-8 flex-1 text-base font-medium"
              onChange={(e) => setTitleDraft(e.target.value)}
              onBlur={(e) => commitTitle(e.currentTarget.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.currentTarget.blur();
                } else if (e.key === "Escape") {
                  cancelTitleEditRef.current = true;
                  e.currentTarget.blur();
                }
              }}
            />
          )}

          <WorkspaceQuota workspaceId={project?.workspace_id} />
          <SnoozeTask key={task.id} task={task} />

          {/* ⋯ menu OMITTED for a PR review (D-10): no Delete-task, no
              Clean-up-worktree yet (Phase 13 re-adds cleanup). ↗ open-on-GitHub
              lives in the PR meta line instead. */}
          {!isPR && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon-sm" aria-label="Task actions">
                  <Ellipsis className="size-4" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="min-w-52">
                <DropdownMenuItem
                  disabled={updateRecurrence.isPending}
                  onSelect={() =>
                    updateRecurrence.mutate({ id: task.id, recurrent: !task.recurrent })
                  }
                >
                  {task.recurrent ? "Make task non-recurrent" : "Make task recurrent"}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                {/* D-31 menu path: neutral item — it opens a gated dialog;
                    `Delete task` stays the menu's only red item. */}
                {task.worktree_path && !task.adopted && (
                  <>
                    <DropdownMenuItem onSelect={() => setCleanup("menu")}>
                      Clean up worktree
                    </DropdownMenuItem>
                    <DropdownMenuSeparator />
                  </>
                )}
                <DropdownMenuItem
                  variant="destructive"
                  onSelect={() => setDeleteOpen(true)}
                >
                  Delete task
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          )}

          {/* D-08 (Phase 13): a PR review re-gains a ⋯ menu, but with ONLY
              "Clean up worktree" — no Delete task (a PR review is GitHub-synced,
              not a board task). Opens the SAME gated CleanupWorktreeDialog the
              manual menu uses (confirm/force/stop-sessions); manual semantics
              keep the row and null the worktree, so re-opening the PR
              re-provisions. Guarded on task.worktree_path: with no worktree
              there is nothing to clean up (a clean auto-removed PR has had its
              row deleted by the reaper so it never reaches here; a skipped one
              still has worktree_path set). Mirrors the non-PR menu's gate. */}
          {isPR && task.worktree_path && !task.adopted && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label="Review actions"
                >
                  <Ellipsis className="size-4" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => setCleanup("menu")}>
                  Clean up worktree
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </header>
        <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
          {!isPR && project && (
            <TaskStatusDropdown
              task={task}
              projectName={project.name}
              surface="task"
              disabled={moveTask.isPending}
              onMove={(task, status) => {
                moveTask.mutate({ task, status }, {
                  onSuccess: (updated) => {
                    if (updated.status === "done" && updated.worktree_path && !updated.adopted) setCleanup("done");
                  },
                });
              }}
            />
          )}
          {!isPR && <span className="font-mono">#{task.id}</span>}
          {vm && <TaskIsolation task={taskId} vm={vm} active={sessions?.some(s => s.status === "running") ?? false} />}
          {activeAgent && (
            <span className="min-w-0 truncate">{activeAgent.name} · {vm?.enabled ? vm.model || "VM connection" : task.model || "Agent default"}</span>
          )}
        </div>
        {oldMode && (
          <p role="status" className="text-sm font-medium text-amber-700 dark:text-amber-300">
            {oldMode.isolationId
              ? "These terminals are still in the VM. Close them before starting host sessions."
              : "These terminals still run on the host. Close them before starting isolated sessions."}
          </p>
        )}
        {moveTask.isError && (
          <p role="alert" className="text-sm text-destructive">
            Could not move task. {moveTask.error.message}
          </p>
        )}
        {updateRecurrence.isError && (
          <p role="alert" className="text-sm text-destructive">
            Could not change recurrence. {updateRecurrence.error.message}
          </p>
        )}

        {isPR ? (
          // PR meta (D-09): a single GitHub-style merge line with the clickable
          // PR number as the GitHub link — #<num> @<author> wants to merge <N>
          // commits into <base> from <head>. Lives inside the w-full shrink-0
          // header block so it never steals flex height from the tabs/terminal
          // chain (12-07 fix #6). The worktree always exists by render time, so
          // no Create/Retry affordance applies. Degrades gracefully: if prDetail
          // is absent (hard refresh on a deep link) the spans render with the
          // task-field fallbacks; head/commits may be blank — never breaks.
          <>
            <div className="flex min-w-0 flex-wrap items-center gap-1 text-xs text-muted-foreground">
              <a
                href={prDetail?.url}
                target="_blank"
                rel="noreferrer"
                aria-label={`Open PR #${task.pr_number} on GitHub`}
                className="font-medium text-muted-foreground hover:text-foreground hover:underline"
              >
                #{task.pr_number}
              </a>
              <span>@{prDetail?.author}</span>
              <span>wants to merge</span>
              <span>{prDetail?.commits}</span>
              <span>{prDetail?.commits === 1 ? "commit" : "commits"}</span>
              <span>into</span>
              <span className="font-mono">
                {prDetail?.baseRefName ?? task.pr_base_ref}
              </span>
              <span>from</span>
              <span className="font-mono">{prDetail?.headRefName}</span>
            </div>

            {/* D-09: merged/closed banner. Inline, non-blocking advisory shown
                when the PR is no longer OPEN — the discoverability path for a
                skipped (dirty/busy) or not-yet-reaped leftover worktree. Lives
                INSIDE this w-full shrink-0 header block (sibling of the merge
                line) so it never joins the tabs/terminal flex chain (12-07
                fix #6). Never a modal. Degrades: when prDetail is undefined
                (hard reload pre-hydration, or gh down) it simply doesn't render
                — the header keeps its task-field fallbacks. The clean
                auto-removed case has its row deleted by the reaper, so an open
                tab degrades to "Task not found" on the next fetch — acceptable;
                this banner serves the skipped / not-yet-reaped window. */}
            {prDetail && prDetail.state !== "OPEN" && (
              <div
                className="mt-1 flex flex-wrap items-center gap-2 rounded-md border border-amber-500/30 bg-amber-500/10 px-2 py-1 text-xs text-amber-700 dark:text-amber-400"
                role="status"
              >
                <span>
                  This PR was{" "}
                  {prDetail.state === "MERGED" ? "merged" : "closed"}.
                </span>
                {task.worktree_path && !task.adopted && (
                  <button
                    type="button"
                    className="font-medium underline underline-offset-2 hover:no-underline"
                    onClick={() => setCleanup("menu")}
                  >
                    Clean up worktree
                  </button>
                )}
              </div>
            )}
          </>
        ) : (
          <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
            <WorktreeMetaLine
              task={task}
              onCreate={() => createWorktree.mutate()}
              creating={createWorktree.isPending}
            />
            <TaskPRLinks task={task} />
          </div>
        )}
      </div>

      {seenCompletions.isError && <p role="alert" className="text-sm text-destructive">
        Could not archive completion messages. <button className="underline" onClick={seenCompletions.retry}>Retry</button>
      </p>}
      <RemoveArtifactDialog artifact={removingArtifact} taskId={taskId} onClose={() => setRemovingArtifact(null)} />
      {renameArtifact.error && <p role="alert" className="text-sm text-destructive">{renameArtifact.error.message}</p>}
      {artifactQuery.error && <p role="alert" className="text-sm text-destructive">Artifacts could not be refreshed. {artifactQuery.error.message}</p>}
      <TaskTabs
        tabs={tabs}
        value={activeTab}
        onValueChange={setActiveTab}
        trailing={trailing}
      />

      <CleanupWorktreeDialog
        open={cleanup !== null}
        onOpenChange={(open) => { if (!open) setCleanup(null); }}
        taskId={task.id}
        taskTitle={task.title}
        projectId={projectId}
        trigger={cleanup ?? "menu"}
      />

      <DeleteTaskDialog
        open={deleteOpen}
        onOpenChange={setDeleteOpen}
        taskId={task.id}
        taskTitle={task.title}
        sharedFolder={!!task.project_folder}
        projectId={projectId}
      />
    </div>
  );
}
