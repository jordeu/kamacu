import { useContext, useState } from "react";
import { Link } from "react-router";
import { AudioLines, BookOpen, ChevronDown, Download, ExternalLink, Monitor, Smartphone } from "lucide-react";
import {
  useAssistantConfig, useAssistantContext, useSaveAssistant, useSaveAssistantContext,
  type AssistantConfig, type AssistantContext,
} from "@/api/assistant";
import { useIntegrations } from "@/api/integrations";
import { useAgents } from "@/api/queries";
import type { Agent } from "@/api/types";
import { androidApkURL, latestReleaseURL } from "@/api/update";
import { ContextChoices } from "@/components/ContextChoices";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { useFrontend, type ControlMode } from "@/frontends/context";
import { UpdateContext } from "@/lib/updateContext";

const selectStyle = "min-h-10 w-full rounded-lg border border-input bg-background px-2 text-sm";
const cardStyle = "grid min-w-0 content-start gap-4 rounded-xl border bg-card/60 p-4";

export function AssistantSection({ active }: { active: boolean }) {
  const config = useAssistantConfig();
  const agents = useAgents();
  return (
    <div className="space-y-4" data-local-only="">
      {config.data?.agent && agents.data ? (
        <VoiceSettings config={config.data} agents={agents.data} />
      ) : config.isError || agents.isError ? (
        <p role="alert" className="text-sm text-destructive">Couldn’t load the assistant configuration.</p>
      ) : (
        <p role="status" className="text-sm text-muted-foreground">Loading assistant…</p>
      )}
      <AndroidCompanion />
      <AssistantContextSettings active={active} />
      <BrowserSettings />
    </div>
  );
}

function VoiceSettings({ config, agents }: { config: AssistantConfig; agents: Agent[] }) {
  const save = useSaveAssistant();
  const integrations = useIntegrations();
  const [picked, setPicked] = useState<number>();
  const [drafts, setDrafts] = useState<Record<number, string>>({});
  const id = picked ?? config.agent.id;
  const agent = agents.find((a) => a.id === id);
  const prompt = drafts[id] ?? config.prompts[id] ?? "";
  const integration = integrations.data?.find((i) => i.engine === agent?.engine);
  return (
    <form className={cardStyle} onSubmit={(event) => {
      event.preventDefault();
      save.mutate({ agent_id: id, prompt }, {
        onSuccess() {
          setPicked(undefined);
          setDrafts({});
        },
      });
    }}>
      <h3 className="flex items-center gap-2 font-semibold"><AudioLines className="size-4" />Voice session</h3>
      <div className="space-y-2">
        <Label htmlFor="assistant-agent">Assistant agent</Label>
        <select id="assistant-agent" className={selectStyle} value={id} disabled={save.isPending}
          onChange={(event) => { save.reset(); setPicked(Number(event.target.value)); }}>
          {agents.map((a) => <option key={a.id} value={a.id}>{a.name}{a.command_available === false ? " (not installed)" : ""}</option>)}
        </select>
        <p className="text-xs text-muted-foreground">
          {integration?.mcp === "registered" ? "Kamacu MCP is registered." : "To control Kamacu by voice, connect the agent to Kamacu MCP."}{" "}
          {agent?.engine !== "custom" && !integration?.enabled && "Enable the integration to load skills and context. "}
          <Link className="underline" to="/settings?section=agents&agent=integrations">Kamacu integrations</Link>
        </p>
        {integration?.message && <p className="text-xs text-amber-500">{integration.message}</p>}
        <p className="text-xs text-muted-foreground">
          {agent?.engine === "custom"
            ? <>Use <code>{"{{session_id}}"}</code> in a custom command to pass a stable ID. Custom agents manage their own history and context.</>
            : "Each agent resumes its own assistant conversation, even after you switch agents."}
        </p>
      </div>
      <div className="space-y-2">
        <Label htmlFor="assistant-prompt">Startup prompt</Label>
        <Textarea id="assistant-prompt" className="font-mono" maxLength={4096} value={prompt}
          disabled={save.isPending} placeholder="Leave blank to type manually"
          onChange={(event) => { save.reset(); setDrafts({ ...drafts, [id]: event.target.value }); }} />
        <p className="text-xs text-muted-foreground">
          Sent once when the agent is ready. Each agent keeps its own prompt. Use <code>/voice call</code> for Claude Code or <code>/voice</code> for Codex.
        </p>
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <Button type="submit" disabled={!agent || save.isPending}>{save.isPending ? "Saving…" : "Save assistant"}</Button>
        {save.isError ? <p role="alert" className="text-sm text-destructive">{save.error.message}</p> :
          <p role="status" className="text-xs text-muted-foreground">{save.isSuccess ? "Saved for the next start." : "Applies across browsers on the next start."}</p>}
      </div>
    </form>
  );
}

