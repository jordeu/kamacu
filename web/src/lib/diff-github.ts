import type { DiffFile, DiffResponse } from "@/api/diffs";
import type { Side } from "./diff-lines";

type GitHubFile = Pick<DiffFile, "path" | "oldPath" | "status" | "binary" | "uncommitted" | "unpushed">;

function encodePath(path: string) {
  return path.split("/").map(encodeURIComponent).join("/");
}

function lines(side: "L" | "R", start?: number, end?: number) {
  if (!start || !Number.isSafeInteger(start) || start < 1) return "";
  const range = end && Number.isSafeInteger(end) && end > start ? "-" + side + end : "";
  return side + start + range;
}

export function githubLink(
  { github, mergeBase }: Pick<DiffResponse, "github" | "mergeBase">,
  file?: GitHubFile,
  side: Side = "new",
  start?: number,
  end?: number,
): { title: string; href?: string } | undefined {
  if (!github) return;
  const { repository, branch, defaultBranch, prNumber, prFiles, missing } = github;
  const root = "https://github.com/" + encodePath(repository);
  const old = side === "old" || file?.status === "deleted";
  const line = file?.binary ? undefined : start;
  const fallback = "No pushed task branch found. ";

  if (!branch && prNumber) {
    const pr = root + "/pull/" + prNumber;
    const hash = file && prFiles?.[file.path];
    return {
      href: hash ? pr + "/files#diff-" + hash + lines(old ? "L" : "R", line, end) : pr,
      title: fallback + "Open pull request " + prNumber + (hash ? " changes" : "") + " on GitHub",
    };
  }
  const ref = branch || defaultBranch;
  const title = branch
    ? "Open pushed branch " + branch + " on GitHub"
    : fallback + "Open the default branch" + (defaultBranch ? " " + defaultBranch : "") + " on GitHub";
  if (!file) return { href: ref ? root + "/tree/" + encodePath(ref) : root, title };

  // Deleted files and the old side of a rename live at the merge base.
  // For a local-only rename the remote still has the previous path.
  const previous = old || !branch || missing?.[file.path] === true;
  const path = (previous && file.oldPath) || file.path;
  if (previous && file.status === "new") {
    return { title: "This new file is only available locally. Push it to open it on GitHub." };
  }
  const anchor = lines("L", line, end);
  const plain = anchor && /\.(md|markdown|mdx)$/i.test(path) ? "?plain=1" : "";
  const revision = old ? mergeBase : ref || "HEAD";
  const warning = file.uncommitted || file.unpushed ? ". Local changes may differ." : "";
  return {
    href: root + "/blob/" + encodePath(revision) + "/" + encodePath(path) + plain + (anchor ? "#" + anchor : ""),
    title: old ? "Open the original file at the merge base on GitHub" : title + warning,
  };
}
