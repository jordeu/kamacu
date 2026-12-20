import { scrollContent, scrollPage } from "@/frontends/scroll";

const actions = [
  "a[href]", "button", "summary", "input", "select", "textarea", "[contenteditable=true]",
  "[role=button]", "[role=tab]", "[role=checkbox]", "[role=radio]", "[role=switch]",
].join(",");
const controls = actions + ",[tabindex]:not([tabindex='-1'])";
const layer = '[role="dialog"][data-state="open"],[role="alertdialog"][data-state="open"],[role="menu"][data-state="open"],[role="listbox"][data-state="open"],[data-slot="popover-content"][data-state="open"]';
const editor = "textarea,input:not([type=checkbox],[type=radio]),[contenteditable=true]";
const terminal = "[data-tv-terminal]";

declare global {
  interface Window {
    KamacuTV?: { back: () => boolean; menu: () => void; scroll: (direction: "up" | "down") => void };
  }
}

function topLayer() {
  return Array.from(document.querySelectorAll<HTMLElement>(layer)).at(-1);
}

type Box = Pick<DOMRect, "left" | "right" | "top" | "bottom">;

// Prefer controls in the same row/column. Compare facing edges so a short
// button beside a long input wins over a nearby control on a different row.
export function directionCost(from: Box, to: Box, direction: string) {
  const horizontal = direction === "ArrowLeft" || direction === "ArrowRight";
  const reverse = direction === "ArrowLeft" || direction === "ArrowUp";
  const axes = (rect: Box) => horizontal
    ? [rect.left, rect.right, rect.top, rect.bottom]
    : [rect.top, rect.bottom, rect.left, rect.right];
  const [a, b, low, high] = axes(from);
  const [c, d, min, max] = axes(to);
  const distance = reverse ? a - d : c - b;
  if (distance < -3 && (reverse ? c >= a - 3 || d > b : d <= b + 3 || c < a)) return Infinity;
  const gap = Math.max(0, min - high, low - max);
  const center = Math.abs(min + max - low - high) / 2;
  return Math.max(distance, 0) + gap * 3 + center * 0.2 + (gap > 0 ? 64 : 0);
}

function visible(el: HTMLElement) {
  return !el.matches(':disabled,[aria-disabled=true],[data-disabled]:not([data-disabled=false]),.xterm-helper-textarea,[data-radix-focus-guard]') &&
    !el.closest('[hidden],[inert],[aria-hidden=true]') &&
    (el.matches(actions + "," + terminal) || !el.querySelector(controls)) &&
    el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true }) && el.offsetWidth > 1 && el.offsetHeight > 1;
}

// Android opens its keyboard as soon as an arrow lands on a text field.
// Keep the D-pad available for navigation until the user actually selects it.
const browsing = new WeakSet<HTMLElement>();

function focus(el: HTMLElement) {
  if (el !== document.activeElement && el.matches(editor) && el.inputMode !== "none") {
    const mode = el.getAttribute("inputmode");
    const release = () => el.blur();
    el.inputMode = "none";
    browsing.add(el);
    el.addEventListener("pointerdown", release);
    el.addEventListener("blur", () => {
      browsing.delete(el);
      el.removeEventListener("pointerdown", release);
      if (mode === null) el.removeAttribute("inputmode");
      else el.setAttribute("inputmode", mode);
    }, { once: true });
  }
  el.focus({ preventScroll: true });
  el.scrollIntoView({ block: "nearest", inline: "nearest" });
}

function scrollPane(from: HTMLElement, key: string, next?: HTMLElement) {
  const vertical = key === "ArrowUp" || key === "ArrowDown";
  const sign = key === "ArrowUp" || key === "ArrowLeft" ? -1 : 1;
  for (let pane: HTMLElement | null = from; pane; pane = pane.parentElement) {
    const overflow = getComputedStyle(pane)[vertical ? "overflowY" : "overflowX"];
    if (overflow !== "scroll" && overflow !== "auto") continue;
    const pos = vertical ? pane.scrollTop : pane.scrollLeft;
    const size = vertical ? pane.clientHeight : pane.clientWidth;
    const total = vertical ? pane.scrollHeight : pane.scrollWidth;
    if (sign < 0 ? pos <= 1 : pos + size >= total - 1) continue;
    if (next && pane.contains(next)) {
      const target = next.getBoundingClientRect();
      const bounds = pane.getBoundingClientRect();
      const distance = vertical
        ? (sign > 0 ? target.top - bounds.bottom : bounds.top - target.bottom)
        : (sign > 0 ? target.left - bounds.right : bounds.left - target.right);
      if (distance < size / 2) return false;
    }
    pane.scrollBy(vertical ? { top: size * 0.65 * sign } : { left: size * 0.65 * sign });
    return true;
  }
  return false;
}