function AssistantContextSettings({ active }: { active: boolean }) {
  const query = useAssistantContext(active);
  const save = useSaveAssistantContext();
  const [draft, setDraft] = useState<AssistantContext>();
  const context = draft ?? query.data;
  const selected = context?.use_defaults
    ? context.items.filter(item => item.default).map(item => item.id)
    : context?.selected ?? [];
  const chosen = new Set(selected);
  const missing = context?.unavailable?.filter(id => chosen.has(id)) ?? [];
  const items = context?.items.filter(item => chosen.has(item.id)) ?? [];
  const skills = items.filter(item => item.kind === "skill");
  const memories = items.filter(item => item.kind === "memory");
  const conflict = new Set(skills.map(item => item.name)).size !== skills.length ||
    new Set(memories.map(item => item.scope)).size !== memories.length;
  function edit(changes: Partial<AssistantContext>) {
    if (!context) return;
    save.reset();
    setDraft({ ...context, ...changes });
  }
  function refresh() {
    save.reset();
    setDraft(undefined);
    void query.refetch();
  }
  return (
    <details className="group rounded-xl border bg-card/60 p-4 text-sm">
      <summary className="flex cursor-pointer flex-wrap items-center gap-2 font-semibold">
        <BookOpen className="size-4" />Skills and context
        {context && <span className="text-xs font-normal text-muted-foreground">
          {skills.length} {skills.length === 1 ? "skill" : "skills"} · {memories.length} {memories.length === 1 ? "memory" : "memories"}
          {context.instructions.trim() && " · Instructions"}
        </span>}
        {missing.length > 0 && <span className="text-xs text-amber-500">{missing.length} unavailable</span>}
        <ChevronDown className="ml-auto size-4 group-open:rotate-180" />
      </summary>
      {query.isError && <p role="alert" className="mt-3 text-destructive">{query.error.message} <button className="underline" onClick={refresh}>Reload</button></p>}
      {query.isPending && <p className="mt-3 text-muted-foreground" role="status">Loading context…</p>}
      {context && <form className="mt-4 grid min-w-0 gap-4" onSubmit={(event) => {
        event.preventDefault();
        save.mutate(context, { onSuccess: () => setDraft(undefined) });
      }}>
        <div className="space-y-2">
          <Label htmlFor="assistant-instructions">Assistant instructions</Label>
          <Textarea id="assistant-instructions" maxLength={16384} value={context.instructions}
            placeholder="Keep spoken answers short. Ask before changing tasks."
            disabled={save.isPending} onChange={(event) => edit({ instructions: event.target.value })} />
          <p className="text-xs text-muted-foreground">
            These instructions follow the selected memories. The same context applies to every integrated assistant agent on its next start.
          </p>
        </div>
        <div className="space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <label className="flex cursor-pointer items-center gap-2 font-medium">
              <Checkbox checked={context.use_defaults} disabled={save.isPending}
                onCheckedChange={value => edit({ use_defaults: value === true })} />
              Follow global Always rules
            </label>
            <Button type="button" size="sm" variant="ghost" disabled={save.isPending}
              onClick={() => edit({ use_defaults: false, selected: [] })}>Select none</Button>
          </div>
          <p className="text-xs text-muted-foreground">
            Choose individual skills and memories to save a custom selection. Choose one version of each skill and up to one memory per scope.
          </p>
          <ContextChoices items={context.items} selected={selected} disabled={save.isPending}
            onChange={(ids) => edit({ selected: ids, use_defaults: false })} />
          {conflict && <p role="alert" className="text-destructive">Deselect duplicate skill names or memories from the same scope.</p>}
          {missing.length > 0 && <div role="alert" className="space-y-1 break-all text-xs text-amber-500">
            <p>Unavailable sources are skipped when the assistant starts.</p>
            {missing.map(id => <p key={id}>{id}</p>)}
            <button type="button" className="underline" disabled={save.isPending}
              onClick={() => edit({ selected: selected.filter(id => !missing.includes(id)) })}>Remove unavailable sources</button>
          </div>}
        </div>
        <div className="flex flex-wrap items-center gap-3">
          <Button type="submit" disabled={!draft || save.isPending || query.isFetching || conflict || !!missing.length}>Save context</Button>
          <Button type="button" variant="ghost" disabled={save.isPending || query.isFetching} onClick={refresh}>
            {draft ? "Discard changes and reload" : "Reload sources"}
          </Button>
          {save.isSuccess && <span role="status" className="text-xs text-muted-foreground">Context saved for the next start.</span>}
          {save.isError && <span role="alert" className="text-xs text-destructive">{save.error.message}</span>}
        </div>
      </form>}
    </details>
  );
}

