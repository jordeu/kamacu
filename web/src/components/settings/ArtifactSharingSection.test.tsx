import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import { quotaMessage, type SharingOverview, type SharingUsage } from "@/api/artifactSharing";
import { ArtifactSharingSection } from "./ArtifactSharingSection";

const fresh: SharingOverview = {
  target: { service_url: "https://kamacu.dev" },
  shares: [],
};
const usage: SharingUsage = {
  limits: { links: 7, daily: 18, bytes: 42_000_000 },
  used: { links: 2, daily: 5, bytes: 1_800_000 },
  reset_at: "2030-01-02T00:00:00Z",
};

function render(data: SharingOverview) {
  const client = new QueryClient();
  client.setQueryData(["/api/artifact-sharing", "overview", ""], data);
  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}><ArtifactSharingSection active /></QueryClientProvider>,
  );
  client.clear();
  return html;
}

describe("artifact sharing", () => {
  it("offers a private email sign-in by default and leaves self-hosting optional", () => {
    const html = render(fresh);
    expect(html).toContain("Sign in to kamacu.dev");
    expect(html).toContain("if the server allows registration");
    expect(html).toContain("resumes automatic updates");
    expect(html).toContain('type="email"');
    expect(html).toContain("Send code");
    expect(html).toContain("Cloud server URL");
    expect(html).toContain("data-local-only");
    expect(html).not.toContain('type="password"');
    expect(html).not.toContain("Sign out");
  });

  it("displays the service allowances and labels links from other devices", () => {
    const html = render({
      target: { ...fresh.target, account: "account@example.org" }, usage, plan: "free",
      shares: [{
        id: "abcdef012345", title: "Shared snapshot", created_at: "2026-01-01T00:00:00Z", revision: "",
        task_id: 0, artifact_id: "", service_url: "https://kamacu.dev", confirmed: true, auto_update: false, version: "143",
      }],
    });
    for (const text of ["account@example.org", "Sign out", "2 / 7", "5 / 18", "1.8 MB / 42 MB",
      "Source unavailable on this device", "Copy link", "Revoke link abcdef01"]) expect(html).toContain(text);
    expect(html).not.toContain("Auto-update link");
    expect(html).not.toContain("Send code");
  });

  it("recognizes daily and simultaneous quotas with different remedies", () => {
    expect(quotaMessage(usage)).toBe("");
    for (const key of ["links", "bytes"] as const) {
      expect(quotaMessage({ ...usage, used: { ...usage.used, [key]: usage.limits[key] } })).toContain("Revoke a link");
      expect(quotaMessage({ ...usage, used: { ...usage.used, [key]: usage.limits[key] } }, true)).toBe("");
    }
    expect(quotaMessage({ ...usage, used: usage.limits })).toContain("Daily upload limit");
    expect(quotaMessage({ ...usage, used: usage.limits }, true)).toContain("Daily upload limit");
  });

  it("shows which server receives the email and offers a return to the default", () => {
    const html = render({ ...fresh, target: { service_url: "https://my.cloud.example:8443" } });
    expect(html).toContain("Sign in to my.cloud.example:8443");
    expect(html).toContain("Use kamacu.dev");
    expect(html).toContain('value="https://my.cloud.example:8443"');
    expect(html).not.toContain("Sign in to kamacu.dev");
  });

  it("allows local sign-out while a custom server is offline", () => {
    const html = render({
      ...fresh,
      target: { account: "me@example.org", service_url: "https://cloud.example.org" },
      account_error: "Cloud server unavailable",
    });
    expect(html).toContain("Sign out to change servers");
    expect(html).toContain("Cloud server unavailable");
    expect(html).not.toContain("No active links.");
    expect(html).not.toContain("Send code");
    expect(html).not.toContain("Use kamacu.dev");
  });
});
