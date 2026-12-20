import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import type { IsolationSettings, Scope } from "@/api/isolation";
import { IsolationSection, ProjectAccess } from "./IsolationSection";

const project: Scope = {
  id: 2, workspace: 1, name: "Foreground", enabled: null,
  access: { share: true, github: true, reference: 7, rules: [{ path: "config/private", access: "none" }] },
  connection: "2-example.json",
};

describe("task isolation settings", () => {
  it("shows effective modes and the private file name without asking for tokens", () => {
    const client = new QueryClient();
    const settings: IsolationSettings = {
      enabled: false, revision: 1,
      workspaces: [{ id: 1, name: "Personal", enabled: true, access: {} }],
      projects: [project],
    };
    client.setQueryData(["isolation"], settings);
    const html = renderToStaticMarkup(
      <QueryClientProvider client={client}><IsolationSection active /></QueryClientProvider>,
    );
    expect(html).toContain("Override · <strong>SmolVM</strong>");
    expect(html).toContain("Inherited · <strong>SmolVM</strong>");
    expect(html).toContain("connections/2-example.json");
    expect(html).toContain("config/private");
    expect(html).toContain("Sharing revoked");
    expect(html).toContain("data-local-only");
    expect(html).not.toContain('type="password"');
    client.clear();
  });

  it("offers only another project's explicitly shared reference", () => {
    const projects = [
      project,
      { ...project, id: 7, name: "Shared library", access: { share: true } },
      { ...project, id: 8, name: "Personal files", access: {} },
    ];
    const html = renderToStaticMarkup(
      <ProjectAccess project={project} projects={projects} busy={false} save={() => {}} />,
    );
    expect(html).toContain("Shared library · 7");
    expect(html).not.toContain("Foreground · 2");
    expect(html).not.toContain("Personal files");
    expect(html).not.toContain("Sharing revoked");
    expect(html).toContain("Host connections");
    expect(html).toContain("Development tools");
  });
});
