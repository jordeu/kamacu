import { useState } from "react";
import { ArrowLeft, ArrowRight, Check, ChevronDown, FolderGit2, GitBranch, Loader2, RefreshCw, Search } from "lucide-react";
import { useNavigate } from "react-router";
import { useWorkspaces } from "@/api/queries";
import { useSettings } from "@/api/settings";
import { editorLabels, selectedEditor } from "@/lib/ide";
import {
  useImportSessions, useRecentSessions, useSetupStatus,
  type Engine, type ImportProposal, type ProposedProject, type RecentSession,
} from "@/api/sessionImport";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useActiveWorkspace } from "@/lib/useActiveWorkspace";
import { formatDateTime } from "@/lib/time";
import { cn } from "@/lib/utils";

const selectStyle = "h-9 min-w-0 rounded-lg border border-input bg-card px-2 text-sm focus-visible:outline-ring max-md:h-11";

function sessionKey(s: RecentSession) {
  return `${s.engine}/${s.session_id}`;
}

function sessionCount(count: number) {
  return `${count} ${count === 1 ? "session" : "sessions"}`;
}

function proposalCount(sessions: number, projects: number) {
  return `${sessionCount(sessions)} in ${projects} ${projects === 1 ? "project" : "projects"}`;
}

function SessionRange({ days, change }: { days: number; change: (days: number) => void }) {
  return (
    <label className="flex items-center gap-2 text-xs text-muted-foreground">
      History
      <select aria-label="History" value={days} className={cn(selectStyle, "text-foreground")} onChange={(e) => change(Number(e.target.value))}>
        {[1, 7, 14, 30, 90, 365].map((n) => (
          <option value={n} key={n}>{n === 1 ? "Last 24 hours" : `Last ${n} days`}</option>
        ))}
      </select>
    </label>
  );
}

function AgentOptions({ proposal, choice, choose, firstRun }: {
  proposal: ImportProposal;
  choice: Engine | "";
  choose: (value: Engine | "") => void;
  firstRun: boolean;
}) {
  return (
    <fieldset>
      <legend className="mb-3 text-base font-semibold">Default coding agent</legend>
      {!firstRun && (
        <label className="mb-3 flex cursor-pointer items-center gap-2">
          <input type="radio" name="default-agent" className="size-4 accent-primary" checked={!choice} onChange={() => choose("")} />
          Keep the current default
        </label>
      )}
      <div className="overflow-hidden rounded-xl border bg-card/60">
        <div className="hidden grid-cols-[1fr_7rem_9rem_4rem] items-center gap-3 border-b px-4 py-2 text-xs text-muted-foreground lg:grid">
          <span>Agent</span><span>Command</span><span>Last used</span><span className="text-right">Sessions</span>
        </div>
        <div className="divide-y">
          {proposal.agents.map((agent) => (
            <label key={agent.engine} className={cn(
              "grid grid-cols-[1fr_auto] items-center gap-x-3 gap-y-1 px-4 py-3 lg:grid-cols-[1fr_7rem_9rem_4rem] lg:py-4",
              agent.installed && "cursor-pointer hover:bg-accent/70",
              agent.engine === choice && "bg-primary/5",
            )}>
              <span className="flex min-w-0 flex-wrap items-center gap-2">
                <input type="radio" name="default-agent" className="size-4 accent-primary" aria-label={agent.name}
                  checked={choice === agent.engine} disabled={!agent.installed} onChange={() => choose(agent.engine)} />
                <span className="break-all font-medium">{agent.name}</span>
                {proposal.suggested_default === agent.engine && (
                  <span className="rounded bg-primary/10 px-1.5 py-0.5 text-xs text-primary">Suggested</span>
                )}
              </span>
              <span className={cn("flex items-center gap-1 text-xs", agent.installed ? "text-emerald-400" : "text-muted-foreground")}>
                {agent.installed && <Check className="size-3.5" />}
                {agent.installed ? "Installed" : "Not found"}
              </span>
              <span className="text-xs text-muted-foreground max-lg:pl-6">
                {agent.last_used ? (
                  <time dateTime={agent.last_used} title={new Date(agent.last_used).toLocaleString()}>
                    <span className="lg:hidden">Last used </span>{formatDateTime(agent.last_used)}
                  </time>
                ) : agent.in_use ? "Data folder found" : "No history"}
              </span>
              <span className="text-right text-xs tabular-nums text-muted-foreground">
                {agent.recent_count}<span className="lg:hidden"> {agent.recent_count === 1 ? "session" : "sessions"}</span>
              </span>
            </label>
          ))}
        </div>
      </div>
      <p className="mt-3 text-sm text-muted-foreground">
        {proposal.suggested_default
          ? "Kamacu suggests the installed agent with the most sessions in this period. Imported tasks keep their original agent."
          : "Install a coding CLI on this computer to resume a conversation. You can still import saved sessions."}
      </p>
    </fieldset>
  );
}

