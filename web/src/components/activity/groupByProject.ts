interface ProjectGroup<T> {
  projectId: number;
  projectName: string;
  entries: T[];
}

/**
 * Bucket rows by projectId, preserving arrival order within each group.
 * Used by both ActivityList (tasks) and ReviewsList (reviews, post-sort).
 *
 * Null/undefined-safe: a buggy or older server can ship `tasks: null` (Go nil
 * slice -> JSON null); guard the iteration so the page never blanks.
 */
export function groupByProject<
  T extends { projectId: number; projectName: string },
>(rows: T[] | null | undefined): ProjectGroup<T>[] {
  const map = new Map<number, ProjectGroup<T>>();
  for (const r of rows ?? []) {
    let g = map.get(r.projectId);
    if (!g) {
      g = { projectId: r.projectId, projectName: r.projectName, entries: [] };
      map.set(r.projectId, g);
    }
    g.entries.push(r);
  }
  return [...map.values()];
}
