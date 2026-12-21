import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import type { UsageProvider, UsageResponse } from "@/api/usage";
import { QuotaPopup, WorkspaceQuota } from "./QuotaIndicator";

const unavailable: UsageResponse = {
  state: "no_credentials", fetchedAt: null, windows: null, extraUsage: null, stale: false,
};
const openai: UsageResponse = {
  ...unavailable, state: "ok", plan: "plus", fetchedAt: "2026-01-01T00:00:00Z",
  credits: { balance: 12.5, hasCredits: true, unlimited: false },
  windows: [
    { key: "five_hour", label: "5h", utilization: 22, resetsAt: null },
    { key: "seven_day", label: "7d", utilization: 85, resetsAt: null },
  ],
};

function renderWorkspace(workspaceId: number | undefined) {
  const client = new QueryClient();
  client.setQueryData(["workspaces"], [
    { id: 1, usage_panels: ["claude"] },
    { id: 2, usage_panels: ["gemini", "openai"] },
    { id: 3, usage_panels: [] },
  ]);
  client.setQueryData(["usage", "openai"], openai);
  client.setQueryData(["usage", "gemini"], unavailable);
  client.setQueryData(["usage", "claude"], { ...unavailable, state: "auth_expired" });
  return renderToStaticMarkup(
    <QueryClientProvider client={client}><WorkspaceQuota workspaceId={workspaceId} /></QueryClientProvider>,
  );
}

function details(provider: UsageProvider, data: UsageResponse) {
  return renderToStaticMarkup(
    <QueryClientProvider client={new QueryClient()}><QuotaPopup provider={provider} data={data} /></QueryClientProvider>,
  );
}

it("renders only the owning workspace's providers in order, even when other results are cached", () => {
  const personal = renderWorkspace(1);
  expect(personal).toMatch(/Claude.*Sign in again.*quota details/);
  expect(personal).toContain("Sign in again");
  expect(personal).not.toMatch(/OpenAI|Gemini/);
  const work = renderWorkspace(2);
  expect(work).toMatch(/Gemini.*Not configured.*quota details.*OpenAI 5h.*quota details/);
  expect(work).not.toContain("Claude");
  expect(work).toContain("width:22%");
  expect(work).toContain("bg-red-500");
});

it("shows nothing for a cleared, loading or missing workspace", () => {
  expect(renderWorkspace(3)).toBe("");
  expect(renderWorkspace(undefined)).toBe("");
  expect(renderWorkspace(99)).toBe("");
});

it("keeps plan credits distinct from Claude spending and labels remaining quota", () => {
  const html = details("openai", openai);
  expect(html).toContain("plus plan");
  expect(html).toContain("78% left");
  expect(html).toContain("15% left");
  expect(html).toContain("Credits left");
  expect(html).toContain("12.5");
  expect(html).not.toMatch(/Extra-credit|Daily extra|\$/);
  expect(details("openai", { ...openai, credits: { hasCredits: true, unlimited: true, balance: null } })).toContain("Unlimited");
});

it("shows per-model Gemini counts, including exhausted quotas, and setup guidance without credentials", () => {
  const html = details("gemini", {
    ...unavailable, state: "ok",
    windows: [{ label: "gemini-pro", key: "gemini-pro", remaining: 0, utilization: 100, resetsAt: null }],
  });
  expect(html).toContain("gemini-pro");
  expect(html).toContain("0 remaining");
  expect(html).not.toMatch(/Credits left|Extra-credit|Claude/);
  expect(details("gemini", unavailable)).toContain("Not configured. For personal accounts, run agy login");
  const denied = details("gemini", { ...unavailable, state: "no_access" });
  expect(denied).toContain("no quota access");
  expect(denied).toContain("agy login");
  expect(denied).not.toContain("Sign-in expired");
  expect(details("openai", unavailable)).toContain("Sign in to Codex with ChatGPT");
});
