import { NotificationRunDetails } from "@/components/inbox/NotificationRunDetails";
import type { AutomationKind } from "@/api/automations";
import { useState } from "react";
import { Link, useSearchParams } from "react-router";
import { useProjects } from "@/api/queries";
import {
  handoffOutcome,
  useAutomationActivity,
  ruleBoard,
} from "@/api/automations";
import {
  useInboxAgentConfig,
  useSaveInboxAgentConfig,
  type InboxRule,
} from "@/api/inboxAgent";
import { useNotificationRules } from "@/api/notificationRules";
import { AutomationRuleDialog } from "@/components/automations/RuleEditor";
import { NotificationSchedule } from "@/components/inbox/NotificationSchedule";
import { NotificationProcessing } from "@/components/inbox/NotificationProcessing";
import { Button } from "@/components/ui/button";

export default function AutomationsPage() {
  const [params, setParams] = useSearchParams();
  const view = params.get("view") ?? "activity";
  const board = Number(params.get("board")) || 0;
  const projects = useProjects();
  function select(key: string, value: string) {
    const next = new URLSearchParams(params);
    next.set(key, value);
    setParams(next);
  }
  return (
    <main className="h-full overflow-y-auto p-4 sm:p-8">
      <div className="mx-auto max-w-3xl space-y-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h1 className="text-2xl font-semibold">Automations</h1>
          <label className="flex items-center gap-2 text-sm">
            Board
            <select
              className="rounded border bg-background p-2"
              value={board}
              onChange={(e) => select("board", e.target.value)}
            >
              <option value="0">All boards</option>
              {projects.data?.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
          </label>
        </div>
        <nav
          aria-label="Automation views"
          className="flex flex-wrap gap-2 border-b pb-3"
        >
          {[
            ["activity", "Activity"],
            ["triage", "Triage notifications"],
            ["reply", "Handle inbox messages"],
          ].map(([key, title]) => (
            <Button
              key={key}
              variant={view === key ? "secondary" : "ghost"}
              onClick={() => select("view", key)}
              aria-pressed={view === key}
            >
              {title}
            </Button>
          ))}
        </nav>
        {projects.error && <p role="alert">{projects.error.message}</p>}
        {view === "triage" || view === "reply" ? (
          <Manage key={view + board} kind={view} board={board} />
        ) : (
          <Activity key={board} board={board} />
        )}
      </div>
    </main>
  );
}
function Manage({ kind, board }: { kind: AutomationKind; board: number }) {
  const projects = useProjects(),
    triage = useNotificationRules(),
    inbox = useInboxAgentConfig(),
    save = useSaveInboxAgentConfig();
  const [editing, setEditing] = useState<InboxRule | "new" | null>(null);
  const config = inbox.data;
  const loading = kind === "triage" ? triage.isPending : inbox.isPending;
  const error = kind === "triage" ? triage.error : inbox.error;
  const rules = (
    kind === "triage"
      ? triage.data?.find((s) => s.status === "active")?.rules
      : config?.rules
  )?.filter(
    (r) => !board || !r.project_id || ruleBoard(r, projects.data)?.id === board,
  );
  return (
    <section className="space-y-5">
      {kind === "triage" ? (
        <>
          <NotificationProcessing layout="page" allBoards />
          <NotificationSchedule />
        </>
      ) : (
        config && (
          <div className="space-y-2">
            <label className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                checked={!config.replies_paused}
                disabled={save.isPending}
                onChange={(e) =>
                  save.mutate({ ...config, replies_paused: !e.target.checked })
                }
              />
              Allow automatic replies
            </label>
            <label className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                checked={!config.snooze_review_paused}
                disabled={save.isPending}
                onChange={(e) =>
                  save.mutate({
                    ...config,
                    snooze_review_paused: !e.target.checked,
                  })
                }
              />
              Check snoozed messages when they return
            </label>
            <p className="text-xs text-muted-foreground">
              These controls apply across all boards. Automatic replies require
              a model and an enabled rule.
            </p>
          </div>
        )
      )}
      <Link
        className="text-sm underline"
        to={`/settings?section=agents&agent=${kind === "triage" ? "notifications" : "inbox"}`}
      >
        Model settings
      </Link>
      <div className="flex items-center justify-between border-t pt-4">
        <h2 className="font-semibold">Rules</h2>
        <Button
          size="sm"
          disabled={loading || !!error}
          onClick={() => setEditing("new")}
        >
          Add rule
        </Button>
      </div>
      {loading && <p>Loading rules…</p>}
      {(error || save.error) && (
        <p role="alert">{(error || save.error)?.message}</p>
      )}
      {rules?.length === 0 && (
        <p className="text-sm text-muted-foreground">No rules in this scope.</p>
      )}
      <ul className="divide-y">
        {rules?.map((r) => (
          <li
            key={r.id}
            className="flex items-start justify-between gap-3 py-3"
          >
            <div className="min-w-0">
              <p className="break-words whitespace-pre-wrap text-sm">
                {r.text}
              </p>
              <p className="text-xs text-muted-foreground">
                {r.project_id
                  ? (ruleBoard(r, projects.data)?.name ?? "Unavailable board")
                  : "All boards"}{" "}
                · {r.enabled ? "Enabled" : "Disabled"}
              </p>
            </div>
            <Button size="sm" variant="outline" onClick={() => setEditing(r)}>
              Edit
            </Button>
          </li>
        ))}
      </ul>
      {editing && (
        <AutomationRuleDialog
          kind={kind}
          board={board || undefined}
          rule={editing === "new" ? undefined : editing}
          onClose={() => setEditing(null)}
        />
      )}
    </section>
  );
}
function Activity({ board }: { board: number }) {
  const [offset, setOffset] = useState(0);
  const query = useAutomationActivity(board, offset);
  return (
    <section className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="font-semibold">Recent handoffs</h2>
        <Link to="/notifications" className="text-sm underline">
          All source notifications
        </Link>
      </div>
      {query.isPending && <p>Loading activity…</p>}
      {query.error && <p role="alert">{query.error.message}</p>}
      {query.data?.items.length === 0 && (
        <p className="text-sm text-muted-foreground">
          No handoffs in this view yet.
        </p>
      )}
      <ul className="divide-y">
        {query.data?.items.map((item) => (
          <li key={item.id} className="py-3">
            <details>
              <summary className="cursor-pointer break-words text-sm">
                <strong>{handoffOutcome(item)}</strong> · {item.title}
              </summary>
              <div className="mt-2 space-y-1 pl-4 text-sm">
                <p className="text-xs text-muted-foreground">
                  {new Date(item.at).toLocaleString()} ·{" "}
                  {item.origin === "notification"
                    ? "Notification triage"
                    : "Inbox message"}
                  {item.assessment && " · Inbox assessment"}
                </p>
                {item.reason && <p>{item.reason}</p>}
                {item.batch_id && (
                  <NotificationRunDetails
                    id={item.batch_id}
                    label="Triage decision details"
                  />
                )}
                {item.delivery && <p>Delivery · {item.delivery}</p>}
                <Link
                  className="underline"
                  to={`/inbox?message=${encodeURIComponent(item.id)}`}
                >
                  Open message and details
                </Link>
              </div>
            </details>
          </li>
        ))}
      </ul>
      {(offset > 0 || query.data?.has_more) && (
        <nav aria-label="Activity pages" className="flex justify-between">
          <Button
            variant="outline"
            disabled={!offset}
            onClick={() => setOffset(offset - 30)}
          >
            Previous
          </Button>
          <Button
            variant="outline"
            disabled={!query.data?.has_more}
            onClick={() => setOffset(offset + 30)}
          >
            Next
          </Button>
        </nav>
      )}
    </section>
  );
}
