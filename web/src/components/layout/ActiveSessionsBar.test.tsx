import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router";
import { expect, it, vi } from "vitest";
import { TooltipProvider } from "@/components/ui/tooltip";
import { ActiveSessionsBar } from "./ActiveSessionsBar";

vi.mock("@/lib/useActiveWorkspace", () => ({ useActiveWorkspace: () => ({ activeWorkspaceId: 1 }) }));

it("keeps the bottom bar actions icon-only with accessible names when idle", () => {
  const client = new QueryClient();
  client.setQueryData(["pending-check"], { id: "", state: "idle", items: [] });
  vi.stubGlobal("localStorage", { getItem: () => null });
  try {
    const html = renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <TooltipProvider>
            <ActiveSessionsBar />
          </TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>,
    );
    expect(html).toContain('aria-label="Open the Scratchpad');
    expect(html).toContain('aria-label="Activity"');
    expect(html).toContain('aria-label="What&#x27;s pending?"');
    expect(html.replace(/<[^>]+>/g, "")).not.toMatch(/Scratchpad|Activity|pending/i);
  } finally {
    vi.unstubAllGlobals();
    client.clear();
  }
});
