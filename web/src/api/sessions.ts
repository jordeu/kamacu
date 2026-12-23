import { useMutation, useMutationState, useQuery, useQueryClient } from "@tanstack/react-query";
import { del, get, patch, post } from "./client";
import type { ApiError } from "./client";

export interface TermSession {
  isolationId?: string;
  prompt_delivery?: "delivered" | "not_ready" | "uncertain";
  assistant?: boolean;
  assistantId?: string;
  id: string; // opaque uuid — NEVER parse ("" on a restored orphaned ghost)
  label: string; // "bash #3" (dev), "Bash 3" (task-scoped), "Agent" — server-assigned
  status: "running" | "exited";
  exitCode?: number;
  createdAt: string; // RFC3339
  taskId?: number; // omitted for unscoped dev sessions
  kind?: "bash" | "agent"; // session discriminator (04-02 server Info JSON)
  engine?: string; // agent engine reported by the server
  agentName?: string; // Configured agent name joined by GET /api/sessions
  agentStatus?: "working" | "idle" | "waiting" | "exited" | "error"; // agent sessions only
  exitSource?: "terminal" | "external";
  stopRequested?: boolean; // Kamacu-initiated stop (gray-dot discriminator)
  // Restored tmux survivor (TMUX-05, D-88): a DB-derived ghost (id "") the
  // server emits for a tmux session that outlived a Kamacu restart. orphaned
  // is the "needs a one-shot reattach spawn" signal; tmuxName carries the name
  // to reattach against. Both absent on every real, live session — tmux stays
  // invisible (D-77).
  orphaned?: boolean;
  tmuxName?: string;
  // Mirrors session.Info.Global (session.go:73): true on global-scope
  // sessions — the orphaned global tmux ghosts are synthesized with it after
  // a restart (sessions.go). Type-honesty only, not load-bearing for
  // rendering: the ?scope=global list is already all-global.
  global?: boolean;
}

// An event refresh can finish before the spawn response. Keep the server's
// existing entry (which may already be exited) instead of duplicating it or
// replacing it with the older spawn snapshot.
export function mergeSpawnedSession(
  old: TermSession[] | undefined,
  session: TermSession,
): TermSession[] {
  if (old?.some((entry) => entry.id === session.id)) return old;
  return [session, ...(old ?? [])];
}

export function useSessions(taskId?: number) {
  return useQuery({
    queryKey: taskId !== undefined ? ["sessions", taskId] : ["sessions"],
    queryFn: () =>
      get<TermSession[]>(
        taskId !== undefined
          ? `/api/sessions?task_id=${taskId}`
          : "/api/sessions",
      ),
    // Keeps non-attached rows' status honest (research Pattern 4)
    refetchInterval: 5000,
  });
}

export function useSpawnSession(taskId?: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () =>
      taskId !== undefined
        ? post<TermSession>("/api/sessions", { task_id: taskId })
        : post<TermSession>("/api/sessions"),
    onSettled: () => {
      if (taskId !== undefined) void queryClient.invalidateQueries({ queryKey: ["task-vm", taskId] });
    },
    onSuccess: (session) => {
      // Spawn-select race fix (Phase 2): write the fresh session into the
      // scoped cache BEFORE invalidating so the new tab renders immediately.
      if (taskId !== undefined) {
        queryClient.setQueryData<TermSession[]>(["sessions", taskId], (old) =>
          mergeSpawnedSession(old, session),
        );
      }
      // Prefix-matches the scoped ["sessions", taskId] keys too.
      queryClient.invalidateQueries({ queryKey: ["sessions"] });
    },
  });
}

// useReattachTmux fires a one-shot reattach spawn for a restored (orphaned)
// tmux survivor (TMUX-05, D-88). The mutate arg is the persisted tmux name; the
// server runs new-session -A (attach-or-create) and returns a REAL in-memory
// session (orphaned:false, real id) that replaces the ghost. No Resume button,
// no banner — the reattach is automatic and invisible (D-77 divergence from the
// agent Resume flow).
export function useReattachTmux(taskId: number) {
  const queryClient = useQueryClient();
  return useMutation<TermSession, ApiError, string>({
    mutationFn: (name: string) =>
      post<TermSession>("/api/sessions", {
        task_id: taskId,
        reattach_tmux_name: name,
      }),
    onSuccess: (session) => {
      // Same spawn-select race fix as useSpawnSession: write the real session
      // into the scoped cache so the tab attaches immediately; the next poll
      // drops the orphaned ghost (its row no longer surfaces a survivor entry
      // once the live session covers the name).
      queryClient.setQueryData<TermSession[]>(["sessions", taskId], (old) =>
        mergeSpawnedSession(old, session),
      );
      queryClient.invalidateQueries({ queryKey: ["sessions"] });
    },
  });
}

