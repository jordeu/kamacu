import { useEffect, useMemo, useState } from "react";
import {
  DndContext,
  DragOverlay,
  KeyboardSensor,
  MouseSensor,
  TouchSensor,
  closestCorners,
  pointerWithin,
  useSensor,
  useSensors,
  type CollisionDetection,
  type DragEndEvent,
  type DragOverEvent,
  type DragStartEvent,
} from "@dnd-kit/core";
import { arrayMove, sortableKeyboardCoordinates } from "@dnd-kit/sortable";
import { useMoveTask } from "@/api/mutations";
import { STATUSES, type Status, type Task } from "@/api/types";
import { CleanupWorktreeDialog } from "@/components/task/CleanupWorktreeDialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { orderColumnTasks, sameTaskSection } from "./taskOrder";
import { Column } from "./Column";
import { ReviewColumn } from "./ReviewColumn";
import { TaskCardOverlay } from "./TaskCard";

/**
 * Pointer-first collision detection — fixes cross-column drag overshoot where a
 * card dropped on the adjacent column jumped to the next-next column.
 *
 * `closestCorners` compares the dragged card's RECTANGLE corners to every
 * droppable. A card is a full column-width box, so dragged sideways its leading
 * corners reach into the FAR column and corner-distance minimization selects
 * that column instead of the one under the cursor — compounded by
 * handleDragOver's live reflow (moving the card into the hovered column grows it
 * and shifts every rect, oscillating the corner-closest target). `pointerWithin`
 * instead picks the droppable the cursor is literally inside; a column's
 * horizontal position is stable across the vertical reflow, so the target no
 * longer jumps. Among the pointer hits we prefer a card (numeric id) over its
 * enclosing column (`column:<status>` id) so the within-column insert index
 * stays precise. When the pointer is over the gaps between columns — or absent
 * entirely, as in keyboard dragging — fall back to closestCorners so gap-hover
 * and keyboard moves keep working.
 */
const boardCollisionDetection: CollisionDetection = (args) => {
  const pointerHits = pointerWithin(args);
  if (pointerHits.length === 0) return closestCorners(args);
  const cardHit = pointerHits.find((c) => typeof c.id === "number");
  return cardHit ? [cardHit] : pointerHits;
};

function groupTasks(tasks: Task[], doneSince: number): Record<Status, Task[]> {
  const columns: Record<Status, Task[]> = {
    todo: [],
    in_progress: [],
    in_review: [],
    done: [],
  };
  // Filter before sorting so drag positions and counts match the visible cards.
  const visible = tasks.filter(
    (task) => task.status !== "done" || Date.parse(task.done_at ?? task.updated_at) >= doneSince,
  );
  for (const task of visible.sort((a, b) => a.position - b.position)) {
    columns[task.status].push(task);
  }
  columns.todo = orderColumnTasks("todo", columns.todo);
  return columns;
}

interface BoardProps {
  /** useTasks(projectId) query data, passed down from BoardPage — the single derivation source for columns. */
  tasks: Task[];
  projectId: number;
}

