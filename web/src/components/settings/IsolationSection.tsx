import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { CheckCircle2, FolderGit2, Plus, Server, Shield, Trash2 } from "lucide-react";
import { get, put } from "@/api/client";
import type { Access, IsolationSettings, PathRule, Scope } from "@/api/isolation";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";

const selectStyle = "min-h-9 w-full min-w-0 rounded-md border bg-background px-2 text-sm text-foreground";
const card = "min-w-0 space-y-4 rounded-xl border bg-card/60 p-4 sm:p-5";
const note = "text-xs leading-relaxed text-muted-foreground";

function Toggle({ label, help, checked, onChange }: {
  label: string; help: string; checked?: boolean; onChange: (value: boolean) => void;
}) {
  return (
    <label className="flex items-start justify-between gap-4">
      <span className="min-w-0 space-y-1">
        <span className="block text-sm font-medium">{label}</span>
        <span className={`block ${note}`}>{help}</span>
      </span>
      <Switch aria-label={label} checked={!!checked} onCheckedChange={onChange} />
    </label>
  );
}

function Mode({ title, scope, inherited, save, busy }: {
  title: string; scope: Scope; inherited: boolean; busy: boolean;
  save: (value: boolean | null) => void;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2">
      <p className={note}>{scope.enabled == null ? "Inherited" : "Override"} · <strong>{(scope.enabled ?? inherited) ? "SmolVM" : "Host"}</strong></p>
      <div role="group" aria-label={title} className="flex gap-1 rounded-lg bg-muted p-1">
        {([null, true, false] as const).map((value) => (
          <Button type="button" size="sm" key={String(value)} aria-pressed={scope.enabled === value}
            variant={scope.enabled === value ? "default" : "ghost"}
            className="h-7 px-3 text-xs" disabled={busy} onClick={() => save(value)}>
            {value == null ? "Inherit" : value ? "On" : "Off"}
          </Button>
        ))}
      </div>
    </div>
  );
}

const connections = [
  ["model", "Agent model", "Send selected project content to the configured model API. API billing may apply. Required for agents, optional for Bash."],
  ["github", "GitHub pull request", "Read metadata and checks for one approved pull request and commit."],
  ["aws", "AWS staging", "Verify a role identity and optionally list a single S3 prefix."],
  ["packages", "Pinned packages", "Fetch approved public dependencies before boot. No general guest network."],
] as const;

