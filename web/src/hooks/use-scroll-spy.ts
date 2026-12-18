import { useLayoutEffect, useRef, useState, type RefObject } from "react";

// Section tops stay in normal flow even when their headers are pinned.
// Remember an offset within the file so a refresh that inserts files above
// it doesn't send the reviewer to an unrelated change.
export function useScrollSpy<T extends HTMLElement>(
  scrollRef: RefObject<T | null>,
  pathListKey: string,
  active = true,
) {
  const [path, setPath] = useState<string | null>(null);
  const position = useRef<{ path: string; offset: number } | undefined>(undefined);
  useLayoutEffect(() => {
    const root = scrollRef.current;
    if (!active || !root) return;
    const sections = Array.from(root.querySelectorAll<HTMLElement>("[data-diff-anchor]"));
    const previous = position.current;
    const anchor = previous && sections.find((el) => el.dataset.diffAnchor === previous.path);
    root.scrollTop = anchor
      ? anchor.offsetTop +
        Math.min(
          previous.offset,
          Math.max(0, anchor.offsetHeight - (anchor.firstElementChild?.clientHeight ?? 1)),
        )
      : 0;
    function observe() {
      if (!root || root.clientHeight === 0) return;
      let lo = 0,
        hi = sections.length;
      while (lo < hi) {
        const mid = (lo + hi) >> 1;
        if (sections[mid].offsetTop <= root.scrollTop + 1) lo = mid + 1;
        else hi = mid;
      }
      const top = sections[Math.max(0, lo - 1)];
      if (!top) return;
      const path = top.dataset.diffAnchor!;
      position.current = { path, offset: Math.max(0, root.scrollTop - top.offsetTop) };
      setPath(path);
    }
    const frame = requestAnimationFrame(observe);
    root.addEventListener("scroll", observe, { passive: true });
    return () => {
      cancelAnimationFrame(frame);
      root.removeEventListener("scroll", observe);
    };
  }, [scrollRef, pathListKey, active]);
  return path;
}
