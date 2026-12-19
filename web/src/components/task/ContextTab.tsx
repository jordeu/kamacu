import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { ChevronRight, RefreshCw } from "lucide-react";
import { useIntegrations } from "@/api/integrations";
import { useContextPreview, useTaskContext, type ContextEntry } from "@/api/taskContext";
import type { Agent } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { RecurringContext } from "./RecurringContext";

function Preview({ taskId, entry }: { taskId: number; entry: ContextEntry }) {
  const preview = useContextPreview(taskId, entry.id);
  if (preview.isError) return <p role="alert">Couldn’t read this file. Refresh to try again.</p>;
  if (preview.isPending) return <p role="status">Loading file…</p>;
  return (
    <>
      <code className="text-xs text-muted-foreground">{entry.path}</code>
      <pre className="mt-2 max-h-[50vh] overflow-y-auto whitespace-pre-wrap text-[13px] leading-5">{preview.data.text || "Empty file"}</pre>
      {preview.data.truncated && <p className="mt-2 text-amber-400">Showing the first 256 KiB.</p>}
    </>
  );
}

function EntryRow({ taskId, entry }: { taskId: number; entry: ContextEntry }) {
  const canPreview = entry.available && !entry.preview_blocked;
  const [open, setOpen] = useState(false);
  return (
    <li>
      <button
        type="button"
        className="flex w-full items-start gap-2 p-3 text-left enabled:hover:bg-muted/50 focus-visible:outline-blue-500"
        disabled={!canPreview}
        aria-expanded={canPreview && open}
        onClick={() => setOpen(!open)}
      >
        <ChevronRight aria-hidden className={`mt-0.5 size-4 shrink-0 text-muted-foreground ${open ? "rotate-90" : ""} ${canPreview ? "" : "invisible"}`} />
        <span className="min-w-0 flex-1">
          <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span className="font-medium">{entry.kind === "memory" ? entry.path : entry.display_name}</span>
            <span className="rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground capitalize">{entry.scope}</span>
            {entry.preview_blocked && <span className="text-xs text-muted-foreground">Preview unavailable</span>}
            {!entry.available && <span className="text-xs text-amber-400">Unavailable</span>}
          </span>
          {entry.description && <span className="mt-1 block text-muted-foreground">{entry.description}</span>}
        </span>
      </button>
      {open && canPreview && (
        <div className="border-t bg-muted/30 p-3 md:px-9">
          <Preview taskId={taskId} entry={entry} />
        </div>
      )}
    </li>
  );
}

const origins: Record<string, string> = {
  api: "API", board: "Board", mcp: "MCP", issue: "Issue import", pull_request: "Pull request",
  session_import: "Session import", recurrence: "Recurring task", notification: "Notification",
};

const order = { global: 0, workspace: 1, project: 2 };