type StartOptions = { sendDescription: true } | void;

// Keep delivery feedback attached to the originating task and session, even
// when the user visits another page while the server waits for the prompt.
export function useFirstPromptDelivery(taskId: number, sessionId?: string) {
  const starts = useMutationState({
    filters: { mutationKey: ["spawn-task-agent", taskId] },
    select: ({ state }) => {
      if (!(state.variables as StartOptions)?.sendDescription) return;
      if (state.status === "pending") return "pending" as const;
      const session = state.data as TermSession | undefined;
      if (!sessionId || (session && session.id !== sessionId)) return;
      return session?.prompt_delivery ?? "uncertain";
    },
  });
  return starts.at(-1);
}

export function useSpawnAgent(taskId: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationKey: ["spawn-task-agent", taskId],
    mutationFn: (options: StartOptions) =>
      post<TermSession>("/api/sessions", {
        task_id: taskId,
        kind: "agent",
        ...(options?.sendDescription && { send_description: true }),
      }),
    onSettled: () => {
      if (taskId !== undefined) void queryClient.invalidateQueries({ queryKey: ["task-vm", taskId] });
    },
    onSuccess: (session) => {
      // Same spawn-select race fix as useSpawnSession: write the fresh
      // session into the scoped cache so the pane attaches immediately.
      queryClient.setQueryData<TermSession[]>(["sessions", taskId], (old) =>
        mergeSpawnedSession(old, session),
      );
      queryClient.invalidateQueries({ queryKey: ["sessions"] });
      // Board/tab dots appear without waiting a poll period.
      queryClient.invalidateQueries({ queryKey: ["agent-statuses"] });
      queryClient.invalidateQueries({ queryKey: ["task", taskId] });
      queryClient.invalidateQueries({ queryKey: ["tasks"] });
    },
  });
}

export function useResumeAgent(taskId: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () =>
      post<TermSession>("/api/sessions", {
        task_id: taskId,
        kind: "agent",
        resume: true,
      }),
    onSettled: () => {
      if (taskId !== undefined) void queryClient.invalidateQueries({ queryKey: ["task-vm", taskId] });
    },
    onSuccess: (session) => {
      // Same spawn-select race fix as useSpawnAgent: write the fresh session
      // into the scoped cache so the pane attaches from the mutation result.
      queryClient.setQueryData<TermSession[]>(["sessions", taskId], (old) =>
        mergeSpawnedSession(old, session),
      );
      queryClient.invalidateQueries({ queryKey: ["sessions"] });
      queryClient.invalidateQueries({ queryKey: ["agent-statuses"] });
      queryClient.invalidateQueries({ queryKey: ["task", taskId] });
      queryClient.invalidateQueries({ queryKey: ["tasks"] });
    },
  });
}

export function useStopSession() {
  const queryClient = useQueryClient();
  return useMutation<void, ApiError, string>({
    mutationFn: (id: string) => post<void>(`/api/sessions/${id}/stop`, { source: "terminal" }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["sessions"] });
    },
  });
}

// useRenameSession renames a session's display label via PATCH /api/sessions/{id}
// (TABS-01/02, D-03). The server (Plan 01) trims + caps at 200 runes, persists a
// tmux tab's label to tmux_sessions.label (survives restart), and re-derives the
// Bash N default on an empty/whitespace commit (D-05) — the returned TermSession
// already carries the resolved label, so onSuccess just mirrors it into the
// scoped cache (copying the useSpawnSession optimistic write) for an immediate
// render, then invalidates so the 5s poll stays authoritative.
export function useRenameSession(taskId: number) {
  const queryClient = useQueryClient();
  return useMutation<TermSession, ApiError, { id: string; label: string }>({
    mutationFn: ({ id, label }) =>
      patch<TermSession>(`/api/sessions/${id}`, { label }),
    onSuccess: (session) => {
      queryClient.setQueryData<TermSession[]>(["sessions", taskId], (old) =>
        old ? old.map((s) => (s.id === session.id ? session : s)) : old,
      );
      queryClient.invalidateQueries({ queryKey: ["sessions"] });
    },
  });
}

