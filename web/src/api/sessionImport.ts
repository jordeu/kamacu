import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { get, post } from "./client";
import type { Agent } from "./types";

export type Engine = Exclude<Agent["engine"], "custom">;

export interface DetectedAgent {
  engine: Engine;
  name: string;
  installed: boolean;
  in_use: boolean;
  recent_count: number;
  last_used: string | null;
  is_default: boolean;
}

export interface RecentSession {
  engine: Engine;
  session_id: string;
  cwd: string;
  branch: string;
  recorded_branch?: string;
  first_prompt: string;
  summary: string;
  last_activity: string;
}

export interface ProposedProject {
  project_id?: number;
  workspace_id?: number;
  name: string;
  repo?: string;
  repo_path?: string;
  sessions: RecentSession[];
}

export interface ImportProposal {
  agents: DetectedAgent[];
  suggested_default: Engine | "";
  projects: ProposedProject[];
  already_imported: number;
  skipped: number;
  warnings?: string[];
}

interface ImportRequest {
  sessions: {
    engine: Engine;
    session_id: string;
    expected_cwd: string;
    expected_branch: string;
  }[];
  workspace_id?: number;
  workspace_name?: string;
  default_engine?: Engine | "";
  complete_setup: boolean;
}

interface ImportResult {
  workspace_id: number;
  projects_created: number;
  tasks: { task_id: number; project_id: number; workspace_id: number; existing: boolean }[];
}

export function useSetupStatus(enabled = true) {
  return useQuery({
    queryKey: ["setup"],
    queryFn: () => get<{ needed: boolean }>("/api/setup"),
    enabled,
  });
}

export function useRecentSessions(days: number) {
  return useQuery({
    queryKey: ["session-import", days],
    queryFn: ({ signal }) => get<ImportProposal>(`/api/session-import?days=${days}`, { signal }),
    // Prompt excerpts only belong to the open review.
    gcTime: 0,
    retry: false,
  });
}

export function useImportSessions() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (body: ImportRequest) => post<ImportResult>("/api/session-import", body),
    onSuccess: async () => {
      client.setQueryData(["setup"], { needed: false });
      await Promise.all(
        ["projects", "workspaces", "agents", "tasks", "agent-statuses"].map((key) =>
          client.invalidateQueries({ queryKey: [key] }),
        ),
      );
    },
  });
}
