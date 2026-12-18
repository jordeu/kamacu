import { useQuery } from "@tanstack/react-query";
import { ApiError, get, post } from "./client";

export interface Release {
  version: string;
  notes: string;
  size: number;
}

type Stage = "downloading" | "verifying" | "installing" | "restarting";

export interface UpdateStatus {
  current: string;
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

function status(signal?: AbortSignal) {
  const timeout = AbortSignal.timeout(5_000);
  return get<UpdateStatus>(endpoint, {
    cache: "no-store",
    signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
  });
}

export function isUpdating(s: UpdateStatus): s is UpdateStatus & { stage: Stage } {
  return ["downloading", "verifying", "installing", "restarting"].includes(s.stage);
}

export function useUpdateStatus(enabled: boolean) {
  return useQuery({
    queryKey: ["update"],
    queryFn: ({ signal }) => status(signal),
    enabled,
    refetchOnWindowFocus: true,
    refetchInterval: ({ state: { data } }) =>
      data?.stage === "checking" || (data && isUpdating(data)) ? 1_000 : 5 * 60_000,
  });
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
