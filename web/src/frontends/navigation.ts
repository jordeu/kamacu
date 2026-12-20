import type { QueryClient } from "@tanstack/react-query";
import type { BrowserPreferences } from "./context";
import { parseRouteIds } from "@/presence/beacon";
import { isScrollDirection, scrollContent } from "./scroll";
import { currentInbox, currentPane, currentTabs } from "./targets";

export interface BrowserView extends BrowserPreferences {
  clientId: string;
  route: string;
  search: string;
  workspaceId: number | null;
  audio: "off" | "sharing" | "muted";
  assistantOpen: boolean;
  sidebarOpen: boolean;
  catchUp: boolean;
  setAssistantOpen: (open: boolean) => void;
  setSidebarOpen: (open: boolean) => void;
  openCatchUp: () => void;
  closeCatchUp: () => void;
  navigate: (url: string) => void;
  client: QueryClient;
}

// Session and artifact commands arrive with ownership resolved by Kamacu.
// Construct routes here from recognized views, never from a supplied URL.
export interface Command {
  action: string;
  view?: string;
  workspace_id?: number;
  project_id?: number;
  task_id?: number;
  session_id?: string;
  artifact_id?: string;
  message_id?: string;
  revision?: string;
  tab?: string;
  section?: string;
  fullscreen?: boolean;
  sidebar_open?: boolean;
  ref?: string;
  value?: string;
  offset?: number;
}

const sections = ["workspace", "agents", "context", "prompts", "github", "cleanup", "updates"];

function settingsSection(search: string) {
  const params = new URLSearchParams(search);
  const section = params.get("section") ?? "";
  if (section === "agents" && params.get("agent") === "assistant") return "assistant";
  if (section === "monitoring") return "agents";
  return sections.includes(section) ? section : "workspace";
}

export function snapshot(app: BrowserView) {
  const ids = parseRouteIds(app.route);
  const pane = app.catchUp ? undefined : currentPane(app.assistantOpen);
  const data = pane?.element.dataset;
  const inbox = app.catchUp || !app.assistantOpen && app.route === "/inbox" ? currentInbox(app.catchUp) : undefined;
  const view = app.catchUp ? "catch_up" : app.assistantOpen ? "assistant"
    : data?.artifactId ? "artifact" : data?.kamacuSession ? "session"
    : ids.taskId ? "task" : ids.projectId ? "board"
    : app.route.startsWith("/workspaces/") ? "workspace"
    : app.route === "/global" ? "scratchpad" : app.route.split("/")[1] || "home";
  let section = inbox?.section;
  if (view === "settings") section = settingsSection(app.search);
  if (view === "automations") {
    const chosen = new URLSearchParams(app.search).get("view");
    section = chosen === "reply" || chosen === "triage" ? chosen : "activity";
  }
  return {
    client_id: app.clientId, name: app.name, mode: app.mode,
    visible: document.visibilityState === "visible", focused: document.hasFocus(),
    audio: app.audio, route: app.route,
    workspace_id: app.workspaceId ?? undefined,
    project_id: ids.projectId, task_id: ids.taskId, view, section, message_id: inbox?.messageId,
    tab: app.catchUp || app.assistantOpen ? undefined : currentTabs()?.value ?? undefined,
    session_id: data?.kamacuSession,
    artifact_id: data?.artifactId, revision: data?.artifactRevision,
    fullscreen: pane?.fullscreen ?? false, catch_up: app.catchUp, assistant_open: app.assistantOpen,
    sidebar_open: app.sidebarOpen, dialog_open: !!blocked(),
  };
}

function destination(c: Command) {
  switch (c.view) {
    case "home": return "/";
    case "board": return `/projects/${c.project_id}`;
    case "workspace": return `/workspaces/${c.workspace_id}/overview`;
    case "task": return `/projects/${c.project_id}/tasks/${c.task_id}`;
    case "scratchpad": return "/global";
    case "settings":
      if (c.section === "assistant") return "/settings?section=agents&agent=assistant";
      return c.section && sections.includes(c.section) ? "/settings?section=" + c.section : "/settings";
    case "inbox": return c.message_id ? "/inbox?message=" + encodeURIComponent(c.message_id) : "/inbox";
    case "activity": case "automations": case "notifications": case "import": case "terminal":
      return "/" + c.view;
    default: throw new Error("Unknown Kamacu view.");
  }
}

function blocked() {
  // Don't navigate underneath a modal or silently dismiss an unfinished form.
  return document.querySelector(
    '[data-slot="dialog-content"]:not([data-state="closed"]),[role="alertdialog"],[data-slot="sheet-content"][data-state="open"]',
  );
}