function AndroidCompanion() {
  const version = useContext(UpdateContext)?.status?.current;
  const apk = androidApkURL(version);
  return (
    <section
      id="android-companion"
      tabIndex={-1}
      aria-labelledby="android-companion-heading"
      className={`${cardStyle} @container scroll-mt-28 scroll-mb-4 focus-visible:outline-2 focus-visible:outline-ring`}
    >
      <div className="space-y-2">
        <h3 id="android-companion-heading" className="flex items-center gap-2 font-semibold">
          <Smartphone className="size-4" aria-hidden /> Android companion app
        </h3>
        <p>Talk to the Kamacu assistant by voice from your Android phone, even with the screen locked.</p>
      </div>
      <div className="flex flex-col gap-2 @md:flex-row">
        {apk && (
          <Button asChild variant="outline">
            <a href={apk} target="_blank" rel="noopener noreferrer">
              <Download aria-hidden /> Download APK v{version}
            </a>
          </Button>
        )}
        <Button asChild variant={apk ? "link" : "outline"}>
          <a href={latestReleaseURL} target="_blank" rel="noopener noreferrer">
            Latest release on GitHub <ExternalLink aria-hidden />
          </a>
        </Button>
      </div>
      <p className="text-xs text-muted-foreground">
        {!apk && "Download the .apk file under Assets. "}
        On Android 12 or later, open the APK and select “Allow from this source” if prompted.
      </p>
    </section>
  );
}

function BrowserSettings() {
  const frontend = useFrontend();
  const [name, setName] = useState<string>();
  const [mode, setMode] = useState<ControlMode>();
  const [notice, setNotice] = useState("");
  if (!frontend) return null;
  const currentName = name ?? frontend.name;
  const currentMode = mode ?? frontend.mode;
  return (
    <form className={cardStyle} onSubmit={(event) => {
      event.preventDefault();
      const saved = frontend.save({ name: currentName.trim(), mode: currentMode });
      setNotice(saved ? "Saved in this browser." : "Applied to this tab. Browser storage is unavailable.");
      setMode(undefined);
      setName(undefined);
    }}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="flex items-center gap-2 font-semibold"><Monitor className="size-4" />This browser</h3>
        <span className="text-xs text-muted-foreground" role="status">
          {frontend.mode === "off" ? "Disconnected" : frontend.connected ? "Connected" : "Connecting…"}
        </span>
      </div>
      <div className="space-y-2">
        <Label htmlFor="frontend-name">Browser name</Label>
        <Input id="frontend-name" value={currentName} maxLength={64} required
          onChange={(event) => { setNotice(""); setName(event.target.value); }} />
        <p className="text-xs text-muted-foreground">Use a name you can say, like Office laptop. Each tab has its own ID.</p>
      </div>
      <div className="space-y-2">
        <Label htmlFor="frontend-mode">MCP control</Label>
        <select id="frontend-mode" className={selectStyle} value={currentMode}
          onChange={(event) => { setNotice(""); setMode(event.target.value as ControlMode); }}>
          <option value="off">Off</option>
          <option value="navigate">Navigation only</option>
          <option value="interact">Navigation and interaction</option>
        </select>
        <p className="text-xs text-muted-foreground">
          {currentMode === "off" ? "Disconnect this browser from remote control. Normal presence updates continue."
            : currentMode === "navigate" ? "MCP clients with the instance token can see your current view, open pages, switch tabs and change full screen."
            : "Trusted MCP clients can also see control labels, click buttons and fill forms. This can change data. Microphone and browser access settings stay local."}
        </p>
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <Button type="submit" variant="outline" disabled={!currentName.trim() || /\p{Cc}/u.test(currentName)}>Save browser</Button>
        {notice && <span role="status" className="text-xs text-muted-foreground">{notice}</span>}
      </div>
    </form>
  );
}
