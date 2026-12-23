import { useEffect } from "react";
import { Minimize2, SquareTerminal } from "lucide-react";
import { useAgentStatuses } from "@/api/agents";
import { useSessionInbox } from "@/api/inbox";
import { useProjects } from "@/api/queries";
import { useSessions } from "@/api/sessions";
import { AudioButton } from "@/audio/AudioSharing";
import { useAudioSharing } from "@/audio/useAudioSharing";
import { KamacuMark } from "@/components/brand/KamacuMark";
import { SessionCard } from "@/components/sessions/SessionCard";
import { Button } from "@/components/ui/button";
import { useRequiredFrontend } from "@/frontends/context";
import { activeTaskSessions, dotMeta } from "@/lib/agentStatus";
import { useIsCatchUpOpen } from "@/lib/useCatchUp";
import { useInboxFavicon } from "@/lib/useInboxFavicon";
import { cn } from "@/lib/utils";

export default function ActiveSessionsPage() {
  const { sessionsBar: { minimize }, assistantOpen } = useRequiredFrontend();
  const catchUpOpen = useIsCatchUpOpen();
  const audio = useAudioSharing();
  const statuses = useAgentStatuses();
  const sessions = useSessions();
  const projects = useProjects();
  const inbox = useSessionInbox();
  useInboxFavicon(inbox.data?.length);

  useEffect(() => {
    if (assistantOpen || catchUpOpen) return;
    function onKeyDown(event: KeyboardEvent) {
      // A confirmation dialog or PR preview gets the first Escape.
      if (event.key !== "Escape" || event.defaultPrevented || event.repeat || event.isComposing) return;
      if (document.querySelector('[role="alertdialog"], [role="dialog"]')) return;
      event.preventDefault();
      minimize();
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [assistantOpen, catchUpOpen, minimize]);

  const entries = activeTaskSessions(statuses.data);
  const bySession = new Map(sessions.data?.map((session) => [session.id, session]));
  const byProject = new Map(projects.data?.map((project) => [project.id, project]));
  const questions = inbox.data?.filter((item) =>
    item.status === "pending" && item.kind !== "completion" && item.origin !== "notification",
  );
  const failed = [statuses, sessions, inbox].filter((query) => query.isError);

  return (
    <div className="flex h-full min-h-0 flex-col text-[clamp(0.875rem,1.05vw,2.25rem)]">
      <header className="flex shrink-0 flex-wrap items-center gap-x-[1.5em] gap-y-2 border-b bg-sidebar px-[1.4em] pb-[1em] pt-[calc(1em+env(safe-area-inset-top))] max-sm:px-3">
        <div className="flex items-center gap-[0.5em]">
          <KamacuMark className="size-[2.25em]" />
          <h1 className="text-[1.5em] font-semibold tracking-tight">Active sessions</h1>
          {statuses.data && <span className="rounded-md bg-muted px-[0.5em] py-[0.125em] font-semibold tabular-nums">{entries.length}</span>}
        </div>
        {!!entries.length && (
          <ul aria-label="Session totals" className="flex flex-wrap gap-x-[1.2em] gap-y-1 text-muted-foreground max-lg:order-last max-lg:w-full">
            {(["error", "waiting", "working", "idle"] as const).map((status) => {
              const count = entries.filter((entry) => entry.status === status).length;
              return count > 0 && (
                <li key={status} className="flex items-center gap-[0.45em]">
                  <span className={cn("size-[0.6em] rounded-full", dotMeta({ status, exitCode: null, stopRequested: false }).className)} />
                  <span><strong className="font-semibold tabular-nums text-foreground">{count}</strong>{" "}
                    {status === "error" ? (count === 1 ? "needs attention" : "need attention") : status}
                  </span>
                </li>
              );
            })}
          </ul>
        )}
        <div className="ml-auto flex items-center gap-2">
          {audio && audio.phase !== "off" && <AudioButton compact />}
          <Button
            variant="outline"
            aria-label="Minimize active sessions"
            aria-keyshortcuts="Escape"
            title="Minimize active sessions (Esc)"
            onClick={minimize}
            className="h-[2.5em] gap-[0.5em] text-[1em] sm:px-[0.8em]"
          >
            <Minimize2 className="size-[1.15em]" />
            <span className="max-sm:hidden">Minimize</span>
          </Button>
          <kbd aria-hidden="true" className="rounded border px-1 text-[0.8em] text-muted-foreground max-md:hidden">Esc</kbd>
        </div>
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-[1.4em] pb-[calc(1.4em+env(safe-area-inset-bottom))] max-sm:px-3">
        {failed.length > 0 && (
          <div role="alert" className="mb-4 flex flex-wrap items-center gap-3 text-amber-300">
            {statuses.isError
              ? statuses.data ? "Couldn’t refresh active sessions. Showing the last known status." : "Couldn’t load active sessions."
              : "Some session details couldn’t be refreshed."}
            <Button variant="outline" onClick={() => failed.forEach((query) => void query.refetch())}>Retry</Button>
          </div>
        )}
        {statuses.isPending && <p role="status" className="text-muted-foreground">Loading active sessions…</p>}
        {statuses.isSuccess && !entries.length && (
          <div className="grid h-full place-content-center justify-items-center gap-2 text-center">
            <SquareTerminal className="mb-2 size-[2.5em] text-muted-foreground" />
            <h2 className="text-[1.3em] font-semibold">No active sessions</h2>
            <p className="text-muted-foreground">Start an agent from a task to see it here.</p>
          </div>
        )}
        <div className="grid grid-cols-1 gap-[1em] md:grid-cols-2 xl:grid-cols-3">
          {entries.map((entry) => (
            <SessionCard
              key={entry.sessionId}
              entry={entry}
              session={bySession.get(entry.sessionId)}
              project={byProject.get(entry.projectId)}
              question={questions?.find((item) => item.session_id === entry.sessionId && item.task_id === entry.taskId)}
              now={statuses.dataUpdatedAt}
            />
          ))}
        </div>
      </div>
    </div>
  );
}
