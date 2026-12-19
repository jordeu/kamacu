import type { PolicyEdit, PolicyPreview } from "@/api/taskContext";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";

export function ContextPolicyReview({
  preview,
  edit,
  save,
  cancel,
  pending,
  error,
  sourceName,
}: {
  preview: PolicyPreview;
  sourceName: (id: string) => string | undefined;
  edit: PolicyEdit;
  save: () => void;
  cancel: () => void;
  pending: boolean;
  error?: string;
}) {
  const name = (id: string) =>
    preview.policy.entries.find((e) => e.id === id)?.display_name ?? sourceName(id);
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !pending) cancel();
      }}
    >
      <DialogContent className="sm:max-w-xl" showCloseButton={!pending}>
        <DialogHeader>
          <DialogTitle>Review changes to {preview.policy.name}</DialogTitle>
          <DialogDescription>
            Existing task selections stay the same. Dynamic recurring tasks use the new Always rules on their
            next run.
          </DialogDescription>
        </DialogHeader>
        <ul className="space-y-1.5 rounded-lg bg-muted/40 p-3 text-sm [overflow-wrap:anywhere]">
          {edit.enabled !== undefined && (
            <li>{edit.enabled ? "Enable dynamic selection" : "Return to legacy selection"}</li>
          )}
          {edit.changes.map((c) => (
            <li key={c.source_id}>
              {name(c.source_id)} · {c.action === "require" ? "Always include" : "Remove local requirement"}
            </li>
          ))}
        </ul>
        <div className="space-y-2">
          <h3 className="font-semibold">
            {preview.affected.length} {preview.affected.length === 1 ? "project" : "projects"} affected ·{" "}
            {preview.unchanged} unchanged
          </h3>
          <p className="text-xs leading-relaxed text-muted-foreground">
            Counts show what a new task receives with no optional choices. Legacy projects keep all defaults
            until enabled.
          </p>
          {!!preview.unchanged_siblings?.length && (
            <details className="text-xs text-muted-foreground">
              <summary className="cursor-pointer">
                Unchanged projects {edit.scope === "project" && "in this workspace"}
              </summary>
              <p className="mt-1 [overflow-wrap:anywhere]">
                {preview.unchanged_siblings.map((p) => p.name).join(", ")}
              </p>
            </details>
          )}
          <ul className="max-h-64 divide-y overflow-y-auto [overflow-wrap:anywhere]">
            {preview.affected.map((item) => (
              <li key={item.project_id} className="space-y-1 py-2">
                <div className="flex flex-wrap justify-between gap-1">
                  <span className="font-medium">{item.name}</span>
                  <span className="text-muted-foreground">
                    {item.before_count} → {item.after_count} included
                  </span>
                </div>
                <p className="text-xs capitalize">
                  {item.before_mode} {item.before_mode !== item.after_mode && `→ ${item.after_mode}`}
                </p>
                {item.newly_automatic.length > 0 && (
                  <p className="text-xs">
                    Now included automatically · {item.newly_automatic.map(name).join(", ")}
                  </p>
                )}
                {item.no_longer_automatic.length > 0 && (
                  <p className="text-xs">Now optional · {item.no_longer_automatic.map(name).join(", ")}</p>
                )}
                {item.after_mode === "legacy" && item.before_mode === "legacy" && (
                  <p className="text-xs text-muted-foreground">
                    Rules staged until dynamic selection is enabled.
                  </p>
                )}
              </li>
            ))}
          </ul>
        </div>
        {error && (
          <p role="alert" className="text-destructive">
            {error}
          </p>
        )}
        <DialogFooter>
          <Button variant="outline" onClick={cancel} disabled={pending}>
            Back to rules
          </Button>
          <Button onClick={save} disabled={pending || !preview.preview_id || !!error}>
            {pending ? "Saving…" : "Save changes"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
