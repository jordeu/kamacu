import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import type { DiffFile, DiffResponse } from "@/api/diffs";
import DiffReview from "./DiffReview";

function renderReview(viewed: boolean) {
  const file: DiffFile = {
    path: "map.ts",
    oldPath: null,
    status: "modified",
    binary: false,
    additions: 1,
    deletions: 0,
    hunks: [],
    hash: "map",
    reviewHash: "map",
    viewed,
    uncommitted: true,
    unpushed: false,
  };
  const diff: DiffResponse = {
    worktreePath: "/work",
    base: "main",
    mergeBase: "base",
    totals: { files: 2, additions: 2, deletions: 0, uncommitted: 2, unpushed: 0 },
    files: [file, { ...file, path: "map.test.ts", viewed: true }],
  };
  const client = new QueryClient();
  try {
    return renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <DiffReview taskId={1} diff={diff} active refreshing={false} refresh={() => {}} />
      </QueryClientProvider>,
    );
  } finally {
    client.clear();
  }
}

it("separates each file type from its visible count and names the unit", () => {
  const html = renderReview(false);
  const counts = { All: 2, Code: 1, Tests: 1, Markdown: 0, Config: 0, Others: 0 };
  for (const [type, count] of Object.entries(counts)) {
    expect(html).toContain(`aria-label="${type}, ${count} ${count === 1 ? "file" : "files"}"`);
    expect(html).toContain(`${type} <span>${count}</span>`);
  }
});

it("keeps the next-file action and visible progress in the same name", () => {
  const html = renderReview(false);
  expect(html).toContain('aria-label="Next unviewed file — 1/2 viewed"');
  expect(html).toContain('class="view-progress">1/2 viewed</span>');
  expect(renderReview(true)).toMatch(
    /<button[^>]*disabled=""[^>]*aria-label="Next unviewed file — 2\/2 viewed"/,
  );
});
