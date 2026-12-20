import { useState } from "react";
import { Link } from "react-router";
import { useQueryClient } from "@tanstack/react-query";
import { FileDiff, Shield, Square, Trash2 } from "lucide-react";
import { diffLines } from "diff";
import { vmAction, type FileReview, type TaskVM, type VMChange } from "@/api/isolation";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";

// Make trailing newline and CRLF-only changes visible before approval.
// Prefix blank lines too, and never merge the last old and new lines.
function displayChunk(value: string, prefix: string) {
  const newline = value.endsWith("\n");
  const text = newline ? value.slice(0, -1) : value;
  return prefix + text.replaceAll("\r", "␍").replaceAll("\n", "\n" + prefix) +
    (newline ? "\n" : "\n  ⟪No newline at end of file⟫\n");
}

function ReviewText({ review }: { review: FileReview }) {
  const before = review.before ?? "";
  const after = review.after ?? "";
  const lines = diffLines(before, after, { timeout: 100, maxEditLength: 3000 });
  return (
    <div className="min-w-0 space-y-2">
      <h3 className="font-mono text-xs font-medium wrap-anywhere">{review.path}</h3>
      <p className="text-xs text-muted-foreground">
        {review.before === null ? "Create" : review.after === null ? "Delete" : "Replace"} on the host
        {review.beforeExecutable !== review.afterExecutable && (review.afterExecutable ? " · Add executable permission" : " · Remove executable permission")}
      </p>
      <pre className="max-h-72 overflow-auto rounded-md border bg-muted/40 py-2 font-mono text-xs">
        {lines ? lines.map((chunk, index) => (
          <span key={index} className={chunk.added ? "bg-emerald-500/15 text-emerald-800 dark:text-emerald-300" : chunk.removed ? "bg-destructive/15 text-destructive" : ""}>
            {displayChunk(chunk.value, chunk.added ? "+ " : chunk.removed ? "− " : "  ")}
          </span>
        )) : `Host\n${before}\n\nVM\n${after}`}
      </pre>
      <p className="text-xs leading-relaxed text-muted-foreground">Review the complete file, including executable code. This updates one worktree file. It does not commit or push.</p>
    </div>
  );
}

