import { useContext, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { useLocation, useNavigate } from "react-router";
import { useQueryClient } from "@tanstack/react-query";
import { useAudioSharing } from "@/audio/useAudioSharing";
import { useSidebar } from "@/components/ui/use-sidebar";
import { useActiveWorkspace } from "@/lib/useActiveWorkspace";
import { CloseCatchUpContext, useIsCatchUpOpen, useOpenCatchUp } from "@/lib/useCatchUp";
import { ensureClientId } from "@/presence/usePresenceBeacon";
import { FrontendContext, preferencesKey, readPreferences, type BrowserPreferences } from "./context";
import { connectFrontend } from "./connection";
import type { BrowserView } from "./navigation";

export function FrontendProvider({ children }: { children: ReactNode }) {
  const [prefs, setPrefs] = useState(readPreferences);
  const [connected, setConnected] = useState(false);
  const [assistantOpen, setAssistantOpen] = useState(false);
  const { pathname, search } = useLocation();
  const audio = useAudioSharing();
  const sidebar = useSidebar();
  const app: BrowserView = {
    ...prefs, clientId: ensureClientId(), route: pathname, search, navigate: useNavigate(),
    client: useQueryClient(), workspaceId: useActiveWorkspace().activeWorkspaceId,
    audio: audio?.phase === "sharing" ? (audio.muted ? "muted" : "sharing") : "off",
    catchUp: useIsCatchUpOpen(), openCatchUp: useOpenCatchUp(), closeCatchUp: useContext(CloseCatchUpContext),
    assistantOpen, setAssistantOpen,
    sidebarOpen: sidebar.isMobile ? sidebar.openMobile : sidebar.open,
    setSidebarOpen: sidebar.isMobile ? sidebar.setOpenMobile : sidebar.setOpen,
  };
  const current = useRef(app);
  const connection = useRef<ReturnType<typeof connectFrontend> | undefined>(undefined);
  useLayoutEffect(() => {
    current.current = app;
    connection.current?.changed();
  });

  // One profile name and permission across tabs. Each document keeps its
  // own presence ID and socket, including across route transitions.
  useEffect(() => {
    const sync = (event: StorageEvent) => {
      if (event.key === preferencesKey || event.key === null) setPrefs(readPreferences());
    };
    window.addEventListener("storage", sync);
    try {
      if (!localStorage.getItem(preferencesKey)) localStorage.setItem(preferencesKey, JSON.stringify(prefs));
    } catch { /* The in-memory name still works. */ }
    return () => window.removeEventListener("storage", sync);
  }, [prefs]);

  useEffect(() => {
    if (prefs.mode === "off") return;
    const handle = connectFrontend(() => current.current, setConnected);
    connection.current = handle;
    return () => {
      handle.dispose();
      connection.current = undefined;
    };
  }, [prefs.mode]);

  function save(next: BrowserPreferences) {
    setPrefs(next);
    try {
      localStorage.setItem(preferencesKey, JSON.stringify(next));
      return true;
    } catch {
      return false;
    }
  }

  return (
    <FrontendContext.Provider value={{ ...prefs, connected, save, assistantOpen, setAssistantOpen }}>
      {children}
    </FrontendContext.Provider>
  );
}
