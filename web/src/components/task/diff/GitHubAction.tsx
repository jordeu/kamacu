import type { SyntheticEvent } from "react";
import type { DiffFile, DiffResponse } from "@/api/diffs";
import { Button } from "@/components/ui/button";
import { githubLink } from "@/lib/diff-github";
import type { Side } from "@/lib/diff-lines";

interface Props {
  diff: DiffResponse;
  file?: DiffFile;
  side?: Side;
  start?: number;
  end?: number;
  readingLine?: () => number;
}

export function GitHubAction({ diff, file, side, start, end, readingLine }: Props) {
  const link = githubLink(diff, file, side, start, end);
  if (!link) return null;
  // The sticky file header stays mounted while the source scrolls. Resolve
  // its line on interaction so opening in another tab or copying a link uses
  // the current reading position without layout work on every scroll.
  function updateLine(event: SyntheticEvent<HTMLAnchorElement>) {
    if (!readingLine || !file || file.binary) return;
    const href = githubLink(diff, file, side, readingLine())?.href;
    if (href) event.currentTarget.href = href;
  }
  const action = (
    <a
      href={link.href}
      target="_blank"
      rel="noopener noreferrer"
      title={link.title}
      aria-label={readingLine ? `Open ${file?.path} on GitHub` : "Open on GitHub"}
      aria-description={link.title}
      role={link.href ? undefined : "link"}
      aria-disabled={!link.href || undefined}
      className={readingLine ? "file-action" : !file ? "open-github" : undefined}
      onPointerDown={updateLine}
      onFocus={updateLine}
      onClick={updateLine}
    >
      <i aria-hidden="true" className="github-mark" />
      {!readingLine && <span>Open on GitHub</span>}
    </a>
  );
  return file && !readingLine ? <Button asChild size="sm" variant="ghost">{action}</Button> : action;
}
