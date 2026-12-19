import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { AudioSharingProvider } from "@/audio/AudioSharing";
import { TerminalPane } from "./TerminalPane";

it("shows the compact audio control before entering full screen", () => {
  const html = renderToStaticMarkup(
    <QueryClientProvider client={new QueryClient()}>
      <AudioSharingProvider>
        <TerminalPane sessionId="shell" label="Bash 1" status="running" />
      </AudioSharingProvider>
    </QueryClientProvider>,
  );

  expect(html).toContain('aria-label="Full screen terminal"');
  expect(html).toContain('aria-label="Share microphone and audio"');
  expect(html).not.toContain("Share audio");
});
