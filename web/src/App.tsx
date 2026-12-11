import { useEffect, useRef, useState, type ReactNode } from "react";
import { Navigate, Route, Routes, useParams } from "react-router";
import { AppLayout } from "@/components/layout/AppLayout";
import { useProjects, useWorkspaces } from "@/api/queries";
import { useActiveWorkspace } from "@/lib/useActiveWorkspace";
import {
  getWorkspaceProject,
  rememberWorkspaceProject,
} from "@/lib/workspaceProject";
import { Button } from "@/components/ui/button";
import { AddProjectDialog } from "@/components/sidebar/AddProjectDialog";
import ActivityPage from "@/pages/ActivityPage";
import BoardPage from "@/pages/BoardPage";
import AutomationsPage from "@/pages/AutomationsPage";
import NotificationsPage from "@/pages/NotificationsPage";
import InboxPage from "@/pages/InboxPage";
import GlobalTaskPage from "@/pages/GlobalTaskPage";
import SettingsPage from "@/pages/SettingsPage";
import TaskPage from "@/pages/TaskPage";
import TerminalPage from "@/pages/TerminalPage";
import WorkspaceOverviewPage from "@/pages/WorkspaceOverviewPage";

function RedirectToWorkspaceProject() {
  const { data: projects, isLoading } = useProjects();
  const { data: workspaces } = useWorkspaces();
  const { activeWorkspaceId } = useActiveWorkspace();
  const [addOpen, setAddOpen] = useState(false);

  // Wait until projects have loaded AND the active workspace has resolved
  // (activeWorkspaceId is null only while useWorkspaces() is still loading).
  if (isLoading || activeWorkspaceId === null) return null;

  const project = getWorkspaceProject(activeWorkspaceId, projects ?? []);
  if (project) {
    return <Navigate to={`/projects/${project.id}`} replace />;
  }

  // Workspace-scoped empty state (D-13): never a global "No projects yet" while
  // other workspaces still hold projects. Name resolved from useWorkspaces().
  const workspaceName =
    workspaces?.find((w) => w.id === activeWorkspaceId)?.name ?? "";

  return (
    <div className="flex h-full items-center justify-center">
      <div className="flex flex-col items-center gap-4 py-8 text-center">
        <div className="flex flex-col items-center gap-1">
          <h1 className="text-xl font-medium">
            No projects in {workspaceName} yet
          </h1>
          <p className="text-muted-foreground">
            Add a project to this workspace to get a board.
          </p>
        </div>
        <Button onClick={() => setAddOpen(true)}>Add project</Button>
      </div>
      <AddProjectDialog open={addOpen} onOpenChange={setAddOpen} />
    </div>
  );
}

/**
 * URL-wins deep-link sync (D-14): the URL's project decides the active
 * workspace on reload/deep-link. When the URL project exists and belongs to a
 * different workspace than the (localStorage-restored) active one, flip the
 * active workspace to the project's own workspace so the viewed project is
 * always visible under its workspace's sidebar filter. Workspace never enters
 * the URL — this only mutates the localStorage-backed active-workspace state.
 * Renders the underlying page unchanged.
 *
 * The reconciliation must fire ONLY when the URL's project itself changes
 * (deep-link / navigation TO a project) — never when `activeWorkspaceId` changes
 * underneath a stationary URL. React Router runs navigations inside a
 * `startTransition`, so picking an EMPTY workspace in the switcher (which
 * `setActiveWorkspaceId(target)` then `navigate("/")`) produces an intermediate
 * render where the active workspace has already flipped but the URL is still the
 * old project route — this effect would otherwise re-fire on the `activeWorkspaceId`
 * change, see the URL project's (old) workspace differ, and REVERT the switch,
 * so the index redirect bounces back to the old workspace. A ref tracking the
 * last-synced projectId gates the reconcile to genuine URL-project changes,
 * letting the switcher win while preserving the D-14 URL-wins deep-link behavior.
 */
function BoardWorkspaceSync({ children }: { children: ReactNode }) {
  const params = useParams();
  const projectId = Number(params.projectId);
  const { data: projects } = useProjects();
  const { activeWorkspaceId, setActiveWorkspaceId } = useActiveWorkspace();

  const projectWorkspaceId = projects?.find(
    (p) => p.id === projectId,
  )?.workspace_id;

  // Track the URL project independently of workspace reconciliation. A project
  // can move workspaces without changing the URL; record its new owner too.
  // Do not depend on activeWorkspaceId: switching workspaces may temporarily
  // leave the previous project's URL visible while navigation is pending.
  useEffect(() => {
    if (projectWorkspaceId !== undefined) {
      rememberWorkspaceProject(projectWorkspaceId, projectId);
    }
  }, [projectId, projectWorkspaceId]);

  // The last projectId we reconciled against. Reconciliation is idempotent per
  // URL project: a workspace switch under the same URL must not be reverted.
  const lastSyncedProjectId = useRef<number | null>(null);

  useEffect(() => {
    // Only reconcile once both sides have resolved: the URL project exists in
    // useProjects() (T-26-07 — never trust a workspace_id we can't see) and the
    // active workspace has settled (non-null).
    if (projectWorkspaceId === undefined || activeWorkspaceId === null) return;

    // Reconcile ONLY when the URL project changed since our last sync — deep-link
    // or navigation TO a project. A change driven by the switcher (activeWorkspaceId
    // moves while the URL stays put) hits this guard and is left alone.
    if (projectId === lastSyncedProjectId.current) return;
    lastSyncedProjectId.current = projectId;

    // URL wins on a genuine project change: flip the active workspace to the
    // project's own workspace when they differ (D-14).
    if (projectWorkspaceId !== activeWorkspaceId) {
      setActiveWorkspaceId(projectWorkspaceId);
    }
  }, [projectId, projectWorkspaceId, activeWorkspaceId, setActiveWorkspaceId]);

  return <>{children}</>;
}

export default function App() {
  return (
    <Routes>
      <Route element={<AppLayout />}>
        <Route index element={<RedirectToWorkspaceProject />} />
        <Route path="/workspaces/:workspaceId/overview" element={<WorkspaceOverviewPage />} />
        <Route
          path="/projects/:projectId"
          element={
            <BoardWorkspaceSync>
              <BoardPage />
            </BoardWorkspaceSync>
          }
        />
        <Route
          path="/projects/:projectId/tasks/:taskId"
          element={
            <BoardWorkspaceSync>
              <TaskPage />
            </BoardWorkspaceSync>
          }
        />
        <Route path="/settings" element={<SettingsPage />} />
        {/* Phase 16 — top-level Scratchpad route (plain sibling of
            /settings; no params, NOT wrapped in BoardWorkspaceSync — the
            scratchpad has no workspace linkage). */}
        <Route path="/global" element={<GlobalTaskPage />} />
        {/* Phase 11 — bare top-level Activity route (sibling of /settings).
            scope/window live in localStorage (CONTEXT D-06), so /activity has
            NO :projectId and is NOT wrapped in BoardWorkspaceSync. */}
        <Route path="/inbox" element={<InboxPage />} />
        <Route path="/automations" element={<AutomationsPage />} />
        <Route path="/notifications" element={<NotificationsPage />} />
        <Route path="/activity" element={<ActivityPage />} />
        {/* Dev/debug surface for the terminal engine (D-12) — reached by URL */}
        <Route path="/terminal" element={<TerminalPage />} />
      </Route>
    </Routes>
  );
}
