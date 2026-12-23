import { MonitoringSetup } from "@/components/settings/MonitoringSetup";
import { GuideLink } from "@/components/shared/GuideLink";
import { lazy, useEffect, useRef, useState, type ReactNode } from "react";
import { FolderGit2, GitBranch, ListChecks, Plus } from "lucide-react";
import { Link, Navigate, Route, Routes, useParams } from "react-router";
import { AppLayout } from "@/components/layout/AppLayout";
import { activeSessionsPath } from "@/lib/useSessionsBar";
import { useProjects, useWorkspaces } from "@/api/queries";
import { useSetupStatus } from "@/api/sessionImport";
import { useActiveWorkspace } from "@/lib/useActiveWorkspace";
import { getWorkspaceProject, rememberWorkspaceProject } from "@/lib/workspaceProject";
import { Button } from "@/components/ui/button";
import { AddProjectDialog } from "@/components/sidebar/AddProjectDialog";
import BoardPage from "@/pages/BoardPage";

const ActivityPage = lazy(() => import("@/pages/ActivityPage"));
const ActiveSessionsPage = lazy(() => import("@/pages/ActiveSessionsPage"));
const GlobalTaskPage = lazy(() => import("@/pages/GlobalTaskPage"));
const AutomationsPage = lazy(() => import("@/pages/AutomationsPage"));
const NotificationsPage = lazy(() => import("@/pages/NotificationsPage"));
const InboxPage = lazy(() => import("@/pages/InboxPage"));
const WorkspaceOverviewPage = lazy(() => import("@/pages/WorkspaceOverviewPage"));
const SessionImportPage = lazy(() => import("@/pages/SessionImportPage"));
const SettingsPage = lazy(() => import("@/pages/SettingsPage"));
const TaskPage = lazy(() => import("@/pages/TaskPage"));
const TerminalPage = lazy(() => import("@/pages/TerminalPage"));

function RedirectToWorkspaceProject() {
  const projectsQuery = useProjects();
  const { data: projects, isLoading } = projectsQuery;
  const workspaceQuery = useWorkspaces();
  const setup = useSetupStatus(projects?.length === 0);
  const { data: workspaces } = workspaceQuery;
  const { activeWorkspaceId } = useActiveWorkspace();
  const [addOpen, setAddOpen] = useState(false);

  // Wait until projects have loaded AND the active workspace has resolved
  // (activeWorkspaceId is null only while useWorkspaces() is still loading).
  if ((!projects && projectsQuery.isError) || (!workspaces && workspaceQuery.isError)) {
    return (
      <div className="grid h-full place-content-center justify-items-center gap-4">
        <p role="alert">Couldn’t load your workspace.</p>
        <Button
          onClick={() => {
            void projectsQuery.refetch();
            void workspaceQuery.refetch();
          }}
        >
          Retry
        </Button>
      </div>
    );
  }
  if (isLoading || activeWorkspaceId === null || (projects?.length === 0 && setup.isPending)) {
    return (
      <p role="status" className="p-6 text-muted-foreground">
        Loading workspace…
      </p>
    );
  }

  if (projects?.length === 0 && setup.data?.needed) {
    return <Navigate to="/import" replace />;
  }

  const project = getWorkspaceProject(activeWorkspaceId, projects ?? []);
  if (project) {
    return <Navigate to={`/projects/${project.id}`} replace />;
  }

  // Workspace-scoped empty state (D-13): never a global "No projects yet" while
  // other workspaces still hold projects. Name resolved from useWorkspaces().
  const workspaceName = workspaces?.find((w) => w.id === activeWorkspaceId)?.name ?? "";

  return (
    <div className="flex h-full overflow-y-auto p-5">
      <section className="m-auto w-full max-w-xl py-6">
        <p className="mb-3 truncate text-sm font-medium text-primary">{workspaceName} workspace</p>
        <h1 className="text-3xl font-semibold tracking-tight">
          {projects?.length ? "Add a project to this workspace" : "Welcome to Kamacu"}
        </h1>
        <p className="mt-3 text-base leading-relaxed text-muted-foreground">
          Run coding agents side by side. Each project gets a board. In Git projects, each task gets
          its own worktree.
        </p>
        <ol className="my-7 divide-y rounded-xl border bg-card/60 px-5">
          {(
            [
              [
                FolderGit2,
                "Add a project",
                "Start from scratch with just a name or use an existing Git repository.",
              ],
              [
                GitBranch,
                "Give an agent a task",
                "Choose a CLI you’ve installed and signed in to, then select Create & Start.",
              ],
              [
                ListChecks,
                "Review the result",
                "Answer questions in the Inbox and review the files your agent changed.",
              ],
            ] as const
          ).map(([Icon, title, detail]) => (
            <li key={title} className="flex gap-4 py-4">
              <Icon className="mt-0.5 size-5 shrink-0 text-primary" aria-hidden="true" />
              <div>
                <h2 className="font-semibold">{title}</h2>
                <p className="mt-1 leading-relaxed text-muted-foreground">{detail}</p>
              </div>
            </li>
          ))}
        </ol>
        <MonitoringSetup workspaceId={activeWorkspaceId} />
        <div className="mt-5 flex flex-wrap items-center gap-3">
          <Button size="lg" onClick={() => setAddOpen(true)}>
            <Plus />
            Add project
          </Button>
          <Button asChild size="lg" variant="outline">
            <Link to="/settings?section=agents">Configure agents</Link>
          </Button>
          <GuideLink guide="tour" />
        </div>
      </section>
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

  const projectWorkspaceId = projects?.find((p) => p.id === projectId)?.workspace_id;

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
        <Route path="/import" element={<SessionImportPage />} />
        <Route path="/settings" element={<SettingsPage />} />
        {/* Phase 16 — top-level Scratchpad route (plain sibling of
            /settings; no params, NOT wrapped in BoardWorkspaceSync — the
            scratchpad has no workspace linkage). */}
        <Route path="/global" element={<GlobalTaskPage />} />
        {/* Phase 11 — bare top-level Activity route (sibling of /settings).
            scope/window live in localStorage (CONTEXT D-06), so /activity has
            NO :projectId and is NOT wrapped in BoardWorkspaceSync. */}
        <Route path="/inbox" element={<InboxPage />} />
        <Route path={activeSessionsPath} element={<ActiveSessionsPage />} />
        <Route path="/automations" element={<AutomationsPage />} />
        <Route path="/notifications" element={<NotificationsPage />} />
        <Route path="/activity" element={<ActivityPage />} />
        {/* Dev/debug surface for the terminal engine (D-12) — reached by URL */}
        <Route path="/terminal" element={<TerminalPage />} />
      </Route>
    </Routes>
  );
}
