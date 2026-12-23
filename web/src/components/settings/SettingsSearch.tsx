import { useRef, useState } from "react";
import { ArrowRight, Search } from "lucide-react";
import { Input } from "@/components/ui/input";

// Index destinations and synonyms only. Never search stored tokens or drafts.
const destinations = [
  {
    title: "Task isolation",
    section: "isolation",
    target: "isolation-heading",
    keywords: "smolvm virtual machine linux kvm files folders read write credentials secrets security bash sandbox",
  },
  {
    title: "Worktree base directory",
    section: "workspace",
    target: "setting-worktree_base",
    keywords: "path folder files git",
  },
  {
    title: "Shell",
    section: "workspace",
    target: "setting-shell",
    keywords: "bash tabs tmux terminal",
  },
  {
    title: "Branch name template",
    section: "workspace",
    target: "setting-branch_template",
    keywords: "git slug title id",
  },
  {
    title: "Open in IDE",
    section: "workspace",
    target: "open-in-ide",
    keywords: "diff editor worktree detect automatic vs code vscode cursor windsurf intellij idea jetbrains toolbox goland pycharm webstorm phpstorm rubymine clion rider rustrover datagrip dataspell zed ssh host remote url template",
  },
  {
    title: "Browser notifications",
    section: "workspace",
    target: "delivery",
    keywords: "inbox alerts permissions desktop",
  },
  {
    title: "Telegram inbox",
    section: "workspace",
    target: "telegram-heading",
    keywords: "bot token pair notifications phone",
  },
  {
    title: "Artifact sharing",
    section: "workspace",
    target: "artifact-sharing",
    keywords: "share shared links revoke HTML snapshots account register email code login sign in kamacu.dev quota usage storage cloud server URL custom server self-hosted domain",
  },
  {
    title: "Coding agents",
    section: "agents",
    agent: "coding",
    keywords:
      "default custom command model discovery claude codex opencode pi google antigravity agy cli executable path install missing",
  },
  {
    title: "Import recent sessions",
    section: "agents",
    agent: "coding",
    target: "import-sessions",
    keywords: "history conversations setup",
  },
  {
    title: "Kamacu integrations",
    section: "agents",
    agent: "integrations",
    keywords: "skills context tools mcp repair",
  },
  {
    title: "Terminal monitoring",
    section: "agents",
    agent: "monitoring",
    keywords: "status detection model",
  },
  {
    title: "Notifications",
    section: "agents",
    agent: "notifications",
    keywords: "triage rules model schedule processing",
  },
  {
    title: "Inbox automation",
    section: "agents",
    agent: "inbox",
    keywords: "reply automation rules model",
  },
  { title: "Model profiles", section: "agents", agent: "profiles", keywords: "provider api key llm" },
  { title: "Scratchpad", section: "agents", agent: "scratchpad", keywords: "global root directory" },
  { title: "Assistant", section: "agents", agent: "assistant", keywords: "voice call microphone audio prompt browser name frontend remote control mcp codex claude skills context memory instructions resume" },
  {
    title: "Android companion app",
    section: "agents",
    agent: "assistant",
    target: "android-companion",
    keywords: "kamacu assistant voice microphone audio phone mobile apk download install sideload github release",
  },
  { title: "Task context", section: "context", keywords: "skills memories memory always included mandatory dynamic project global workspace" },
  { title: "Custom prompts", section: "prompts", keywords: "templates shortcuts" },
  { title: "GitHub integration and PR review prompt", section: "github", keywords: "gh pull requests" },
  {
    title: "Notification sources",
    section: "github",
    target: "notifications-heading",
    keywords: "repository account notifications",
  },
  {
    title: "Done session timeout",
    section: "cleanup",
    target: "setting-done_session_ttl",
    keywords: "ttl idle stop duration",
  },
  {
    title: "Worktree cleanup",
    section: "cleanup",
    target: "worktree-cleanup",
    keywords: "remove orphans disk",
  },
  {
    title: "Check for updates",
    section: "updates",
    target: "updates",
    keywords: "kamacu server version automatic checks last checked latest stable release notes github what's new what’s new upgrade install",
  },
];

export function SettingsSearch({
  onSelect,
}: {
  onSelect: (section: string, agent?: string, target?: string) => void;
}) {
  const [query, setQuery] = useState("");
  const search = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const terms = query.toLowerCase().trim().split(/\s+/);
  const matches = (text: string) => terms.every((term) => text.toLowerCase().includes(term));
  const results = destinations
    .filter((item) => matches([item.title, item.section, item.keywords].join(" ")))
    .sort((a, b) => Number(matches(b.title)) - Number(matches(a.title)));
  function select(item: (typeof destinations)[number]) {
    setQuery("");
    onSelect(item.section, item.agent, item.target);
  }

  return (
    <div
      className="relative w-full sm:w-72"
      onKeyDown={(event) => {
        if (!query.trim() || event.nativeEvent.isComposing) return;
        if (event.key === "Escape") {
          event.preventDefault();
          setQuery("");
          search.current?.focus();
        }
        if (event.key === "ArrowDown" || event.key === "ArrowUp") {
          const items = [search.current, ...Array.from(list.current?.querySelectorAll("button") ?? [])];
          const index = items.findIndex((item) => item === event.target);
          const delta = event.key === "ArrowDown" ? 1 : -1;
          event.preventDefault();
          items[(index + delta + items.length) % items.length]?.focus();
        }
      }}
    >
      <Search
        aria-hidden="true"
        className="pointer-events-none absolute top-3 left-3 size-4 text-muted-foreground"
      />
      <Input
        ref={search}
        type="search"
        aria-label="Find a setting"
        placeholder="Find a setting…"
        value={query}
        className="h-10 pl-9"
        onChange={(event) => setQuery(event.target.value)}
        onKeyDown={(event) => {
          if (event.key === "Enter" && !event.nativeEvent.isComposing && query.trim() && results.length)
            select(results[0]);
        }}
      />
      {query.trim() && (
        <div ref={list} className="mt-2 grid max-h-60 overflow-y-auto rounded-lg border bg-card p-1">
          <p role="status" className={results.length ? "sr-only" : "p-3 text-muted-foreground"}>
            {results.length
              ? results.length === 1
                ? "1 setting found"
                : results.length + " settings found"
              : "No results. Try “agent” or “branch”."}
          </p>
          {results.map((item) => (
            <button
              key={item.title}
              onClick={() => select(item)}
              className="flex items-center gap-2 rounded-md p-2 text-left hover:bg-accent focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
            >
              <span className="flex-1">{item.title}</span>
              <span className="text-xs text-muted-foreground capitalize">{item.section}</span>
              <ArrowRight className="size-3.5 text-primary" aria-hidden="true" />
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
