import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { TooltipProvider } from "@/components/ui/tooltip";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter, Route, Routes } from "react-router";
import { beforeEach, expect, it, vi } from "vitest";
import WorkspaceOverviewPage from "./WorkspaceOverviewPage";

const mocks = vi.hoisted(() => ({
  tasks: vi.fn(),
  reviews: vi.fn(),
  settings: vi.fn(),
  visibility: vi.fn(),
}));
vi.mock("@/api/queries", () => ({
  useAgents: () => ({ data: [{ id: 1, name: "Claude Code" }, { id: 2, name: "Codex" }] }),
  useWorkspaces: () => ({ data: [{ id: 1, name: "Seqera" }] }),
  useProjects: () => ({
    data: [
      {
        id: 1,
        workspace_id: 1,
        name: "sched",
        agent_id: 1,
        github_repo: "org/sched",
        icon_letters: "SC",
        icon_color: "#84689e",
      },
      {
        id: 2,
        workspace_id: 1,
        name: "fusion",
        github_repo: "org/fusion",
        icon_letters: "FU",
        icon_color: "#84689e",
      },
    ],
  }),
}));
vi.mock("@/api/workspaceOverview", () => ({
  useWorkspaceTasks: mocks.tasks,
  useWorkspaceReviews: mocks.reviews,
}));
vi.mock("@/api/settings", () => ({ useSettings: mocks.settings }));
vi.mock("@/api/agents", () => ({ useAgentStatuses: () => ({ data: [] }) }));
vi.mock("@/api/pullRequests", () => ({
  useOpenReview: () => ({ isPending: false, isError: false }),
  useSetPRHidden: mocks.visibility,
}));
vi.mock("@/lib/useActiveWorkspace", () => ({
  useActiveWorkspace: () => ({ setActiveWorkspaceId: () => {} }),
}));

const pr = {
  number: 17,
  title: "Fix restore",
  author: "alice",
  updatedAt: "2026-11-19T08:00:00Z",
  checks: "pass",
  url: "https://github.com/org/sched/pull/17",
};
const cached = {
  projectId: 1,
  repository: "org/sched",
  failed: false,
  data: { state: "ok", stale: false, fetchedAt: pr.updatedAt, prs: [pr] },
};
beforeEach(() => {
  mocks.visibility.mockReset().mockReturnValue({ isPending: false, isError: false });
  mocks.tasks.mockReturnValue({ data: [], dataUpdatedAt: 1795075200000 });
  mocks.reviews.mockReturnValue({
    data: [cached],
    dataUpdatedAt: 1795075200000,
  });
  mocks.settings.mockReturnValue({
    data: { github_integration: { value: "on" } },
  });
});
function render(path = "/workspaces/1/overview") {
  const client = new QueryClient();
  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <TooltipProvider>
        <MemoryRouter initialEntries={[path]}>
          <Routes>
            <Route
              path="/workspaces/:workspaceId/overview"
              element={<WorkspaceOverviewPage />}
            />
          </Routes>
        </MemoryRouter>
      </TooltipProvider>
    </QueryClientProvider>,
  );
  client.clear();
  return html;
}

it("renders three board columns using project task cards and project badges", () => {
  mocks.tasks.mockReturnValue({
    data: [
      {
        id: 10,
        project_id: 1,
        title: "Restore task",
        source: "manual",
        status: "in_progress",
        updated_at: pr.updatedAt,
      },
    ],
    dataUpdatedAt: 1795075200000,
  });
  const html = render();
  expect(html.indexOf('id="overview-progress-heading"')).toBeLessThan(
    html.indexOf('id="overview-review-heading"'),
  );
  expect(html.indexOf('id="overview-review-heading"')).toBeLessThan(
    html.indexOf('id="overview-prs-heading"'),
  );
  expect(html).toContain('aria-label="Restore task · sched"');
  expect(html).toContain("Claude Code");
  expect(html).toContain(
    'aria-label="Change status of Restore task · sched: In Progress"',
  );
  expect(html).toContain('aria-label="Filter to sched"');
  expect(html).not.toContain("Show all");
  expect(html).toContain(pr.url);
  expect(html).toContain('aria-label="Hide PR #17"');
});

