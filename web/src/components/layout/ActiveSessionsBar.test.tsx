import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router";
import { expect, it, vi } from "vitest";
import type { AgentStatusEntry } from "@/api/agents";
import { TooltipProvider } from "@/components/ui/tooltip";
import { AudioSharingProvider } from "@/audio/AudioSharing";
import { CatchUpProvider } from "@/components/inbox/CatchUpProvider";
import { FrontendProvider } from "@/frontends/FrontendProvider";
import { useIsMobile } from "@/hooks/use-mobile";
import { ActiveSessionsBar } from "./ActiveSessionsBar";

vi.mock("@/lib/useActiveWorkspace", () => ({ useActiveWorkspace: () => ({ activeWorkspaceId: 1 }) }));
vi.mock("@/hooks/use-mobile", () => ({ useIsMobile: vi.fn() }));

function renderBar(statuses: AgentStatusEntry["status"][], compact = false, expanded = false) {
  vi.mocked(useIsMobile).mockReturnValue(compact);
  const client = new QueryClient();
  client.setQueryData(["pending-check"], { id: "", state: "idle", items: [] });
  client.setQueryData(["agent-statuses"], statuses.map((status) => ({ live: true, status })));
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => expanded && key === "kamacu:sessions-bar-collapsed" ? "0" : null,
  });
  try {
    return renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <TooltipProvider>
            <AudioSharingProvider>
              <CatchUpProvider>
                <FrontendProvider>
                  <ActiveSessionsBar />
                </FrontendProvider>
              </CatchUpProvider>
            </AudioSharingProvider>
          </TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>,
    );
  } finally {
    vi.unstubAllGlobals();
    client.clear();
  }
}

it("keeps the idle shortcuts accessible and audio sharing off", () => {
  const html = renderBar([]);
  expect(html).toContain('aria-label="Open the Scratchpad');
  expect(html).toContain('aria-label="Activity"');
  expect(html).toContain('aria-label="Kamacu assistant"');
  expect(html).not.toContain('aria-label="Assistant terminal"');
  expect(html).toContain('aria-label="Active agent sessions: No active sessions — expand"');
  expect(html).toContain('title="Share microphone and audio"');
  expect(html).not.toContain('aria-label="Share microphone and audio"');
  expect(html).toContain(">Share audio</span>");
  expect(html).toContain(">Share microphone and audio</span>");
  expect(html).not.toContain("Stop sharing");
  expect(html).toContain('aria-label="What&#x27;s pending?"');
  expect(html.replace(/<[^>]+>/g, "")).not.toMatch(/Scratchpad|Activity|pending/i);
});

it("names the compact control from its session and attention counts", () => {
  const html = renderBar(["working", "waiting", "error"], true);
  expect(html).not.toContain('aria-label="Active agent sessions:');
  expect(html).toContain('aria-description="1 working, 1 waiting, 0 idle, 1 needs attention"');
  expect(html.replace(/<[^>]+>/g, "")).toContain("Active agent sessions: 3 sessions 2 need input");
});

it("uses the displayed zero when the compact bar is empty", () => {
  const html = renderBar([], true);
  expect(html).not.toContain('aria-label="Active agent sessions:');
  expect(html.replace(/<[^>]+>/g, "").replace(/\s+/g, " ")).toContain("Active agent sessions: 0 sessions — expand");
});

it("offers Maximize only in the expanded panel, even when it is empty", () => {
  expect(renderBar([])).not.toContain("Maximize active sessions");
  expect(renderBar([], true, true)).toContain('aria-label="Maximize active sessions"');
});
