import { useEffect, useRef, useState } from "react";
import { Link, useLocation, useNavigate, useParams } from "react-router";
import { ChevronUp, ChevronDown, Globe, Activity } from "lucide-react";
import { useAgentStatuses, type AgentStatusEntry } from "@/api/agents";
import { dotMeta, statusLabels } from "@/lib/agentStatus";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import { useIsMobile } from "@/hooks/use-mobile";
import { PendingDialog } from "./PendingDialog";
import { AudioButton } from "@/audio/AudioSharing";
import { Assistant } from "./Assistant";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";

/**
 * The Global Active Sessions Bar (SBAR-01..09) — a persistent, collapsible bar
 * pinned to the bottom of the app shell (mounted once in AppLayout, outside the
 * <Outlet/>), present on every route. It is the 4th consumer of the existing
 * useAgentStatuses() 5s poll (D-12) — no new polling hook.
 *
 * Collapsed (default, SBAR-02/03): per-state colored counts (working / waiting /
 * idle), with the waiting count amber-emphasized and pulsing ONLY when
 * > 0. Expanded (SBAR-04/05): a flat list across all projects, attention-first
 * (waiting -> working -> idle), each row a clickable [state dot · project · task/
 * PR title] navigating cross-project to that task's agent view (SBAR-06).
 *
 * D-12 flip (2026-08-28, supersedes the KEEP settlement): the Scratchpad has NO
 * list row — a row reading `Global · Scratchpad` looked like "another active
 * session". Instead an always-visible globe icon sits AHEAD of the counters;
 * clicking it opens /global. It carries the live global agent's status dot when
 * one runs, and highlights while /global is open (GINT-01's substance kept:
 * live-global visibility + click-through, without the confusing row). The list
 * and the counters are task-scoped.
 *
 * The expanded panel floats UP over content as an overlay (the whole component is
 * `fixed inset-x-0 bottom-0`), so main content and the height-sensitive xterm
 * terminals NEVER reflow or resize (D-03). Collapse state persists in
 * localStorage under a single GLOBAL key, default collapsed (SBAR-07 / D-04).
 * Only LIVE sessions appear; historical and exited entries are
 * excluded by the process-derived live flag.
 */
