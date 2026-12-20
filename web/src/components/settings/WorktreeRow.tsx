import { useState } from "react";
import { Check, Copy, TriangleAlert } from "lucide-react";
import {
  useClearPointer,
  type WorktreeRow as WorktreeRowData,
} from "@/api/worktreeCleanup";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { ForceRemoveDialog } from "@/components/settings/ForceRemoveDialog";

interface WorktreeRowProps {
  row: WorktreeRowData;
}

/** Copy of the PR-state suffix — a quiet ` · merged`/` · closed`/` · open`
 *  appended after `PR #<n>`, and only when pr_state is known (never a broken
 *  chip when gh is off — Research Open Q1). */
function prSuffix(state: WorktreeRowData["pr_state"]): string {
  return state ? ` · ${state}` : "";
}

// Git may report a relative path, or the backend may only know the worktree
// root. Only build a command for a specific directory inside the worktree.
function removalHint(root: string, blocked: string | null) {
  if (!root.startsWith("/") || !blocked?.startsWith(root + "/")) return null;
  if (blocked.split("/").slice(1).some(part => !part || part === "." || part === "..")) return null;
  if (/[\p{Cc}\p{Cf}]/u.test(blocked)) return null;
  return `sudo rm -rf -- '${blocked.replaceAll("'", "'\\''")}'`;
}

/**
 * One worktree row in the cleanup panel (WTREE-01). Layout:
 * `[classification] [path (flex-1, truncate)] [flag chips] [association] [action]`.
 *
 * Classification badge is muted for Referenced/Orphan/Stale and red only for
 * Blocked (UI-SPEC § Color). Flag chips for cleanup blockers render only when
 * their count > 0 — a pristine row is quiet. The Remove action opens the
 * force-remove confirm; a `blocked` remove degrades to the inline D-01 banner
 * with a COPYABLE `sudo rm -rf <path>` hint — the app never runs the command
 * (D-01, Security V5). A stale-pointer row offers Clear pointer instead.
 */
