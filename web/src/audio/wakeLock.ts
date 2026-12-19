import { useEffect, useState } from "react";

type ScreenLockState = "idle" | "held" | "unavailable";
const storageKey = "kamacu.audio.keepScreenOn";

export function useScreenWakeLock(sharing: boolean) {
  const supported = typeof navigator !== "undefined" && typeof navigator.wakeLock?.request === "function";
  const [enabled, setPreference] = useState(() => {
    try {
      return supported && localStorage.getItem(storageKey) === "1";
    } catch {
      return false;
    }
  });
  const [state, setState] = useState<ScreenLockState>("idle");

  function setEnabled(value: boolean) {
    setPreference(value);
    try {
      localStorage.setItem(storageKey, value ? "1" : "0");
    } catch {
      // The choice still works for this tab if storage is blocked.
    }
  }

  const requested = sharing && enabled && supported;
  useEffect(() => {
    if (requested) return holdScreenWakeLock(setState);
  }, [requested]);

  return { supported, enabled, setEnabled, state: requested ? state : "idle" };
}

// Invalidate pending requests on hide or cleanup. A late grant must be
// released without replacing a newer lock acquired when the tab returned.
export function holdScreenWakeLock(report: (state: ScreenLockState) => void) {
  let pending: symbol | undefined;
  let lock: WakeLockSentinel | undefined;

  function lost() {
    lock = undefined;
    report("unavailable");
  }

  function release() {
    pending = undefined;
    if (lock) {
      lock.removeEventListener("release", lost);
      if (!lock.released) void lock.release().catch(() => {});
      lock = undefined;
    }
    report("idle");
  }

  async function sync() {
    if (document.visibilityState !== "visible") return release();
    if (pending || lock) return;
    const request = Symbol();
    pending = request;
    let granted: WakeLockSentinel | undefined;
    try {
      granted = await navigator.wakeLock.request("screen");
    } catch {
      // Power saving or browser policy can deny the lock. Audio can continue.
    }
    if (pending !== request) {
      void granted?.release().catch(() => {});
      return;
    }
    pending = undefined;
    if (!granted || granted.released) return lost();
    lock = granted;
    lock.addEventListener("release", lost, { once: true });
    report("held");
  }

  document.addEventListener("visibilitychange", sync);
  void sync();
  return () => {
    document.removeEventListener("visibilitychange", sync);
    release();
  };
}
