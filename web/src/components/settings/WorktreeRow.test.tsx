import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import type { WorktreeRow as Row } from "@/api/worktreeCleanup";
import { WorktreeRow } from "./WorktreeRow";

const root = "/home/demo/task worktree";

function renderBlockedRow(blockedPath: string | null, overrides: Partial<Row> = {}) {
  const client = new QueryClient();
  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <WorktreeRow
        row={{
          path: root,
          repo: "/home/demo/code",
          task_id: 1,
          classification: "referenced",
          association: null,
          pr_state: null,
          branch: "task/example",
          dirty: 0,
          unpushed: 0,
          stash: 0,
          locked: false,
          detached: false,
          sessions: 0,
          blocked: true,
          blocked_path: blockedPath,
          ...overrides,
        }}
      />
    </QueryClientProvider>,
  );
  client.clear();
  return html.replaceAll("&#x27;", "'");
}

describe("worktree cleanup blockers", () => {
  it("shows a real blocker without flagging a shared stash", () => {
    const html = renderBlockedRow(null, { blocked: false, sessions: 2, stash: 1 });
    expect(html).toContain("2 sessions running");
    expect(html).not.toContain("Stash");
  });

  it("shows a lock and detached HEAD without a misleading unpushed warning", () => {
    const html = renderBlockedRow(null, { blocked: false, detached: true, locked: true, unpushed: null });
    expect(html).toContain("Locked");
    expect(html).toContain("Detached HEAD");
    expect(html).not.toContain("History unavailable");
  });

  it("explains why a failed session check prevents cleanup", () => {
    const html = renderBlockedRow(null, { blocked: false, sessions_unavailable: true });
    expect(html).toContain("Can’t verify terminal sessions");
    expect(html).not.toContain(">Remove<");
  });
});

describe("blocked worktree guidance", () => {
  it("quotes the complete directory, including spaces and single quotes", () => {
    const html = renderBlockedRow(root + "/Sam's files");
    expect(html).toContain(`sudo rm -rf -- '${root}/Sam'\\''s files'`);
    expect(html).toContain("permanently deletes");
    expect(html).toContain("Copy command");
  });

  it.each([null, root, root + "/../other", root + "-suffix/sub", root + "/a\nb", "relative", "/"])(
    "does not suggest a deletion command for %s",
    (blockedPath) => {
      const html = renderBlockedRow(blockedPath);
      expect(html).not.toContain("sudo");
      expect(html).not.toContain("Copy command");
    },
  );
});
