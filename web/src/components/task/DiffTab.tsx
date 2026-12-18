import { lazy, Suspense } from "react";
import { useTaskDiff } from "@/api/diffs";
import type { TermSession } from "@/api/sessions";
import { Delayed } from "@/components/Delayed";
import { Button } from "@/components/ui/button";

const DiffReview = lazy(() => import("./diff/DiffReview"));

/** Fetch on activation. Keep the task's review state alive across tab changes
 * without polling or loading syntax grammars for tasks that never open Diff. */
export function DiffTab({
  taskId,
  active = true,
  session,
}: {
  taskId: number;
  active?: boolean;
  session?: TermSession;
}) {
  const { data, error, isFetching, refetch } = useTaskDiff(taskId, active);
  const loading = (
    <Delayed>
      <p className="p-5 text-center text-sm text-muted-foreground">Loading diff…</p>
    </Delayed>
  );
  if (!data) {
    if (!active) return null;
    if (!error) return loading;
    return (
      <div className="flex h-full flex-col items-center justify-center gap-2 p-4 text-center">
        <p>Couldn’t load the diff.</p>
        <p className="text-xs text-muted-foreground">{error.message}</p>
        <Button variant="outline" size="sm" onClick={() => refetch()}>
          Reload diff
        </Button>
      </div>
    );
  }
  return (
    <Suspense fallback={loading}>
      <DiffReview
        taskId={taskId}
        active={active}
        session={session}
        diff={data}
        error={error?.message}
        refreshing={isFetching}
        refresh={() => {
          void refetch({ cancelRefetch: false });
        }}
      />
    </Suspense>
  );
}
