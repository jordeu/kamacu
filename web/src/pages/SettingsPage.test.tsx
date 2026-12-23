import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import type { UpdateStatus } from "@/api/update";
import { UpdateNotice } from "@/components/layout/UpdateNotice";
import SettingsPage from "./SettingsPage";

vi.mock("@/components/settings/TelegramSection", () => ({ TelegramSection: () => <div>Telegram inbox</div> }));
const github = vi.hoisted(() => ({
  enabled: "off",
  status: vi.fn(() => ({ data: { gh_available: true, version: "", warning: "" } })),
}));
vi.mock("@/api/settings", () => ({
  useSettings: () => ({ data: {
    github_integration: { value: github.enabled },
    ide_editor: { value: "custom" },
    ide_ssh_host: { value: "" },
    ide_url_template: { value: "editor://file{file}" },
  } }),
  useSaveSetting: () => ({}),
}));
vi.mock("@/api/queries", () => ({
  useGithubStatus: github.status,
  useAgents: () => ({ data: [] }),
  useProjects: () => ({ data: [] }),
  useWorkspaces: () => ({ data: [] }),
}));
vi.mock("@/components/settings/SettingsField", () => ({ SettingsField: ({ label }: { label: string }) => <div>{label}</div> }));
vi.mock("@/components/settings/AgentsSection", () => ({ AgentsSection: () => <div>Agent controls</div> }));
vi.mock("@/components/settings/AgentIntegrations", () => ({ AgentIntegrations: () => <div>Integration controls</div> }));
vi.mock("@/components/settings/ScratchpadSection", () => ({ ScratchpadSection: () => <div>Scratchpad controls</div> }));
vi.mock("@/components/settings/MonitoringSection", () => ({ MonitoringSection: ({ view }: { view: string }) => <div>{view === "profiles" ? "Profile controls" : "Monitor controls"}</div> }));
vi.mock("@/components/settings/InboxAgentSection", () => ({ InboxAgentSection: () => <div>Inbox agent controls</div> }));
vi.mock("@/components/settings/NotificationModel", () => ({ NotificationModel: () => <div>Notification model controls</div> }));
vi.mock("@/components/settings/NotificationRules", () => ({ NotificationRules: () => <div>Notification rules controls</div> }));
vi.mock("@/components/inbox/NotificationSchedule", () => ({ NotificationSchedule: () => <div>Notification schedule controls</div> }));
vi.mock("@/components/settings/NotificationsSection", () => ({ NotificationsSection: () => <div>Notification controls</div> }));
vi.mock("@/components/settings/WorktreeCleanupSection", () => ({ WorktreeCleanupSection: () => <div>Cleanup controls</div> }));

const current: UpdateStatus = {
  current: "1.19.0", automatic_checks: true, stage: "idle",
  latest_version: "1.19.0", last_checked_at: "2026-12-19T05:30:00Z",
};

function render(section = "", status = current) {
  const client = new QueryClient();
  client.setQueryData(["update"], status);
  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[`/settings${section}`]}>
        <UpdateNotice><SettingsPage /></UpdateNotice>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  client.clear();
  return html;
}

function panel(html: string, name: string) {
  return html.match(new RegExp(`<div[^>]*data-state="[^"]*"[^>]*id="[^"]*-content-${name}"[^>]*>`))?.[0];
}

