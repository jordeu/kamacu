import { useQuery } from "@tanstack/react-query";
import { get } from "./client";

export interface AgentStatusEntry {
  monitor?: {
    state: string;
    health: string;
    detail?: string;
    observed_at?: string;
  };
  live: boolean; // The terminal process is open, independent of detected status.
  taskId: number;
  projectId: number;
  sessionId: string;
  status: "working" | "idle" | "waiting" | "exited" | "error"; // All engines share terminal-derived status.
  exitCode: number | null;
  stopRequested: boolean;
  resumable: boolean;
  resumeFallback?: boolean;
  prNumber: number | null; // null for source='manual' (D-15)
  // "global" = the Scratchpad agent entry the server synthesizes since
  // Phase 15 (agents.go — taskId 0, "Scratchpad"/"Global" labels). The only
  // runtime branch on this field is the PR badge (=== "github_pr"), which a
  // global value flows through harmlessly (Pitfall 7 audit).
  source: "manual" | "github_pr" | "global";
  taskTitle: string; // tasks.title — bar row label (SBAR-10)
  projectName: string; // projects.name — bar row label (SBAR-10)
}

// Codex can look for a conversation by directory even in a brand new worktree.
// Only the start/resume chooser needs this hint. Keep actual exits, including
// those with a known session ID and conversations recovered after a restart.
function knownAgentSessions(entries: AgentStatusEntry[]) {
  return entries.filter((entry) => !(entry.resumeFallback && entry.status === "exited" && !entry.sessionId));
}

/** Card dots and the start/resume chooser share one status poll. */
export function useAgentStatuses({ includeResumeFallback = false } = {}) {
  return useQuery({
    queryKey: ["agent-statuses"],
    queryFn: () => get<AgentStatusEntry[]>("/api/agents/status"),
    select: includeResumeFallback ? undefined : knownAgentSessions,
    refetchInterval: 5000, // UI-SPEC: waiting surfaces within 5s
  });
}
