import type { AgentStatusEntry } from "@/api/agents";

const rank = { error: 0, waiting: 1, working: 2, idle: 3, exited: 4 };

// Keep both views in feed order within each state. Process lifetime decides
// membership, and the Scratchpad has its own shortcut in the bar.
export function activeTaskSessions(entries: AgentStatusEntry[] = []) {
  return entries
    .filter((entry) => entry.live && entry.source !== "global")
    .sort((a, b) => rank[a.status] - rank[b.status]);
}

export const statusLabels = {
  working: "Working",
  idle: "Idle",
  waiting: "Waiting for input",
  error: "Needs attention",
  exited: "Exited",
} satisfies Record<AgentStatusEntry["status"], string>;

/** Pure status → presentation mapping (D-43). Stop-initiated exits (e.g.
 *  code 143) render GRAY, not red — only the color softens; the tooltip
 *  always shows the real exit code (research OQ4). */
export function dotMeta(
  entry: Pick<AgentStatusEntry, "status" | "exitCode" | "stopRequested" | "monitor">,
): { className: string; tooltip: string } {
  const meta = activityMeta(entry);
  if (entry.monitor?.health === "unavailable") {
    meta.tooltip += ` · Monitoring unavailable${entry.monitor.detail ? `: ${entry.monitor.detail}` : ""}`;
  }
  return meta;
}

function activityMeta(entry: Pick<AgentStatusEntry, "status" | "exitCode" | "stopRequested">): {
  className: string;
  tooltip: string;
} {
  switch (entry.status) {
    case "error":
      return { className: "bg-red-500", tooltip: "Agent needs attention" };
    case "working":
      return { className: "bg-green-500", tooltip: "Working" };
    case "waiting":
      return {
        className: "bg-amber-400 animate-pulse motion-reduce:animate-none",
        tooltip: "Waiting for input",
      };
    case "idle":
      return { className: "bg-zinc-400", tooltip: "Idle" };
    case "exited":
      if (entry.exitCode === null && !entry.stopRequested) {
        // Post-restart DB-derived entry (D-57 / Pitfall 3): a resumable past
        // session the manager no longer knows about. Muted exited gray with a
        // code-free tooltip — never red, never "code null". No new dot states,
        // no pulse, no badge.
        return { className: "bg-zinc-600", tooltip: `Exited` };
      }
      return {
        className: entry.exitCode === 0 || entry.stopRequested ? "bg-zinc-600" : "bg-red-500",
        tooltip: `Exited (code ${entry.exitCode})`,
      };
  }
}
