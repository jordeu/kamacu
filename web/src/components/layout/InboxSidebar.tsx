import { lazy, useRef, useState } from "react";
import { Link } from "react-router";
import { ArrowUpRight, CheckCheck, ChevronLeft, ChevronRight, CirclePlay, Inbox } from "lucide-react";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { Button } from "@/components/ui/button";
import { useInbox } from "@/api/inbox";
import { useInboxFavicon } from "@/lib/useInboxFavicon";
import { AutomationFooter } from "@/components/automations/AutomationFooter";
import { useOpenCatchUp } from "@/lib/useCatchUp";
import { useIsMobile } from "@/hooks/use-mobile";
import { Sheet, SheetContent, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { ContentBoundary } from "@/components/ContentBoundary";

const CompactMessage = lazy(() => import("./CompactMessage"));

export function InboxSidebar() {
  const isMobile = useIsMobile();
  const isCompact = useIsMobile(1280);
  const [collapsed, setCollapsed] = useState(() => localStorage.getItem("kamacu:inbox-collapsed") !== "0");
  const drawerRef = useRef<HTMLDivElement>(null);
  const openCatchUp = useOpenCatchUp();
  const toggleButton = useRef<HTMLButtonElement | null>(null);
  const [offset, setOffset] = useState(0);
  const [notice, setNotice] = useState("");
  const inbox = useInbox("pending", offset, "oldest");
  // Keep the global count subscribed to a stable query while message pages load.
  const pendingCount = useInbox("pending", 0, "oldest");
  function toggle() {
    setCollapsed((current) => {
      localStorage.setItem("kamacu:inbox-collapsed", current ? "0" : "1");
      return !current;
    });
  }
  function collapse() {
    localStorage.setItem("kamacu:inbox-collapsed", "1");
    setCollapsed(true);
  }
  const count = pendingCount.data?.pending_count;
  useInboxFavicon(count);
  const panel = <div className={collapsed ? "flex h-full min-h-0 flex-col items-center gap-4 py-4" : "flex h-full min-h-0 w-full flex-col"}>
      <div className={`flex items-center gap-2 ${collapsed ? "relative flex-col" : "shrink-0 border-b border-border px-4 py-3"}`}>
        <Tooltip><TooltipTrigger asChild><Button ref={toggleButton} size="icon-sm" variant={collapsed && (count ?? 0) > 0 ? "secondary" : "ghost"} className={collapsed ? `size-9 ${ (count ?? 0) > 0 ? "bg-orange-500/10 text-orange-400 ring-1 ring-orange-400/40 hover:bg-orange-500/20" : ""}` : undefined} onClick={toggle} aria-expanded={!collapsed} aria-controls="inbox-sidebar-messages" aria-label={`${collapsed ? "Expand" : "Collapse"} inbox sidebar`} title={collapsed ? "Expand inbox" : "Collapse inbox"}>
          {collapsed ? <Inbox className="size-4" /> : <ChevronRight className="size-4" />}
        </Button></TooltipTrigger><TooltipContent side="left">{collapsed ? "Expand inbox" : "Collapse inbox"}</TooltipContent></Tooltip>
        {!collapsed && <Link to="/inbox" onClick={collapse} className="min-w-0 flex-1 text-sm font-semibold hover:underline">Inbox</Link>}
        <span aria-label={count === undefined ? "Loading pending messages" : `${count} pending messages`} aria-live="polite" className={`${collapsed ? "pointer-events-none absolute -right-0.5 -top-1.5 min-w-4 px-1 text-[10px] ring-2 ring-sidebar" : "px-2 text-xs"} rounded-full py-0.5 text-center font-semibold tabular-nums ${(count ?? 0) > 0 ? "bg-orange-500/20 text-orange-400" : "text-muted-foreground"}`}>{count === undefined ? "…" : collapsed && count > 99 ? "99+" : count}</span>
        {!collapsed && <Button size="sm" variant="outline" onClick={openCatchUp}><CirclePlay className="size-3.5" />Catch up</Button>}
        {!collapsed && <Button asChild size="icon-sm" variant="ghost"><Link to="/inbox" onClick={collapse} aria-label="Open full inbox"><ArrowUpRight className="size-4" /></Link></Button>}
      </div>
      {collapsed && <Tooltip><TooltipTrigger asChild><Button size="icon-sm" variant="ghost" onClick={openCatchUp} aria-label="Catch up"><CirclePlay className="size-4" /></Button></TooltipTrigger><TooltipContent side="left">Catch up</TooltipContent></Tooltip>}
      {!collapsed && <div id="inbox-sidebar-messages" className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
        <div className="flex items-center justify-between px-4 pb-2 pt-4 text-xs text-muted-foreground"><span className="font-medium">Waiting for you</span><span>Oldest first</span></div>
        {notice && <p role="status" className="border-b border-border p-3 text-xs">{notice}</p>}
        {inbox.isError && <div role="alert" className="p-3 text-sm">Couldn’t refresh inbox.<Button variant="ghost" size="sm" onClick={() => void inbox.refetch()}>Retry</Button></div>}
        {inbox.isPending && <p className="p-4 text-sm text-muted-foreground">Loading messages…</p>}
        {inbox.data?.items.length === 0 && <div className="flex flex-col items-center gap-2 px-6 py-10 text-center"><CheckCheck className="size-7 text-muted-foreground" aria-hidden="true" /><p className="text-sm font-medium">{offset ? "No more pending messages." : "You’re all caught up"}</p><p className="text-xs text-muted-foreground">New requests and completed tasks will appear here.</p></div>}
        <ContentBoundary>
          {inbox.data?.items.map((q) => <CompactMessage key={`${q.id}:${q.revision}`} question={q} onOpenTask={collapse} onResult={setNotice} />)}
        </ContentBoundary>
        {(offset > 0 || inbox.data?.has_more) && <nav aria-label="Sidebar inbox pages" className="flex justify-between p-3"><Button variant="ghost" size="sm" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - 50))}><ChevronLeft className="size-4" />Previous</Button><Button variant="ghost" size="sm" disabled={!inbox.data?.has_more} onClick={() => setOffset(offset + 50)}>Next</Button></nav>}
      </div>}
      <AutomationFooter collapsed={collapsed} onNavigate={collapse} />
    </div>;
  return <aside aria-label="Inbox sidebar" className={`relative hidden min-h-0 shrink-0 md:flex flex-col border-l border-border bg-sidebar pb-9 ${collapsed ? "w-12" : "w-12 xl:w-96"}`}>
    {isCompact && !isMobile && !collapsed ? <>
      <Button ref={toggleButton} size="icon-sm" variant="ghost" className="mx-auto mt-4" onClick={toggle} aria-label="Collapse inbox sidebar" aria-expanded aria-controls="inbox-sidebar-messages"><Inbox className="size-4" /></Button>
      <Sheet open onOpenChange={(open) => { if (!open) collapse(); }}>
        <SheetContent ref={drawerRef} side="right" aria-describedby={undefined} onOpenAutoFocus={(event) => { event.preventDefault(); drawerRef.current?.focus(); }} showCloseButton={false} className="data-[side=right]:w-[min(24rem,calc(100vw-3rem))] sm:max-w-none p-0" onCloseAutoFocus={(event) => { event.preventDefault(); toggleButton.current?.focus(); }}>
          <SheetHeader className="sr-only"><SheetTitle>Inbox</SheetTitle></SheetHeader>
          {panel}
        </SheetContent>
      </Sheet>
    </> : panel}
  </aside>;
}