function move(key: string) {
  const origin = document.activeElement;
  const scope = topLayer() ?? document;
  const options = Array.from(scope.querySelectorAll<HTMLElement>(controls)).filter(visible);
  if (!(origin instanceof HTMLElement) || !origin.matches(controls) || !scope.contains(origin)) {
    const first = options.find((el) => el.hasAttribute("data-tv-menu")) ?? options[0];
    if (first) focus(first);
    return;
  }
  let best: HTMLElement | undefined;
  let cost = Infinity;
  const source = origin.getBoundingClientRect();
  const row = key === "ArrowLeft" || key === "ArrowRight"
    ? origin.closest("[data-tv-row],[role=tablist],[role=toolbar]") : null;
  for (const candidate of options) {
    if (origin === candidate || candidate.contains(origin)) continue;
    const score = directionCost(source, candidate.getBoundingClientRect(), key)
      + (row && !row.contains(candidate) ? window.innerWidth : 0);
    if (score < cost) {
      cost = score;
      best = candidate;
    }
  }
  if (scrollPane(origin, key, best)) return;
  if (best) focus(best);
  else if (key === "ArrowUp" || key === "ArrowDown") scroll(key === "ArrowUp" ? "up" : "down");
}

function scroll(direction: "up" | "down") {
  const overlay = topLayer();
  if (overlay && !overlay.matches("[data-tv-artifact],.diff-review,[data-kamacu-catch-up]")) {
    scrollPage(overlay, direction);
    return;
  }
  void scrollContent(direction);
}

export function installRemote() {
  function menu() {
    const entry = document.querySelector<HTMLElement>("[data-tv-menu]");
    if (entry && visible(entry)) focus(entry);
  }

  function restore() {
    if (document.activeElement?.matches("body,#root") && !topLayer()) menu();
  }

  // Dialog triggers and task buttons can disappear after a successful action.
  // Give the component a chance to restore focus before falling back to Views.
  let pending = 0;
  function lostFocus() {
    cancelAnimationFrame(pending);
    pending = requestAnimationFrame(restore);
  }

  function back() {
    const active = document.activeElement;
    if (active instanceof HTMLElement && active.matches(editor + ",iframe")) {
      const wrapper = active.closest<HTMLElement>(terminal + ",[data-tv-artifact]");
      active.blur();
      if (wrapper) focus(wrapper);
      return true;
    }
    const overlay = topLayer();
    if (overlay) {
      (active ?? overlay).dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
      return true;
    }
    const exit = document.querySelector<HTMLButtonElement>('[aria-label^="Exit full screen"]') ??
      document.querySelector<HTMLButtonElement>('[data-kamacu-assistant]:not([hidden]) [aria-label="Minimize assistant terminal"]');
    if (exit) {
      exit.click();
      return true;
    }
    if (history.state?.idx > 0) {
      history.back();
      return true;
    }
    return false;
  }

  let lastScroll = 0;
  function handle(event: KeyboardEvent) {
    // Let MCP's targeted key presses reach the requested web control.
    if (!event.isTrusted || event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey || event.isComposing) return;
    const active = document.activeElement;
    const page = ["PageUp", "PageDown", "ChannelUp", "ChannelDown"].includes(event.key);
    const vertical = event.key === "ArrowUp" || event.key === "ArrowDown";
    const artifact = active?.closest<HTMLElement>("[data-tv-artifact]");
    // Keep focus outside a sandboxed preview and out of the terminal's input
    // while reading. Short arrows still select controls in ordinary lists.
    if (page || (vertical && !active?.closest(editor + ",.xterm,[role=menu],[role=listbox]") && (
      active?.closest("[data-artifact-id],.diff-scroll") || active?.matches(terminal) ||
      (event.repeat && active?.closest("main,[data-sessions-list],[data-kamacu-catch-up]"))
    ))) {
      event.preventDefault();
      event.stopPropagation();
      if (artifact && active !== artifact) focus(artifact);
      if (!event.repeat || performance.now() - lastScroll >= 200) {
        lastScroll = performance.now();
        scroll(event.key.endsWith("Up") ? "up" : "down");
      }
      return;
    }
    if (active?.closest('[role=menu], [role=listbox], .xterm')) return;
    if (event.key === "Enter" && active instanceof HTMLElement && browsing.has(active)) {
      event.preventDefault();
      active.blur();
      active.focus({ preventScroll: true });
      return;
    }
    if (artifact && active === artifact && (event.key === "Enter" || event.key.startsWith("Arrow"))) {
      const target = artifact.querySelector<HTMLElement>('[aria-label="Exit full screen"]');
      if (target) {
        event.preventDefault();
        focus(target);
        return;
      }
    }
    if (event.key === "Enter" && active?.matches(terminal)) {
      event.preventDefault();
      (active as HTMLElement).click();
      return;
    }
    if (!event.key.startsWith("Arrow")) return;
    if (active instanceof HTMLElement && active.matches(editor) && !browsing.has(active) &&
      (event.key === "ArrowLeft" || event.key === "ArrowRight")) return;
    event.preventDefault();
    event.stopPropagation();
    move(event.key);
  }

  window.KamacuTV = { back, menu, scroll };
  window.addEventListener("focusout", lostFocus);
  window.addEventListener("focus", restore);
  window.addEventListener("keydown", handle, true);
  menu();
  return () => {
    window.removeEventListener("keydown", handle, true);
    window.removeEventListener("focusout", lostFocus);
    cancelAnimationFrame(pending);
    window.removeEventListener("focus", restore);
    delete window.KamacuTV;
  };
}
