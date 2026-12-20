import type { TaskVM } from "@/api/isolation";
import { MonitoringSetup } from "@/components/settings/MonitoringSetup";
import { needsMonitoring, useMonitoringConfig } from "@/api/monitoring";
import { useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { ChevronDown, Ellipsis } from "lucide-react";
import { useTask } from "@/api/queries";
import { useGlobal } from "@/api/global";
import { useAgentStatuses } from "@/api/agents";
import { useSettings } from "@/api/settings";
import { parseCustomPrompts } from "@/lib/customPrompts";
import {
  useResumeAgent,
  useResumeGlobalAgent,
  useSpawnAgent,
  useSpawnGlobalAgent,
  useStopSession,
  type TermSession,
} from "@/api/sessions";
import { Button } from "@/components/ui/button";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { TerminalPane } from "@/components/terminal/TerminalPane";
import type { PromptInput } from "@/components/terminal/promptInput";

/**
 * Scope discriminator (16-02, research Pattern 4): the ONE prop that selects
 * task vs global behavior. "task" needs a working directory.
 * "global" (the Phase 16 Scratchpad, /global) resolves the scope-aware hooks
 * and the D-36/D-41 divergences. Scope is transparent to the terminal
 * engine — sessions are cwd-driven.
 */
export type AgentTabScope =
  | { kind: "task"; taskId: number; workspaceId?: number }
  | { kind: "global" };

/**
 * The permanent Agent tab's content (D-38..D-41, revised at checkpoint
 * 2026-06-11): pre-start empty state, running TerminalPane with the
 * Insert-description header action (task scope only — the global scope's ⋯
 * menu renders Stop alone, D-36), and the code-free exited banner
 * ("Agent session ended.") over a dimmed terminal whose single
 * "Reset session" action spawns a FRESH claude session. The pane NEVER
 * spawns — all spawning happens here from click handlers (StrictMode
 * double-spawn guard).
 */
export function AgentTab({
  scope,
  agentSession,
  description,
  seed,
  autoFocus,
  taskSpawnMutation,
  vm,
  sendingDescription = false,
}: {
  scope: AgentTabScope;
  agentSession: TermSession | undefined;
  // Task-scope Insert text (D-35/36/37): the task's description. The global
  // scope passes none — no description exists there, so that menu item
  // degrades away (D-36).
  description?: string;
  // PR-review seed: when set, expose the Send review prompt action.
  // Task scope only; selecting the action inserts and submits the prompt.
  seed?: string;
  autoFocus?: boolean;
  // Share the task page mutation so automatic startup and manual retries
  // use the same pending and error state.
  taskSpawnMutation?: ReturnType<typeof useSpawnAgent>;
  sendingDescription?: boolean;
  vm?: TaskVM;
}) {
  const isTask = scope.kind === "task";
  // Both hook sets are declared unconditionally (rules-of-hooks); the set a
  // given scope doesn't use never fires — mutations only hit the wire on
  // .mutate(). NaN disables the task query on the global branch (useTask's
  // !isNaN guard): the global pre-start reads its metadata from useGlobal().
  const taskId = isTask ? scope.taskId : Number.NaN;
  const taskSpawn = useSpawnAgent(taskId);
  const taskResume = useResumeAgent(taskId);
  const globalSpawn = useSpawnGlobalAgent();
  const globalResume = useResumeGlobalAgent();
  const spawn = isTask ? (taskSpawnMutation ?? taskSpawn) : globalSpawn;
  const resume = isTask ? taskResume : globalResume;
  // Stop is scope-blind: it targets a session id either way.
  const stopSession = useStopSession();
  const queryClient = useQueryClient();
  const promptInputRef = useRef<PromptInput | null>(null);
  const [promptError, setPromptError] = useState(false);

  function sendPrompt(text: string) {
    setPromptError(promptInputRef.current?.sendPrompt(text) !== true);
  }

  // Scope metadata from the already-shared caches — never a new round-trip:
  // the task scope reads ["task", id] (TaskPage resolved it before mounting
  // this tab — it early-returns on pending), the global scope reads the ONE
  // ["global"] query the /global shell drives (D-17; both cached app-wide).
  const { data: task } = useTask(taskId);
  const workspaceId = isTask ? scope.workspaceId : undefined;
  const monitoring = useMonitoringConfig(false, !vm?.enabled && agentSession?.status !== "running");
  const setupRequired = !vm?.enabled && needsMonitoring(monitoring.data, workspaceId);
  const { data: globalConfig } = useGlobal();
  const { data: settings } = useSettings();
  const customPrompts = isTask ? parseCustomPrompts(settings?.custom_prompts?.value) : [];

  // The server's resumable flag is the SINGLE driver for which pair renders —
  // the UI never infers resumability client-side (UI-SPEC). Read it from the
  // already-polled shared query (Phase 4 dedupe pattern; no new props): the
  // task scope finds its task's entry, the global scope the server's
  // synthesized source === "global" entry (Phase 15; taskId 0).
  const statusEntries = useAgentStatuses({ includeResumeFallback: true }).data ?? [];
  const agentStatus = isTask
      ? statusEntries.find((e) => e.taskId === scope.taskId)
      : statusEntries.find((e) => e.source === "global");
  const resumable = vm?.enabled ? vm.resume && !vm.changed : agentStatus?.resumable ?? false;
  const resumeFallback = !vm?.enabled && agentStatus?.resumeFallback;
  // Mutual exclusion: while either Resume or Reset is in flight both buttons
  // disable, preventing a double-spawn racing the one-per-task 409 gate.
  const busy = spawn.isPending || resume.isPending || sendingDescription;
  const startupError = spawn.error?.message || resume.error?.message || "Couldn't start a session. Try again.";

  // State A — pre-start (task D-40 / global D-41): no agent session has run.
  if (!agentSession) {
    // D-54b resumable pre-start: post-restart the manager has no session but
    // the server reports a resumable transcript. Same envelope as the plain
    // pre-start (centered block, py-8, gap-2; body max-w-[480px]) — offers the
    // Reset/Resume pair instead of a single Start. The server only reports
    // resumable when a working directory is assigned.
    if (resumable) {
      return (
        <div className="flex flex-col items-center gap-2 py-8 text-center">
          <h2 className="text-xl font-medium">{resumeFallback ? `Start or resume an agent` : `Agent session ended.`}</h2>
          <p className="max-w-[480px] text-sm text-muted-foreground">
            {vm?.enabled && vm.engine === "codex" ? "Resume opens the Codex session picker inside this task’s VM. Reset starts a fresh session." :
              resumeFallback ? `Resume looks for the latest Codex conversation in this directory, if one exists.` : `A previous conversation can be picked up where it left off. Reset starts a fresh session instead.`}
          </p>
          {!vm?.enabled && <MonitoringSetup workspaceId={workspaceId} />}
          <div className="flex items-center gap-2">
            <Button variant={resumeFallback ? "default" : "ghost"} disabled={busy || setupRequired} onClick={() => spawn.mutate()}>
              {spawn.isPending ? `Starting…` : resumeFallback ? `Start agent` : `Reset session`}
            </Button>
            <Button variant={resumeFallback ? "outline" : "default"} disabled={busy || setupRequired} onClick={() => resume.mutate()}>
              {resume.isPending ? `Resuming…` : `Resume session`}
            </Button>
          </div>
          {(spawn.isError || resume.isError) && !busy && (
            <span role="alert" className="text-sm break-words text-destructive">
              {startupError}
            </span>
          )}
        </div>
      );
    }

    if (isTask) {
      const hasDirectory = Boolean(task?.worktree_path || task?.project_folder);
      const branch = task?.branch ?? "";
      const cta = (
        <Button disabled={!hasDirectory || setupRequired || busy || (vm?.enabled && (!vm.access.model || vm.changed))} onClick={() => spawn.mutate()}>
          {spawn.isPending ? `Starting…` : `Start agent`}
        </Button>
      );
      return (
        <div className="flex flex-col items-center gap-2 py-8 text-center">
          <h2 className="text-xl font-medium">{`No agent session`}</h2>
          {vm?.enabled ? (
            <p className="max-w-md text-sm text-muted-foreground">
              {vm.changed ? "The saved VM has different access settings. Open the VM panel to resolve them before launching." : vm.connectionError || (vm.access.model
                ? "The agent and Bash tabs share a private VM copy. Open the VM panel to review and apply edits."
                : "Enable a model connection for this project in Settings → Isolation to run the agent. Bash works offline.")}
            </p>
          ) : task?.project_folder ? (
            <p className="text-sm text-muted-foreground">
              The agent edits files directly in the shared project folder.
            </p>
          ) : hasDirectory ? (
            <p className="text-sm text-muted-foreground">
              {`Runs the agent in this task's worktree on `}
              <span className="font-mono [overflow-wrap:anywhere]">{branch}</span>
              {`.`}
            </p>
          ) : (
            <p className="text-sm text-muted-foreground">
              {`The agent needs a worktree. Use Create worktree above.`}
            </p>
          )}
          {!vm?.enabled && <MonitoringSetup workspaceId={workspaceId} />}
          {hasDirectory ? (
            cta
          ) : (
            <Tooltip>
              <TooltipTrigger asChild>
                {/* Disabled buttons swallow pointer events — the span keeps
                    the explanation tooltip firing. */}
                <span className="inline-flex">{cta}</span>
              </TooltipTrigger>
              <TooltipContent>{`Agent sessions need a worktree`}</TooltipContent>
            </Tooltip>
          )}
          {spawn.isError && !spawn.isPending && (
            <span role="alert" className="text-sm break-words text-destructive">
              {startupError}
            </span>
          )}
        </div>
      );
    }

    // Scratchpad uses the global monitoring model and runs directly in its root.
    return (
      <div className="flex flex-col items-center gap-2 py-8 text-center">
        <h2 className="text-xl font-medium">{`No agent session`}</h2>
        <p className="text-sm text-muted-foreground">
          {`The agent runs directly in `}
          <span className="font-mono [overflow-wrap:anywhere]">{globalConfig?.root_path ?? ""}</span>
          {`.`}
        </p>
        <MonitoringSetup />
        <Button disabled={spawn.isPending || setupRequired} onClick={() => spawn.mutate()}>
          {spawn.isPending ? `Starting…` : `Start agent`}
        </Button>
        {spawn.isError && !spawn.isPending && (
          <span role="alert" className="text-sm break-words text-destructive">
            {startupError}
          </span>
        )}
      </div>
    );
  }

  // Agent ⋯ menu (D-06/D-07): folds the old standalone Insert-description
  // header button, the manual PR-review-prompt insert (D-09, no longer
  // auto-pasted on connect), and Stop into a single dropdown that supersedes
  // the pane's inline Stop button (headerMenu, D-07). Built ONLY while running;
  // when not running, agentMenu is undefined so TerminalPane's default
  // exited/not-found handling applies.
  //
  // Global scope (D-36): Insert affordances are forced false — the menu
  // renders exactly ONE item (Stop, destructive) with no separator before a
  // lone item, and no Settings shortcut joins it.
  //
  // All prompt actions paste through xterm's bracketed-paste mechanism,
  // then send a separate Enter to submit the prompt to the agent.
  const running = agentSession.status === "running";
  // Insert text items: task scope only. `description` is undefined and `seed`
  // is undefined on the global scope, so both flags are false there.
  const desc = description ?? "";
  const showInsertDescription = isTask && desc !== "" && running;
  const showInsertSeed = isTask && Boolean(seed) && running;
  const agentMenu = running ? (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="sm" aria-label="Agent actions">
          <span className="hidden md:inline">Agent actions</span>
          <ChevronDown className="hidden size-4 md:block" />
          <Ellipsis className="size-4 md:hidden" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent landmarkLabel="Agent actions" align="end" className="w-80 max-w-[calc(100vw-2rem)]">
        {(showInsertDescription || showInsertSeed || customPrompts.length > 0) && (
          <p className="px-2 py-1.5 text-xs text-muted-foreground">Select a prompt to send it immediately.</p>
        )}
        {showInsertDescription && (
          <DropdownMenuItem disabled={sendingDescription} onSelect={() => sendPrompt(desc)}>
            Send description
          </DropdownMenuItem>
        )}
        {showInsertSeed && (
          <DropdownMenuItem
            onSelect={() => sendPrompt(seed as string)}
          >
            Send review prompt
          </DropdownMenuItem>
        )}
        {(showInsertDescription || showInsertSeed) && customPrompts.length > 0 && <DropdownMenuSeparator />}
        {customPrompts.map((prompt, index) => (
          <DropdownMenuItem key={index} disabled={sendingDescription} onSelect={() => sendPrompt(prompt.text)}>
            <span className="min-w-0 flex-1 truncate" title={prompt.title}>{prompt.title}</span>
          </DropdownMenuItem>
        ))}
        {(showInsertDescription || showInsertSeed || customPrompts.length > 0) && <DropdownMenuSeparator />}
        <DropdownMenuItem
          variant="destructive"
          onSelect={() => stopSession.mutate(agentSession.id)}
        >
          {`Stop`}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  ) : undefined;

  // State B — session exists (running or exited). Exited output stays
  // frozen, readable, copyable under the banner (D-15) but renders dimmed
  // so the dead agent looks disabled (checkpoint revision).
  //
  // Keep the restart action visible during setup. The setup dialog stays
  // mounted until the user finishes, including after a model is selected.
  const restartDisabled = busy || (!vm?.enabled && monitoring.isLoading) || setupRequired;
  const restartActions = (
    <>
      {!vm?.enabled && <MonitoringSetup workspaceId={workspaceId} compact />}
      <Button variant={resumable ? "ghost" : "default"} size="sm" disabled={restartDisabled} onClick={() => spawn.mutate()}>
        {spawn.isPending ? `Resetting…` : `Reset session`}
      </Button>
      {resumable && (
        <Button size="sm" disabled={restartDisabled} onClick={() => resume.mutate()}>
          {resume.isPending ? `Resuming…` : `Resume session`}
        </Button>
      )}
      {(spawn.isError || resume.isError) && !busy && (
        <span role="alert" className="text-sm break-words text-destructive">
          {startupError}
        </span>
      )}
    </>
  );

  return (
    <TerminalPane
      autoFocus={autoFocus}
      key={agentSession.id} // a fresh session id (from Reset or Resume) remounts the pane
      sessionId={agentSession.id}
      label={`Agent`}
      status={agentSession.status}
      exitCode={agentSession.exitCode}
      exitedMessage={`Agent session ended.`} // code-free — users don't know exit codes; codes still drive dot colors
      exitedActions={restartActions}
      dimWhenExited // exited agent terminal renders visually disabled; bash panes unchanged
      showExitedClose={false} // D-38: permanent tab, no Close
      onSessionExit={() =>
        // Scoped key either way — both spellings live under the ["sessions"]
        // prefix the scope-blind hooks invalidate (16-01 hook contract).
        queryClient.invalidateQueries({
          queryKey: isTask
            ? ["sessions", scope.taskId]
            : ["sessions", "global"],
        })
      }
      onReady={(api) => {
        promptInputRef.current = api;
      }}
      headerMenu={agentMenu}
      headerActions={promptError && running ? (
        <span role="alert" className="max-w-56 text-xs text-destructive">
          Prompt not sent. Wait for the agent to be ready, then try again.
        </span>
      ) : undefined}
    />
  );
}
