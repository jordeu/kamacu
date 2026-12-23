import { createContext, useContext } from "react";
import type { useSessionsBar } from "@/lib/useSessionsBar";

export type ControlMode = "off" | "navigate" | "interact";
export interface BrowserPreferences {
  name: string;
  mode: ControlMode;
}

export const preferencesKey = "kamacu.frontend";

export function readPreferences(): BrowserPreferences {
  try {
    const saved = JSON.parse(localStorage.getItem(preferencesKey) ?? "null");
    if (typeof saved?.name === "string" && saved.name.trim() && saved.name.length <= 64 &&
      !/\p{Cc}/u.test(saved.name) &&
      ["off", "navigate", "interact"].includes(saved.mode)) {
      return { name: saved.name, mode: saved.mode };
    }
  } catch {
    // A private browsing context can disable storage.
  }
  return { name: "Browser " + crypto.getRandomValues(new Uint16Array(1))[0].toString(16).padStart(4, "0").toUpperCase(), mode: "navigate" };
}

interface Frontend extends BrowserPreferences {
  connected: boolean;
  save: (prefs: BrowserPreferences) => boolean;
  assistantOpen: boolean;
  setAssistantOpen: (open: boolean) => void;
  sessionsBar: ReturnType<typeof useSessionsBar>;
}

export const FrontendContext = createContext<Frontend | null>(null);

export function useFrontend() {
  return useContext(FrontendContext);
}

export function useRequiredFrontend() {
  const frontend = useFrontend();
  if (!frontend) throw new Error("FrontendProvider is required");
  return frontend;
}
