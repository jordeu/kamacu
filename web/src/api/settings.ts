import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { get, put } from "./client";
import type { ApiError } from "./client";

export interface SettingEntry {
  value: string;
  default: string;
  options?: string[];
  detected?: string[];
  local_launch?: boolean;
}

export type Settings = Record<string, SettingEntry>;

export const SETTINGS_CHANGED_KEY = "kamacu:settings-changed";

// Other tabs, including a review that opened Settings, can refresh after
// a manual save or when a rescan changes the automatic editor.
export function notifySettingsChanged() {
  try {
    localStorage.setItem(SETTINGS_CHANGED_KEY, crypto.randomUUID());
  } catch { /* The local cache update still succeeds. */ }
}

/** All settings in one fetch (GET /api/settings). */
export function useSettings() {
  return useQuery({
    queryKey: ["settings"],
    queryFn: ({ signal }) => get<Settings>("/api/settings", { signal }),
  });
}

/**
 * Per-key save (PUT /api/settings/{key}) — no optimistic update: the
 * per-field commit model holds the draft locally; a 400 leaves the cache
 * untouched (SET-04 isolation). On success the response entry replaces the
 * cached one and becomes the new revert target.
 */
export function useSaveSetting(key: string) {
  const qc = useQueryClient();
  return useMutation<SettingEntry, ApiError, string>({
    // Consecutive edits to one field must reach the server in order. Other
    // settings can still save independently.
    scope: { id: `setting-${key}` },
    mutationFn: (value) => put<SettingEntry>(`/api/settings/${key}`, { value }),
    onSuccess: (entry) => {
      qc.setQueryData<Settings>(
        ["settings"],
        (old) => old && { ...old, [key]: entry },
      );
      notifySettingsChanged();
    },
  });
}
