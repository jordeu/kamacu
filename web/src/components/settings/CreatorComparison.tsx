import { useMemo, useState } from "react";
import { diffLines } from "diff";
import { useCreatorComparison } from "@/api/taskContext";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";

export function CreatorComparison({ sourceId }: { sourceId: string }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="space-y-2 rounded-lg border border-amber-600/40 bg-amber-500/5 p-3 text-xs leading-relaxed">
      <p>
        This scope uses a customized <code>new-task</code> skill. Before enabling dynamic selection, check
        that it requests <code>view="dynamic"</code> and sends <code>dynamic_context</code> with{" "}
        <code>context_revision</code>. Kamacu preserves your edits.
      </p>
      <Button variant="outline" size="sm" onClick={() => setOpen(true)}>
        Compare instructions
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="min-w-0 sm:max-w-3xl">
          <DialogHeader>
            <DialogTitle>Compare new-task instructions</DialogTitle>
            <DialogDescription>
              Review the differences before manually merging changes into the installed skill. This preview
              leaves both copies untouched.
            </DialogDescription>
          </DialogHeader>
          {open && <Changes sourceId={sourceId} />}
        </DialogContent>
      </Dialog>
    </div>
  );
}

function Changes({ sourceId }: { sourceId: string }) {
  const query = useCreatorComparison(sourceId);
  const changes = useMemo(
    () => query.data && diffLines(query.data.current, query.data.original, { timeout: 250 }),
    [query.data],
  );
  if (query.isError)
    return (
      <p role="alert">
        {query.error.message}{" "}
        <button className="underline" onClick={() => void query.refetch()}>
          Retry
        </button>
      </p>
    );
  if (query.isPending) return <p role="status">Comparing instructions…</p>;
  if (!changes) return <p role="alert">Too many changes for an inline comparison.</p>;
  return (
    <div className="min-w-0">
      <div className="mb-2 flex gap-4 text-xs">
        <span className="text-red-400">− Installed</span>
        <span className="text-emerald-400">+ Bundled</span>
      </div>
      <pre className="max-h-[55vh] overflow-y-auto whitespace-pre-wrap rounded border p-2 text-xs leading-5 [overflow-wrap:anywhere]">
        {changes.map((part, index) => (
          <span
            key={index}
            className={
              part.added
                ? "bg-emerald-500/10 text-emerald-400"
                : part.removed
                  ? "bg-red-500/10 text-red-400"
                  : ""
            }
          >
            {part.value.replace(/^(?=.)/gm, part.added ? "+ " : part.removed ? "- " : "  ")}
          </span>
        ))}
      </pre>
    </div>
  );
}
