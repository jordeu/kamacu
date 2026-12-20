import { ControlReferences } from "./controls";
import { navigateFrontend, snapshot, type BrowserView, type Command } from "./navigation";
import { viewChanged } from "./targets";

export function connectFrontend(read: () => BrowserView, connected: (up: boolean) => void) {
  let socket: WebSocket | undefined;
  let lifetime: AbortController | undefined;
  let previous = "";
  let scheduled = false;
  let timer: number | undefined;
  let backoff = 500;
  let paused = false;

  function publish() {
    scheduled = false;
    if (socket?.readyState !== WebSocket.OPEN || read().mode === "off") return;
    const message = JSON.stringify({ type: "state", ...snapshot(read()) });
    if (message !== previous) {
      socket.send(message);
      previous = message;
    }
  }

  function changed() {
    // Let layout effects finish registering this render's selected pane.
    if (!scheduled) {
      scheduled = true;
      queueMicrotask(publish);
    }
  }

  function connect() {
    if (paused || socket || read().mode === "off") return;
    window.clearTimeout(timer);
    const url = new URL("/api/frontends/ws", location.href);
    url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
    const ws = new WebSocket(url);
    let registered = 0;
    const controls = new ControlReferences();
    const active = new AbortController();
    let pending: AbortController | undefined;
    active.signal.addEventListener("abort", () => pending?.abort());
    lifetime = active;
    socket = ws;
    ws.onopen = () => {
      if (active.signal.aborted) return;
      registered = Date.now();
      previous = "";
      publish();
    };
    ws.onmessage = async (event) => {
      if (active.signal.aborted || read().mode === "off") return;
      let request: { type?: string; request_id: string; command: Command; deadline_ms: number };
      try {
        request = JSON.parse(event.data);
      } catch {
        return;
      }
      if (request?.type === "ready") {
        backoff = 500;
        connected(true);
        return;
      }
      if (!request?.request_id || !request.command) return;
      const deadline = registered + request.deadline_ms - 250;
      if (!Number.isFinite(deadline) || Date.now() >= deadline) return;
      // The server admits one command per tab. Another request means the
      // previous caller has left, even if React is still loading its target.
      pending?.abort();
      const current = new AbortController();
      pending = current;
      const command = request.command;
      let result = {};
      try {
        if (command.action === "inspect") {
          if (read().mode === "interact") result = controls.inspect(command.offset ?? 0);
        } else if (["open", "fullscreen", "sidebar", "close"].includes(command.action) ||
                   (command.action === "scroll" && command.ref === undefined)) {
          controls.clear();
          await navigateFrontend(read, command, current.signal, deadline);
        } else {
          if (read().mode !== "interact") throw new Error("This browser allows navigation only.");
          controls.perform(command);
          // Let synchronous React event handlers and their commits settle.
          await new Promise((resolve) => setTimeout(resolve, 30));
        }
      } catch (error) {
        result = { error: error instanceof Error ? error.message : "The browser could not apply the command." };
      }
      if (!current.signal.aborted && ws.readyState === WebSocket.OPEN && read().mode !== "off") {
        ws.send(JSON.stringify({ type: "result", request_id: request.request_id, ...snapshot(read()), ...result }));
      }
    };
    ws.onclose = () => {
      if (active.signal.aborted) return;
      active.abort();
      socket = undefined;
      connected(false);
      if (paused) return;
      timer = window.setTimeout(connect, backoff);
      backoff = Math.min(15000, backoff * 2);
    };
  }

  function pause() {
    paused = true;
    window.clearTimeout(timer);
    lifetime?.abort();
    socket?.close();
    socket = undefined;
    connected(false);
  }

  function resume() {
    paused = false;
    connect();
    changed();
  }

  const events = ["focus", "blur", "focusin", "kamacu-terminal-view", viewChanged];
  for (const event of events) window.addEventListener(event, changed);
  document.addEventListener("visibilitychange", changed);
  window.addEventListener("pagehide", pause);
  window.addEventListener("pageshow", resume);
  window.addEventListener("online", connect);
  connect();
  return {
    changed,
    dispose() {
      pause();
      for (const event of events) window.removeEventListener(event, changed);
      document.removeEventListener("visibilitychange", changed);
      window.removeEventListener("pagehide", pause);
      window.removeEventListener("pageshow", resume);
      window.removeEventListener("online", connect);
    },
  };
}
