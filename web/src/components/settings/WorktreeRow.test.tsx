import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { WorktreeRow } from "./WorktreeRow";

const root = "/home/demo/task worktree";

function renderBlockedRow(blockedPath: string | null) {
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
          sessions: 0,
          blocked: true,
          blocked_path: blockedPath,
        }}
      />
    </QueryClientProvider>,
  );
  client.clear();
  return html.replaceAll("&#x27;", "'");
}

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
