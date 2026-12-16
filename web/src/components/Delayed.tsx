import { useEffect, useState, type ReactNode } from "react";

/** Mount only during a pending operation to avoid flashing on fast loads. */
export function Delayed({ children }: { children: ReactNode }) {
  const [visible, setVisible] = useState(false);
  useEffect(() => {
    const timer = window.setTimeout(() => setVisible(true), 150);
    return () => window.clearTimeout(timer);
  }, []);
  return visible ? children : null;
}
