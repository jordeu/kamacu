import { currentPane, type ScrollDirection } from "./targets";

export function isScrollDirection(value: unknown): value is ScrollDirection {
  return value === "up" || value === "down" || value === "top" || value === "bottom";
}

// The sandbox gives every artifact an opaque origin. Send only a direction
// and accept a boolean on a one-use reply port. Never inspect the document.
function scrollArtifact(frame: HTMLIFrameElement, direction: ScrollDirection) {
  const target = frame.contentWindow;
  if (!target) return false;
  return new Promise<boolean>((resolve) => {
    const { port1, port2 } = new MessageChannel();
    function finish(handled: boolean) {
      clearTimeout(timer);
      port1.close();
      resolve(handled);
    }
    const timer = setTimeout(() => finish(false), 1500);
    port1.onmessage = event => finish(event.data === true && frame.isConnected);
    target.postMessage({ kind: "kamacu-artifact-scroll", direction }, "*", [port2]);
  });
}

function scrollable(element: Element) {
  return element.clientHeight > 0 && element.scrollHeight > element.clientHeight &&
    /^(auto|scroll)$/.test(getComputedStyle(element).overflowY) &&
    !element.closest("[hidden],[inert],[aria-hidden=true],textarea,select,[contenteditable=true]");
}

// Prefer the focused column or list. When focus is on the TV toolbar, find
// the main scroll area without falling through to a sidebar or a hidden tab.
export function scrollPage(root: HTMLElement, direction: ScrollDirection) {
  let target = document.activeElement;
  while (target && root.contains(target) && !scrollable(target)) target = target.parentElement;
  if (!target || !root.contains(target)) {
    target = scrollable(root) ? root : Array.from(root.querySelectorAll(
      ".diff-scroll, .overflow-y-auto, .overflow-auto, [data-session-rail]",
    )).find(scrollable) ?? null;
  }
  if (!target) return false;
  const step = Math.max(1, Math.floor(target.clientHeight * 0.8));
  const top = direction === "top" ? 0 : direction === "bottom" ? target.scrollHeight :
    target.scrollTop + (direction === "up" ? -step : step);
  target.scrollTo({ top, behavior: "instant" });
  return true;
}

export async function scrollContent(direction: ScrollDirection) {
  const overlay = document.querySelector<HTMLElement>("[data-kamacu-catch-up]") ??
    document.querySelector<HTMLElement>("[data-sessions-list]:not([inert])");
  if (overlay && !overlay.closest("[inert]")) return scrollPage(overlay, direction);
  const assistant = document.querySelector<HTMLElement>("[data-kamacu-assistant]:not([hidden])");
  const pane = currentPane(!!assistant);
  if (pane?.element.hasAttribute("data-artifact-id")) {
    const frame = pane.element.querySelector<HTMLIFrameElement>('iframe[data-preview="loaded"]');
    return frame ? scrollArtifact(frame, direction) : false;
  }
  if (pane?.scroll) {
    const rail = !pane.fullscreen && !assistant && document.querySelector<HTMLElement>("[data-session-rail]");
    if (rail && rail.contains(document.activeElement)) return scrollPage(rail, direction);
    return pane.scroll(direction) || (!!rail && scrollPage(rail, direction));
  }
  const root = pane?.element ?? assistant ?? document.querySelector("main");
  return root ? scrollPage(root, direction) : false;
}
