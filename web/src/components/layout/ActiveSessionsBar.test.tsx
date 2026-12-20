import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router";
import { expect, it, vi } from "vitest";
import { SidebarProvider } from "@/components/ui/sidebar";
import { TooltipProvider } from "@/components/ui/tooltip";
import { AudioSharingProvider } from "@/audio/AudioSharing";
import { CatchUpProvider } from "@/components/inbox/CatchUpProvider";
import { FrontendProvider } from "@/frontends/FrontendProvider";
import { ActiveSessionsBar } from "./ActiveSessionsBar";

vi.mock("@/lib/useActiveWorkspace", () => ({ useActiveWorkspace: () => ({ activeWorkspaceId: 1 }) }));

it("keeps the idle shortcuts accessible and audio sharing off", () => {
  const client = new QueryClient();
  client.setQueryData(["pending-check"], { id: "", state: "idle", items: [] });
  vi.stubGlobal("localStorage", { getItem: () => null });
  try {
    const html = renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <TooltipProvider>
            <AudioSharingProvider>
              <CatchUpProvider>
                <SidebarProvider>
                  <FrontendProvider>
                    <ActiveSessionsBar />
                  </FrontendProvider>
                </SidebarProvider>
              </CatchUpProvider>
            </AudioSharingProvider>
          </TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>,
    );
    expect(html).toContain('aria-label="Open the Scratchpad');
    expect(html).toContain('aria-label="Activity"');
    expect(html).toContain('aria-label="Kamacu assistant"');
    expect(html).not.toContain('aria-label="Assistant terminal"');
    expect(html).toContain('aria-label="Share microphone and audio"');
    expect(html).not.toContain('Stop sharing');
    expect(html).toContain('aria-label="What&#x27;s pending?"');
    expect(html.replace(/<[^>]+>/g, "")).not.toMatch(/Scratchpad|Activity|pending/i);
  } finally {
    vi.unstubAllGlobals();
    client.clear();
  }
});
