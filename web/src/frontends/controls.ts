import type { Command } from "./navigation";

const candidates = [
  "a[href]", "button", "summary", "input", "select", "textarea",
  ...["button", "tab", "menuitem", "menuitemcheckbox", "menuitemradio", "checkbox", "switch", "combobox", "option", "radio"]
    .map((role) => `[role="${role}"]`),
].join(",");

function labelFor(element: HTMLElement) {
  const name = element.getAttribute("aria-label") || element.title ||
    element.getAttribute("aria-labelledby")?.split(/\s+/).map((id) => document.getElementById(id)?.textContent).join(" ");
  if (name) return name;
  const field = element instanceof HTMLInputElement || element instanceof HTMLTextAreaElement || element instanceof HTMLSelectElement;
  const label = field ? element.labels?.[0] : element.closest("label");
  if (label) {
    // A wrapping label includes the select's entire option list and can
    // include default textarea text. Return just the caption.
    const caption = label.cloneNode(true) as HTMLElement;
    caption.querySelectorAll("input,textarea,select,button,[aria-hidden=true],[hidden]").forEach((el) => el.remove());
    if (caption.textContent?.trim()) return caption.textContent;
  }
  if (field) return element.getAttribute("placeholder") || element.name || element.id;
  return element.innerText;
}

function allowed(element: HTMLElement) {
  if (!element.isConnected || element.closest(
    '[data-local-only],[data-kamacu-session],.xterm,[aria-hidden="true"],[inert],[hidden],iframe,[role="alertdialog"]',
  )) return false;
  if (element instanceof HTMLInputElement && !["text", "search", "number", "date", "time", "checkbox", "radio", "url"].includes(element.type)) return false;
  if (element instanceof HTMLInputElement || element instanceof HTMLTextAreaElement) {
    const field = [element.id, element.name, element.autocomplete, labelFor(element)].join(" ");
    if (/password|passwd|secret|token|credential|api.?key|private.?key|one-time-code/i.test(field)) return false;
  }
  const link = element.closest("a");
  if (link && (link.origin !== location.origin || !/^\/(?:$|projects\/|workspaces\/|global$|activity$|settings$|inbox$|automations$|notifications$|import$|terminal$)/.test(link.pathname)
    || link.hasAttribute("download") || link.target && link.target !== "_self")) return false;
  if (element.checkVisibility && !element.checkVisibility({ opacityProperty: true })) return false;
  const style = getComputedStyle(element);
  return element.getClientRects().length > 0 && style.visibility === "visible" && style.pointerEvents !== "none";
}

function describe(element: HTMLElement) {
  if (!allowed(element)) return;
  const label = labelFor(element)?.replace(/\s+/g, " ").trim().slice(0, 180);
  if (!label) return;
  const role = element.getAttribute("role") || (element instanceof HTMLInputElement ? element.type :
    element instanceof HTMLAnchorElement ? "link" : element.tagName.toLowerCase());
  const state = ["checked", "pressed", "selected", "expanded", "current"]
    .filter((key) => element.hasAttribute("aria-" + key))
    .map((key) => key + "=" + element.getAttribute("aria-" + key));
  if (element instanceof HTMLInputElement && ["radio", "checkbox"].includes(element.type)) state.push("checked=" + element.checked);
  if (element instanceof HTMLSelectElement && element.selectedIndex >= 0) {
    state.push("selected=" + element.options[element.selectedIndex].label.slice(0, 100));
  }
  const options = element instanceof HTMLSelectElement
    ? Array.from(element.options).filter((option) => !option.disabled && !option.hidden).slice(0, 50).map((option) => option.label.slice(0, 100))
    : undefined;
  return { role, label, disabled: element.matches(":disabled,[aria-disabled=true],[readonly]"), state: state.join(", ") || undefined, options };
}

function signatureOf(element: HTMLElement, description: ReturnType<typeof describe>) {
  return JSON.stringify([description, element.id, element.closest("a")?.href]);
}

