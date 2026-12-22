import { useEffect, useRef, useState, type ReactNode } from "react";
import { ArrowUpCircle, Bot, FolderGit2, GitPullRequest, MessageSquareText, Eraser, Layers, Shield } from "lucide-react";
import { IsolationSection } from "@/components/settings/IsolationSection";
import { TaskContextSettings } from "@/components/settings/TaskContextSettings";
import { SettingsSearch } from "@/components/settings/SettingsSearch";
import { GuideLink } from "@/components/shared/GuideLink";
import { useLocation, useSearchParams } from "react-router";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { useSaveSetting, useSettings, type Settings } from "@/api/settings";
import { useGithubStatus } from "@/api/queries";
import { AgentSettings } from "@/components/settings/AgentSettings";
import { SettingsField } from "@/components/settings/SettingsField";
import { IDESection } from "@/components/settings/IDESection";
import { WorktreeCleanupSection } from "@/components/settings/WorktreeCleanupSection";
import { NotificationsSection } from "@/components/settings/NotificationsSection";
import { TelegramSection } from "@/components/settings/TelegramSection";
import { ArtifactSharingSection } from "@/components/settings/ArtifactSharingSection";
import { BrowserNotificationsSection } from "@/components/settings/BrowserNotificationsSection";
import { CustomPromptsSection } from "@/components/settings/CustomPromptsSection";
import { UpdatesSection } from "@/components/settings/UpdatesSection";

/**
 * Wraps the given substrings of a contract literal in the mono stack at
 * render time, so every UI-SPEC string stays a single grep-able template
 * literal in source (Phase 3 convention) while flags/tokens/examples still
 * render in font-mono.
 */
function withMono(text: string, tokens: string[]): ReactNode {
  let parts: ReactNode[] = [text];
  for (const token of tokens) {
    parts = parts.flatMap((part, partIndex) => {
      if (typeof part !== "string" || !part.includes(token)) return [part];
      const out: ReactNode[] = [];
      part.split(token).forEach((piece, i) => {
        if (i > 0) {
          out.push(
            <span key={`${token}-${partIndex}-${i}`} className="font-mono">
              {token}
            </span>,
          );
        }
        if (piece !== "") out.push(piece);
      });
      return out;
    });
  }
  return parts;
}

const WORKTREE_HELP = `New task worktrees are created under this directory. Existing worktrees stay where they are.`;
const SHELL_HELP = `Used when opening a new bash tab.`;
const BRANCH_HELP = `Combine {slug}, {id} and {title} to name new branches. For example, task/fix-login-42.`;
const DONE_TTL_HELP = "Stop agents and terminals, including detached tmux sessions, after a task has been Done for this long. Use 24h, 90m or never. Worktree cleanup runs separately.";
const GITHUB_INTEGRATION_HELP = `Kamacu uses the GitHub CLI on its host to clone repositories, import issues and review pull requests.`;
const GITHUB_GH_MISSING_HELP = `Install the GitHub CLI (gh) on the Kamacu host and sign in with gh auth login. Then check again.`;
const PR_REVIEW_SEED_HELP = `Choose Agent actions → Send review prompt in the terminal to send this text. Use <n> for the PR number and <title> for the PR title. Leave blank to hide the action.`;

/**
 * The GitHub integration on/off Switch (GHSET-01/GHSET-03). A Switch has no
 * draft — it commits immediately via the shared settings KV (PUT
 * /api/settings/github_integration). The cache is replaced on success
 * (useSaveSetting), flipping `enabled`; on failure the cache is untouched so
 * `checked` falls back to the last saved value (never sticks mid-flip) and the
 * canonical error renders under the row. This section stays available in the
 * GitHub tab even when integration is off, so users can enable it again.
 *
 * Selecting the enabled query starts a fresh CLI check after saving.
 */
