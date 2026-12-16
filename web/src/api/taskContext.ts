import { useQuery } from "@tanstack/react-query";
import { get } from "./client";

export interface ContextEntry {
  id: string;
  scope: "global" | "workspace" | "project";
  kind: "skill" | "memory";
  path: string;
  display_name: string;
  description: string;
  available: boolean;
  preview_blocked?: boolean;
}

export function useTaskContext(taskId: number) {
  return useQuery({
    queryKey: ["task-context", taskId],
    queryFn: ({ signal }) =>
      get<{ entries: ContextEntry[]; warning?: string }>(`/api/tasks/${taskId}/context`, { signal }),
    gcTime: 0,
    staleTime: 0,
    retry: false,
  });
}

export function useContextPreview(taskId: number, id: string) {
  return useQuery({
    queryKey: ["task-context", taskId, id],
    queryFn: ({ signal }) =>
      get<{ text: string; truncated: boolean }>(`/api/tasks/${taskId}/context/${id}`, { signal }),
    gcTime: 0,
    staleTime: 0,
    retry: false,
  });
}