export function ActiveSessionsBar() {
  // --- Collapse persistence — mirror ReviewColumn exactly, GLOBAL key
  // (SBAR-07 / D-04). Absent key => collapsed (the `!== "0"` idiom); explicit
  // expand persists as "0". ---
  const storageKey = "kamacu:sessions-bar-collapsed";
  const [collapsed, setCollapsed] = useState<boolean>(
    () => localStorage.getItem(storageKey) !== "0",
  );
  const toggle = () =>
    setCollapsed((c) => {
      const next = !c;
      localStorage.setItem(storageKey, next ? "1" : "0");
      return next;
    });
  // --- Unconditional collapse used when a row is opened (SBAR-06): the expanded
  // list has served its purpose, so dismiss it and persist collapsed ("1") so the
  // state survives a reload. Distinct from `toggle`, which flips relative state. ---
  const collapse = () => {
    setCollapsed(true);
    localStorage.setItem(storageKey, "1");
  };

  // --- Outside-click auto-collapse (D-11): when expanded, a pointer press
  // anywhere outside the bar dismisses it via collapse() (persists "1"). Mirrors
  // the TaskPage document-listener idiom (add-on-mount / remove-on-cleanup). Uses
  // the `mousedown` bubble phase so nested surfaces inside the bar count as
  // "inside" via the ref-contains check — the collapsed bar's own onClick={toggle}
  // therefore keeps toggling without this listener double-firing a re-expand. The
  // effect is a no-op while already collapsed (guarded on `collapsed`), and it
  // deliberately does NOT collapse on Escape — the gesture is click-only this pass. ---
  const barRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (collapsed) return;
    function onMouseDown(e: MouseEvent) {
      if (barRef.current && !barRef.current.contains(e.target as Node)) {
        collapse();
      }
    }
    document.addEventListener("mousedown", onMouseDown);
    return () => document.removeEventListener("mousedown", onMouseDown);
  }, [collapsed]);

  // --- Data — the single existing 5s poll (D-12); no new hook. ---
  const { data } = useAgentStatuses();
  const navigate = useNavigate();
  const { taskId: openTaskId } = useParams(); // current-task highlight (D-07)
  // Global-route highlight (Pitfall 6): no taskId param exists on /global, so
  // a global row's currency is derived from the pathname instead.
  const location = useLocation();

  // Process lifetime controls membership; classification only changes the dot.
  const live = (data ?? []).filter((entry) => entry.live);

  // --- D-12 flip: the global entry is NOT a list row — it drives the globe
  // icon's status dot instead. List + counters are task-scoped. ---
  const globalLive = live.find((e) => e.source === "global");
  const taskLive = live.filter((e) => e.source !== "global");

  const working = taskLive.filter((e) => e.status === "working").length;
  const waiting = taskLive.filter((e) => e.status === "waiting").length;
  const idle = taskLive.filter((e) => e.status === "idle").length;
  const errors = taskLive.filter((e) => e.status === "error").length;
  const total = taskLive.length;
  const compact = useIsMobile(1024);

  // --- Sorted list (SBAR-05 / D-05), attention-first, STABLE within a state
  // (Array.prototype.sort is stable in modern engines, so equal-rank rows keep
  // feed order — avoids 5s jitter). ---
  const rank = {
    error: 0,
    waiting: 1,
    working: 2,
    idle: 3,
    exited: 4,
  } as const;
  const sorted = [...taskLive].sort(
    (a, b) =>
      rank[a.status as keyof typeof rank] - rank[b.status as keyof typeof rank],
  );

  const loading = data === undefined;

  // --- Globe icon (D-12 flip): the Scratchpad's single bar surface. Carries
  // the live global agent's status dot (same dotMeta palette as every other
  // status surface — never hardcoded) and highlights while /global is open.
  // dotMeta is called only when a live entry exists so the no-global case
  // costs nothing. ---
  const onGlobal = location.pathname === "/global";
  const globalDot = globalLive
    ? dotMeta({
        status: globalLive.status,
        exitCode: null,
        stopRequested: false,
      }).className
    : null;
  const globeAria = globalLive
    ? `Open the Scratchpad — global agent ${globalLive.status}`
    : "Open the Scratchpad — global session";

  // Compact counts name the button directly, even when only the digits fit.
  const attention = waiting + errors;
  const sessionLabel = total === 1 ? "session" : "sessions";
  const attentionLabel = attention === 1 ? "needs input" : "need input";
  const Chevron = collapsed ? ChevronUp : ChevronDown;
  const details = `${working} working, ${waiting} waiting, ${idle} idle, ${errors} ${errors === 1 ? "needs" : "need"} attention`;
  const action = collapsed ? "expand" : "collapse";
  const counts = loading ? "Loading" : total === 0 ? "No active sessions" : details;
  const barAriaLabel = compact && !loading ? undefined : `Active agent sessions: ${counts} — ${action}`;

  return (
    <div role="region" aria-label="Agent sessions" ref={barRef} className="fixed inset-x-0 bottom-0 z-30 flex flex-col">
      {/* Expanded panel — rendered ABOVE the collapsed bar so it floats UP over
          content (overlay; never reflows the xterm terminals, D-03). */}
      {!collapsed && (
        <div className="max-h-[50dvh] overflow-y-auto overscroll-contain md:max-h-80 border-t border-border bg-sidebar p-3 transition-[max-height,opacity] duration-150 ease-out motion-reduce:transition-none">
          {total === 0 ? (
            <div className="flex flex-col gap-1 py-6 text-center">
              <div className="text-sm text-muted-foreground">
                No active sessions
              </div>
              <div className="text-xs text-muted-foreground">
                Agent sessions appear here while their terminals are open.
              </div>
            </div>
          ) : (
            <div className="flex flex-col gap-0.5">
              {sorted.map((entry) => (
                <SessionRow
                  // Keyed by sessionId (P6). Empty sessionIds occur only on
                  // DB-derived exited rows, which the live flag excludes
                  // before render — live rows always carry unique
                  // sessionIds (16-RESEARCH Pitfall 5).
                  key={entry.sessionId}
                  entry={entry}
                  isCurrent={String(entry.taskId) === openTaskId}
                  onOpen={() => {
                    navigate(
                      `/projects/${entry.projectId}/tasks/${entry.taskId}`,
                    );
                    collapse();
                  }}
                />
              ))}
            </div>
          )}
        </div>
      )}

      {/* Separate actions so keyboard users can reach the counts, links and menu independently. */}
      <div
        data-slot="sessions-bar"
        className="flex h-[calc(2.75rem+env(safe-area-inset-bottom))] pb-[env(safe-area-inset-bottom)] md:h-9 md:pb-0 items-center sm:gap-2 border-t border-border bg-sidebar px-1 sm:px-3"
      >
        <Assistant />
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={globeAria}
          title="Scratchpad"
          onClick={() => navigate("/global")}
          className={cn(
            "text-muted-foreground",
            onGlobal && "bg-sidebar-accent text-sidebar-accent-foreground",
          )}
        >
          <span className="relative inline-flex">
            <Globe className="size-3.5" />
            {globalDot && (
              <span
                aria-hidden="true"
                className={cn(
                  "absolute -right-1 -top-1 size-1.5 rounded-full",
                  globalDot,
                )}
              />
            )}
          </span>
        </Button>
        <Tooltip>
          <TooltipTrigger asChild>
            <Button asChild variant="ghost" size="icon-sm"
              className={cn("text-muted-foreground", location.pathname === "/activity" && "bg-sidebar-accent text-sidebar-accent-foreground")}>
              <Link to="/activity" aria-label="Activity" aria-current={location.pathname === "/activity" ? "page" : undefined}>
                <Activity className="size-3.5" aria-hidden="true" />
              </Link>
            </Button>
          </TooltipTrigger>
          <TooltipContent side="top">Activity</TooltipContent>
        </Tooltip>
        <button
          type="button"
          aria-expanded={!collapsed}
          aria-label={barAriaLabel}
          aria-description={compact && total ? details : undefined}
          onClick={toggle}
          className="@container flex h-full min-w-0 flex-1 cursor-pointer items-center gap-1 overflow-x-auto rounded-md focus-visible:outline-2 focus-visible:outline-ring sm:gap-2 [scrollbar-width:none]"
        >
          {loading ? (
            <Skeleton className="h-3 w-24" />
          ) : compact ? (
            <span className="flex flex-col items-start gap-x-3 whitespace-nowrap text-xs font-medium text-muted-foreground tabular-nums @min-[12rem]:flex-row">
              <span className="sr-only">Active agent sessions: </span>
              <span>
                {total}<span className="@max-[5rem]:sr-only"> {sessionLabel}</span>
              </span>{" "}
              {attention > 0 && (
                <span className="text-amber-400">
                  {attention}<span className="@max-[7rem]:sr-only"> {attentionLabel}</span>
                  <span aria-hidden="true" className="@min-[7rem]:hidden">!</span>
                </span>
              )}
              <span className="sr-only"> — {action}</span>
            </span>
          ) : total === 0 ? (
            <span className="shrink-0 whitespace-nowrap text-xs text-muted-foreground">
              No active sessions
            </span>
          ) : (
            <>
              {/* Working count */}
              <CountGroup status="working" count={working} />{" "}
              {/* Waiting count — amber-emphasized + pulsing ONLY when > 0 */}
              <CountGroup status="waiting" count={waiting} />{" "}
              {/* Idle count */}
              <CountGroup status="idle" count={idle} />{" "}
              {errors > 0 && <CountGroup status="error" count={errors} />}
            </>
          )}
          {/* Share the count's tap target when a separate chevron would crowd out the count. */}
          <Chevron className="size-3.5 shrink-0 text-muted-foreground sm:hidden" />
        </button>

        <AudioButton />
        {/* Chevron — up = will expand (collapsed), down = will collapse. */}
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={
            collapsed ? "Expand active sessions" : "Collapse active sessions"
          }
          aria-expanded={!collapsed}
          onClick={toggle}
          className="text-muted-foreground max-sm:hidden"
        >
          <Chevron className="size-3.5" />
        </Button>
        <PendingDialog />
      </div>
    </div>
  );
}