function ProjectSelection({ project, selected, toggle, proposal, workspace, expanded }: {
  project: ProposedProject;
  selected: Set<string>;
  toggle: (sessions: RecentSession[], checked: boolean) => void;
  proposal: ImportProposal;
  workspace?: string;
  expanded: boolean;
}) {
  const [open, setOpen] = useState(expanded);
  const { sessions } = project;
  const count = sessions.filter((s) => selected.has(sessionKey(s))).length;
  const changedBranch = sessions.filter((s) => s.recorded_branch).length;
  return (
    <section className="overflow-hidden rounded-xl border bg-card/50">
      <div className="flex items-center gap-3 bg-card px-3 sm:px-4">
        <input type="checkbox" className="size-4 shrink-0 cursor-pointer accent-primary" aria-label={`Select project ${project.name}`}
          ref={(el) => { if (el) el.indeterminate = count > 0 && count < sessions.length; }}
          checked={count === sessions.length} onChange={(e) => toggle(sessions, e.target.checked)} />
        <button type="button" onClick={() => setOpen(!open)} aria-expanded={open}
          className="flex min-w-0 flex-1 items-center gap-2 py-3 text-left">
          <FolderGit2 aria-hidden className="hidden size-4 shrink-0 text-muted-foreground sm:block" />
          <span className="min-w-0 flex-1">
            <span className="block truncate font-semibold">{project.name}</span>
            <span className="block truncate text-xs text-muted-foreground" title={project.repo || project.repo_path}>
              {project.repo || project.repo_path}
            </span>
            {workspace && <span className="block text-xs text-primary">Existing project in {workspace}</span>}
            {changedBranch > 0 && (
              <span className="block text-xs text-amber-400">
                {sessionCount(changedBranch)} recorded on a different branch
              </span>
            )}
          </span>
          <span className="shrink-0 text-xs tabular-nums text-muted-foreground">{count} of {sessions.length}</span>
          <ChevronDown className={cn("size-4 shrink-0", open && "rotate-180")} />
        </button>
      </div>
      {open && sessions.map((s) => {
        const agent = proposal.agents.find((a) => a.engine === s.engine);
        return (
          <label key={sessionKey(s)} className="flex cursor-pointer items-start gap-3 border-t px-3 py-3 hover:bg-accent/50 sm:pr-5 sm:pl-10">
            <input type="checkbox" className="mt-0.5 size-4 shrink-0 accent-primary" aria-label={s.first_prompt || s.summary}
              checked={selected.has(sessionKey(s))} onChange={(e) => toggle([s], e.target.checked)} />
            <span className="min-w-0 flex-1">
              <span className="mb-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
                <span className="font-medium text-foreground">{agent?.name ?? s.engine}</span>
                {!agent?.installed && <span className="text-amber-400">Install to resume</span>}
                <span className="flex min-w-0 items-center gap-1"><GitBranch className="size-3 shrink-0" />
                  <span className="break-all font-mono">{s.branch || "Detached HEAD"}</span>
                </span>
                <time dateTime={s.last_activity} className="sm:ml-auto">{formatDateTime(s.last_activity)}</time>
              </span>
              <span className="line-clamp-2 font-medium [overflow-wrap:anywhere]" title={s.first_prompt}>{s.first_prompt || s.summary}</span>
              {s.summary && s.summary !== s.first_prompt && (
                <span className="mt-1 line-clamp-2 text-xs text-muted-foreground [overflow-wrap:anywhere]" title={s.summary}>{s.summary}</span>
              )}
              <span className="mt-1 block break-all font-mono text-xs text-muted-foreground">{s.cwd}</span>
              {s.recorded_branch && (
                <span className="mt-1 block break-all text-xs text-amber-400">Recorded on {s.recorded_branch}. Resume uses the current checkout.</span>
              )}
            </span>
          </label>
        );
      })}
    </section>
  );
}