export function useDeleteSession() {
  const queryClient = useQueryClient();
  return useMutation<void, ApiError, string>({
    mutationFn: (id: string) => del(`/api/sessions/${id}`),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["sessions"] });
    },
  });
}

// --- Global-scope variants (Phase 16, GVIEW-01) --------------------------------
//
// Keyed ["sessions", "global"] — a CHILD of the ["sessions"] prefix, so every
// existing prefix invalidation (useStopSession / useDeleteSession are
// scope-blind) keeps matching the scoped list unchanged. Bodies follow the
// POST grammar shipped in Phase 15 (sessions.go): scope "global" is mutually
// exclusive with task_id. Every mutation's onSuccess mirrors the task-scoped
// contracts: the spawn-select race fix (setQueryData writing the returned
// TermSession FIRST), then the prefix invalidation; agent variants also
// invalidate ["agent-statuses"] (useSpawnAgent precedent).

/** The /global view's tab strip: the scoped list GET (?scope=global) —
 *  exactly the global sessions plus the scoped tmux reconcile (orphaned
 *  ghosts included). 5s poll parity with the task-scoped hooks. */
export function useGlobalSessions() {
  return useQuery({
    queryKey: ["sessions", "global"],
    queryFn: () => get<TermSession[]>("/api/sessions?scope=global"),
    refetchInterval: 5000,
  });
}

export function useSpawnGlobalSession() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => post<TermSession>("/api/sessions", { scope: "global" }),
    onSuccess: (session) => {
      // Spawn-select race fix, global spelling (useSpawnSession precedent).
      queryClient.setQueryData<TermSession[]>(["sessions", "global"], (old) =>
        mergeSpawnedSession(old, session),
      );
      queryClient.invalidateQueries({ queryKey: ["sessions"] });
    },
  });
}

export function useSpawnGlobalAgent() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () =>
      post<TermSession>("/api/sessions", { scope: "global", kind: "agent" }),
    onSuccess: (session) => {
      queryClient.setQueryData<TermSession[]>(["sessions", "global"], (old) =>
        mergeSpawnedSession(old, session),
      );
      queryClient.invalidateQueries({ queryKey: ["sessions"] });
      // The bar's Global · Scratchpad row appears without waiting a poll.
      queryClient.invalidateQueries({ queryKey: ["agent-statuses"] });
    },
  });
}

export function useResumeGlobalAgent() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () =>
      post<TermSession>("/api/sessions", {
        scope: "global",
        kind: "agent",
        resume: true,
      }),
    onSuccess: (session) => {
      queryClient.setQueryData<TermSession[]>(["sessions", "global"], (old) =>
        mergeSpawnedSession(old, session),
      );
      queryClient.invalidateQueries({ queryKey: ["sessions"] });
      queryClient.invalidateQueries({ queryKey: ["agent-statuses"] });
    },
  });
}

// useReattachGlobalTmux fires the one-shot reattach spawn for an orphaned
// global tmux ghost — the global spelling of useReattachTmux (TMUX-05, D-88):
// the server runs new-session -A (attach-or-create) under scope "global" and
// returns a REAL session that replaces the ghost. The mutate arg is the
// persisted tmux name.
export function useReattachGlobalTmux() {
  const queryClient = useQueryClient();
  return useMutation<TermSession, ApiError, string>({
    mutationFn: (name: string) =>
      post<TermSession>("/api/sessions", {
        scope: "global",
        reattach_tmux_name: name,
      }),
    onSuccess: (session) => {
      queryClient.setQueryData<TermSession[]>(["sessions", "global"], (old) =>
        mergeSpawnedSession(old, session),
      );
      queryClient.invalidateQueries({ queryKey: ["sessions"] });
    },
  });
}

// useRenameGlobalSession mirrors useRenameSession with cache writes keyed to
// the global list: the returned TermSession (label already resolved
// server-side) is merged into ["sessions", "global"] for an immediate
// render, then the prefix invalidation keeps the 5s poll authoritative.
export function useRenameGlobalSession() {
  const queryClient = useQueryClient();
  return useMutation<TermSession, ApiError, { id: string; label: string }>({
    mutationFn: ({ id, label }) =>
      patch<TermSession>(`/api/sessions/${id}`, { label }),
    onSuccess: (session) => {
      queryClient.setQueryData<TermSession[]>(["sessions", "global"], (old) =>
        old ? old.map((s) => (s.id === session.id ? session : s)) : old,
      );
      queryClient.invalidateQueries({ queryKey: ["sessions"] });
    },
  });
}
