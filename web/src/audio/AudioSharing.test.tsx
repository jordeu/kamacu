import { renderToStaticMarkup } from "react-dom/server";
import { expect, it, vi } from "vitest";
import { AudioButton } from "./AudioSharing";
import { SharingContext, type Sharing } from "./useAudioSharing";

function renderAudio(phase: Sharing["phase"], compact = false, muted = false) {
  const audio: Sharing = {
    phase,
    assistantPending: false,
    muted,
    routes: { listening: phase === "sharing" ? ["a", "b"] : [], playing: [] },
    wakeLock: { supported: true, enabled: false, state: "idle", setEnabled: vi.fn() },
    start: vi.fn(),
    toggle: vi.fn(),
    details: vi.fn(),
    setMuted: vi.fn(),
  };
  return renderToStaticMarkup(
    <SharingContext.Provider value={audio}>
      <AudioButton compact={compact} />
    </SharingContext.Provider>,
  );
}

it.each([
  ["off", "Share audio", "Share microphone and audio"],
  ["checking", "Cancel", "Cancel audio sharing"],
  ["starting", "Cancel", "Cancel audio sharing"],
  ["sharing", "Stop sharing", "Stop sharing microphone and audio"],
] as const)("names the text and icon versions while %s", (phase, text, label) => {
  const bar = renderAudio(phase);
  expect(bar).toContain(`class="hidden sm:inline">${text}</span>`);
  expect(bar).toContain(`class="sr-only sm:hidden">${label}</span>`);
  expect(bar).not.toContain(`aria-label="${label}"`);
  const compact = renderAudio(phase, true);
  expect(compact).toContain(`aria-label="${label}"`);
  expect(compact).not.toContain(`>${text}</span>`);
});

it("includes the phone's stream count even when the status reads Muted", () => {
  expect(renderAudio("sharing")).toContain('aria-label="Audio details · 2 listening"');
  const html = renderAudio("sharing", false, true);
  expect(html).toContain('aria-label="Audio details · Muted · 2 microphone streams"');
  expect(html).toContain('aria-live="polite"');
});
