import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { useAgentStatuses } from "./agents";

it("offers Codex directory lookup without showing it as a previous session", () => {
  const client = new QueryClient();
  client.setQueryData(["agent-statuses"], [
    { taskId: 1, status: "exited", sessionId: "", resumeFallback: true },
    { taskId: 2, status: "exited", sessionId: "known", resumeFallback: true },
    { taskId: 3, status: "exited", sessionId: "", resumable: true },
    { taskId: 4, status: "working", sessionId: "live" },
  ]);
  function StatusList({ chooser = false }) {
    const { data } = useAgentStatuses({ includeResumeFallback: chooser });
    return <span>{data?.map((row) => row.taskId).join(",")}</span>;
  }
  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <StatusList />
      <StatusList chooser />
    </QueryClientProvider>,
  );
  expect(html).toBe("<span>2,3,4</span><span>1,2,3,4</span>");
});