/**
 * A single collapsed-bar count group: a state dot + the numeric count. The
 * waiting group gets the amber chip treatment (mirroring ProjectSidebar) ONLY
 * when count > 0; otherwise it renders with the same muted treatment as the
 * working/idle groups. All dot colors come from dotMeta() — never hardcoded.
 */
function CountGroup({
  status,
  count,
}: {
  status: "working" | "waiting" | "idle" | "error";
  count: number;
}) {
  const { className: dotClassName, tooltip } = dotMeta({
    status,
    exitCode: null,
    stopRequested: false,
  });
  const waitingEmphasis = status === "waiting" && count > 0;
  return (
    <span
      aria-label={`${count} ${tooltip.toLowerCase()}`}
      className={cn(
        "inline-flex shrink-0 items-center gap-1 text-xs font-medium tabular-nums",
        waitingEmphasis ? "text-amber-400" : "text-muted-foreground",
      )}
    >
      <span className={cn("size-2 rounded-full", dotClassName)} />
      {count} <span>{status === "error" ? count === 1 ? "needs attention" : "need attention" : status}</span>
    </span>
  );
}

/**
 * A single expanded-list row: [state dot · project name · task/PR title]. The
 * whole row is the click target (SBAR-06). PR-review rows (source==='github_pr')
 * append a muted #<n> identifier badge (D-06). The current open task's row is
 * subtly highlighted, non-chromatic (D-07).
 */
