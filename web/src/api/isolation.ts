import { useQuery } from "@tanstack/react-query";
import { get, post } from "./client";

export type PathRule = { path: string; access: "none" | "read" | "edit" };
export type Access = {
  onlySelected?: boolean;
  readOnly?: boolean;
  rules?: PathRule[];
  share?: boolean;
  reference?: number;
  model?: boolean;
  github?: boolean;
  aws?: boolean;
  packages?: boolean;
  go?: boolean;
  node?: boolean;
  python?: boolean;
};

export type Scope = {
  id: number;
  name: string;
  connection?: string;
  enabled: boolean | null;
  workspace?: number;
  access: Access;
};

export type IsolationSettings = {
  revision: number;
  enabled: boolean;
  workspaces: Scope[];
  projects: Scope[];
};

export type TaskVM = {
  id?: string;
  enabled: boolean;
  running: boolean;
  needsStop: boolean;
  reviewOnly: boolean;
  ready: boolean;
  resume: boolean;
  changed: boolean;
  expires?: string;
  engine: string;
  model?: string;
  connectionError?: string;
  files: number;
  hidden: number;
  access: Access;
};

export type VMChange = {
  path: string;
  kind: "added" | "deleted" | "modified";
  allowed: boolean;
};
export type FileReview = {
  path: string;
  before: string | null;
  after: string | null;
  beforeExecutable: boolean;
  afterExecutable: boolean;
  approval: string;
};

export function useTaskVM(task: number) {
  return useQuery({
    queryKey: ["task-vm", task],
    queryFn: () => get<TaskVM>(`/api/tasks/${task}/isolation`),
    enabled: task > 0,
    refetchInterval: (q) => q.state.data?.enabled || q.state.data?.id ? 5000 : false,
  });
}

export function vmAction<T>(task: number, id: string, action: "open" | "stop" | "discard" | "changes" | "review" | "apply", path?: string, approval?: string) {
  return post<T>(`/api/tasks/${task}/isolation/${action}`, { id, path, approval });
}