export function ContextTab({ taskId, projectId, agent }: { taskId: number; projectId: number; agent?: Agent }) {
  const context = useTaskContext(taskId);
  const integrations = useIntegrations();
  const client = useQueryClient();
  const [filter, setFilter] = useState("");
  const entries = context.isSuccess ? context.data.entries : [];
  const memory = entries.filter(e => e.kind === "memory").sort((a, b) => order[a.scope] - order[b.scope]);
  const skills = entries.filter(e => e.kind === "skill").sort((a, b) => a.display_name.localeCompare(b.display_name));
  const query = filter.trim().toLowerCase();
  const matches = skills.filter(e =>
    [e.display_name, e.scope, e.description, e.path].some(value => value.toLowerCase().includes(query)),
  );
  const integration = integrations.data?.find(i => i.engine === agent?.engine);
  const decision = context.data?.decision;
  const dynamic = decision?.mode === "dynamic";
  const unavailable = entries.filter(e => !e.available).length;
  let guidance = "Refresh to see the latest file contents.";
  if (agent?.engine === "custom") {
    guidance = "Custom agents don’t receive this task’s context.";
  } else if (integrations.isError || (integrations.isSuccess && !integration)) {
    guidance = "Couldn’t verify whether the agent receives this context.";
  } else if (agent && integration) {
    guidance = integration.enabled
      ? `${agent.name} receives these links on start or resume. Refresh to see the latest file contents.`
      : `The Kamacu integration is off for ${agent.name}. This selection won’t be passed to the agent.`;
  }

  function rows(items: ContextEntry[]) {
    return (
      <ul className="divide-y overflow-hidden rounded-lg border">
        {items.map(entry => <EntryRow key={entry.id} taskId={taskId} entry={entry} />)}
      </ul>
    );
  }

  return (
    <div className="h-full max-w-[860px] space-y-5 overflow-y-auto pb-6 pr-1 text-sm [overflow-wrap:anywhere]">
      <header>
        <div className="flex items-center justify-between gap-2">
          <h2 className="text-base font-semibold">Kamacu context</h2>
          <Button size="sm" variant="ghost" disabled={context.isFetching} onClick={() => {
            void client.invalidateQueries({ queryKey: ["task-context", taskId] });
            void integrations.refetch();
          }}>
            <RefreshCw className={context.isFetching ? "animate-spin" : ""} /> Refresh
          </Button>
        </div>
        <p className="text-muted-foreground">{guidance}</p>
      </header>
      {context.isPending && <p role="status">Loading context…</p>}
      {context.isError && <p role="alert">Couldn’t load context. {context.error.message}</p>}
      {context.isSuccess && (
        <>
          {(unavailable > 0 || context.data.warning) && (
            <div className="space-y-1 text-amber-400" role="status">
              {unavailable > 0 && <p>{unavailable} {unavailable === 1 ? "file is" : "files are"} unavailable. Start or resume the task to reconnect restored files.</p>}
              {context.data.warning && <details><summary>Last setup warning</summary><p className="whitespace-pre-wrap">{context.data.warning}</p></details>}
            </div>
          )}
          {decision && (
            <p className="text-xs text-muted-foreground">
              {dynamic
                ? <>{decision.always_count} Always included · {decision.option_count === 0
                    ? "No optional items available"
                    : `${decision.selected_count} of ${decision.option_count} optional ${decision.option_count === 1 ? "item" : "items"} selected`}</>
                : decision.reason === "exact" ? "Exact selection at creation" : "Project defaults at creation"}
              {" · "}{origins[decision.route] ?? decision.route}
              {decision.initial_provisioning && decision.initial_provisioning !== "ready" && !context.data.warning &&
                " · Repaired after initial setup"}
            </p>
          )}
          {context.data.template_revision && <RecurringContext projectId={projectId} taskId={taskId} context={context.data} />}
          {!entries.length && <p>No skills or memories were selected for this task.</p>}
          {dynamic && entries.length > 0 && (
            <>
              {skills.length > 0 && <Input type="search" aria-label="Filter skills" placeholder="Filter skills…" className="h-8 max-w-60" value={filter} onChange={e => setFilter(e.target.value)} />}
              {(["always", "dynamic"] as const).map(inclusion => {
                const group = [...matches, ...memory].filter(e => e.inclusion === inclusion);
                return (
                  <section key={inclusion} className="space-y-2">
                    <h3 className="font-semibold">{inclusion === "always" ? "Always included" : "Selected at creation"} · {group.length}</h3>
                    {group.length ? rows(group) : <p className="text-muted-foreground">{query ? "No matching items." : "None"}</p>}
                  </section>
                );
              })}
              {memory.length > 1 && <p className="text-xs text-muted-foreground">Memory is read in global, workspace and project order.</p>}
            </>
          )}
          {!dynamic && skills.length > 0 && (
            <section className="space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h3 className="font-semibold">Skills <span className="text-muted-foreground">{query ? `${matches.length} of ${skills.length}` : skills.length}</span></h3>
                <Input type="search" aria-label="Filter skills" placeholder="Filter skills…" className="h-8 max-w-60" value={filter} onChange={e => setFilter(e.target.value)} />
              </div>
              {matches.length ? rows(matches) : <p className="text-muted-foreground">No matching skills.</p>}
            </section>
          )}
          {!dynamic && memory.length > 0 && (
            <section className="space-y-2">
              <h3 className="font-semibold">Memory <span className="text-muted-foreground">{memory.length}</span></h3>
              {memory.length > 1 && <p className="text-muted-foreground">Read in this order. Later files take precedence.</p>}
              {rows(memory)}
            </section>
          )}
        </>
      )}
    </div>
  );
}