export function ProjectAccess({ project, projects, save, busy }: {
  project: Scope; projects: Scope[]; save: (value: Access) => void; busy: boolean;
}) {
  const [access, set] = useState<Access>(project.access);
  const rules = access.rules ?? [];
  const update = (index: number, patch: Partial<PathRule>) =>
    set({ ...access, rules: rules.map((r, i) => i === index ? { ...r, ...patch } : r) });
  const dirty = JSON.stringify(project.access) !== JSON.stringify(access);
  const references = projects.filter((p) => p.id !== project.id && p.access.share);
  const bad = rules.some((r, i) => !r.path.trim() || r.path.startsWith("/") || r.path.split("/").some(part => ["..", ".", ""].includes(part)) || rules.findIndex(row => row.path === r.path) !== i);
  return (
    <div className={card}>
      <div className="flex flex-wrap items-center gap-2">
        <FolderGit2 className="size-4" aria-hidden="true" />
        <h3 className="font-semibold wrap-anywhere">{project.name} · VM access</h3>
      </div>
      <p className={note}>These rules apply only inside isolated tasks. The VM gets a private copy of tracked files. Host changes always require file review. Hidden credentials can still occur in tracked source, so exclude sensitive paths before launch.</p>
      <Toggle label="Only include listed paths" help="Exclude everything except paths with a Read or Edit rule. Leave the list empty to start with a blank checkout."
        checked={access.onlySelected} onChange={(onlySelected) => set({ ...access, onlySelected })} />
      {!access.onlySelected && <Toggle label="Read-only by default" help="Block export unless an edit rule allows it. Changes to private copies can still be made inside the VM."
        checked={access.readOnly} onChange={(readOnly) => set({ ...access, readOnly })} />}
      <div className="space-y-2 border-t pt-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h4 className="text-sm font-medium">File and folder rules</h4>
          <Button type="button" size="sm" variant="outline" disabled={rules.length >= 64}
            onClick={() => set({ ...access, rules: [...rules, { path: "", access: "none" }] })}><Plus /> Add rule</Button>
        </div>
        <p className={note}>Use paths relative to the project root. The closest rule wins. Exclusions apply to every descendant.</p>
        {rules.map((r, i) => (
          <div className="grid min-w-0 grid-cols-[minmax(0,1fr)_6.5rem_auto] items-center gap-2" key={i}>
            <Input aria-label={`Path ${i+1}`} placeholder="config/private" value={r.path} onChange={e => update(i, { path: e.target.value })} />
            <select className={selectStyle} aria-label={`Access ${i+1}`} value={r.access}
              onChange={e => update(i, { access: e.target.value as PathRule["access"] })}>
              <option value="none">Exclude</option><option value="read">Read</option><option value="edit">Edit</option>
            </select>
            <Button type="button" variant="ghost" size="icon" aria-label={`Remove rule ${i+1}`} onClick={() => set({ ...access, rules: rules.filter((_, n) => n !== i) })}><Trash2 /></Button>
          </div>
        ))}
        {bad && <p className="text-xs text-destructive">Use a unique relative path for every rule.</p>}
      </div>
      <Toggle label="Offer as a read-only reference" help="Allow another project to request this project’s filtered checkout, including tracked local edits."
        checked={access.share} onChange={(share) => set({ ...access, share })} />
      <label className="grid gap-1 text-sm font-medium">
        Additional read-only repository
        <select className={selectStyle} value={access.reference ?? 0}
          onChange={e => set({ ...access, reference: Number(e.target.value) })}>
          <option value={0}>None</option>
          {!!access.reference && !references.some(r => r.id === access.reference) && <option value={access.reference}>Sharing revoked · remove reference</option>}
          {references.map(p => <option key={p.id} value={p.id}>{p.name} · {p.id}</option>)}
        </select>
        <span className={note}>Only projects that allow sharing appear. Read their snapshot at <code>/opt/input/reference</code>.</span>
      </label>
      <div className="space-y-4 border-t pt-4">
        <h4 className="text-sm font-medium">Development tools</h4>
        <p className={note}>Copy installed Linux runtimes to the VM at first launch. Each task keeps its own caches. Leave tools off to keep the disk small.</p>
        <Toggle label="Go" help="Go, gofmt and the standard library. Pure Go builds only."
          checked={access.go} onChange={(go) => set({ ...access, go })} />
        <Toggle label="Node.js and npm" help="Run JavaScript and install local packages offline."
          checked={access.node} onChange={(node) => set({ ...access, node })} />
        <Toggle label="Python" help="System Python 3 and uv when installed. To use pip, pin its wheel in the package list."
          checked={access.python} onChange={(python) => set({ ...access, python })} />
      </div>
      <div className="space-y-4 border-t pt-4">
        <h4 className="text-sm font-medium">Host connections</h4>
        <p className={note}>Every tab in the task can use these grants for up to one hour per VM start. Configure the private file <code className="break-all">&lt;database&gt;.isolation/connections/{project.connection}</code> on the server. Keep tokens out of these settings.</p>
        {connections.map(([key,label,help]) =>
          <Toggle key={key} label={label} help={help} checked={access[key]} onChange={value => set({ ...access, [key]: value })} />)}
      </div>
      <div className="flex flex-wrap items-center gap-3 border-t pt-4">
        <Button type="button" disabled={!dirty || bad || busy} onClick={() => save(access)}>Save project access</Button>
        {dirty && <Button type="button" variant="ghost" onClick={() => set(project.access)}>Cancel</Button>}
        <span className={note}>Review outstanding changes before changing access. New file and connection rules need a fresh VM disk.</span>
      </div>
    </div>
  );
}

type Update = {scope: "global" | "workspace" | "project"; id: number; enabled: boolean | null; access?: Access};

