import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { ApiError, get, post } from "./client";

export interface Release {
  version: string;
  notes: string;
  size: number;
}

type Stage = "downloading" | "verifying" | "installing" | "restarting";

export interface UpdateStatus {
  current: string;
  automatic_checks: boolean;
  disabled_reason?: string;
  last_checked_at?: string;
  check_error?: string;
  latest_version?: string;
  release?: Release;
  stage: Stage | "idle" | "checking" | "failed";
  downloaded?: number;
  error?: string;
}

export interface Progress {
  stage: Stage | "waiting";
  downloaded?: number;
  reconnecting?: boolean;
}

const endpoint = "/api/update";
const updateKey = ["update"];
const releasesURL = "https://github.com/jordeu/kamacu/releases";
export const latestReleaseURL = `${releasesURL}/latest`;

export function releaseURL(version: string) {
  return `${releasesURL}/tag/v${version}`;
}

export function androidApkURL(version?: string) {
  // Signed APKs first shipped in v1.22.0. Snapshots can look like prereleases.
  const stable = version?.match(/^([1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/);
  if (!stable || (stable[1] === "1" && Number(stable[2]) < 22)) return;
  return `${releasesURL}/download/v${version}/kamacu_${version}_android.apk`;
}

function status(signal?: AbortSignal) {
  const timeout = AbortSignal.timeout(5_000);
  return get<UpdateStatus>(endpoint, {
    cache: "no-store",
    signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
  });
}

export async function checkForUpdates(client: QueryClient) {
  const data = await get<UpdateStatus>(endpoint + "?refresh=1", {
    cache: "no-store",
    signal: AbortSignal.timeout(5_000),
  });
  // An older poll must not replace "checking" and delay the next poll by
  // five minutes. Subsequent status reads use the normal cached endpoint.
  await client.cancelQueries({ queryKey: updateKey });
  client.setQueryData(updateKey, data);
}

export function isUpdating(s: UpdateStatus): s is UpdateStatus & { stage: Stage } {
  return ["downloading", "verifying", "installing", "restarting"].includes(s.stage);
}

export function useUpdateStatus(enabled: boolean) {
  const client = useQueryClient();
  const query = useQuery({
    queryKey: updateKey,
    queryFn: ({ signal }) => status(signal),
    enabled,
    networkMode: "always",
    refetchOnWindowFocus: true,
    refetchInterval: ({ state: { data } }) =>
      data?.stage === "checking" || (data && isUpdating(data)) ? 1_000 : 5 * 60_000,
  });
  const refresh = useMutation({
    mutationFn: () => checkForUpdates(client),
    networkMode: "always",
    retry: false,
  });
  const requestFailed = query.isError || (refresh.isError && refresh.submittedAt >= query.dataUpdatedAt);
  return {
    data: query.data,
    refetch: query.refetch,
    check: refresh.mutate,
    checking: refresh.isPending || (!requestFailed && query.data?.stage === "checking"),
    checkError: requestFailed
      ? "Couldn’t reach Kamacu to check for updates. Check your connection and try again."
      : query.data?.check_error,
  };
}

// Never repeat a POST on a lost response. Follow the same server-side job
// through the connection gap, including on proxies that return 502 or HTML.
export async function installUpdate(version: string, report: (progress: Progress) => void, resume: boolean) {
  let progress: Progress = { stage: "downloading" };
  let state: UpdateStatus | undefined;
  let startError: Error | undefined;
  if (!resume) {
    try {
      state = await post<UpdateStatus>(endpoint, { version }, { signal: AbortSignal.timeout(10_000) });
    } catch (error) {
      // Another tab may have accepted the same update just before this one.
      if (error instanceof ApiError && error.status < 500 && error.status !== 409) throw error;
      startError = error instanceof ApiError ? error : new Error("Couldn’t start the update. Try again.");
    }
  }

  // Allow the server's five-minute download and two-minute startup budgets.
  const deadline = Date.now() + 8 * 60_000;
  do {
    if (!state) state = await status().catch(() => undefined);
    if (!state?.current) {
      report({ ...progress, reconnecting: true });
    } else if (state.current === version) {
      progress = { stage: "waiting" };
      report(progress);
      const health = await get<{ status: string; version: string }>("/api/healthz", {
        cache: "no-store",
        signal: AbortSignal.timeout(5_000),
      }).catch(() => undefined);
      if (health?.status === "ok" && health.version === version) return;
    } else if (state.stage === "failed" && state.release?.version === version) {
      throw new Error(state.error || "Kamacu couldn’t install the update.");
    } else if (!isUpdating(state) || state.release?.version !== version) {
      throw startError ?? new Error(`Kamacu ${version} didn’t start. Version ${state.current} is running.`);
    } else {
      startError = undefined;
      progress = { stage: state.stage, downloaded: state.downloaded };
      report(progress);
    }
    await new Promise((resolve) => setTimeout(resolve, state ? 350 : 800));
    state = undefined;
  } while (Date.now() < deadline);
  throw new Error("Kamacu hasn’t confirmed the new version yet. Check the server connection and try again.");
}