function GithubSection({ active, enabled, settings }: { active: boolean; enabled: boolean; settings: Settings }) {
  const save = useSaveSetting("github_integration");
  const [error, setError] = useState<string | null>(null);
  const status = useGithubStatus(active, enabled);
  const ghStatus = status.data;
  const warning = status.isError
    ? "Couldn’t check GitHub CLI. Try again."
    : ghStatus?.gh_available === false ? GITHUB_GH_MISSING_HELP : ghStatus?.warning;
  const ghAvailable = ghStatus?.gh_available === true;
  const effectiveEnabled = enabled && ghAvailable;

  return (
    <section className="flex flex-col gap-3">
      <h2 className="text-xs font-medium tracking-wide text-muted-foreground uppercase">{`GitHub`}</h2>
      <div className="flex items-center gap-2">
        <Switch
          id="github-integration"
          disabled={save.isPending || !ghAvailable}
          aria-label={`GitHub integration`}
          checked={effectiveEnabled}
          onCheckedChange={(checked) => {
            save.mutate(checked ? "on" : "off", {
              onSuccess: () => setError(null),
              onError: () => setError(`Couldn't save. Try again.`),
            });
          }}
        />
        <Label htmlFor="github-integration" className="text-sm font-medium">
          {`GitHub integration`}
        </Label>
      </div>
      {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
      <div className="flex items-start gap-3 text-xs">
        <div className="flex-1 space-y-1">
          <p className="text-muted-foreground">{GITHUB_INTEGRATION_HELP}</p>
          {status.isFetching ? (
            <p role="status">Checking GitHub CLI…</p>
          ) : (
            <>
              {ghStatus?.version && <p>GitHub CLI {ghStatus.version}</p>}
              {warning && <p role="alert" className="text-amber-500">{warning}</p>}
            </>
          )}
        </div>
        <Button size="sm" variant="outline" disabled={status.isFetching || save.isPending} onClick={() => void status.refetch()}>
          Check again
        </Button>
      </div>
      {/* PR review prompt (12-07 fix #7): the configurable seed bound to
          pr_review_seed. Lives in the section the toggle controls, so it only
          shows while integration is enabled. Default-prefilled from the stored
          value or the code default; edit + blur persists via the settings PUT
          the review view (TaskPage) then reads. */}
      {effectiveEnabled && settings.pr_review_seed && (
        <SettingsField
          settingKey="pr_review_seed"
          label={`PR review prompt`}
          entry={settings.pr_review_seed}
          control="textarea"
          help={withMono(PR_REVIEW_SEED_HELP, ["<n>", "<title>"])}
        />
      )}
    </section>
  );
}

const SETTINGS_GROUPS = [
  {
    id: "workspace",
    icon: FolderGit2,
    label: "Workspace",
    description: "Choose where tasks run and how shells and branches are created.",
  },
  {
    id: "agents",
    icon: Bot,
    label: "Agents",
    description: "Configure coding agents, integrations, and Kamacu automation.",
  },
  {
    id: "isolation",
    icon: Shield,
    label: "Isolation",
    description: "Run each task’s agent and Bash tabs in a separate Linux microVM.",
  },
  {
    id: "context",
    icon: Layers,
    label: "Task context",
    description: "Choose which skills and memories come with a task. Review changes before saving.",
  },
  {
    id: "prompts",
    icon: MessageSquareText,
    label: "Prompts",
    description: "Manage reusable prompts for your tasks.",
  },
  {
    id: "github",
    icon: GitPullRequest,
    label: "GitHub",
    description: "Manage GitHub integration, review prompts, and notification sources.",
  },
  {
    id: "cleanup",
    icon: Eraser,
    label: "Cleanup",
    description: "Choose when to stop sessions and review leftover worktrees.",
  },
  {
    id: "updates",
    icon: ArrowUpCircle,
    label: "Updates",
    description: "Check GitHub for the latest stable release. Checking won’t install anything.",
  },
] as const;

export default function SettingsPage() {
  const { data: settings, isLoading, isError, refetch } = useSettings();
  const [params, setParams] = useSearchParams();
  const { key: locationKey, hash } = useLocation();
  const requestedGroup = params.get("section") === "monitoring" ? "agents" : params.get("section");
  const selectedGroup = SETTINGS_GROUPS.find((group) => group.id === requestedGroup) ?? SETTINGS_GROUPS[0];
  const activeGroup = selectedGroup.id;

  const scroll = useRef<HTMLDivElement>(null);
  const destination = useRef<string | null>(null);
  useEffect(() => {
    if (isLoading) return;
    if (scroll.current) scroll.current.scrollTop = 0;
    const target = destination.current ?? (["#open-in-ide", "#artifact-sharing"].includes(hash) ? hash.slice(1) : null);
    if (target) {
      const element = document.getElementById(target);
      destination.current = null;
      element?.focus({ preventScroll: true });
      element?.scrollIntoView({ block: "nearest" });
    }
  }, [locationKey, hash, isLoading]);

  function selectGroup(value: string, agent?: string) {
    setParams((previous) => {
      const next = new URLSearchParams(previous);
      next.set("section", value);
      if (agent) next.set("agent", agent);
      return next;
    });
  }

  if (isError) {
    // Mirrors the board load-failure pattern.
    return (
      <div className="flex h-full flex-col items-center justify-center gap-3">
        <p className="text-muted-foreground">{`Couldn't load settings.`}</p>
        <Button variant="outline" onClick={() => refetch()}>
          {`Retry loading`}
        </Button>
      </div>
    );
  }

  return (
    <div ref={scroll} className="h-full overflow-y-auto p-4 md:p-7">
      <div className="mx-auto w-full max-w-5xl">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="flex-1 basis-72">
            <div className="flex flex-wrap items-center gap-x-4">
              <h1 className="text-2xl font-semibold tracking-tight">Settings</h1>
              <GuideLink guide="settings" />
            </div>
            <p className="mt-2 max-w-lg text-sm leading-relaxed text-muted-foreground">
              {activeGroup === "updates" || activeGroup === "context"
                ? selectedGroup.description
                : "Text fields save when you leave them. Switches apply immediately. Use Save where shown."}
            </p>
          </div>
          <SettingsSearch
            onSelect={(section, agent, target) => {
              destination.current = target ?? "settings-content";
              selectGroup(section, agent);
            }}
          />
        </div>
        {isLoading || !settings ? (
          <div className="mt-6 flex flex-col gap-6">
            {[0, 1, 2, 3].map((i) => (
              <div key={i} className="flex flex-col gap-2">
                <Skeleton className="h-3 w-24" />
                <Skeleton className="h-8 w-full" />
              </div>
            ))}
          </div>
        ) : (
          <Tabs
            value={activeGroup}
            onValueChange={selectGroup}
            activationMode="manual"
            className="@container mt-6 gap-5"
          >
            <TabsList
              aria-label="Settings categories"
              className="sticky -top-4 z-10 grid h-auto! w-full grid-cols-4 gap-1 border bg-sidebar p-1 shadow-sm md:-top-7 @4xl:grid-cols-8"
            >
              {SETTINGS_GROUPS.map((group) => (
                <TabsTrigger
                  key={group.id}
                  value={group.id}
                  className="min-h-10 min-w-0 px-0 text-[11px] dark:data-active:bg-accent dark:data-active:text-primary @sm:px-1 @sm:text-xs @xl:px-2 @xl:text-sm"
                >
                  <group.icon className="hidden @xl:block @4xl:hidden @5xl:block" aria-hidden="true" />
                  {group.id === "context" ? <><span className="@sm:hidden">Context</span><span className="hidden @sm:inline">{group.label}</span></> : group.label}
                </TabsTrigger>
              ))}
            </TabsList>
            <div id="settings-content" tabIndex={-1} className="min-w-0 scroll-mt-28 outline-none">
              {/* Keep panels mounted so drafts and save feedback survive tab changes. */}
              <TabsContent
                value="workspace"
                forceMount
                hidden={activeGroup !== "workspace"}
                className="space-y-6"
              >
                <div className="@container">
                  <div className="grid items-start gap-5 @3xl:grid-cols-2">
                    <section
                      id="execution"
                      tabIndex={-1}
                      className="grid min-w-0 scroll-mt-28 gap-5 rounded-xl border bg-card/60 p-5"
                    >
                      <div>
                        <h2 className="text-lg font-semibold">Task defaults</h2>
                        <p className="mt-1 text-sm text-muted-foreground">
                          These settings apply to new worktrees and shell tabs across projects.
                        </p>
                      </div>
                      <SettingsField
                        settingKey="worktree_base"
                        label={`Worktree base directory`}
                        entry={settings.worktree_base}
                        mono
                        help={WORKTREE_HELP}
                      />
                      {/* Dropdown options come from entry.options in the API payload —
                        never a frontend constant (the SHELL-02 seam). */}
                      <SettingsField
                        settingKey="shell"
                        label={`Shell`}
                        entry={settings.shell}
                        control="select"
                        help={SHELL_HELP}
                      />
                      <SettingsField
                        settingKey="branch_template"
                        label={`Branch name template`}
                        entry={settings.branch_template}
                        mono
                        help={withMono(BRANCH_HELP, [`{slug}`, `{id}`, `{title}`, `task/fix-login-42`])}
                      />
                      {settings.ide_editor && <IDESection settings={settings} />}
                    </section>
                    <div
                      id="delivery"
                      tabIndex={-1}
                      className="grid min-w-0 scroll-mt-28 gap-5 rounded-xl border bg-card/60 p-5"
                    >
                      <h2 className="text-lg font-semibold">Inbox delivery</h2>
                      <BrowserNotificationsSection settings={settings} />
                      <div className="border-t pt-5">
                        <TelegramSection active={activeGroup === "workspace"} />
                      </div>
                    </div>
                  </div>
                  <div className="mt-5">
                    <ArtifactSharingSection active={activeGroup === "workspace"} />
                  </div>
                </div>
              </TabsContent>
              <TabsContent
                value="agents"
                forceMount
                hidden={activeGroup !== "agents"}
                className="space-y-6"
              >
                <AgentSettings active={activeGroup === "agents"} />
              </TabsContent>
              <TabsContent value="isolation" forceMount hidden={activeGroup !== "isolation"}>
                <IsolationSection active={activeGroup === "isolation"} />
              </TabsContent>
              <TabsContent value="context" forceMount hidden={activeGroup !== "context"}>
                <TaskContextSettings active={activeGroup === "context"} />
              </TabsContent>
              <TabsContent
                value="prompts"
                forceMount
                hidden={activeGroup !== "prompts"}
                className="space-y-6 rounded-xl border bg-card/50 p-5"
              >
                <p className="text-sm text-muted-foreground">
                  {SETTINGS_GROUPS.find((group) => group.id === "prompts")?.description}
                </p>
                <CustomPromptsSection settings={settings} />
              </TabsContent>
              <TabsContent
                value="github"
                forceMount
                hidden={activeGroup !== "github"}
                className="space-y-6 rounded-xl border bg-card/50 p-5"
              >
                <p className="text-sm text-muted-foreground">
                  {SETTINGS_GROUPS.find((group) => group.id === "github")?.description}
                </p>
                <GithubSection
                  active={activeGroup === "github"}
                  enabled={settings.github_integration?.value === "on"}
                  settings={settings}
                />
                <NotificationsSection settings={settings} />
              </TabsContent>
              <TabsContent
                value="cleanup"
                forceMount
                hidden={activeGroup !== "cleanup"}
                className="space-y-6 rounded-xl border bg-card/50 p-5"
              >
                <p className="text-sm text-muted-foreground">
                  {SETTINGS_GROUPS.find((group) => group.id === "cleanup")?.description}
                </p>
                <section className="flex flex-col gap-3">
                  <h2 className="text-xs font-medium tracking-wide text-muted-foreground uppercase">{`Cleanup`}</h2>
                  {/* REAP-01/D-91: read-at-use TTL; "never"/empty/0 disable reaping
                    (the disable copy here mirrors ParseDoneSessionTTL semantics). */}
                  <SettingsField
                    settingKey="done_session_ttl"
                    label="Done session timeout"
                    entry={settings.done_session_ttl}
                    mono
                    help={DONE_TTL_HELP}
                  />
                </section>
                <WorktreeCleanupSection />
              </TabsContent>
              <TabsContent value="updates" forceMount hidden={activeGroup !== "updates"}>
                <UpdatesSection />
              </TabsContent>
            </div>
          </Tabs>
        )}
      </div>
    </div>
  );
}