export function IsolationSection({ active }: { active: boolean }) {
  const client = useQueryClient();
  const [workspaceId, setWorkspace] = useState<number>();
  const [projectId, setProject] = useState<number>();
  const query = useQuery({
    queryKey: ["isolation"], queryFn: () => get<IsolationSettings>("/api/isolation"), enabled: active,
  });
  const runtime = useMutation({ mutationFn: () => get<{ supported: boolean; detail: string }>("/api/isolation/runtime") });
  const data = query.data;
  const save = useMutation({
    mutationFn: (change: Update) => put<IsolationSettings>("/api/isolation", { ...change, revision: data?.revision }),
    onSuccess: (value) => {
      client.setQueryData(["isolation"], value);
      void client.invalidateQueries({ queryKey: ["task-vm"] });
    },
  });
  const workspace = data?.workspaces.find(w => w.id === workspaceId) ?? data?.workspaces[0];
  const projects = data?.projects.filter(p => p.workspace === workspace?.id) ?? [];
  const project = projects.find(p => p.id === projectId) ?? projects[0];
  return (
    <section data-local-only className="space-y-4">
      <div className={card}>
        <div className="flex flex-wrap items-center gap-2">
          <Shield className="size-5 text-primary" aria-hidden="true" />
          <h2 className="text-lg font-semibold" id="isolation-heading" tabIndex={-1}>Task isolation</h2>
          <span className="rounded-full bg-muted px-2 py-1 text-xs font-medium">Linux pilot</span>
        </div>
        <p className="max-w-3xl text-sm text-muted-foreground">Start one SmolVM for each active Git task. Its agent and Bash tabs share a private disk. Scratchpad and the assistant stay on the host. Existing tabs stay where they started. Close them before switching modes.</p>
        <div className="flex flex-wrap items-center gap-3">
          <Button type="button" variant="outline" size="sm" disabled={runtime.isPending} onClick={() => runtime.mutate()}>
            <Server /> {runtime.isPending ? "Checking…" : "Check SmolVM and KVM"}
          </Button>
          <p role="status" className={note}>{runtime.data?.detail ?? runtime.error?.message ?? "Requires Linux x86-64, KVM and SmolVM 1.42.0."}</p>
        </div>
        {data && (
          <div className="border-t pt-4">
            <Toggle label="Isolate task sessions by default" help="Inherited by all workspaces unless overridden. Unsupported isolated launches stop with an error."
              checked={data.enabled} onChange={(enabled) => save.mutate({ scope: "global", id: 0, enabled })} />
          </div>
        )}
      </div>
      {query.isLoading && <p role="status">Loading isolation settings…</p>}
      {query.isError && <p role="alert" className="text-sm text-destructive">{query.error.message}</p>}
      {data && workspace && (
        <div className="grid items-start gap-4 @3xl:grid-cols-[minmax(16rem,0.8fr)_minmax(0,1.3fr)]">
          <div className="grid min-w-0 gap-4">
            <div className={card}>
              <label className="grid gap-2 text-sm font-medium">Workspace
                <select className={selectStyle} value={workspace.id}
                  onChange={e => { setWorkspace(Number(e.target.value)); setProject(undefined); save.reset(); }}>
                  {data.workspaces.map(w => <option key={w.id} value={w.id}>{w.name}</option>)}
                </select>
              </label>
              <Mode title="Workspace isolation" scope={workspace} inherited={data.enabled} busy={save.isPending}
                save={(enabled) => save.mutate({ scope: "workspace", id: workspace.id, enabled })} />
              {project ? (
                <>
                  <label className="grid gap-2 border-t pt-4 text-sm font-medium">Project
                    <select className={selectStyle} value={project.id} onChange={e => { setProject(Number(e.target.value)); save.reset(); }}>
                      {projects.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
                    </select>
                  </label>
                  <Mode title="Project isolation" scope={project} inherited={workspace.enabled ?? data.enabled}
                    busy={save.isPending} save={enabled => save.mutate({ scope: "project", id: project.id, enabled, access: project.access })} />
                  <p className={note}>The project setting takes precedence over the workspace and global defaults.</p>
                </>
              ) : <p className={note}>This workspace has no projects.</p>}
            </div>
            <div className={card}>
              <h3 className="text-sm font-medium">Inside an isolated task</h3>
              <ul className={`list-disc space-y-2 pl-4 ${note}`}>
                <li>Tracked files and private Git history. Host edits require approval in the task’s VM panel.</li>
                <li>No general network, host home directory, SSH agent, host tmux, Docker socket or automatic terminal monitoring.</li>
                <li>Choose an agent API connection before starting an agent. Subscription and host login profiles stay separate.</li>
              </ul>
            </div>
          </div>
          {project && <ProjectAccess key={`${project.id}-${JSON.stringify(project.access)}`} project={project}
            projects={data.projects} busy={save.isPending} save={access => save.mutate({scope: "project", id: project.id, enabled: project.enabled, access})} />}
        </div>
      )}
      {save.isError && <div role="alert" className="sticky bottom-2 flex items-center justify-between gap-2 rounded-lg border bg-background p-3 text-sm text-destructive">
        {save.error.message} <Button variant="outline" size="sm" onClick={() => void query.refetch()}>Refresh</Button>
      </div>}
      {save.isSuccess && <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground"><CheckCircle2 className="size-4" /> Saved</p>}
    </section>
  );
}
