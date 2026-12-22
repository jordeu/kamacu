import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "./client";

export const defaultCloudServer = "https://kamacu.dev";

export interface ShareTarget {
  service_url: string;
  account?: string;
}

export function serverName(server: string) {
  return server.replace(/^https:\/\//, "");
}

export interface ArtifactShare {
  id: string;
  task_id: number;
  artifact_id: string;
  title: string;
  revision: string;
  created_at: string;
  service_url: string;
  confirmed: boolean;
}

interface Allowance {
  links: number;
  bytes: number;
  daily: number;
}

export interface SharingUsage {
  limits: Allowance;
  used: Allowance;
  reset_at: string;
}

export function quotaMessage(usage?: SharingUsage) {
  if (!usage) return "";
  const { used, limits, reset_at } = usage;
  if (used.daily >= limits.daily) return `Daily upload limit reached. Try again after ${new Date(reset_at).toLocaleString()}.`;
  if (used.links >= limits.links || used.bytes >= limits.bytes) return "Sharing limit reached. Revoke a link to free up space.";
  return "";
}

export interface SharingOverview {
  target: ShareTarget;
  shares: ArtifactShare[];
  plan?: string;
  usage?: SharingUsage;
  account_error?: string;
}

const targetPath = "/api/artifact-sharing";
const listPath = "/api/artifact-shares";
const board = { headers: { "X-Kamacu-Client": "board" }, cache: "no-store" } as const;
const immediate = { networkMode: "always", retry: false, gcTime: 0 } as const;
const overviewKey = [targetPath, "overview"] as const;

export function useSharingOverview(enabled: boolean, artifactId?: string) {
  const filter = artifactId ? `?artifact_id=${encodeURIComponent(artifactId)}` : "";
  return useQuery({
    ...immediate,
    queryKey: [...overviewKey, filter],
    queryFn: ({ signal }) => api<SharingOverview>(`${targetPath}/overview${filter}`, { ...board, signal }),
    enabled,
    staleTime: 0,
    refetchOnWindowFocus: true,
  });
}

export function useSaveShareTarget() {
  const client = useQueryClient();
  return useMutation({
    ...immediate,
    mutationFn: (service_url: string) =>
      api<ShareTarget>(targetPath, { ...board, method: "PUT", body: JSON.stringify({ service_url }) }),
    onSuccess: () => client.resetQueries({ queryKey: overviewKey }),
  });
}

// Keep one-time codes in the form only. Never put them into mutation
// variables, the query cache, localStorage or a deferred offline queue.
export function sendSignInCode(service_url: string, email: string) {
  return api<{ challenge: string }>(`${targetPath}/code`, {
    ...board, method: "POST", body: JSON.stringify({ service_url, email }),
  });
}

export function useVerifySignIn() {
  const client = useQueryClient();
  return async (service_url: string, email: string, challenge: string, code: string) => {
    await api<void>(`${targetPath}/session`, {
      ...board, method: "POST", body: JSON.stringify({ service_url, email, challenge, code }),
    });
    await client.resetQueries({ queryKey: overviewKey });
  };
}

export function useSignOutOfSharing() {
  const client = useQueryClient();
  return useMutation({
    ...immediate,
    mutationFn: (target: ShareTarget) => api<void>(`${targetPath}/session`, {
      ...board, method: "DELETE", body: JSON.stringify(target),
    }),
    onSettled: () => client.resetQueries({ queryKey: overviewKey }),
  });
}

export function useCreateArtifactShare(taskId: number, artifactId: string) {
  const client = useQueryClient();
  return useMutation({
    // Don't queue a public upload for a later reconnect or keep the link
    // around after its dialog has gone away.
    ...immediate,
    mutationFn: ({ revision, target }: { revision: string; target: ShareTarget }) =>
      api<ArtifactShare & { url: string }>(`/api/tasks/${taskId}/artifacts/${artifactId}/shares`, {
        ...board, method: "POST", body: JSON.stringify({ revision, target, confirm: true }),
      }),
    onSettled: () => { void client.invalidateQueries({ queryKey: overviewKey }); },
  });
}

export function useRevokeArtifactShare() {
  const client = useQueryClient();
  return useMutation({
    ...immediate,
    mutationFn: ({ id, target }: { id: string; target: ShareTarget }) => api<void>(`${listPath}/${id}`, { ...board, method: "DELETE", body: JSON.stringify(target) }),
    onSettled: () => { void client.invalidateQueries({ queryKey: overviewKey }); },
  });
}