function press(element: HTMLElement, key: string) {
  element.focus();
  const options = { key, bubbles: true, cancelable: true };
  const unhandled = element.dispatchEvent(new KeyboardEvent("keydown", options));
  if (unhandled && (key === "Enter" || key === " ") && element.matches('button,a,summary,[role="button"]')) element.click();
  element.dispatchEvent(new KeyboardEvent("keyup", options));
}

function scroll(element: HTMLElement, direction: string) {
  const horizontal = direction === "left" || direction === "right";
  for (let parent: HTMLElement | null = element; parent; parent = parent.parentElement) {
    const style = getComputedStyle(parent);
    const size = horizontal ? parent.clientWidth : parent.clientHeight;
    const total = horizontal ? parent.scrollWidth : parent.scrollHeight;
    if (total <= size || !/auto|scroll/.test(horizontal ? style.overflowX : style.overflowY)) continue;
    if (direction === "top" || direction === "bottom") parent.scrollTop = direction === "top" ? 0 : total;
    else if (horizontal) parent.scrollLeft += size * (direction === "left" ? -0.8 : 0.8);
    else parent.scrollTop += size * (direction === "up" ? -0.8 : 0.8);
    return;
  }
  throw new Error("No scrollable area for this control.");
}

// References stay in this document. Never evaluate supplied selectors, page
// scripts or arbitrary URLs. A new inspection replaces all earlier refs.
export class ControlReferences {
  private handles = new Map<string, { element: HTMLElement; signature: string }>();
  private expires = 0;
  private href = "";

  clear() {
    this.handles.clear();
  }

  inspect(offset: number) {
    this.clear();
    this.href = location.href;
    this.expires = Date.now() + 120000;
    const controls = [];
    let index = 0;
    let size = 0;
    const prefix = crypto.getRandomValues(new Uint32Array(2)).join("-");
    for (const element of Array.from(document.querySelectorAll<HTMLElement>(candidates))) {
      const description = describe(element);
      if (!description || index++ < offset) continue;
      size += JSON.stringify(description).length;
      if (controls.length >= 50 || (size > 30000 && controls.length)) return { controls, next_offset: index - 1 };
      const ref = prefix + "-" + index;
      this.handles.set(ref, { element, signature: signatureOf(element, description) });
      controls.push({ ref, ...description });
    }
    return { controls };
  }

  perform({ action, ref, value = "" }: Command) {
    const target = ref && this.handles.get(ref);
    const control = target && describe(target.element);
    if (!target || !control || Date.now() > this.expires || this.href !== location.href ||
      signatureOf(target.element, control) !== target.signature) throw new Error("Stale control. Inspect the tab again.");
    if (control.disabled) throw new Error("This control is disabled.");
    const { element } = target;
    if (action === "scroll") return scroll(element, value);
    element.scrollIntoView({ block: "nearest", inline: "nearest" });
    if (action === "focus") return element.focus();
    if (action === "press") return press(element, value);
    if (action === "click") {
      // Radix tabs and menus activate on mouse/pointer down or keyboard.
      if (element.matches('[role="tab"],[role="combobox"],[aria-haspopup="menu"]')) return press(element, "Enter");
      element.click();
      return;
    }
    if (action === "fill" && (element instanceof HTMLTextAreaElement || element instanceof HTMLInputElement)
      && !["checkbox", "radio"].includes(element.type)) {
      if (element.maxLength >= 0 && value.length > element.maxLength) throw new Error("Text exceeds the field limit.");
      // React's controlled input tracker watches the instance property.
      const prototype = element instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
      Object.getOwnPropertyDescriptor(prototype, "value")?.set?.call(element, value);
      element.dispatchEvent(new Event("input", { bubbles: true }));
      element.dispatchEvent(new Event("change", { bubbles: true }));
      return;
    }
    if (action === "select" && element instanceof HTMLSelectElement) {
      const options = Array.from(element.options).filter((option) => option.label === value && !option.disabled && !option.hidden);
      if (options.length !== 1) throw new Error("Choose one available option by its exact label.");
      element.selectedIndex = options[0].index;
      element.dispatchEvent(new Event("change", { bubbles: true }));
      return;
    }
    throw new Error("Unsupported action for this control.");
  }
}
