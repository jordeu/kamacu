import { useCallback, useState } from "react";
import { useLocation, useMatch, useNavigate } from "react-router";

export const activeSessionsPath = "/active-sessions";
const storageKey = "kamacu:sessions-bar-collapsed";

// The bar and browser commands share the same transitions. Only go back for
// an entry we pushed ourselves. A bookmark can have external browser history.
export function useSessionsBar() {
  const navigate = useNavigate();
  const { state } = useLocation();
  const maximized = !!useMatch(activeSessionsPath);
  const [collapsed, setCollapsedState] = useState(
    () => maximized || localStorage.getItem(storageKey) !== "0",
  );
  const setCollapsed = useCallback((next: boolean) => {
    setCollapsedState(next);
    localStorage.setItem(storageKey, next ? "1" : "0");
  }, []);

  function maximize() {
    if (maximized) return;
    // Keep the panel clear of a task or Inbox opened from the full page.
    setCollapsed(true);
    navigate(activeSessionsPath, { state: { fromKamacu: true } });
  }

  function minimize() {
    setCollapsed(false);
    if (state?.fromKamacu) navigate(-1);
    else navigate("/", { replace: true });
  }

  return { collapsed, setCollapsed, maximized, maximize, minimize };
}
