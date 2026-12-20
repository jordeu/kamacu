import { useFrontendPane, type ScrollDirection } from "@/frontends/targets";
import { isTV } from "@/tv/platform";
import { useLayoutEffect, useRef, useState } from "react";

// Task tabs can stay mounted while hidden. Release the rest of the app as
// soon as the fullscreen tab becomes inactive or unmounts.
export function useFullscreenPane(active = true, scroll?: (direction: ScrollDirection) => boolean) {
  const paneRef = useRef<HTMLDivElement>(null);
  const [fullscreen, setFullscreen] = useState(false);
  useFrontendPane(paneRef, active, fullscreen, setFullscreen, scroll);
  if (!active && fullscreen) setFullscreen(false);

  useLayoutEffect(() => {
    if (!fullscreen || !paneRef.current) return;
    const detachViewport = followVisualViewport(paneRef.current);
    const restoreBackground = isolateFullscreenPane(paneRef.current);
    if (isTV()) {
      // Start on a safe D-pad target, outside the terminal or preview.
      const pane = paneRef.current;
      const target = pane.hasAttribute("data-artifact-id") ? pane :
        pane.querySelector<HTMLElement>('[aria-label^="Exit full screen"]');
      target?.focus({ preventScroll: true });
    }
    return () => {
      detachViewport();
      restoreBackground();
    };
  }, [fullscreen]);

  return { paneRef, fullscreen, setFullscreen };
}

// Keep navigation and screen readers out of the covered app without moving
// the pane DOM (which would interrupt live terminals and reset review state).
// Newly opened portal menus remain available while the pane is fullscreen.
export function isolateFullscreenPane(element: HTMLElement): () => void {
  const siblings: { element: HTMLElement; inert: boolean }[] = [];
  let branch: HTMLElement | null = element;
  while (branch && branch !== document.body) {
    const parent: HTMLElement | null = branch.parentElement;
    if (!parent) break;
    for (const sibling of parent.children) {
      if (sibling !== branch && sibling instanceof HTMLElement) {
        siblings.push({ element: sibling, inert: sibling.inert });
        sibling.inert = true;
      }
    }
    branch = parent;
  }
  return () => {
    for (const sibling of siblings) sibling.element.inert = sibling.inert;
  };
}

// Android's keyboard can shrink only the visual viewport, leaving 100dvh at
// the layout viewport's height. Follow both its size and pan offsets.
export function followVisualViewport(element: HTMLElement): () => void {
  const viewport = window.visualViewport;
  const update = () => {
    element.style.top = `${viewport?.offsetTop ?? 0}px`;
    element.style.left = `${viewport?.offsetLeft ?? 0}px`;
    element.style.width = `${viewport?.width ?? window.innerWidth}px`;
    element.style.height = `${viewport?.height ?? window.innerHeight}px`;
  };
  update();
  viewport?.addEventListener("resize", update);
  viewport?.addEventListener("scroll", update);
  window.addEventListener("resize", update);
  return () => {
    viewport?.removeEventListener("resize", update);
    viewport?.removeEventListener("scroll", update);
    window.removeEventListener("resize", update);
    for (const property of ["top", "left", "width", "height"]) element.style.removeProperty(property);
  };
}
