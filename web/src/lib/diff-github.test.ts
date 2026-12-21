import { describe, expect, it } from "vitest";
import { githubLink } from "./diff-github";

const root = "https://github.com/maps/offline";
const mergeBase = "f".repeat(40);
const repository = "maps/offline";
const branch = { mergeBase, github: { repository, branch: "task/cache-#7" } };
const fallback = { mergeBase, github: { repository, defaultBranch: "stable/latest" } };
const file = {
  path: "src/é #1?.ts", oldPath: null, status: "modified", binary: false, unpushed: false, uncommitted: false,
} as const;
const path = "src/%C3%A9%20%231%3F.ts";

describe("Open on GitHub", () => {
  it("hides the action without a GitHub remote or project integration", () => {
    expect(githubLink({ mergeBase })).toBeUndefined();
    expect(githubLink({ mergeBase }, file)).toBeUndefined();
  });

  it("uses the pushed ref and escapes branch and path components independently", () => {
    expect(githubLink(branch)?.href).toBe(root + "/tree/task/cache-%237");
    const url = root + "/blob/task/cache-%237/" + path;
    expect(githubLink(branch, file)?.href).toBe(url);
    expect(githubLink(branch, file, "new", 10)?.href).toBe(url + "#L10");
    expect(githubLink(branch, file, "new", 10, 10)?.href).toBe(url + "#L10");
    expect(githubLink(branch, file, "new", 10, 20)?.href).toBe(url + "#L10-L20");
    expect(githubLink(branch, file, "new", -1, 20)?.href).toBe(url);
    expect(githubLink(branch, { ...file, binary: true }, "new", 10)?.href).toBe(url);
    expect(githubLink(branch, { ...file, path: "read me.md" }, "new", 2)?.href)
      .toBe(root + "/blob/task/cache-%237/read%20me.md?plain=1#L2");
    expect(githubLink(branch, { ...file, uncommitted: true })?.title).toContain("Local changes");
  });

  it("uses the GitHub PR diff and its left/right anchors when a fork has no tracked branch", () => {
    const hash = "a".repeat(64);
    const pr = { mergeBase, github: { repository, prNumber: 52, prFiles: { [file.path]: hash } } };
    expect(githubLink(pr)?.href).toBe(root + "/pull/52");
    expect(githubLink(pr)?.title).toContain("pull request 52");
    const url = root + "/pull/52/files#diff-" + hash;
    expect(githubLink(pr, file, "new", 10)?.href).toBe(url + "R10");
    expect(githubLink(pr, file, "old", 10, 20)?.href).toBe(url + "L10-L20");
    expect(githubLink(pr, { ...file, status: "deleted" }, "new", 8)?.href).toBe(url + "L8");
  });

  it("explains the default-branch fallback even when its name is unknown", () => {
    expect(githubLink(fallback)?.href).toBe(root + "/tree/stable/latest");
    expect(githubLink(fallback, file, "new", 10)?.href).toBe(root + "/blob/stable/latest/" + path + "#L10");
    expect(githubLink(fallback, file)?.title).toContain("default branch stable/latest");
    const unknown = { mergeBase, github: { repository } };
    expect(githubLink(unknown)?.href).toBe(root);
    expect(githubLink(unknown, file)?.href).toBe(root + "/blob/HEAD/" + path);
    expect(githubLink(unknown)?.title).toContain("default branch");
  });

  it("uses existing paths for old, deleted and renamed files and explains unpublished additions", () => {
    const renamed = { ...file, status: "renamed", oldPath: "old name.ts" } as const;
    expect(githubLink(branch, renamed, "old", 10)?.href).toBe(root + "/blob/" + mergeBase + "/old%20name.ts#L10");
    expect(githubLink(branch, renamed)?.href).toBe(root + "/blob/task/cache-%237/" + path);
    expect(githubLink(fallback, renamed)?.href).toBe(root + "/blob/stable/latest/old%20name.ts");
    expect(githubLink(branch, { ...file, status: "deleted" })?.href).toBe(root + "/blob/" + mergeBase + "/" + path);
    const local = { ...file, status: "new" } as const;
    const missing = { mergeBase, github: { ...branch.github, missing: { [file.path]: true } } };
    expect(githubLink(missing, local)?.href).toBeUndefined();
    expect(githubLink(missing, local)?.title).toContain("Push it");
    expect(githubLink(fallback, local)?.href).toBeUndefined();
    expect(githubLink(missing, renamed)?.href).toBe(root + "/blob/task/cache-%237/old%20name.ts");
  });
});
