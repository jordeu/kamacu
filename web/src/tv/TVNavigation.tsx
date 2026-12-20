import { useEffect } from "react";
import { Link, useLocation } from "react-router";
import {
  Activity, Bell, Columns3, Download, Inbox, LayoutGrid, Monitor, Network,
  NotebookPen, Settings, Terminal, Workflow,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { useFrontend } from "@/frontends/context";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { useActiveWorkspace } from "@/lib/useActiveWorkspace";
import { installRemote } from "./remote";
import "./tv.css";

export function TVNavigation() {
  const { activeWorkspaceId } = useActiveWorkspace();
  const location = useLocation();
  const frontend = useFrontend();
  const status = frontend?.mode === "off" ? "Control off" : frontend?.connected ? "Connected" : "Connecting…";

  useEffect(installRemote, []);
  useEffect(() => {
    if (document.activeElement?.matches("body,#root")) window.KamacuTV?.menu();
  }, [location.key]);

  const views = [
    [Columns3, "Board", "/"],
    [Network, "Workspace", activeWorkspaceId && `/workspaces/${activeWorkspaceId}/overview`],
    [NotebookPen, "Scratchpad", "/global"],
    [Inbox, "Inbox", "/inbox"],
    [Activity, "Activity", "/activity"],
    [Workflow, "Automations", "/automations"],
    [Bell, "Notifications", "/notifications"],
    [Terminal, "Terminals", "/terminal"],
    [Download, "Import", "/import"],
    [Settings, "Settings", "/settings"],
  ] as const;

  return (
    <nav data-tv-row aria-label="TV navigation" className="flex shrink-0 items-center gap-1 border-b bg-sidebar px-3 py-2">
      <Dialog>
        <DialogTrigger asChild>
          <Button data-tv-menu variant="secondary"><LayoutGrid /> Views</Button>
        </DialogTrigger>
        <DialogContent className="sm:max-w-xl" onOpenAutoFocus={(event) => {
          event.preventDefault();
          document.querySelector<HTMLElement>("[data-tv-view]")?.focus();
        }}>
          <DialogHeader>
            <DialogTitle>Kamacu TV</DialogTitle>
          <DialogDescription>Use the arrows to move and OK to select. Hold Up or Down to scroll. Hold OK for a pointer or to change servers.</DialogDescription>
          </DialogHeader>
          <div className="grid grid-cols-3 gap-2">
            {views.map(([Icon, name, url]) => url ? (
              <DialogClose key={name} asChild>
                <Button asChild variant="outline" className="h-11 justify-start gap-2">
                  <Link to={url} data-tv-view><Icon />{name}</Link>
                </Button>
              </DialogClose>
            ) : null)}
          </div>
        </DialogContent>
      </Dialog>
      <Button variant="ghost" asChild>
        <Link to="/global" aria-current={location.pathname === "/global" ? "page" : undefined}>
          <NotebookPen /> Scratchpad
        </Link>
      </Button>
      <Button variant="ghost" asChild><Link to="/inbox"><Inbox /> Inbox</Link></Button>
      <span className="ml-auto truncate px-2 text-xs text-muted-foreground">Hold OK for controls</span>
      {frontend && (
        <Button variant="outline" asChild>
          <Link to="/settings?section=agents&agent=assistant" data-local-only="" title="Change TV name and MCP control">
            <Monitor className={frontend.connected ? "text-emerald-500" : ""} />
            <span className="max-w-40 truncate">{frontend.name}</span>
            <span className="text-xs text-muted-foreground" aria-live="polite">{status}</span>
          </Link>
        </Button>
      )}
    </nav>
  );
}
