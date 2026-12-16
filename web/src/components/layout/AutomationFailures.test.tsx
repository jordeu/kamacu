import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router";
import { expect, it, vi } from "vitest";
import { useNotificationSources, useNotificationStatus } from "@/api/notifications";
import { useSettings } from "@/api/settings";
import { AutomationFailures } from "./AutomationFailures";

vi.mock("@/api/settings", () => ({ useSettings: vi.fn() }));
vi.mock("@/api/notifications", () => ({
  useNotificationStatus: vi.fn(),
  useNotificationSources: vi.fn(),
}));

function show(status: "failed" | "running" | "completed", lastError = "", enabled = true, failedPending = true, github = "on") {
  vi.mocked(useSettings).mockReturnValue({
    data: { github_integration: { value: github, default: "on" } },
  } as unknown as ReturnType<typeof useSettings>);
  vi.mocked(useNotificationStatus).mockReturnValue({
    data: { pending_count: 1, failed_batch_pending: failedPending, processing: { id: "batch", status, error: status === "failed" ? "TLS handshake timed out" : "" } },
  } as ReturnType<typeof useNotificationStatus>);
  vi.mocked(useNotificationSources).mockReturnValue({
    data: [{ id: "source", provider: "github", name: "GitHub", enabled, last_error: lastError,
      processing_error: status === "failed" ? "TLS handshake timed out" : "" }],
  } as ReturnType<typeof useNotificationSources>);
  return renderToStaticMarkup(<MemoryRouter><AutomationFailures /></MemoryRouter>);
}

it("announces failed triage once and links to the retry page", () => {
  const html = show("failed");
  expect(html).toContain('role="alert"');
  expect(html).toContain("Notification triage failed");
  expect(html.match(/TLS handshake timed out/g)).toHaveLength(1);
  expect(html).toContain('href="/notifications"');
});

it("groups independent failures and keeps source failures visible during retries", () => {
  expect(show("failed", "Login required")).toContain("2 automation failures");
  const html = show("running", "Login required");
  expect(html).toContain("Login required");
  expect(html).toContain('href="/settings?section=github"');
});

it("clears after recovery and ignores disabled sources", () => {
  expect(show("completed")).toBe("");
  expect(show("failed", "", true, false)).toBe("");
  expect(show("completed", "Login required", true, false, "off")).toBe("");
  expect(show("completed", "Login required", false)).toBe("");
});
