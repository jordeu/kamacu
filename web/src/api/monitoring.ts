import { useQuery } from "@tanstack/react-query";
import { get } from "./client";

export type Profile = {
  id: number;
  name: string;
  backend: string;
  model: string;
  endpoint: string;
  executable: string;
  credential_env: string;
  revision: number;
};
export type Usage = {
  calls: number;
  failures: number;
  timeouts: number;
  last_latency_ms: number;
  input_tokens: number;
  output_tokens: number;
  token_reports: number;
};
type Config = {
  usage?: Record<number, Usage>;
  profiles: Profile[];
  default_profile_id: number | null;
  workspaces: { id: number; name: string; profile_id: number | null }[];
};

export function useMonitoringConfig(poll = false, enabled = true) {
  return useQuery({
    queryKey: ["monitor-config"],
    queryFn: () => get<Config>("/api/monitor"),
    refetchInterval: poll ? 15000 : false,
    enabled,
  });
}

// Match the server's task resolution. Scratchpad has no workspace override.
export function needsMonitoring(config: Config | undefined, workspaceId?: number) {
  if (!config || config.default_profile_id !== null) return false;
  return !config.workspaces.some((w) => w.id === workspaceId && w.profile_id != null);
}