function VMControls({ task, vm, active, close }: { task: number; vm: TaskVM; active: boolean; close: () => void }) {
  const client = useQueryClient();
  const [changes, setChanges] = useState<VMChange[]>();
  const [review, setReview] = useState<FileReview>();
  const [busy, setBusy] = useState(false);
  const [discard, setDiscard] = useState(false);
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");

  async function perform(action: "open" | "changes" | "review" | "apply" | "stop" | "discard", path?: string) {
    if (!vm.id || busy) return;
    setBusy(true);
    setError("");
    setMessage("");
    setReview(undefined);
    try {
      if (action === "review") {
        setReview(await vmAction<FileReview>(task, vm.id, "review", path));
      } else if (action === "changes" || action === "open") {
        setChanges(await vmAction<VMChange[]>(task, vm.id, action));
      } else if (action === "apply" && review) {
        await vmAction(task, vm.id, "apply", review.path, review.approval);
        setMessage(`Applied ${review.path} to the worktree.`);
        setChanges(old => old?.filter(c => c.path !== review.path));
        void client.invalidateQueries({ queryKey: ["diff", task] });
      } else if (action === "stop" || action === "discard") {
        await vmAction(task, vm.id, action);
        close();
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "The VM action failed.");
    } finally {
      setBusy(false);
      void client.invalidateQueries({ queryKey: ["task-vm", task] });
    }
  }

  return (
    <div className="grid min-w-0 gap-4">
      <div className="grid grid-cols-2 gap-3 rounded-lg border p-3 text-xs">
        <div><p className="text-muted-foreground">Runtime</p><p className="mt-1 font-medium">{vm.reviewOnly ? "Offline review" : vm.running ? "Running" : vm.needsStop ? "Stop required" : vm.ready ? "Disk saved" : vm.id ? "Incomplete" : "Ready to configure"}</p></div>
        <div><p className="text-muted-foreground">Source snapshot</p><p className="mt-1 font-medium">{vm.ready ? `${vm.files} ${vm.files === 1 ? "file" : "files"} · ${vm.hidden} excluded` : "On first launch"}</p></div>
        <div><p className="text-muted-foreground">Project default</p><p className="mt-1 font-medium">{vm.access.onlySelected ? "Listed paths only" : vm.access.readOnly ? "Read-only" : "Review edits"}</p></div>
        <div><p className="text-muted-foreground">Connections</p><p className="mt-1 font-medium">{vm.reviewOnly ? "Off" : [vm.access.model && "Model API", vm.access.github && "GitHub", vm.access.aws && "AWS", vm.access.packages && "Packages"].filter(Boolean).join(" · ") || "Off"}</p></div>
      </div>
      {(vm.access.go || vm.access.node || vm.access.python) &&
        <p className="text-sm">Development tools · {[vm.access.go && "Go", vm.access.node && "Node.js", vm.access.python && "Python"].filter(Boolean).join(" · ")}</p>}
      {vm.model && <p className="text-sm">Model · <span className="font-mono">{vm.model}</span> · API billing may apply</p>}
      {vm.connectionError && <p role="alert" className="text-sm text-destructive">{vm.connectionError}</p>}
      {vm.expires && <p className="text-xs text-muted-foreground">Connections expire {new Date(vm.expires).toLocaleString()}. To renew, close all tabs, stop the VM and reopen it. File review remains available after expiry.</p>}
      {vm.changed || !vm.enabled ? (
        <p className="rounded-md border border-amber-600/50 p-3 text-sm">This disk belongs to an earlier configuration. Restore that configuration to review it or discard the old disk. Host and VM terminals cannot run together in this task.</p>
      ) : (
        <p className="text-sm leading-relaxed text-muted-foreground">
          {vm.reviewOnly ? "Review this disk without host connections. Stop the VM before launching the agent or a Bash tab." :
            vm.running ? "The agent and all Bash tabs share this private checkout. The Host diff tab shows the host worktree after you apply changes." : "Start an agent or open a Bash tab to use the VM. Closing the last tab saves the disk after a short idle period."}
        </p>
      )}
      <Link to="/settings?section=isolation" className="w-fit text-sm font-medium underline underline-offset-4">Isolation settings</Link>
      {vm.id && vm.ready && vm.enabled && !vm.changed && !vm.needsStop && !active && (
        <Button className="w-fit" disabled={busy} variant="outline" size="sm" onClick={() => void perform("open")}><FileDiff />Review saved changes offline</Button>
      )}
      {vm.running && vm.enabled && !vm.changed && (
        <div className="grid min-w-0 gap-3 border-t pt-4">
          <Button className="w-fit" disabled={busy} variant="outline" size="sm" onClick={() => void perform("changes")}><FileDiff />{changes ? "Refresh changes" : "Review VM changes"}</Button>
          {changes?.length === 0 && <p className="text-sm text-muted-foreground">No pending file changes.</p>}
          {changes && changes.length > 0 && !review && (
            <div className="max-h-64 divide-y overflow-auto rounded-md border">
              {changes.map(c => (
                <button key={c.path} disabled={!c.allowed || busy} className="flex w-full items-center gap-3 p-2 text-left text-xs hover:bg-accent disabled:opacity-60"
                  onClick={() => void perform("review", c.path)}>
                  <span className="flex-1 font-mono wrap-anywhere">{c.path}</span><span>{c.allowed ? c.kind : "Read-only"}</span>
                </button>
              ))}
            </div>
          )}
          {review && <>
            <ReviewText review={review} />
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant={review.after === null ? "destructive" : "default"} disabled={busy} onClick={() => void perform("apply")}>{review.after === null ? "Delete this file" : "Apply this file"}</Button>
              <Button variant="outline" size="sm" onClick={() => setReview(undefined)}>Back to changes</Button>
            </div>
          </>}
        </div>
      )}
      {(busy || message) && <p className="text-sm wrap-anywhere" role="status">{busy ? "Working…" : message}</p>}
      {error && <p role="alert" className="text-sm wrap-anywhere text-destructive">{error}</p>}
      {vm.id && <div className="border-t pt-4">
        {active ? <p className="text-xs text-muted-foreground">Close all running task terminals before stopping the VM or discarding its disk.</p>
        : discard ? (
          <div className="space-y-3">
            <p className="text-sm font-medium">Permanently remove this private disk, including all unapplied edits and conversations?</p>
            <div className="flex gap-2">
              <Button variant="destructive" size="sm" disabled={busy} onClick={() => void perform("discard")}>Discard permanently</Button>
              <Button variant="outline" size="sm" onClick={() => setDiscard(false)}>Cancel</Button>
            </div>
          </div>
        ) : (
          <div className="flex flex-wrap gap-2">
            {vm.needsStop && <Button variant="outline" size="sm" disabled={busy} onClick={() => void perform("stop")}><Square />Stop and retain disk</Button>}
            <Button variant="ghost" size="sm" className="text-destructive" disabled={busy} onClick={() => setDiscard(true)}><Trash2 />Discard disk…</Button>
          </div>
        )}
      </div>}
    </div>
  );
}

export function TaskIsolation({ task, vm, active }: { task: number; vm: TaskVM; active: boolean }) {
  const [open, setOpen] = useState(false);
  if (!vm.enabled && !vm.id) return null;
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button data-local-only size="sm" variant="outline" className="h-7 gap-1 px-2 text-xs">
          <Shield className="size-3.5" />{vm.reviewOnly ? "VM review" : vm.running ? "VM running" : vm.enabled ? "SmolVM" : "Saved VM"}
        </Button>
      </DialogTrigger>
      <DialogContent data-local-only className="max-h-[90dvh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>Task VM</DialogTitle>
          <DialogDescription>Private Linux workspace · {vm.engine} · pilot</DialogDescription>
        </DialogHeader>
        {open && <VMControls key={vm.id ?? task} task={task} vm={vm} active={active} close={() => setOpen(false)} />}
      </DialogContent>
    </Dialog>
  );
}
