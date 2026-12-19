import { createContext } from "react";
import type { UpdateStatus } from "@/api/update";

// The layout owns the poll and the dialog so an installation can finish
// even if the user navigates away from Settings.
export interface UpdateControls {
  status?: UpdateStatus;
  checking: boolean;
  checkError?: string;
  check: () => void;
  update?: () => void;
}

export const UpdateContext = createContext<UpdateControls | null>(null);

export function updateTitle(version: string, active: boolean, cached: boolean) {
  if (active) return `Updating Kamacu to ${version}`;
  if (cached) return `An earlier check found Kamacu ${version}`;
  return `Kamacu ${version} is available`;
}