function SessionRow({
  entry,
  isCurrent,
  onOpen,
}: {
  entry: AgentStatusEntry;
  isCurrent: boolean;
  onOpen: () => void;
}) {
  const { className: dotClassName, tooltip } = dotMeta(entry);
  return (
    <button
      type="button"
      aria-description={tooltip}
      onClick={onOpen}
      className={cn(
        "flex min-h-11 items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm cursor-pointer hover:bg-muted/50 md:min-h-9",
        isCurrent && "bg-sidebar-accent text-sidebar-accent-foreground",
      )}
    >
      <span
        title={tooltip}
        className={cn("size-2 rounded-full shrink-0", dotClassName)}
      />
      <span className="flex min-w-0 flex-1 flex-col items-start gap-x-3 md:flex-row md:items-center">
        <span className="w-full truncate text-xs text-muted-foreground md:w-40 md:shrink-0 md:text-sm">
          {entry.projectName}
        </span>
        <span className="w-full min-w-0 truncate md:flex-1" title={entry.taskTitle}>
          {entry.taskTitle}
        </span>
      </span>
      {entry.source === "github_pr" && entry.prNumber != null && (
        <span className="shrink-0 rounded-full bg-card px-1.5 text-xs font-medium text-muted-foreground tabular-nums">
          #{entry.prNumber}
        </span>
      )}
      <span className={cn(
        "shrink-0 text-xs text-muted-foreground md:w-32",
        entry.status === "waiting" && "text-amber-300",
        entry.status === "error" && "text-red-400",
      )}>
        {statusLabels[entry.status]}
      </span>
    </button>
  );
}
