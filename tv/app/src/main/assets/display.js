// The TV layout supplies its own controls. The original named-frontend
// release also works in a plain WebView, using its normal browser socket.
(() => {
  if (document.documentElement.hasAttribute("data-kamacu-tv")) return true;
  if (document.title !== "Kamacu" || !document.getElementById("root")) return false;

  const style = document.createElement("style");
  style.textContent = `
    [data-slot="audio-controls"], [aria-label="Kamacu assistant"] { display: none !important }
    [data-artifact-id][aria-modal] > :first-child:has([aria-label="Exit full screen"]) {
      position: absolute; top: 0; right: 0; z-index: 1;
    }
    [data-artifact-id][aria-modal] > :first-child:has([aria-label="Exit full screen"]):not(:focus-within, :has([role=status])) {
      opacity: 0; pointer-events: none;
    }
    :focus-visible { outline: 3px solid #ffb85b; outline-offset: 1px }
  `;
  document.head.append(style);

  // Wait for the browser to save its generated name. Keep the existing
  // permission and any user-selected name, including a disabled profile.
  const key = "kamacu.frontend";
  function nameDisplay(attempts) {
    try {
      const prefs = JSON.parse(localStorage.getItem(key));
      if (!prefs && attempts > 0) return setTimeout(() => nameDisplay(attempts - 1), 100);
      if (!prefs || localStorage.getItem("kamacu.tvNamed")) return;
      localStorage.setItem("kamacu.tvNamed", "1");
      if (prefs.mode !== "navigate" || !/^Browser [0-9A-F]{4}$/.test(prefs.name)) return;
      localStorage.setItem(key, JSON.stringify({ ...prefs, name: "Kamacu TV" }));
      window.dispatchEvent(new StorageEvent("storage", { key }));
    } catch { /* The browser can still use its in-memory preferences. */ }
  }
  nameDisplay(50);
  window.KamacuTV = {
    menu() { document.querySelector('[data-slot="sidebar-trigger"]')?.focus(); },
    back() {
      const close = document.querySelector('[aria-label^="Exit full screen"]') ||
        document.querySelector('[data-kamacu-assistant]:not([hidden]) [aria-label="Minimize assistant terminal"]');
      if (close) close.click();
      else if (history.state?.idx > 0) history.back();
      else return false;
      return true;
    },
  };
  return true;
})();
