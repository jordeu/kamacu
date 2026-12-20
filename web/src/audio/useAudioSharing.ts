import { createContext, useContext } from "react";
import type { AudioRoutes } from "./connection";
import type { useScreenWakeLock } from "./wakeLock";

// release only closes audio if this request started it. A later connection,
// or one that the user started independently, belongs to the user.
export type WhenReady = (release: () => void, signal: AbortSignal) => void;

export interface Sharing {
  phase: "off" | "checking" | "starting" | "sharing";
  assistantPending: boolean;
  routes: AudioRoutes;
  wakeLock: ReturnType<typeof useScreenWakeLock>;
  muted: boolean;
  setMuted: (value: boolean) => void;
  start: (ready: WhenReady) => void;
  toggle: () => void;
  details: () => void;
}

export const SharingContext = createContext<Sharing | null>(null);
export function useAudioSharing() {
  return useContext(SharingContext);
}