export function WorktreeRow({ row }: WorktreeRowProps) {
  const clearPointer = useClearPointer();

  // A failed attempt can add a warning before the refreshed inventory arrives.
  const [failure, setFailure] = useState<{ row: WorktreeRowData; path: string | null }>();
  const blocked = row.blocked || failure?.row === row;
  const blockedPath = failure?.row === row ? failure.path : row.blocked_path;
  const [removeOpen, setRemoveOpen] = useState(false);
  const [clearOpen, setClearOpen] = useState(false);
  const [copyState, setCopyState] = useState<"idle" | "copied" | "failed">("idle");

  const isStale = row.classification === "stale";

  const classificationBadge = blocked ? (
    <Badge variant="destructive">{`Blocked`}</Badge>
  ) : row.classification === "referenced" ? (
    <Badge variant="secondary">{row.pr_state ? "PR review" : "Done"}</Badge>
  ) : row.classification === "orphan" ? (
    <Badge variant="outline" className="text-muted-foreground">
      {`Orphan`}
    </Badge>
  ) : (
    <Badge variant="outline">{`Stale pointer`}</Badge>
  );

  const command = removalHint(row.path, blockedPath);

  async function copyHint() {
    // D-01 / T-23-12: pure text to the clipboard — the app NEVER spawns, evals,
    // or shells the command.
    if (!command) return;
    try {
      await navigator.clipboard.writeText(command);
      setCopyState("copied");
      window.setTimeout(() => setCopyState("idle"), 1500);
    } catch {
      setCopyState("failed");
    }
  }

  return (
    <div
      className={
        blocked
          ? "border-l-2 border-destructive/40 pl-2"
          : undefined
      }
    >
      <div className="flex min-h-[40px] flex-wrap items-center gap-2 px-1 py-2 hover:bg-muted/50">
        {classificationBadge}

        <span
          className="min-w-0 basis-full break-all font-mono text-xs md:flex-1 md:basis-52"
          title={row.path}
        >
          {row.path}
        </span>

        {/* Flag chips — only when the count is present and > 0 (quiet by default). */}
        {row.dirty > 0 && (
          <Badge variant="outline">
            <TriangleAlert className="text-amber-400" />
            {`Dirty`}
          </Badge>
        )}
        {row.sessions > 0 && (
          <Badge variant="outline">
            {row.sessions} {row.sessions === 1 ? "session" : "sessions"} running
          </Badge>
        )}
        {row.sessions_unavailable && (
          <Badge variant="outline">Can’t verify terminal sessions</Badge>
        )}
        {row.locked && <Badge variant="outline">Locked</Badge>}
        {row.detached && <Badge variant="outline">Detached HEAD</Badge>}
        {!isStale && !row.detached && (row.unpushed === null ? (
          <Badge variant="outline">History unavailable</Badge>
        ) : (
          row.unpushed > 0 && <Badge variant="outline">Unpushed</Badge>
        ))}

        {/* Association: Task/PR text for referenced rows; nothing for orphans. */}
        {row.association && (
          <span className="max-w-full break-words text-sm text-muted-foreground [overflow-wrap:anywhere]">
            {row.association}
            {row.pr_state !== null && prSuffix(row.pr_state)}
          </span>
        )}

        {/* Row action: Remove (referenced/orphan) / Clear pointer (stale). A
            blocked row has no active Remove — the banner below is the action. */}
        {!blocked && !row.sessions_unavailable &&
          (isStale ? (
            <Button
              variant="outline"
              size="sm"
              onClick={() => setClearOpen(true)}
            >
              {`Clear pointer`}
            </Button>
          ) : (
            <Button
              variant="destructive"
              size="sm"
              onClick={() => setRemoveOpen(true)}
            >
              {`Remove`}
            </Button>
          ))}
      </div>

      {/* D-01 blocked-row banner: informational, never a red error. */}
      {blocked && (
        <div className="mb-1 flex items-start gap-2 rounded-md border-l-2 border-destructive/40 bg-destructive/5 p-3">
          <TriangleAlert className="mt-0.5 size-4 shrink-0 text-destructive" />
          <div className="min-w-0 space-y-2">
            <p className="text-sm">
              Kamacu needs permission to remove files here. Check the directory’s
              ownership and permissions, then refresh the list.
            </p>
            <code className="block select-all whitespace-pre-wrap break-all font-mono text-xs">
              {blockedPath ?? row.path}
            </code>
            {command && (
              <details className="space-y-2 text-sm">
                <summary className="cursor-pointer">Show manual deletion command</summary>
                <p>Review the full path first. This command permanently deletes the directory and its contents.</p>
                <div className="flex items-center gap-2">
                  <code className="min-w-0 flex-1 select-all whitespace-pre-wrap break-all font-mono text-xs">
                    {command}
                  </code>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    data-local-only=""
                    aria-label={copyState === "copied" ? "Command copied" : "Copy command"}
                    onClick={() => void copyHint()}
                  >
                    {copyState === "copied" ? <Check className="size-4" /> : <Copy className="size-4" />}
                  </Button>
                </div>
                {copyState === "failed" && <p role="status">Select the command above and copy it manually.</p>}
              </details>
            )}
          </div>
        </div>
      )}

      {/* Force-remove confirm (referenced/orphan). */}
      {!isStale && (
        <ForceRemoveDialog
          open={removeOpen}
          onOpenChange={setRemoveOpen}
          row={row}
          onBlocked={(path) => setFailure({ row, path })}
        />
      )}

      {/* Clear-stale-pointer confirm (D-07) — non-destructive, deletes no files. */}
      {isStale && (
        <AlertDialog open={clearOpen} onOpenChange={setClearOpen}>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>{`Clear stale pointer?`}</AlertDialogTitle>
              <AlertDialogDescription>
                Git no longer lists this checkout. Clearing the link keeps the
                task, its branch and any remaining files.
              </AlertDialogDescription>
            </AlertDialogHeader>
            {clearPointer.isError && (
              <p className="text-xs text-destructive">
                {`Couldn't clear the pointer: ${clearPointer.error.message}`}
              </p>
            )}
            <AlertDialogFooter>
              <AlertDialogCancel>{`Cancel`}</AlertDialogCancel>
              <AlertDialogAction
                disabled={clearPointer.isPending}
                onClick={(e) => {
                  e.preventDefault();
                  if (clearPointer.isPending) return;
                  clearPointer.mutate(
                    { task_id: row.task_id },
                    { onSuccess: () => setClearOpen(false) },
                  );
                }}
              >
                {clearPointer.isPending ? `Clearing…` : `Clear pointer`}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      )}
    </div>
  );
}
