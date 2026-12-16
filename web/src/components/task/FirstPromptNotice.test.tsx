import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { useFirstPromptDelivery, type TermSession } from "@/api/sessions";
import { FirstPromptNotice } from "./FirstPromptNotice";

function render(client: QueryClient, taskId = 1, sessionId?: string) {
  function AgentStatus() {
    const delivery = useFirstPromptDelivery(taskId, sessionId);
    return delivery && <FirstPromptNotice delivery={delivery} />;
  }
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <AgentStatus />
    </QueryClientProvider>,
  );
}

function launch(client: QueryClient, result: TermSession["prompt_delivery"], send = true) {
  const mutation = client.getMutationCache().build(client, {
    mutationKey: ["spawn-task-agent", 1],
    mutationFn: async (options: { sendDescription: true } | void) => ({
      id: "agent-1",
      prompt_delivery: options?.sendDescription ? result : undefined,
    }),
  });
  return mutation.execute(send ? { sendDescription: true } : undefined);
}

describe("first prompt status", () => {
  it("waits for the intended task and shows success only in the matching terminal", async () => {
    const client = new QueryClient();
    const request = launch(client, "delivered");
    const waiting = render(client);
    expect(waiting).toContain("Waiting for the agent");
    expect(waiting).not.toContain("Dismiss");
    expect(render(client, 2)).toBe("");
    await request;
    expect(render(client)).toBe("");
    expect(render(client, 2, "agent-1")).toBe("");
    expect(render(client, 1, "other")).toBe("");
    const delivered = render(client, 1, "agent-1");
    expect(delivered).toContain("Description sent.");
    expect(delivered).toContain("Dismiss description status");
    client.clear();
  });

  it("distinguishes no submission from an unconfirmed submission", async () => {
    const client = new QueryClient();
    await launch(client, "not_ready");
    const skipped = render(client, 1, "agent-1");
    expect(skipped).toContain('role="alert"');
    expect(skipped).toContain("Description not sent.");
    expect(skipped).toContain("Send description");
    await launch(client, "uncertain");
    expect(render(client, 1, "agent-1")).toContain("Check the terminal before sending");
    await launch(client, undefined);
    expect(render(client, 1, "agent-1")).toContain("Delivery unconfirmed.");
    client.clear();
  });

  it("shows no previous status during a later manual start", async () => {
    const client = new QueryClient();
    await launch(client, "delivered");
    const retry = launch(client, undefined, false);
    expect(render(client, 1, "agent-1")).toBe("");
    await retry;
    expect(render(client, 1, "agent-1")).toBe("");
    client.clear();
  });
});