it("shows a task's selected agent instead of the project default", () => {
  mocks.tasks.mockReturnValue({
    data: [{
      id: 11,
      project_id: 1,
      title: "Test alternate agent",
      agent_id: 2,
      source: "manual",
      status: "in_progress",
      updated_at: pr.updatedAt,
    }],
  });
  const html = render();
  expect(html).toContain("Codex");
  expect(html).not.toContain("Claude Code");
});

it("distinguishes matching task titles and PR numbers across projects", () => {
  mocks.tasks.mockReturnValue({
    data: [1, 2].map((project_id) => ({
      id: 10 + project_id,
      project_id,
      title: "Restore task",
      source: "manual",
      status: "in_progress",
      updated_at: pr.updatedAt,
    })),
  });
  mocks.reviews.mockReturnValue({
    data: [
      cached,
      {
        ...cached,
        projectId: 2,
        repository: "org/fusion",
        data: {
          ...cached.data,
          prs: [{ ...pr, url: "https://github.com/org/fusion/pull/17" }],
        },
      },
    ],
  });
  const html = render();
  for (const project of ["sched", "fusion"]) {
    expect(html).toContain(`aria-label="Restore task · ${project}"`);
    expect(html).toContain(`aria-label="Open review for ${project} PR #17"`);
    expect(html).toContain(
      `aria-label="Open https://github.com/org/${project}/pull/17 on GitHub (opens in a new tab)"`,
    );
  }
  expect(mocks.visibility.mock.calls.map(([id]) => id)).toEqual([1, 2]);
});

it("never reports an unknown PR queue as zero or caught up", () => {
  mocks.reviews.mockReturnValue({
    data: [{ ...cached, data: null, failed: true }],
    dataUpdatedAt: 1795075200000,
  });
  const html = render();
  expect(html).toContain('aria-label="PRs awaiting your review: —"');
  expect(html).toContain("PR count is partial");
  expect(html).not.toContain("No PRs are waiting for your review");
});

it("hides cached PRs when GitHub integration is turned off", () => {
  mocks.settings.mockReturnValue({
    data: { github_integration: { value: "off" } },
  });
  const html = render();
  expect(html).toContain("GitHub integration is turned off");
  expect(html).not.toContain(pr.url);
  expect(mocks.reviews).toHaveBeenLastCalledWith(1, expect.any(Array), false);
});

it("marks cached results and applies URL search filters", () => {
  mocks.reviews.mockReturnValue({
    data: [{ ...cached, data: { ...cached.data, stale: true } }],
    dataUpdatedAt: 1795075200000,
  });
  expect(render()).toContain("Cached");
  expect(render()).toContain('aria-label="PRs awaiting your review: 1 shown"');
  expect(render("/workspaces/1/overview?q=missing")).not.toContain(pr.url);
});

it("does not show an empty task queue when loading failed", () => {
  mocks.tasks.mockReturnValue({
    data: undefined,
    isError: true,
    dataUpdatedAt: 0,
  });
  const html = render();
  expect(html).toContain("Tasks are unavailable");
  expect(html).not.toContain("No tasks in progress");
});

it("does not report a rate-limited initial GitHub fetch as an empty queue", () => {
  mocks.reviews.mockReturnValue({
    data: [
      {
        ...cached,
        data: { state: "ok", stale: false, prs: null, fetchedAt: null },
      },
    ],
    dataUpdatedAt: 1795075200000,
  });
  const html = render();
  expect(html).toContain('aria-label="PRs awaiting your review: —"');
  expect(html).not.toContain("No PRs are waiting for your review");
});

it("explains unsupported GitHub CLI features alongside cached reviews", () => {
  mocks.reviews.mockReturnValue({
    data: [{ ...cached, data: { ...cached.data, state: "gh_outdated", stale: true } }],
    dataUpdatedAt: 1795075200000,
  });
  const html = render();
  expect(html).toContain("Upgrade gh");
  expect(html).toContain(pr.url);
});
