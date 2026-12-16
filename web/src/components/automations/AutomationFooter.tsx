import { Link, useMatch, useSearchParams } from "react-router";
import { Workflow } from "lucide-react";
import {
  useNotificationStatus,
  useProcessNotifications,
} from "@/api/notifications";
import {
  useAutomationActivity,
  handoffOutcome,
  ruleBoard,
} from "@/api/automations";
import { useProjects } from "@/api/queries";
import { useInboxAgentConfig } from "@/api/inboxAgent";
import { Button } from "@/components/ui/button";

export function AutomationFooter({
  collapsed = false,
  onNavigate,
}: {
  collapsed?: boolean;
  onNavigate?: () => void;
}) {
  const match = useMatch("/projects/:projectId/*");
  const automations = useMatch("/automations");
  const [params] = useSearchParams();
  const board =
    Number(automations ? params.get("board") : match?.params.projectId) || 0;
  const projects = useProjects();
  const activity = useAutomationActivity(board);
  const triage = useNotificationStatus();
  const config = useInboxAgentConfig();
  const start = useProcessNotifications();
  const url = `/automations?board=${board}`;
  if (collapsed)
    return (
      <Link
        to={url}
        onClick={onNavigate}
        aria-label="Open Automations"
        title="Automations"
        className="relative mx-auto mt-2 rounded-md p-2 hover:bg-muted"
      >
        <Workflow className="size-4" />
        {(triage.data?.pending_count ?? 0) > 0 && (
          <span
            aria-label={`${triage.data?.pending_count} pending notifications`}
            className="absolute -right-1 -top-1 rounded-full bg-muted px-1 text-[10px]"
          >
            {triage.data?.pending_count}
          </span>
        )}
      </Link>
    );
  const run = triage.data?.processing;
  const working = run?.status === "queued" || run?.status === "running";
  const latest = activity.data?.items?.[0];
  const replyState = !config.data
    ? "Unavailable"
    : config.data.replies_paused
      ? "Paused"
      : config.data.profile_id &&
          config.data.rules?.some((r) => {
            if (!r.enabled) return false;
            if (!r.project_id) return true;
            const project = ruleBoard(r, projects.data);
            return !!project && (!board || project.id === board);
          })
        ? "On"
        : "Off";
  return (
    <section
      aria-label="Automations"
      className="shrink-0 space-y-2 border-t border-border bg-muted/20 px-4 py-3 text-xs"
    >
      <div className="flex items-center justify-between">
        <Link
          onClick={onNavigate}
          to={url}
          className="flex items-center gap-2 font-semibold"
        >
          <Workflow className="size-4" />
          Automations
        </Link>
        <Link onClick={onNavigate} className="underline" to={url}>
          Activity
        </Link>
      </div>
      <div className="flex flex-wrap items-center justify-between gap-1">
        <Link onClick={onNavigate} to={url + "&view=triage"}>
          Triage notifications
        </Link>
        <Button
          size="sm"
          variant="outline"
          aria-label="Process all pending notifications"
          disabled={
            !triage.data?.pending_count ||
            triage.data.model_configured === false ||
            working ||
            start.isPending
          }
          onClick={() => start.mutate()}
        >
          {working
            ? "Processing…"
            : `Process all pending (${triage.data?.pending_count ?? "…"})`}
        </Button>
      </div>
      <div className="flex justify-between gap-2">
        <Link onClick={onNavigate} to={url + "&view=reply"}>
          Handle inbox messages
        </Link>
        <span className="text-muted-foreground">{replyState}</span>
      </div>
      {working && run?.progress && (
        <p role="status">
          {run.progress.stage} · {run.progress.completed} / {run.progress.total}
        </p>
      )}
      {!working && run?.status === "completed" && (
        <Link
          className="block text-muted-foreground"
          to="/notifications"
          onClick={onNavigate}
        >
          Last triage · {run.notification_count} processed · {run.action_count}{" "}
          Inbox messages
        </Link>
      )}
      {latest && (
        <Link
          onClick={onNavigate}
          to={`/inbox?message=${encodeURIComponent(latest.id)}`}
          className="block truncate text-muted-foreground"
          title={latest.title}
        >
          {handoffOutcome(latest)} · {latest.title}
        </Link>
      )}
      {(start.error ||
        triage.error ||
        activity.error ||
        config.error ||
        (run?.status === "failed" && triage.data?.failed_batch_pending !== false)) && (
        <p role="alert" className="break-words text-destructive">
          {(start.error || triage.error || activity.error || config.error)
            ?.message || run?.error}
        </p>
      )}
    </section>
  );
}
