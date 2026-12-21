import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { get } from "./client";

export const usageProviders = {
  claude: {
    name: "Claude",
    label: "Claude",
    byModel: false,
    setup: "Sign in with Claude Code on the Kamacu server.",
  },
  openai: {
    name: "OpenAI / Codex",
    label: "OpenAI",
    byModel: false,
    setup: "Sign in to Codex with ChatGPT on the Kamacu server.",
  },
  gemini: {
    name: "Google Gemini",
    label: "Gemini",
    byModel: true,
    setup: "For personal accounts, run agy login on the Kamacu server. For Code Assist, sign in with Google in Gemini CLI and set GOOGLE_CLOUD_PROJECT if required.",
  },
};

export type UsageProvider = keyof typeof usageProviders;
export const usageProviderIDs = Object.keys(usageProviders) as UsageProvider[];

export interface UsageWindow {
  key: string;
  label: string;
  utilization: number;
  resetsAt: string | null;
  remaining?: number;
}

export interface ExtraUsage {
  enabled: boolean;
  usedCredits: number | null;
  monthlyLimit: number | null;
  utilization: number | null;
  currency: string;
  historyAvailable: boolean;
  daily: { date: string; spent: number; partial: boolean }[] | null;
}

export interface UsageResponse {
  extraUsage: ExtraUsage | null;
  plan?: string;
  credits?: { hasCredits: boolean; unlimited: boolean; balance: number | null };
  state: "ok" | "no_credentials" | "no_access" | "auth_expired" | "error";
  stale: boolean;
  fetchedAt: string | null;
  windows: UsageWindow[] | null;
}

// Credentials belong to the server. Workspaces sharing a provider also share
// its cached result, while refreshes never overwrite a different provider.
export function useQuota(provider: UsageProvider) {
  return useQuery({
    queryKey: ["usage", provider],
    queryFn: () => get<UsageResponse>(`/api/usage?provider=${provider}`),
    refetchInterval: 60_000,
    refetchIntervalInBackground: false, // QUOTA-04: visible-only (explicit, though false is the default)
  });
}

export function useRefreshQuota(provider: UsageProvider) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => get<UsageResponse>(`/api/usage?provider=${provider}&refresh=1`),
    onSuccess: (data) => qc.setQueryData(["usage", provider], data),
  });
}
