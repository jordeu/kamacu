import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router";
import { expect, it, vi } from "vitest";
import type { AgentStatusEntry } from "@/api/agents";
import ActiveSessionsPage from "./ActiveSessionsPage";

vi.mock("@/frontends/context", () => ({
  useRequiredFrontend: () => ({ sessionsBar: { minimize: vi.fn() }, assistantOpen: false }),
}));

const now = Date.parse("2026-12-01T10:00:00Z");
const base: AgentStatusEntry = {
  taskId: 7, projectId: 2, sessionId: "current", status: "working", live: true,
  taskTitle: "Rebuild index", projectName: "Search", source: "manual", prNumber: null,
  stopRequested: false, exitCode: null, resumable: false,
};

function render(entries?: AgentStatusEntry[], seed?: (client: QueryClient) => void) {
  const client = new QueryClient();
  if (entries) client.setQueryData(["agent-statuses"], entries, { updatedAt: now });
  seed?.(client);
  try {
    return renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={["/active-sessions"]}>
          <ActiveSessionsPage />
        </MemoryRouter>
      </QueryClientProvider>,
    );
  } finally {
    client.clear();
  }
}

it("keeps live task agents across projects in the bar's stable attention order", () => {
  const html = render([
    { ...base, taskId: 9, sessionId: "idle", status: "idle", taskTitle: "Idle agent" },
    { ...base, source: "global", taskId: 0, sessionId: "scratch", taskTitle: "Scratchpad" },
    base,
    { ...base, live: false, status: "exited", sessionId: "old", taskTitle: "Historical" },
    { ...base, projectId: 8, taskId: 6, sessionId: "review", taskTitle: "Review agent", source: "github_pr", prNumber: 89 },
    { ...base, taskId: 5, sessionId: "waiting", status: "waiting", taskTitle: "Blocked agent" },
    { ...base, taskId: 4, sessionId: "error", status: "error", taskTitle: "Failed agent" },
  ]);
  expect(html).not.toMatch(/Historical|Scratchpad/);
  expect([...html.matchAll(/<h2[^>]*>([^<]*)<\/h2>/g)].map((match) => match[1])).toEqual([
    "Failed agent", "Blocked agent", "Rebuild index", "Review agent", "Idle agent",
  ]);
  expect(html).toContain("PR #89");
  expect(html).toContain('href="/projects/8/tasks/6"');
  expect(html).toContain('aria-label="Open terminal for Review agent"');
  expect(html).toContain('aria-label="Open task Review agent"');
  expect(html).toContain('aria-label="Stop session for Review agent"');
});

it("joins only this run's agent, runtime and work, and flags unavailable monitoring", () => {
  const html = render([{ ...base, monitor: { state: "unknown", health: "unavailable", detail: "No active profile" } }], (client) => {
    client.setQueryData(["sessions"], [
      { id: "old", taskId: 7, agentName: "Previous agent" },
      { id: "current", taskId: 7, engine: "custom", agentName: "Index bot", createdAt: "2026-12-01T08:45:00Z" },
    ]);
    client.setQueryData(["task", 7], {
      branch: "task/index", model: "test-model", observed_work: [
        { session_id: "old", summary: "Old summary" },
        { session_id: "current", summary: "Checking duplicate keys" },
      ],
    });
  });
  expect(html).toContain("Index bot");
  expect(html).toContain("1h 15m");
  expect(html).toContain("test-model");
  expect(html).toContain("task/index");
  expect(html).toContain("Checking duplicate keys");
  expect(html).toContain("Monitoring unavailable");
  expect(html).toContain("No active profile");
  expect(html).not.toMatch(/Previous agent|Old summary/);
});

it("links the first matching pending question, never a completion or an older run", () => {
  const html = render([base], (client) => {
    const message = { task_id: 7, session_id: "current", status: "pending", kind: "question" };
    client.setQueryData(["inbox", "active-sessions"], [
      { ...message, kind: "completion", question: "Completed" },
      { ...message, session_id: "old", question: "Old question" },
      { ...message, status: "answered", question: "Answered" },
      { ...message, task_id: 123, question: "Other task" },
      { ...message, id: "index&keys", question: "Use the new schema?" },
    ]);
  });
  expect(html).toContain('href="/inbox?message=index%26keys"');
  expect(html).toContain("Use the new schema?");
  expect(html).not.toMatch(/Completed|Old question|Answered|Other task/);
});

it("keeps an older summary's age independent of the monitor's latest observation", () => {
  const html = render([{
    ...base, monitor: { state: "working", health: "ready", observed_at: "2026-12-01T09:59:00Z" },
  }], (client) => {
    client.setQueryData(["task", 7], {
      model: "", observed_work: [
        { session_id: "current", summary: "Checking duplicate keys", observed_at: "2026-12-01T09:40:00Z", stale: true },
      ],
    });
  });
  expect(html).toContain("Older summary · 20m ago");
  expect(html).toContain("Agent default");
  expect(html).not.toContain("1m ago");
});

it("distinguishes loading from empty and suppresses invalid ages", () => {
  expect(render()).toContain("Loading active sessions");
  expect(render([])).toContain("No active sessions");
  const html = render([{
    ...base, stopRequested: true,
    monitor: { state: "unknown", health: "ready", observed_at: "0001-01-01T00:00:00Z" },
  }]);
  expect(html).toContain("Stopping…");
  expect(html).not.toMatch(/observed|NaN|Running for/i);
});