describe("settings categories", () => {
  it("keeps each control in its expected category with labelled panels", () => {
    const html = render();
    const expected = {
      workspace: ["Worktree base directory", "Shell", "Branch name template", "Open in IDE", "Preferred editor", "SSH host (optional)", "Editor URL template", "Browser notifications", "Telegram inbox", "Artifact sharing"],
      agents: ["Agent controls", "Import recent sessions", "Integration controls", "Android companion app", "Profile controls", "Scratchpad controls", "Monitor controls", "Notification model controls", "Notification rules controls", "Inbox agent controls"],
      isolation: ["Task isolation"],
      context: ["Always included", "Edit rules for"],
      prompts: ["Custom prompts", "Add prompt"],
      github: ["GitHub integration", "Notification controls"],
      cleanup: ["Done session timeout", "Cleanup controls"],
      updates: ["Server version", "Automatic checks", "Last checked", "Check for updates"],
    };
    const panels = html.split('role="tabpanel"').slice(1);
    expect(panels).toHaveLength(Object.keys(expected).length);
    Object.entries(expected).forEach(([name, controls], index) => {
      expect(panels[index]).toContain(`-trigger-${name}`);
      controls.forEach(control => expect(panels[index]).toContain(control));
      Object.entries(expected).filter(([other]) => other !== name).forEach(([, otherControls]) => {
        otherControls.forEach(control => expect(panels[index]).not.toContain(`>${control}<`));
      });
    });
  });

  it("starts with workspace and keeps other panels mounted but hidden", () => {
    const html = render();
    expect(panel(html, "workspace")).toContain('data-state="active"');
    for (const name of ["agents", "isolation", "context", "prompts", "github", "cleanup", "updates"]) {
      expect(panel(html, name)).toContain('hidden=""');
    }
    expect(html).toContain("Agent controls");
    expect(html).toContain("Cleanup controls");
  });

  it("opens Updates independently of GitHub integration", () => {
    const html = render("?section=updates");
    expect(panel(html, "updates")).toContain('data-state="active"');
    expect(panel(html, "updates")).not.toContain('hidden=""');
    expect(html).toContain(current.last_checked_at);
    expect(html).toContain("Kamacu is up to date.");
  });

  it("opens the category in the URL, including GitHub when integration is off", () => {
    const html = render("?section=github");
    expect(panel(html, "github")).toContain('data-state="active"');
    expect(panel(html, "github")).not.toContain('hidden=""');
    expect(panel(html, "workspace")).toContain('hidden=""');
    expect(html).toContain("GitHub integration");
    expect(html).toContain("Notification controls");
  });

  it.each([
    ["?section=agents", "Coding agents"],
    ["?section=agents&agent=unknown", "Coding agents"],
    ["?section=agents&agent=profiles", "Model profiles"],
    ["?section=agents&agent=assistant", "Assistant"],
    ["?section=monitoring", "Terminal monitoring"],
  ])("selects the agent category for %s and keeps all category controls mounted", (url, selected) => {
    const html = render(url);
    expect(panel(html, "agents")).toContain('data-state="active"');
    expect(html).toMatch(new RegExp(`<a[^>]*aria-current="page"[^>]*>${selected}</a>`));
    const sections = [...html.matchAll(/<section[^>]*aria-labelledby="([^"]+)-(coding|integrations|assistant|monitoring|notifications|inbox|profiles|scratchpad)"[^>]*>/g)];
    expect(sections).toHaveLength(8);
    expect(sections.filter(([tag]) => !tag.includes('hidden=""'))).toHaveLength(1);
    expect(html).toContain("Profile controls");
  });

  it("falls back to workspace for an unknown category", () => {
    expect(panel(render("?section=missing"), "workspace")).toContain('data-state="active"');
  });
});

describe("Android companion app", () => {
  const assistant = "?section=agents&agent=assistant";

  it.each(["1.22.0", "1.25.0", "2.0.0"])("offers the APK for server %s even when a newer release exists", version => {
    const html = render(assistant, { ...current, current: version, latest_version: "2.1.0" });
    expect(html).toContain(`href="https://github.com/jordeu/kamacu/releases/download/v${version}/kamacu_${version}_android.apk"`);
    expect(html).toContain('href="https://github.com/jordeu/kamacu/releases/latest"');
    expect(html).toContain("Allow from this source");
  });

  it.each(["dev", "1.21.9", "1.26.0-rc.1", ""])("keeps the release link without guessing an APK for %s", version => {
    const html = render(assistant, { ...current, current: version, latest_version: "1.25.0" });
    expect(html).toContain('href="https://github.com/jordeu/kamacu/releases/latest"');
    expect(html).toContain("Download the .apk file under Assets");
    expect(html).not.toContain("_android.apk");
  });
});

describe("update status", () => {
  it("never presents a pending or failed check as current", () => {
    const pending = render("?section=updates", { ...current, stage: "checking" });
    expect(pending).toContain("Checking GitHub");
    expect(pending).not.toContain("up to date");
    const failed = render("?section=updates", { ...current, check_error: "Could not reach GitHub." });
    expect(failed).toContain("Could not reach GitHub.");
    expect(failed).toContain("Try again");
    expect(failed).not.toContain("up to date");
  });

  it("links to a stable release on a dev server without offering an installation", () => {
    const html = render("?section=updates", {
      ...current, current: "dev", automatic_checks: false, disabled_reason: "Local development build.",
    });
    expect(html).toContain("Local development build.");
    expect(html).toContain("Disabled");
    expect(html).toContain("Check for updates");
    expect(html).toContain('href="https://github.com/jordeu/kamacu/releases/tag/v1.19.0"');
    expect(html).not.toMatch(/up to date|is available|>Update</);
  });

  it("shares the offer with the banner and shows notes before the Settings update action", () => {
    const html = render("?section=updates", {
      ...current, latest_version: "1.20.0", release: { version: "1.20.0", size: 100, notes: "New feature" },
    });
    expect(html.match(/Kamacu 1.20.0 is available/g)).toHaveLength(2);
    const settings = html.split('id="updates"')[1];
    expect(settings).toMatch(/What’s new.*New feature.*>Update</s);
  });
});

it("requests a fresh check when GitHub is enabled and displays its warning", () => {
  render("?section=github");
  expect(github.status).toHaveBeenLastCalledWith(true, false);
  github.enabled = "on";
  github.status.mockReturnValueOnce({
    data: { gh_available: true, version: "2.1.0", warning: "Upgrade GitHub CLI" },
  });
  const html = render("?section=github");
  github.enabled = "off";
  expect(github.status).toHaveBeenLastCalledWith(true, true);
  expect(html).toContain("GitHub CLI 2.1.0");
  expect(html).toContain("Upgrade GitHub CLI");
  expect(html).toContain("Check again");
});
