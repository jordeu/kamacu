import { useState, type CSSProperties } from "react";
import { Outlet, useLocation, useMatch } from "react-router";
import { ContentBoundary } from "@/components/ContentBoundary";
import { SidebarProvider } from "@/components/ui/sidebar";
import { TooltipProvider } from "@/components/ui/tooltip";
import { ProjectSidebar } from "@/components/sidebar/ProjectSidebar";
import { ActiveSessionsBar } from "@/components/layout/ActiveSessionsBar";
import { ActiveWorkspaceProvider } from "@/lib/useActiveWorkspace";
import { activeSessionsPath } from "@/lib/useSessionsBar";
import { cn } from "@/lib/utils";
import { usePresenceBeacon } from "@/presence/usePresenceBeacon";
import { useSessionEvents } from "@/api/sessionEvents";

import { AutomationFailures } from "@/components/layout/AutomationFailures";
import { UpdateNotice } from "@/components/layout/UpdateNotice";
import { MobileNavigation } from "@/components/layout/MobileNavigation";
import { CatchUpProvider } from "@/components/inbox/CatchUpProvider";
import { InboxSidebar } from "@/components/layout/InboxSidebar";
import { BrowserNotifications } from "@/components/layout/BrowserNotifications";
import { FrontendProvider } from "@/frontends/FrontendProvider";
import { AudioSharingProvider } from "@/audio/AudioSharing";

const SIDEBAR_STORAGE_KEY = "kamacu.sidebar";

export function AppLayout() {
  return <AudioSharingProvider><AppShell /></AudioSharingProvider>;
}

function AppShell() {
  const { pathname } = useLocation();
  const maximized = !!useMatch(activeSessionsPath);
  // Presence beacon (get_user_activity / MCP): one mount on the shell beats
  // the current route + focused session + visibility on every route. It has
  // no UI — the surface exists for the agents reading the snapshot.
  usePresenceBeacon();
  useSessionEvents();

  // D-04: collapsed state persists across reloads. The generated shadcn
  // SidebarProvider only writes a cookie (never reads it back in an SPA),
  // so the open state is controlled here and backed by localStorage.
  const [open, setOpen] = useState(
    () => localStorage.getItem(SIDEBAR_STORAGE_KEY) !== "false",
  );

  function handleOpenChange(next: boolean) {
    setOpen(next);
    localStorage.setItem(SIDEBAR_STORAGE_KEY, String(next));
  }

  return (
    <TooltipProvider delayDuration={0}>
      <BrowserNotifications />
      <SidebarProvider
        open={open}
        onOpenChange={handleOpenChange}
        // Pin the shell to the viewport (shadcn's wrapper is only `min-h-svh`,
        // which grows with tall content and lets the whole window scroll —
        // dragging the sidebar + Diff file tree up). `h-dvh` + `overflow-hidden`
        // forces scrolling into the designated inner panes (e.g. the Diff tab's
        // right pane), so the file tree stays fixed while the diff scrolls.
        className="h-dvh min-h-0 overflow-hidden"
        style={{ "--sidebar-width": "15rem" } as CSSProperties}
      >
        {/* Single shared active-workspace source (Phase 26): wraps the sidebar,
            <Outlet/>, AND the sessions bar so the switcher and the sidebar
            project filter stay in sync. Mounted inside QueryClientProvider
            (main.tsx) so it can read useWorkspaces(). WSBAR-01: ActiveSessionsBar
            receives NO workspace prop — it stays cross-workspace. */}
        <ActiveWorkspaceProvider>
          <CatchUpProvider>
            <FrontendProvider>
              {!maximized && <ProjectSidebar />}
              {/* The collapsed sidebar is now a 3rem icon rail (collapsible="icon")
                  that occupies layout space, so <main> needs no collapsed padding and
                  the floating re-expand trigger is retired — the rail's header
                  SidebarTrigger is the re-expand entry point (D-02). */}
              <main className={cn(
                "relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden",
                !maximized && "pb-[calc(2.75rem+env(safe-area-inset-bottom))] md:pb-9",
              )}>
                {!maximized && <MobileNavigation />}
                <UpdateNotice>
                  {!maximized && <AutomationFailures />}
                  <div className="min-h-0 min-w-0 flex-1 overflow-hidden">
                    <ContentBoundary key={pathname}>
                      <Outlet />
                    </ContentBoundary>
                  </div>
                </UpdateNotice>
              </main>
              {/* D-13: mounted once outside <main>/<Outlet/> so the bar is present on
                  every route. It is `fixed inset-x-0 bottom-0` (overlay) — a single
                  mount renders it over every route without changing <main>'s layout
                  or height, so the xterm terminals never reflow (D-03). */}
              {!maximized && <InboxSidebar />}
              <ActiveSessionsBar />
            </FrontendProvider>
          </CatchUpProvider>
        </ActiveWorkspaceProvider>
      </SidebarProvider>
    </TooltipProvider>
  );
}
