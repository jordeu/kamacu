import { useFrontendInbox } from "@/frontends/targets";
import { useState } from "react";
import { useSearchParams } from "react-router";
import { Inbox, AlarmClock, Check, Clock } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { useInbox, useInboxMessage, type InboxView } from "@/api/inbox";

import { useOpenCatchUp } from "@/lib/useCatchUp";
import { InboxMessage } from "@/components/inbox/InboxMessage";

export default function InboxPage() {
  const openCatchUp = useOpenCatchUp();
  const [params, setParams] = useSearchParams();
  const messageID = params.get("message");
  const selected = useInboxMessage(messageID);
  const [view, setView] = useState<InboxView>("pending");
  const [offset, setOffset] = useState(0);
  const [notice, setNotice] = useState("");
  const inbox = useInbox(view, offset);
  const activeView = messageID && selected.data ? (selected.data.status === "pending" ? (selected.data.snoozed_until ? "snoozed" : "pending") : "archived") : view;
  useFrontendInbox(activeView, selected.data?.id);
  return <div className="h-full overflow-y-auto p-4 sm:p-6">
    <div className="mx-auto w-full max-w-5xl">
      <div className="flex items-center justify-between gap-3"><h1 className="text-2xl font-semibold tracking-tight">Inbox</h1><Button variant="outline" onClick={openCatchUp}>Catch up</Button></div>
      <p className="mt-1 text-sm text-muted-foreground">Questions and completed work, across all your tasks.</p>
      <div className="mt-6 flex flex-wrap gap-2 border-b border-border pb-3" role="group" aria-label="Inbox view">
        {(["pending", "snoozed", "archived"] as const).map((tab) => <Button key={tab} variant={activeView === tab ? "secondary" : "ghost"} aria-pressed={activeView === tab} onClick={() => { setParams({}); setView(tab); setOffset(0); setNotice(""); }}>
          {tab === "pending" ? <Clock className="size-4" aria-hidden="true" /> : tab === "snoozed" ? <AlarmClock className="size-4" aria-hidden="true" /> : <Check className="size-4" aria-hidden="true" />}
          {tab === "pending" ? `Pending${inbox.data ? ` (${inbox.data.pending_count})` : ""}` : tab === "snoozed" ? "Snoozed" : "Archived"}
        </Button>)}
      </div>
      {notice && <p role="status" className="my-4 flex items-center gap-2 text-sm"><Check className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />{notice}</p>}
      {messageID && <>
        {selected.isPending && <Skeleton aria-label="Loading message" className="mt-4 h-24 w-full" />}
        {selected.isError && <div role="alert" className="my-4 flex items-center gap-3 text-sm"><p>Couldn’t load this message.</p><Button variant="outline" onClick={() => void selected.refetch()}>Retry loading message</Button></div>}
        {selected.data && <InboxMessage key={`${selected.data.id}:${selected.data.revision}`} question={selected.data} expanded onResult={setNotice} />}
      </>}
      {!messageID && inbox.isError && <div role="alert" className="mb-5 flex flex-wrap items-center gap-3 text-sm">
        <p>Couldn’t refresh your inbox.</p><Button variant="outline" onClick={() => void inbox.refetch()}>Retry loading</Button>
      </div>}
      {!messageID && (inbox.isPending ? <div aria-label="Loading inbox" className="space-y-4"><Skeleton className="h-6 w-2/3" /><Skeleton className="h-24 w-full" /><Skeleton className="h-10 w-1/2" /></div> : inbox.data && <>
        {inbox.data.items.length === 0 ? <div className="py-16 text-center">
          <Inbox className="mx-auto mb-4 size-6 text-muted-foreground" aria-hidden="true" />
          <h2 className="text-base font-medium">{view === "pending" ? "No messages waiting" : view === "snoozed" ? "No snoozed messages" : "No archived questions"}</h2>
          <p className="mt-2 text-sm text-muted-foreground">{view === "pending" ? "Agent questions and completion summaries will appear here." : view === "snoozed" ? "Snoozed messages appear here until they’re due or resolved." : "Answered, dismissed, and unanswered questions will appear here."}</p>
        </div> : inbox.data.items.map((q) => <InboxMessage key={`${q.id}:${q.revision}`} question={q} onResult={setNotice} />)}
        {(offset > 0 || inbox.data.has_more) && <nav aria-label="Inbox pages" className="mt-6 flex justify-between gap-3">
          <Button variant="outline" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - 50))}>Previous</Button>
          <Button variant="outline" disabled={!inbox.data.has_more} onClick={() => setOffset(offset + 50)}>Next</Button>
        </nav>}
      </>)}
    </div>
  </div>;
}