function ReviewSessions({ proposal, selected, toggle, clear }: {
  proposal: ImportProposal;
  selected: Set<string>;
  toggle: (sessions: RecentSession[], checked: boolean) => void;
  clear: () => void;
}) {
  const { data: workspaces } = useWorkspaces();
  const [search, setSearch] = useState("");
  const q = search.trim().toLowerCase();
  const visible = proposal.projects.map((p) => ({
    ...p,
    sessions: p.sessions.filter((s) => !q || [p.name, p.repo, s.cwd, s.branch, s.first_prompt, s.summary, s.engine].some((value) => value?.toLowerCase().includes(q))),
  })).filter((p) => p.sessions.length);
  const sessions = visible.flatMap((p) => p.sessions);
  const hidden = q ? selected.size - sessions.filter((s) => selected.has(sessionKey(s))).length : 0;
  return (
    <div className="space-y-3">
      {proposal.projects.length > 0 && (
        <div className="flex flex-wrap items-center gap-2">
          <label className="relative min-w-40 flex-1">
            <Search className="absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input type="search" aria-label="Search sessions" placeholder="Search sessions" className="h-9 pl-8 max-md:h-11"
              value={search} onChange={(e) => setSearch(e.target.value)} />
          </label>
          <Button size="sm" variant="ghost" disabled={!sessions.length} onClick={() => toggle(sessions, true)}>{q ? "Select matches" : "Select all"}</Button>
          <Button size="sm" variant="ghost" onClick={clear}>Clear all</Button>
        </div>
      )}
      <p className="text-xs leading-relaxed text-muted-foreground" role="status">
        {proposalCount(sessions.length, visible.length)}
        {proposal.already_imported > 0 && ` · ${proposal.already_imported} already in Kamacu`}
        {proposal.skipped > 0 && ` · ${proposal.skipped} without an available Git checkout`}
        {hidden > 0 && <span className="block text-primary">{sessionCount(hidden)} selected outside this search</span>}
      </p>
      {!visible.length && (
        <div className="rounded-xl border border-dashed p-6 text-center">
          <h2 className="font-medium">{q ? "No matching sessions" : "No new sessions to import"}</h2>
          <p className="mt-1 text-sm text-muted-foreground">
            {q ? "Try a different search." : "Try a longer history window or start a conversation in a local Git repository."}
          </p>
        </div>
      )}
      {visible.map((p, index) => (
        <ProjectSelection key={`${p.project_id ?? p.repo ?? p.repo_path}-${Boolean(q)}`} project={p}
          workspace={workspaces?.find((w) => w.id === p.workspace_id)?.name}
          toggle={toggle} selected={selected} proposal={proposal} expanded={!!q || visible.length === 1 || (index === 0 && p.sessions.length <= 4)} />
      ))}
    </div>
  );
}

