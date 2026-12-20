import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { get, post, put } from "./client";
import type { TermSession } from "./sessions";
import type { Agent } from "./types";
import type { CatalogEntry } from "./taskContext";

export interface AssistantConfig {
  agent: Pick<Agent, "id" | "name" | "engine">;
  prompts: Record<number, string>;
  command_available?: boolean;
}

export function useAssistantConfig() {
  return useQuery({
    queryKey: ["assistant"],
    queryFn: () => get<AssistantConfig>("/api/assistant"),
  });
}

export function useSaveAssistant() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (config: { agent_id: number; prompt: string }) => put<AssistantConfig>("/api/assistant", config),
    onSuccess: (config) => client.setQueryData(["assistant"], config),
  });
}

export interface AssistantContext {
  items: (CatalogEntry & { owner_name: string; default: boolean })[];
  revision: string;
  selected: string[];
  use_defaults: boolean;
  unavailable?: string[];
  instructions: string;
}

const contextKey = ["assistant-context"];

export function useAssistantContext(active: boolean) {
  return useQuery({
    queryKey: contextKey,
    // Settings keeps inactive sections mounted to retain unsaved edits.
    // Scanning libraries across all projects belongs only to this section.
    enabled: active,
    queryFn: async ({ signal }) => {
      const context = await get<AssistantContext>("/api/assistant/context", { signal });
      if (!Array.isArray(context?.items) || !Array.isArray(context.selected)) {
        throw new Error("Couldn’t load the assistant context.");
      }
      return context;
    },
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
}

export function useSaveAssistantContext() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ revision, selected, use_defaults, instructions }: AssistantContext) =>
      put<AssistantContext>("/api/assistant/context", {
        expected_revision: revision, selected: use_defaults ? [] : selected, use_defaults, instructions,
      }),
    onSuccess: (context) => client.setQueryData(contextKey, context),
  });
}

const sessionKey = ["sessions", "assistant"];
type AssistantLaunch = Omit<TermSession, "prompt_delivery"> & {
  prompt_delivery?: "submitted" | "not_ready" | "uncertain";
};

export function useAssistantSession() {
  return useQuery({
    queryKey: sessionKey,
    queryFn: ({ signal }) => get<TermSession[]>("/api/sessions?scope=assistant", { signal }),
    select: (sessions) => sessions.find((session) => session.assistant),
    refetchInterval: 5000,
  });
}

export function useSpawnAssistant() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ terminalOnly, signal }: { terminalOnly: boolean; signal?: AbortSignal }) =>
      post<AssistantLaunch>("/api/sessions", { scope: "assistant", kind: "agent", terminal_only: terminalOnly }, { signal }),
    // The session events stream also refreshes this list while the startup
    // prompt is pending, so the user can already open or stop the terminal.
    onSettled: () => client.invalidateQueries({ queryKey: sessionKey }),
  });
}
