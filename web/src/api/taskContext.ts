import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, get } from "./client";

export interface ContextEntry {
  id: string;
  source_id: string;
  inclusion: "legacy" | "always" | "dynamic";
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
    queryFn: ({ signal }) => get<TaskContext>(`/api/tasks/${taskId}/context`, { signal }),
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

export interface TaskContext {
  entries: ContextEntry[];
  warning?: string;
  decision?: {
    mode: "legacy" | "dynamic";
    reason: string;
    initial_provisioning?: "ready" | "unavailable" | "failed";
    selection_supplied: boolean;
    route: string;
    option_count: number;
    selected_count: number;
    always_count: number;
  };
  uses_defaults: boolean;
  template_revision?: string;
  next_dynamic_context?: string[];
}

export type Scope = ContextEntry["scope"];
export interface Owner {
  scope: Scope;
  owner_id?: number;
}
export interface CatalogEntry {
  id: string;
  scope: Scope;
  owner: number;
  name: string;
  display_name: string;
  description: string;
  kind: "memory" | "skill";
}

export interface ContextRule extends CatalogEntry {
  default: boolean;
  inclusion: "always" | "dynamic";
  available: boolean;
  locked: boolean;
  required_by?: Owner[];
  local_required: boolean;
  overridden_by?: string;
  problem?: string;
  customized?: boolean;
}

export interface ContextPolicy extends Owner {
  name: string;
  mode: "legacy" | "dynamic";
  revision: string;
  entries: ContextRule[];
  missing?: (Owner & { source_id: string })[];
}

export interface SourceCoverage {
  project_id: number;
  name: string;
  mode: "legacy" | "dynamic";
  available: boolean;
  inclusion: "always" | "dynamic";
  overridden_by?: string;
}

export interface PolicyChange {
  source_id: string;
  action: "require" | "clear_requirement" | "dynamic";
}

export interface PolicyEdit extends Owner {
  expected_revision: string;
  enabled?: boolean;
  changes: PolicyChange[];
}

export interface PolicyPreview {
  preview_id?: string;
  expires_at?: number;
  policy: ContextPolicy;
  unchanged_siblings?: { project_id: number; name: string }[];
  affected: {
    project_id: number;
    name: string;
    before_mode: string;
    after_mode: string;
    added_always: string[];
    removed_always: string[];
    added_dynamic: string[];
    removed_dynamic: string[];
    newly_automatic: string[];
    no_longer_automatic: string[];
    before_count: number;
    after_count: number;
  }[];
  unchanged: number;
}

export interface DynamicCatalog {
  mode: "legacy" | "dynamic";
  revision?: string;
  always_skills: number;
  always_memories: number;
  items: CatalogEntry[];
  unavailable?: string[];
}

export function useDynamicContext(projectId: number, open: boolean) {
  return useQuery({
    queryKey: ["dynamic-context", projectId],
    enabled: open,
    queryFn: async ({ signal }): Promise<DynamicCatalog> => {
      const result = await get<DynamicCatalog | CatalogEntry[]>(
        `/api/projects/${projectId}/context?view=dynamic`,
        { signal },
      );
      // Older servers return their full catalog and ignore the view parameter.
      if (Array.isArray(result)) return { mode: "legacy", items: [], always_skills: 0, always_memories: 0 };
      if (
        result.mode === "legacy" ||
        (result.mode === "dynamic" && result.revision && Array.isArray(result.items))
      )
        return result;
      throw new Error("Couldn’t determine the project’s context mode.");
    },
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    retry: false,
    gcTime: 0,
    staleTime: 0,
  });
}

export function scopeParams(owner: Owner) {
  const params = new URLSearchParams({ scope: owner.scope });
  if (owner.owner_id != null) params.set("owner_id", String(owner.owner_id));
  return params;
}

export function useContextPolicy(owner: Owner, enabled = true) {
  const params = scopeParams(owner).toString();
  return useQuery({
    queryKey: ["context-policy", params],
    queryFn: ({ signal }) => get<ContextPolicy>(`/api/context/policy?${params}`, { signal }),
    enabled,
    gcTime: 0,
    staleTime: 0,
    retry: false,
    refetchOnReconnect: false,
    refetchOnWindowFocus: false,
  });
}

export function useSourceCoverage(entry: CatalogEntry) {
  const params = scopeParams({ scope: entry.scope, owner_id: entry.owner || undefined });
  params.set("source_id", entry.id);
  return useQuery({
    queryKey: ["context-policy", params.toString()],
    queryFn: ({ signal }) =>
      get<{ coverage?: SourceCoverage[] }>(`/api/context/policy?${params}`, { signal }),
    staleTime: 30_000,
    retry: false,
  });
}

export function boardWrite<T>(method: "POST" | "PUT", path: string, body: unknown) {
  return api<T>(path, { method, headers: { "X-Kamacu-Client": "board" }, body: JSON.stringify(body) });
}

export function useEditPolicy() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (edit: PolicyEdit & { preview_id?: string }) =>
      edit.preview_id
        ? boardWrite<PolicyPreview>("PUT", "/api/context/policy", edit)
        : boardWrite<PolicyPreview>("POST", "/api/context/policy/preview", edit),
    onSuccess: (result, edit) => {
      if (!edit.preview_id) return;
      client.setQueryData(["context-policy", scopeParams(edit).toString()], result.policy);
      void client.invalidateQueries({ queryKey: ["context-policy"] });
      void client.invalidateQueries({ queryKey: ["dynamic-context"] });
    },
  });
}

export function useSetRecurringContext(taskId: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (body: {
      dynamic_context: string[];
      context_revision: string;
      expected_template_revision: string;
    }) => boardWrite("PUT", `/api/tasks/${taskId}/context/recurrence`, body),
    onSuccess: () => client.invalidateQueries({ queryKey: ["task-context", taskId] }),
  });
}

interface InventoryPage {
  items: { id: string; content_revision?: string; bundled_revision?: string }[];
  next_cursor?: string;
}

export function useCreatorComparison(sourceId: string) {
  return useQuery({
    queryKey: ["creator-comparison", sourceId],
    retry: false,
    staleTime: 0,
    gcTime: 0,
    queryFn: async ({ signal }) => {
      const bundledId = "global/skill/new-task";
      const params = new URLSearchParams({ kind: "skill", limit: "100" });
      let installed: string | undefined;
      let bundled: string | undefined;
      for (;;) {
        const page = await get<InventoryPage>(`/api/context/sources?${params}`, { signal });
        installed ??= page.items.find((e) => e.id === sourceId)?.content_revision;
        bundled ??= page.items.find((e) => e.id === bundledId)?.bundled_revision;
        if ((installed && bundled) || !page.next_cursor) break;
        params.set("cursor", page.next_cursor);
      }
      if (!installed || !bundled) throw new Error("One of the skill copies is unavailable for preview.");
      async function read(id: string, revision: string, variant: "current" | "bundled") {
        const q = new URLSearchParams({ source_id: id, content_revision: revision, variant });
        const page = await get<{ text: string; truncated: boolean }>(`/api/context/skill?${q}`, { signal });
        if (page.truncated)
          throw new Error(
            "This skill exceeds the 64 KiB comparison limit. Use get_skill_source in MCP to read all pages.",
          );
        return page.text;
      }
      const [current, original] = await Promise.all([
        read(sourceId, installed, "current"),
        read(bundledId, bundled, "bundled"),
      ]);
      return { current, original };
    },
  });
}
