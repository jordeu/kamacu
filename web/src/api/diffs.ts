import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { get, post, put } from "./client";
import type { ApiError } from "./client";

/**
 * The server computes per-file hunks against a resolved Git merge base.
 * Line.text includes the unified patch marker.
 */
export interface DiffResponse {
  worktreePath: string;
  github?: {
    repository: string;
    branch?: string;
    defaultBranch?: string;
    prNumber?: number;
    prFiles?: Record<string, string>;
    missing?: Record<string, boolean>;
  };
  base: string;
  mergeBase: string;
  feedback?: DiffFeedback;
  totals: {
    files: number;
    additions: number;
    deletions: number;
    uncommitted: number;
    unpushed: number;
  };
  files: DiffFile[];
}

export interface DiffFile {
  path: string;
  oldPath: string | null;
  status: "modified" | "new" | "deleted" | "renamed";
  binary: boolean;
  additions: number | null; // null for binary
  deletions: number | null;
  hunks: DiffHunk[];
  // Content hash of the file's current diff (plan 22-02 backend contract). The
  // Viewed toggle is keyed by task + path + hash; a new hash means the file
  // changed since it was last viewed (DIFF-04 auto-reset).
  hash: string;
  // Includes blob identity for files with no renderable line changes.
  reviewHash: string;
  // Server-persisted per-file review state (DIFF-03). Reflected on every open,
  // including after a server restart.
  viewed: boolean;
  // Commit-state markers: `uncommitted` = content not fully captured in
  // commits (staged/unstaged/untracked — the `git status` signal);
  // `unpushed` = committed content missing from the remote. Both can be true
  // at once; neither affects the Viewed hash.
  uncommitted: boolean;
  unpushed: boolean;
}

export interface DiffHunk {
  header: string;
  lines: DiffLine[];
}

export interface DiffLine {
  kind: "context" | "add" | "del";
  text: string;
}

export type Comparison = Pick<DiffResponse, "base" | "mergeBase">;

export interface DiffNote {
  path: string;
  version: string;
  side: "old" | "new" | "file";
  start: number;
  end: number;
  quote: string;
  intent: "question" | "change";
  text: string;
}

export interface DiffFeedback extends Comparison {
  files: Record<string, string>;
  notes: DiffNote[];
  sentAt: string;
  sessionId: string;
}

export function useSendDiffFeedback(taskId: number) {
  const client = useQueryClient();
  return useMutation({
    // A terminal submission is never safe to queue for reconnect or retry.
    retry: false,
    networkMode: "always",
    mutationFn: (review: Comparison & { sessionId: string; message: string; notes: DiffNote[] }) =>
      post<{ feedback: DiffFeedback; warning?: string }>(
        `/api/tasks/${taskId}/diff/feedback`,
        review,
      ),
    onSuccess: ({ feedback }) => {
      client.setQueryData<DiffResponse>(["diff", taskId], (old) => old && { ...old, feedback });
      client.invalidateQueries({ queryKey: ["sessions", taskId] });
    },
    onError: () => {
      client.invalidateQueries({ queryKey: ["diff", taskId], exact: true });
      client.invalidateQueries({ queryKey: ["sessions", taskId] });
    },
  });
}

/** Full two-sided text of one file's diff (GET /api/tasks/{id}/diff/content). */
export interface DiffContentResponse {
  status: DiffFile["status"];
  reviewHash: string;
  mergeBase: string;
  // The merge-base version (`git show <mb>:path`) — null for added files.
  oldText: string | null;
  // The worktree file on disk — the diff's new side; null for deleted files.
  newText: string | null;
}

/**
 * Shared by context expansion, the full file, range quotes and Markdown.
 * Fetch both sides only when the patch doesn't have enough context.
 */
export function useTaskDiffContent(
  taskId: number,
  file: DiffFile,
  { base, mergeBase }: Comparison,
  enabled: boolean,
) {
  const { path, reviewHash: version } = file;
  return useQuery<DiffContentResponse, ApiError>({
    queryKey: ["diff", taskId, "content", path, version, base, mergeBase],
    queryFn: ({ signal }) =>
      get<DiffContentResponse>(
        `/api/tasks/${taskId}/diff/content?${new URLSearchParams({ path, version, base, mergeBase })}`,
        { signal },
      ),
    enabled,
    retry: false,
    // Validated texts belong to one immutable pair of file versions.
    staleTime: Infinity,
  });
}

/**
 * Keep drafts mounted and refetch when Diff becomes active. During a
 * refresh, the previous patch stays readable, including on request errors.
 */
export function useTaskDiff(taskId: number, active = true) {
  return useQuery<DiffResponse, ApiError>({
    queryKey: ["diff", taskId],
    queryFn: ({ signal }) => get<DiffResponse>(`/api/tasks/${taskId}/diff`, { signal }),
    enabled: active,
  });
}

/**
 * Toggle a file's "Viewed" state (DIFF-03) against the plan 22-02 endpoint
 * PUT /api/tasks/{id}/diff/viewed (body { path, hash, viewed } → 204). Mirrors
 * the useMoveTask optimistic pattern: onMutate cancels + snapshots + flips
 * `viewed` on the matching path in the ["diff", taskId] cache; onError rolls
 * back; onSettled invalidates so the authoritative server state reconciles.
 */
export function useToggleViewed(taskId: number) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ path, hash, viewed }: { path: string; hash: string; viewed: boolean }) =>
      put<void>(`/api/tasks/${taskId}/diff/viewed`, { path, hash, viewed }),
    onMutate: async ({ path, hash, viewed }) => {
      await queryClient.cancelQueries({ queryKey: ["diff", taskId], exact: true });
      const prev = queryClient.getQueryData<DiffResponse>(["diff", taskId]);
      queryClient.setQueryData<DiffResponse>(["diff", taskId], (old) =>
        old
          ? {
              ...old,
              files: old.files.map((f) =>
                f.path === path && f.hash === hash ? { ...f, viewed } : f,
              ),
            }
          : old,
      );
      return { prev };
    },
    onError: (_error, { path, hash }, context) => {
      const prev = context?.prev?.files.find((f) => f.path === path && f.hash === hash);
      if (prev)
        queryClient.setQueryData<DiffResponse>(
          ["diff", taskId],
          (old) =>
            old && {
              ...old,
              files: old.files.map((f) =>
                f.path === path && f.hash === hash ? { ...f, viewed: prev.viewed } : f,
              ),
            },
        );
    },
    onSettled: () => {
      queryClient.invalidateQueries({ queryKey: ["diff", taskId], exact: true });
    },
  });
}
