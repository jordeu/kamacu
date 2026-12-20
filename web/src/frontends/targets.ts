import { useLayoutEffect, type RefObject } from "react";

// One routed page, potentially several mounted panes. Use the same state
// setters as the UI so remote navigation respects disabled tabs, preserves
// terminal attachments and runs normal fullscreen cleanup.
interface Tabs {
  value: string | null;
  available: string[];
  select: (id: string) => void;
}

interface Pane {
  element: HTMLElement;
  fullscreen: boolean;
  expand: (expanded: boolean) => void;
  scroll?: (direction: ScrollDirection) => boolean;
}

export type ScrollDirection = "up" | "down" | "top" | "bottom";

let tabs: Tabs | undefined;
const panes = new Set<Pane>();
export const viewChanged = "kamacu-frontend-view";

function changed() {
  window.dispatchEvent(new Event(viewChanged));
}

export function useFrontendTabs(value: Tabs["value"], available: string[], select: Tabs["select"]) {
  useLayoutEffect(() => {
    tabs = { value, available, select };
    return () => { tabs = undefined; };
  }, [value, available, select]);
  useLayoutEffect(() => {
    changed();
    return changed;
  }, [value]);
}

export function currentTabs() {
  return tabs;
}

export function useFrontendPane(
  ref: RefObject<HTMLElement | null>, active: boolean, fullscreen: boolean, expand: Pane["expand"], scroll?: Pane["scroll"],
) {
  // A loading/error branch can replace the DOM node without changing the tab.
  useLayoutEffect(() => {
    if (!active || !ref.current) return;
    const pane = { element: ref.current, fullscreen, expand, scroll };
    panes.add(pane);
    changed();
    return () => {
      panes.delete(pane);
      changed();
    };
  });
}

export function currentPane(assistant: boolean) {
  for (const pane of panes) {
    const element = pane.element;
    if (Boolean(element.closest("[data-kamacu-assistant]")) === assistant &&
      !element.closest("[hidden],[inert]") && element.getClientRects().length > 0) return pane;
  }
}

// Catch up can cover an existing Inbox page. Preserve that page's selection
// while reporting the current message in the pass.
const inboxes = new Map<boolean, { section: string; messageId?: string }>();

export function useFrontendInbox(section: string, messageId?: string) {
  useLayoutEffect(() => {
    const overlay = section === "catch_up";
    inboxes.set(overlay, { section, messageId });
    changed();
    return () => {
      inboxes.delete(overlay);
      changed();
    };
  }, [messageId, section]);
}

export function currentInbox(catchUp: boolean) {
  return inboxes.get(catchUp);
}