export function Board({ tasks, projectId }: BoardProps) {
  const moveTask = useMoveTask(projectId);

  const sensors = useSensors(
    // CRITICAL: 5px activation distance lets plain clicks navigate to the task
    // route while press-and-move starts a drag (Pitfall 4).
    useSensor(MouseSensor, { activationConstraint: { distance: 5 } }),
    // A swipe scrolls; hold a card briefly to start a touch drag.
    useSensor(TouchSensor, { activationConstraint: { delay: 250, tolerance: 8 } }),
    useSensor(KeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
    }),
  );

  const [activeTask, setActiveTask] = useState<Task | null>(null);
  // D-31: a task that just landed in Done with a live worktree gets the
  // cleanup offer — set from the move's onSuccess, AFTER the move persists.
  const [cleanupTask, setCleanupTask] = useState<Task | null>(null);
  // Drag-origin slot, recorded at drag start for same-position no-op detection.
  const [origin, setOrigin] = useState<{
    status: Status;
    index: number;
  } | null>(null);

  // Keep the full project list available to search when it replaces the board.
  const storageKey = `kamacu:done-days:${projectId}`;
  const [doneDays, setDoneDays] = useState(() => {
    const saved = localStorage.getItem(storageKey);
    return saved === "1" || saved === "30" ? saved : "7";
  });
  // Age cards out even when polling returns unchanged tasks.
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 60_000);
    return () => window.clearInterval(timer);
  }, []);
  const doneSince = now - Number(doneDays) * 86_400_000;
  const board = useMemo(() => groupTasks(tasks, doneSince), [tasks, doneSince]);

  // Capture a preview only while dragging or saving a move. Otherwise use
  // query data directly so refreshes and failed moves never paint stale cards.
  const [preview, setColumns] = useState(board);
  const columns = activeTask || moveTask.isPending ? preview : board;

  function findColumnOf(taskId: number): Status | null {
    for (const status of STATUSES) {
      if (columns[status].some((t) => t.id === taskId)) return status;
    }
    return null;
  }

  /** Resolve an `over` id to a target column: `column:*` ids directly, task ids via their current local column. */
  function resolveTargetColumn(overId: string | number): Status | null {
    if (typeof overId === "string" && overId.startsWith("column:")) {
      return overId.slice("column:".length) as Status;
    }
    return findColumnOf(Number(overId));
  }

  function handleDragStart({ active }: DragStartEvent) {
    const activeId = Number(active.id);
    const status = findColumnOf(activeId);
    if (status === null) return;
    const index = columns[status].findIndex((t) => t.id === activeId);
    setColumns(columns);
    setActiveTask(columns[status][index] ?? null);
    setOrigin({ status, index });
  }

  // LOCAL state only — no network. Gives live cross-column preview.
  function handleDragOver({ active, over }: DragOverEvent) {
    if (!over) return;
    const activeId = Number(active.id);
    const from = findColumnOf(activeId);
    const to = resolveTargetColumn(over.id);
    if (from === null || to === null || from === to) return;

    setColumns((prev) => {
      const fromTasks = [...prev[from]];
      const index = fromTasks.findIndex((t) => t.id === activeId);
      if (index === -1) return prev;
      const [moved] = fromTasks.splice(index, 1);

      const toTasks = [...prev[to]];
      // Insert at the hovered card's index, or at the end for bare-column hover.
      let insertAt = toTasks.length;
      if (!(typeof over.id === "string" && over.id.startsWith("column:"))) {
        const overIndex = toTasks.findIndex((t) => t.id === Number(over.id));
        if (overIndex !== -1 && sameTaskSection(to, moved, toTasks[overIndex])) {
          insertAt = overIndex;
        }
      }
      toTasks.splice(insertAt, 0, {
        ...moved,
        status: to,
        // A preview outside TODO cancels snooze only if the drop is committed.
        snoozed_until: to === "todo" ? activeTask?.snoozed_until : null,
        snoozed_from: to === "todo" ? activeTask?.snoozed_from : null,
      });

      return { ...prev, [from]: fromTasks, [to]: orderColumnTasks(to, toTasks) };
    });
  }

  function handleDragEnd({ active, over }: DragEndEvent) {
    const activeId = Number(active.id);

    const finish = () => {
      // Clearing activeTask unfreezes derivation.
      setActiveTask(null);
      setOrigin(null);
    };

    // Dropped outside any droppable — derivation snaps local state back to
    // query truth.
    if (!over) {
      finish();
      return;
    }

    const status = findColumnOf(activeId);
    if (status === null) {
      finish();
      return;
    }

    // Final within-column index: cross-column placement already happened in
    // handleDragOver; same-column reorders resolve here via arrayMove.
    const columnTasks = columns[status];
    const oldIndex = columnTasks.findIndex((t) => t.id === activeId);
    let newIndex = oldIndex;
    if (!(typeof over.id === "string" && over.id.startsWith("column:"))) {
      const overIndex = columnTasks.findIndex((t) => t.id === Number(over.id));
      if (
        overIndex !== -1 &&
        sameTaskSection(status, columnTasks[oldIndex], columnTasks[overIndex])
      ) {
        newIndex = overIndex;
      }
    }
    const finalTasks = orderColumnTasks(
      status,
      arrayMove(columnTasks, oldIndex, newIndex),
    );
    const finalIndex = finalTasks.findIndex((t) => t.id === activeId);
    setColumns((prev) => ({ ...prev, [status]: finalTasks }));

    // Same-position no-op (same column AND same index as drag origin) — skip
    // the mutation entirely.
    if (origin !== null && origin.status === status && origin.index === finalIndex) {
      finish();
      return;
    }

    // afterId = card directly ABOVE the final index; null at the top. Never
    // the moving task itself (it sits at finalIndex, not finalIndex - 1).
    const previous = finalTasks[finalIndex - 1];
    const afterId =
      previous && sameTaskSection(status, finalTasks[finalIndex], previous)
        ? previous.id
        : null;
    moveTask.mutate(
      { id: activeId, status, afterId },
      {
        // Call-site callback (the shared hook stays untouched): the cleanup
        // offer fires AFTER the move persists — the server response Task
        // carries the worktree fields, so no stale-cache predicate. It never
        // blocks or rolls back the move; declining keeps the worktree and
        // re-entering Done prompts again (no suppression state).
        onSuccess: (t) => {
          if (status === "done" && t.worktree_path && !t.adopted) setCleanupTask(t);
        },
      },
    );
    finish();
  }

  return (
    <DndContext
      sensors={sensors}
      collisionDetection={boardCollisionDetection}
      onDragStart={handleDragStart}
      onDragOver={handleDragOver}
      onDragEnd={handleDragEnd}
      onDragCancel={() => {
        setActiveTask(null);
        setOrigin(null);
      }}
    >
      {moveTask.isError && (
        <p role="alert" className="px-6 pb-2 text-sm text-destructive">
          Could not move task. {moveTask.error.message}
        </p>
      )}
      <div className="-mt-2 flex h-full min-h-0 flex-1 pt-2 snap-x snap-proximity gap-3 overflow-x-auto overscroll-x-contain px-3 pb-3 [scroll-padding-inline:0.75rem] md:snap-none md:gap-4 md:px-6 md:pb-6">
        {STATUSES.map((status) => (
          <Column
            key={status}
            status={status}
            tasks={columns[status]}
            headerAction={status === "done" && (
              <Select
                value={doneDays}
                onValueChange={(days) => {
                  setDoneDays(days);
                  localStorage.setItem(storageKey, days);
                }}
              >
                <SelectTrigger
                  size="sm"
                  aria-label="Filter Done by completion date"
                  className="ml-auto -my-1 px-1.5 text-xs"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="1">Last 24h</SelectItem>
                  <SelectItem value="7">Last week</SelectItem>
                  <SelectItem value="30">Last month</SelectItem>
                </SelectContent>
              </Select>
            )}
          />
        ))}
        {/* Review column — sibling of the status columns, to the RIGHT of Done.
            NOT a dnd droppable (D-13). Self-gates to null when integration is
            off or the project is unlinked, so the OFF board is byte-for-byte
            pre-v1.3 (GHSET-02). Board's props are unchanged — the column reads
            settings/project itself. */}
        <ReviewColumn projectId={projectId} />
      </div>
      <DragOverlay>
        {activeTask ? <TaskCardOverlay task={activeTask} /> : null}
      </DragOverlay>
      {cleanupTask && (
        <CleanupWorktreeDialog
          open
          onOpenChange={(o) => {
            if (!o) setCleanupTask(null);
          }}
          taskId={cleanupTask.id}
          taskTitle={cleanupTask.title}
          projectId={projectId}
          trigger="done"
        />
      )}
    </DndContext>
  );
}