export async function navigateFrontend(read: () => BrowserView, command: Command, signal: AbortSignal, expires: number) {
  // Budget includes React navigation, lazy mounting and refetching changed
  // tabs. Stop before the server timeout, even when background timers stall.
  const deadline = Math.min(expires, Date.now() + 5500);
  function check() {
    signal.throwIfAborted();
    if (read().mode === "off") throw new Error("Browser control is off.");
    if (Date.now() > deadline) throw new Error("View unavailable. Check get_frontend before retrying.");
    if (blocked()) throw new Error("A dialog is open. Finish or close it first.");
  }
  async function until(ready: () => boolean) {
    check();
    while (!ready()) {
      await new Promise((resolve) => setTimeout(resolve, 30));
      check();
    }
  }
  function pane() {
    return read().catchUp ? undefined : currentPane(read().assistantOpen);
  }
  async function expand(fullscreen: boolean) {
    const target = pane();
    if (!target) throw new Error("This view has no full screen pane.");
    if (target.fullscreen === fullscreen) return;
    target.expand(fullscreen);
    await until(() => pane()?.element === target.element && pane()?.fullscreen === fullscreen);
  }
  check();
  if (command.action === "scroll") {
    if (!isScrollDirection(command.value)) throw new Error("Scroll up, down, top or bottom.");
    if (!await scrollContent(command.value)) throw new Error("No scrollable content is available in this view.");
    return;
  }
  if (command.action === "sidebar") {
    const open = command.sidebar_open;
    if (typeof open !== "boolean") throw new Error("Specify sidebar_open as true or false.");
    if (read().sidebarOpen === open) return;
    read().setSidebarOpen(open);
    return until(() => read().sidebarOpen === open);
  }
  if (command.action === "fullscreen") return expand(command.fullscreen === true);
  if (command.action === "close") {
    if (read().catchUp) {
      read().closeCatchUp();
      return until(() => !read().catchUp);
    }
    if (pane()?.fullscreen) return expand(false);
    if (read().assistantOpen) {
      read().setAssistantOpen(false);
      return until(() => !read().assistantOpen);
    }
    throw new Error("No full screen pane, Catch up or assistant terminal to close.");
  }
  if (command.action !== "open") throw new Error("Unknown navigation action.");

  if (command.view === "catch_up" && read().catchUp) return;
  if (read().catchUp) {
    read().closeCatchUp();
    await until(() => !read().catchUp);
  }
  if (pane()?.fullscreen) await expand(false);
  if (read().assistantOpen && command.view !== "assistant") {
    read().setAssistantOpen(false);
    await until(() => !read().assistantOpen);
  }
  if (command.view === "catch_up") {
    read().openCatchUp();
    return until(() => read().catchUp && !!currentInbox(true));
  }
  if (command.session_id) {
    const scope = command.view === "task" ? command.task_id : command.view === "scratchpad" ? "global" : "assistant";
    void read().client.invalidateQueries({
      queryKey: command.view === "terminal" ? ["sessions"] : ["sessions", scope], exact: true,
    });
  }
  if (command.artifact_id) {
    void read().client.invalidateQueries({ queryKey: ["artifacts", command.task_id ?? 0] });
  }
  if (command.view === "assistant") {
    read().setAssistantOpen(true);
    await until(() => read().assistantOpen && !!document.querySelector("[data-kamacu-assistant]:not([hidden])"));
  } else {
    const url = destination(command);
    if (read().route + read().search !== url) {
      read().navigate(url);
      await until(() => read().route + read().search === url ||
        (command.view === "home" && /^\/projects\/\d+$/.test(read().route)));
    }
    if (command.message_id) await until(() => currentInbox(false)?.messageId === command.message_id);
    const tab = command.view === "terminal" ? command.session_id : command.tab;
    if (tab) {
      await until(() => currentTabs()?.available.includes(tab) === true);
      if (read().route !== url) throw new Error("Page changed during navigation.");
      if (currentTabs()?.value !== tab) currentTabs()?.select(tab);
      await until(() => currentTabs()?.value === tab);
    }
  }

  if (command.session_id) {
    await until(() => pane()?.element.dataset.kamacuSession === command.session_id);
  }
  if (command.artifact_id) {
    // Reopening an already mounted artifact explicitly requests its latest
    // revision. Manual tab switches continue to preserve an older preview.
    await until(() => {
      const element = pane()?.element;
      if (!element || element.dataset.artifactId !== command.artifact_id) return false;
      if (element.dataset.artifactRevision === command.revision) return true;
      const reload = element.querySelector<HTMLElement>("[data-revision]");
      return reload?.dataset.revision === command.revision;
    });
    const target = pane()?.element;
    if (target?.dataset.artifactRevision !== command.revision) {
      target?.querySelector<HTMLElement>("[data-revision]")?.click();
    }
    // The preview checks the resource and browser support before reporting
    // readiness. Merely mounting an iframe doesn't guarantee either.
    await until(() => {
      if (!target || pane()?.element !== target) throw new Error("Artifact tab changed during navigation.");
      if (target.dataset.artifactRevision !== command.revision) return false;
      const state = target.querySelector<HTMLElement>("[data-preview]")?.dataset.preview;
      if (state === "error") throw new Error("The browser could not load the artifact preview. Check the artifact tab.");
      return state === "loaded";
    });
  }
  if (command.fullscreen) {
    await until(() => !!pane());
    const view = snapshot(read());
    if ((command.artifact_id && command.artifact_id !== view.artifact_id) ||
      (command.session_id && command.session_id !== view.session_id) ||
      (command.tab === "diff" && (view.task_id !== command.task_id || view.tab !== "diff"))) {
      throw new Error("Page changed during navigation.");
    }
    await expand(true);
  }
}
