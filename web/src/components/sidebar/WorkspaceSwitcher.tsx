import { useState } from "react";
import { useMatch, useNavigate } from "react-router";
import { BellOff, ChevronsUpDown, Plus, Settings } from "lucide-react";
import { useProjects, useWorkspaces } from "@/api/queries";
import { useSetNotificationsMuted } from "@/api/notifications";
import { getWorkspaceProject } from "@/lib/workspaceProject";
import { useActiveWorkspace } from "@/lib/useActiveWorkspace";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { WorkspaceNameDialog } from "@/components/sidebar/WorkspaceNameDialog";
import { ManageWorkspacesDialog } from "@/components/sidebar/ManageWorkspacesDialog";
import { NotificationMuteItem } from "@/components/sidebar/NotificationMuteItem";

/**
 * Expanded-only workspace switcher (WSNAV-01, D-01/D-02/D-11). The trigger shows
 * the active workspace's name + a chevron; the dropdown lists every workspace
 * (active marked with a ✓ via DropdownMenuCheckboxItem), then a New-workspace and
 * a Manage-workspaces entry. Picking a workspace sets it active and navigates to
 * that workspace's last active project, falling back to its first project.
 * Empty workspaces navigate to "/" for the workspace-scoped empty state.
 *
 * The whole switcher is hidden in the collapsed icon rail via
 * `group-data-[collapsible=icon]:hidden` (the same brand-lockup idiom as
 * ProjectSidebar) — mounted into the sidebar in plan 06.
 */
export function WorkspaceSwitcher() {
  const { activeWorkspaceId, setActiveWorkspaceId } = useActiveWorkspace();
  const { data: workspaces } = useWorkspaces();
  const { data: projects } = useProjects();
  const navigate = useNavigate();
  const onOverview = useMatch("/workspaces/:workspaceId/overview");

  const [menuOpen, setMenuOpen] = useState(false);
  const [nameOpen, setNameOpen] = useState(false);
  const [manageOpen, setManageOpen] = useState(false);

  const mute = useSetNotificationsMuted();
  const active = workspaces?.find((w) => w.id === activeWorkspaceId);
  const activeName = active?.name ?? "";

  // Name-sorted so the dropdown order is stable regardless of fetch order.
  const sorted = [...(workspaces ?? [])].sort((a, b) =>
    a.name.localeCompare(b.name),
  );

  function handlePick(id: number) {
    setActiveWorkspaceId(id);
    if (onOverview) {
      navigate(`/workspaces/${id}/overview`);
      return;
    }
    const project = getWorkspaceProject(id, projects ?? []);
    navigate(project ? `/projects/${project.id}` : "/");
  }

  return (
    <div className="px-2 group-data-[collapsible=icon]:hidden">
      <DropdownMenu open={menuOpen} onOpenChange={(open) => {
        if (open && mute.isError) mute.reset();
        setMenuOpen(open);
      }}>
        <DropdownMenuTrigger asChild>
          <button
            type="button"
            aria-label={`Workspace: ${activeName}`}
            aria-description={active?.notifications_muted ? "GitHub notifications muted" : undefined}
            className="flex min-h-7 w-full items-center gap-2 rounded-md px-3 text-sm font-medium outline-none transition-colors hover:bg-sidebar-accent focus-visible:bg-sidebar-accent data-[state=open]:bg-sidebar-accent"
          >
            <span className="min-w-0 flex-1 truncate text-left">
              {activeName}
            </span>
            {active?.notifications_muted && <BellOff aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />}
            <ChevronsUpDown
              className="size-4 shrink-0 text-muted-foreground"
              aria-hidden
            />
          </button>
        </DropdownMenuTrigger>
        <DropdownMenuContent side="bottom" align="start" className="w-68 max-w-[calc(100vw-1rem)]">
          {sorted.map((ws) => (
            <DropdownMenuCheckboxItem
              key={ws.id}
              checked={ws.id === activeWorkspaceId}
              onSelect={() => handlePick(ws.id)}
            >
              <span className="min-w-0 truncate">{ws.name}</span>
              {ws.notifications_muted && <BellOff aria-label="GitHub notifications muted" className="text-muted-foreground" />}
            </DropdownMenuCheckboxItem>
          ))}
          <DropdownMenuSeparator />
          {active && (
            <>
              <NotificationMuteItem
                scope="workspaces"
                target={active}
                update={mute}
                onSaved={() => setMenuOpen(false)}
              />
              <DropdownMenuSeparator />
            </>
          )}
          <DropdownMenuItem onSelect={() => setNameOpen(true)}>
            <Plus />
            New workspace
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => setManageOpen(true)}>
            <Settings />
            Manage workspaces…
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>

      <WorkspaceNameDialog
        mode="create"
        open={nameOpen}
        onOpenChange={setNameOpen}
      />
      <ManageWorkspacesDialog open={manageOpen} onOpenChange={setManageOpen} />
    </div>
  );
}