export default function SessionImportPage() {
  const setup = useSetupStatus();
  const workspaces = useWorkspaces();
  const { activeWorkspaceId } = useActiveWorkspace();
  if (setup.isError || workspaces.isError) {
    return <p role="alert" className="p-6">Couldn’t load setup. <Button variant="outline" onClick={() => { void setup.refetch(); void workspaces.refetch(); }}>Retry</Button></p>;
  }
  if (!setup.data || activeWorkspaceId === null) return <p role="status" className="p-6">Loading setup…</p>;
  return <Wizard firstRun={setup.data.needed} initialWorkspace={activeWorkspaceId} />;
}

function Wizard({ firstRun, initialWorkspace }: { firstRun: boolean; initialWorkspace: number }) {
  const [review, setReview] = useState(!firstRun);
  const [days, setDays] = useState(7);
  const [workspace, setWorkspace] = useState(String(initialWorkspace));
  const [name, setName] = useState("");
  const [engine, setEngine] = useState<Engine | "">("");
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const { data: workspaces } = useWorkspaces();
  const { setActiveWorkspaceId } = useActiveWorkspace();
  const scan = useRecentSessions(days);
  const settings = useSettings();
  const editor = selectedEditor(settings.data?.ide_editor);
  const proposal = scan.data;
  const save = useImportSessions();
  const navigate = useNavigate();
  const choice = engine || (firstRun ? proposal?.suggested_default : "") || "";
  const sessions = proposal?.projects.flatMap((p) => p.sessions) ?? [];
  const picked = sessions.filter((s) => selected.has(sessionKey(s)));
  const newWorkspace = workspace === "new";
  const duplicate = newWorkspace && workspaces?.some((w) => w.name.toLowerCase() === name.trim().toLowerCase());

  function toggle(items: RecentSession[], checked: boolean) {
    const next = new Set(selected);
    for (const item of items) {
      if (checked) next.add(sessionKey(item));
      else next.delete(sessionKey(item));
    }
    setSelected(next);
  }

  function confirm(skip = false) {
    save.mutate(skip ? { complete_setup: true, sessions: [] } : {
      complete_setup: firstRun,
      workspace_id: newWorkspace ? undefined : Number(workspace),
      workspace_name: newWorkspace ? name.trim() : undefined,
      default_engine: choice,
      sessions: picked.map((s) => ({
        engine: s.engine, session_id: s.session_id, expected_cwd: s.cwd, expected_branch: s.branch,
      })),
    }, {
      onSuccess(result) {
        const first = result.tasks[0];
        setActiveWorkspaceId(first?.workspace_id ?? result.workspace_id);
        navigate(first ? `/projects/${first.project_id}` : "/", { replace: true });
      },
    });
  }

  return (
    <div className="flex h-full flex-col">
      <div key={String(review)} className="min-h-0 flex-1 overflow-y-auto">
        <fieldset disabled={save.isPending} className="mx-auto min-w-0 max-w-3xl space-y-6 px-4 py-6 sm:px-7 md:py-10">
          <header>
            <div className="mb-3 flex items-center gap-2 text-xs font-medium text-primary">
              {firstRun ? `Step ${review ? 2 : 1} of 2` : "Session import"}
              <span className="h-px flex-1 bg-border" />
              <Button variant="ghost" size="sm" className="text-muted-foreground" disabled={save.isPending}
                onClick={() => firstRun ? confirm(true) : navigate("/", { replace: true })}>
                {firstRun ? "Skip setup" : "Cancel"}
              </Button>
            </div>
            <h1 className="text-2xl font-semibold tracking-tight sm:text-3xl">
              {review ? "Import recent sessions" : firstRun ? "Welcome to Kamacu" : "Detected agents"}
            </h1>
            <p className="mt-2 leading-relaxed text-muted-foreground">
              {review
                ? "Each session becomes a To Do task. Resume works directly in the original folder, including uncommitted changes. Tasks in the same folder share files."
                : "Pick up conversations from the coding agents you already use. Review projects and sessions before adding anything to your board."}
            </p>
          </header>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <SessionRange days={days} change={(n) => { setDays(n); setSelected(new Set()); save.reset(); }} />
            <Button variant="ghost" size="sm" onClick={() => {
              save.reset();
              setSelected(new Set());
              void scan.refetch();
              if (firstRun) void settings.refetch();
            }} disabled={scan.isFetching || save.isPending}>
              <RefreshCw className={cn(scan.isFetching && "animate-spin")} /> Rescan
            </Button>
          </div>
          {scan.isPending && <p role="status" className="flex items-center gap-2 text-muted-foreground"><Loader2 className="size-4 animate-spin" /> Checking local sessions…</p>}
          {scan.isError && <p role="alert" className="text-destructive">{scan.error.message}</p>}
          {proposal?.warnings?.map((message) => <p role="status" key={message} className="text-amber-400">{message}</p>)}
          {proposal && !review && (
            <AgentOptions proposal={proposal} choice={choice} choose={setEngine} firstRun={firstRun} />
          )}
          {firstRun && !review && settings.data?.ide_editor && (
            <div className="rounded-xl border bg-card/60 p-4 text-sm">
              <h2 className="font-semibold">Open in IDE</h2>
              <p className="mt-1 text-muted-foreground">
                {editor && editor !== "none"
                  ? `Diff will use ${editorLabels[editor]}. You can change this in Settings → Workspace.`
                  : "No editor selected. Install one and rescan, or choose one later in Settings → Workspace."}
              </p>
            </div>
          )}
          {proposal && review && (
            <>
              <div className="flex flex-wrap items-center gap-2">
                <label className="flex min-w-0 flex-wrap items-center gap-2 font-medium">
                  Workspace for new projects
                  <select aria-label="Workspace for new projects" className={cn(selectStyle, "max-w-full")} value={workspace} onChange={(e) => setWorkspace(e.target.value)}>
                    {workspaces?.map((w) => <option key={w.id} value={w.id}>{w.name}</option>)}
                    <option value="new">New workspace…</option>
                  </select>
                </label>
                {newWorkspace && <Input className="h-9 w-48 max-md:h-11" aria-label="Workspace name" placeholder="Workspace name" value={name} onChange={(e) => setName(e.target.value)} />}
                {duplicate && <p role="alert" className="text-sm text-destructive">Select that existing workspace from the list.</p>}
              </div>
              <ReviewSessions proposal={proposal} selected={selected} toggle={toggle} clear={() => setSelected(new Set())} />
            </>
          )}
        </fieldset>
      </div>
      <footer className="shrink-0 border-t bg-background">
        <div className="mx-auto max-w-3xl px-4 py-3 sm:px-7 md:py-4">
          {save.isError && <p role="alert" className="mb-2 text-sm text-destructive">{save.error.message}</p>}
          <div className="flex flex-wrap items-center justify-between gap-2">
            {!review ? (
              <>
                <span className="text-sm text-muted-foreground" role="status">
                  {proposal && proposalCount(sessions.length, proposal.projects.length)}
                </span>
                <Button size="lg" disabled={!proposal || scan.isFetching || save.isPending} onClick={() => { setEngine(choice); setReview(true); }}>
                  Review sessions <ArrowRight />
                </Button>
              </>
            ) : (
              <>
                <Button variant="ghost" disabled={save.isPending} onClick={() => setReview(false)}><ArrowLeft /> Agents</Button>
                <Button size="lg" disabled={!proposal || scan.isFetching || save.isPending || (!firstRun && !picked.length) || (newWorkspace && (!name.trim() || duplicate))}
                  onClick={() => confirm()}>
                  {save.isPending ? "Saving…" : picked.length ? `Import ${sessionCount(picked.length)}` : firstRun ? "Finish without importing" : "Import sessions"}
                </Button>
              </>
            )}
          </div>
        </div>
      </footer>
    </div>
  );
}
