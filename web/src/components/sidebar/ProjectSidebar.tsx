import { Fragment, useCallback, useLayoutEffect, useRef, useState } from "react";
import { Link, useLocation, useParams } from "react-router";
import { BellOff, Plus, Settings, PanelsTopLeft } from "lucide-react";
import { useProjects, useWorkspaces } from "@/api/queries";
import type { Project } from "@/api/types";
import { useAgentStatuses } from "@/api/agents";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarTrigger,
} from "@/components/ui/sidebar";
import { useSidebar } from "@/components/ui/use-sidebar";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { ProjectAvatar } from "@/components/ui/ProjectAvatar";
import { KamacuMark } from "@/components/brand/KamacuMark";
import { AddProjectDialog } from "@/components/sidebar/AddProjectDialog";
import { ProjectMenu } from "@/components/sidebar/ProjectMenu";
import { WorkspaceSwitcher } from "@/components/sidebar/WorkspaceSwitcher";
import { AutomationFooter } from "@/components/automations/AutomationFooter";
import { useActiveWorkspace } from "@/lib/useActiveWorkspace";

export function ProjectSidebar() {
  const { setOpenMobile, state, isMobile, openMobile } = useSidebar();
  const { data: projects } = useProjects();
  const { data: workspaces } = useWorkspaces();
  const { data: agentStatuses } = useAgentStatuses();
  const { activeWorkspaceId } = useActiveWorkspace();
  const { projectId } = useParams();
  const location = useLocation();
  const [addOpen, setAddOpen] = useState(false);
  const workspaceProjects = (projects ?? [])
    .filter((project) => project.workspace_id === activeWorkspaceId)
    .sort((a, b) => Number(Boolean(b.pinned)) - Number(Boolean(a.pinned)));
  const pinnedCount = workspaceProjects.filter((project) => project.pinned).length;
  const mutedWorkspaces = new Set(workspaces?.filter((ws) => ws.notifications_muted).map((ws) => ws.id));
  // Several checkouts can share a single GitHub notification feed.
  const mutedRepos = new Map<string, number>();
  for (const project of projects ?? []) {
    if (!project.github_repo) continue;
    if (!project.notifications_muted && !mutedWorkspaces.has(project.workspace_id)) continue;
    const repo = project.github_repo.toLowerCase();
    mutedRepos.set(repo, (mutedRepos.get(repo) ?? 0) + 1);
  }
  function inheritedMute(project: Project) {
    if (!project.github_repo) return;
    if (mutedWorkspaces.has(project.workspace_id)) return "this workspace";
    const count = mutedRepos.get(project.github_repo.toLowerCase()) ?? 0;
    if (count > (project.notifications_muted ? 1 : 0)) return "another project linked to this repository";
  }

  const activeProjectRef = useRef<HTMLAnchorElement>(null);
  // The mobile sheet mounts its links after the parent's opening effect.
  const attachActiveProject = useCallback((node: HTMLAnchorElement | null) => {
    activeProjectRef.current = node;
    node?.scrollIntoView({ block: "nearest" });
  }, []);

  // Reveal the current project on initial load, navigation, and sidebar toggles.
  // Ordinary scrolling stays under the user's control between these changes.
  useLayoutEffect(() => {
    activeProjectRef.current?.scrollIntoView({ block: "nearest" });
  }, [projectId, activeWorkspaceId, projects?.length, state, isMobile, openMobile]);

  // D-49: count agents (not tasks-with-sessions) waiting for input, per project.
  const waitingByProject = new Map<number, number>();
  for (const entry of agentStatuses ?? []) {
    if (entry.status === "waiting") {
      waitingByProject.set(
        entry.projectId,
        (waitingByProject.get(entry.projectId) ?? 0) + 1,
      );
    }
  }

  return (
    <Sidebar collapsible="icon" className="pb-9" role="navigation" aria-label="Workspace navigation">
      <SidebarHeader className="min-h-14 shrink-0 flex-row items-center justify-between border-b group-data-[collapsible=icon]:justify-center">
        {/* Brand lockup (D-07/D-09; D-08 revised at 20-04 UAT): the KamacuMark
            ember spark + "Kamacu" wordmark are EXPANDED-ONLY. When the sidebar is
            collapsed to the icon rail the whole lockup is hidden so the mark can't
            misalign with the toggle button — the rail then shows only the toggle. */}
        <span className="flex items-center gap-2 px-1 group-data-[collapsible=icon]:hidden">
          <KamacuMark className="size-7 shrink-0" />
          <span className="text-base font-semibold tracking-tight group-data-[collapsible=icon]:hidden">
            Kamacu
          </span>
        </span>
        <Tooltip>
          <TooltipTrigger asChild>
            <SidebarTrigger aria-label="Toggle sidebar" />
          </TooltipTrigger>
          <TooltipContent side="right">Toggle sidebar (Ctrl+B)</TooltipContent>
        </Tooltip>
      </SidebarHeader>

      <SidebarContent className="overflow-hidden">
        {/* Keep the expanded-only workspace switcher outside the scrolling list. */}
        <div className="shrink-0 group-data-[collapsible=icon]:hidden">
          <WorkspaceSwitcher />
          <p className="mt-3 px-5 text-xs font-medium text-muted-foreground max-md:hidden">Projects</p>
        </div>
        <nav
          aria-label="Projects"
          tabIndex={0}
          className="no-scrollbar min-h-0 flex-1 overflow-x-hidden overflow-y-auto overscroll-contain [overflow-anchor:none] outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-sidebar-ring"
        >
          <SidebarMenu className="gap-1 px-2 py-1 group-data-[collapsible=icon]:items-center group-data-[collapsible=icon]:gap-1 group-data-[collapsible=icon]:px-0">
            {/* Both sidebar modes share workspace filtering and pinned-first
                ordering. Preserve the API's name order within each group. */}
            {workspaceProjects.map((project, index) => {
              const count = waitingByProject.get(project.id) ?? 0;
              const isActive = projectId === String(project.id);
              // Reuse the EXACT existing chip copy for the avatar a11y label.
              const waitingLabel =
                count === 1
                  ? "1 agent waiting for input"
                  : `${count} agents waiting for input`;
              // The Link name source is its aria-label (tooltip is supplementary);
              // append the waiting copy when present so the rail/row announces both.
              const linkLabel =
                count > 0 ? `${project.name}, ${waitingLabel}` : project.name;
              const mutedBy = inheritedMute(project);
              const muteLabel = project.notifications_muted
                ? "GitHub notifications muted"
                : mutedBy ? `GitHub notifications muted by ${mutedBy}` : undefined;
              return (
                <Fragment key={project.id}>
                  {pinnedCount > 0 && index === pinnedCount && (
                    <li className="mx-3 my-2 self-stretch group-data-[collapsible=icon]:mx-2">
                      <div role="separator" aria-label="Other projects" className="border-t border-sidebar-border" />
                    </li>
                  )}
                  <SidebarMenuItem>
                    <SidebarMenuButton
                      asChild
                      size="sm"
                      isActive={isActive}
                      tooltip={muteLabel ? `${project.name} · ${muteLabel}` : project.name}
                      className="min-h-9 px-3 text-sm transition-colors group-data-[collapsible=icon]:size-10! group-data-[collapsible=icon]:justify-center group-data-[collapsible=icon]:rounded-md group-data-[collapsible=icon]:p-0!"
                    >
                      <Link
                        ref={isActive ? attachActiveProject : undefined}
                        to={`/projects/${project.id}`}
                        aria-label={linkLabel}
                        aria-description={muteLabel}
                        aria-current={isActive ? "page" : undefined}
                      >
                        {/* Collapsed rail (ICON-05/06/07/08/09): the size-6 avatar is
                            centered in a 40px rounded-md icon-mode button that fills
                            the rail row. The active project is highlighted by that
                            button's bg-sidebar-accent fill — the SAME filled-row
                            treatment the expanded selection uses, not a ring on the
                            avatar. Hidden when expanded; the side=right tooltip
                            carries the full project name. */}
                        <span className="hidden group-data-[collapsible=icon]:flex">
                          <ProjectAvatar
                            size="rail"
                            letters={project.icon_letters}
                            color={project.icon_color}
                            waiting={count > 0}
                            waitingLabel={waitingLabel}
                          />
                        </span>
                        {/* Expanded row (ICON-10): inline avatar before the unchanged
                            name + the existing amber count chip. No dot here (D-08).
                            Hidden in icon mode so only the rail avatar shows. */}
                        <ProjectAvatar
                          size="inline"
                          aria-hidden="true"
                          letters={project.icon_letters}
                          color={project.icon_color}
                          className="group-data-[collapsible=icon]:hidden"
                        />
                        <span className="min-w-0 flex-1 truncate group-data-[collapsible=icon]:hidden">
                          {project.name}
                        </span>{" "}
                        {muteLabel && (
                          <span title={muteLabel} className="shrink-0 text-muted-foreground group-data-[collapsible=icon]:hidden">
                            <BellOff aria-hidden className="size-3.5!" />
                          </span>
                        )}
                        {/* UI-SPEC: chip is static (never pulses) and not
                            independently clickable — the row Link is the action. */}
                        {count > 0 && (
                          <span
                            aria-hidden="true"
                            className="ml-auto inline-flex min-w-[18px] shrink-0 items-center justify-center rounded-full bg-amber-400/10 px-1 text-xs font-medium text-amber-400 tabular-nums group-data-[collapsible=icon]:hidden"
                          >
                            {count}
                          </span>
                        )}
                      </Link>
                    </SidebarMenuButton>
                    <ProjectMenu project={project} mutedBy={mutedBy} />
                  </SidebarMenuItem>
                </Fragment>
              );
            })}
          </SidebarMenu>
        </nav>
        <div className="no-scrollbar max-h-[40%] shrink-0 overflow-y-auto md:hidden">
          <AutomationFooter onNavigate={() => setOpenMobile(false)} />
        </div>
      </SidebarContent>

      <SidebarFooter className="border-t shrink-0 flex-row items-center gap-2 md:flex-col md:items-stretch md:gap-1 group-data-[collapsible=icon]:justify-center group-data-[collapsible=icon]:px-0">
        <Button
          variant="ghost"
          size="sm"
          className="flex-1 justify-start md:min-h-9 md:flex-none md:px-3 md:text-sm group-data-[collapsible=icon]:hidden"
          onClick={() => setAddOpen(true)}
        >
          <Plus />
          Add project
        </Button>
        {activeWorkspaceId !== null && (
          <Tooltip>
            <TooltipTrigger asChild>
              <Button asChild variant="ghost" size="icon-sm"
                className={cn(
                  "md:h-9 md:w-full md:justify-start md:gap-2 md:px-3 group-data-[collapsible=icon]:mx-auto group-data-[collapsible=icon]:size-10 group-data-[collapsible=icon]:justify-center group-data-[collapsible=icon]:rounded-md group-data-[collapsible=icon]:p-0",
                  location.pathname === `/workspaces/${activeWorkspaceId}/overview` && "bg-sidebar-accent text-sidebar-accent-foreground",
                )}
              >
                <Link to={`/workspaces/${activeWorkspaceId}/overview`} aria-label="Workspace overview"
                  aria-current={location.pathname === `/workspaces/${activeWorkspaceId}/overview` ? "page" : undefined}
                  onClick={() => setOpenMobile(false)}>
                  <PanelsTopLeft className="size-4" aria-hidden="true" />
                  <span className="hidden md:inline group-data-[collapsible=icon]:hidden">Workspace overview</span>
                </Link>
              </Button>
            </TooltipTrigger>
            <TooltipContent side="right">Workspace overview</TooltipContent>
          </Tooltip>
        )}
        {/* SET-01: gear → dedicated full-page /settings route. Active state
            reuses the selected-sidebar-item treatment from the project rows.
            Hides in the collapsed rail (the Overview button above takes the
            rail footer slot). */}
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              asChild
              variant="ghost"
              size="icon-sm"
              className={cn(
                "md:h-9 md:w-full md:justify-start md:gap-2 md:px-3 group-data-[collapsible=icon]:hidden",
                location.pathname === "/settings" &&
                  "bg-sidebar-accent text-sidebar-accent-foreground",
              )}
            >
              <Link to="/settings" aria-label="Settings">
                <Settings className="size-4" />
                <span className="hidden md:inline">Settings</span>
              </Link>
            </Button>
          </TooltipTrigger>
          <TooltipContent side="right">Settings</TooltipContent>
        </Tooltip>
      </SidebarFooter>

      <AddProjectDialog open={addOpen} onOpenChange={setAddOpen} />
    </Sidebar>
  );
}
