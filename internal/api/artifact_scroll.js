// Runs inside the opaque-origin preview after document.open() clears listeners.
// The parent can page the preview without reading it or injecting keystrokes.
function scrollPreview(direction) {
  if (!["up", "down", "top", "bottom"].includes(direction)) return false;
  const root = document.scrollingElement;
  // Some reports keep the document fixed and scroll a nested pane or dialog.
  const dialog = document.querySelector("dialog[open]");
  const container = dialog || document.documentElement;
  let target = root;
  if (dialog || !root || root.scrollHeight <= root.clientHeight || getComputedStyle(root).overflowY === "hidden") {
    target = null;
    for (let node of [document.activeElement, document.elementFromPoint(innerWidth / 2, innerHeight / 2)]) {
      for (; node && container.contains(node); node = node.parentElement) {
        if (node.scrollHeight > node.clientHeight && /^(auto|scroll)$/.test(getComputedStyle(node).overflowY)) {
          target = node;
          break;
        }
      }
      if (target) break;
    }
  }
  if (!target) return false;
  const step = Math.max(1, Math.floor(target.clientHeight * 0.8));
  const top = direction === "top" ? 0 : direction === "bottom" ? target.scrollHeight :
    target.scrollTop + (direction === "up" ? -step : step);
  target.scrollTo({ top, behavior: "instant" });
  return true;
}

window.addEventListener("message", event => {
  if (parent === window || event.source !== parent || event.data?.kind !== "kamacu-artifact-scroll") return;
  const reply = event.ports[0];
  if (!reply) return;
  reply.postMessage(scrollPreview(event.data.direction));
  reply.close();
});

// A pointer click can place keyboard focus inside this frame. Its key events
// no longer bubble to the TV app's navigation handler in the parent document.
if (/\bKamacuTV\/1\b/.test(navigator.userAgent)) {
  window.addEventListener("keydown", event => {
    if (!event.isTrusted || event.defaultPrevented || event.ctrlKey || event.altKey || event.metaKey ||
        event.target.closest("input,textarea,select,[contenteditable=true]")) return;
    if (event.key === "ArrowDown" || event.key === "ArrowUp" || event.key === "PageDown" || event.key === "PageUp") {
      if (scrollPreview(event.key.endsWith("Up") ? "up" : "down")) event.preventDefault();
    }
  });
}
