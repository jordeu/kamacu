import { QueryClient } from "@tanstack/react-query";
import { afterEach, expect, it, vi } from "vitest";
import { connectFrontend } from "./connection";
import { readPreferences } from "./context";
import type { BrowserView, Command } from "./navigation";
import { ensureClientId } from "@/presence/usePresenceBeacon";

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function fixture() {
  vi.useFakeTimers();
  vi.stubGlobal("window", Object.assign(new EventTarget(), { setTimeout, clearTimeout }));
  vi.stubGlobal("document", Object.assign(new EventTarget(), {
    visibilityState: "visible", hasFocus: () => true, querySelector: () => null,
  }));
  vi.stubGlobal("location", new URL("https://kamacu.test/inbox"));
  const app: BrowserView = {
    name: "Desktop", mode: "navigate", clientId: crypto.randomUUID(), route: "/inbox", search: "",
    workspaceId: 1, audio: "off", assistantOpen: false, catchUp: false,
    sidebarOpen: false, setSidebarOpen: vi.fn((open) => { app.sidebarOpen = open; }),
    setAssistantOpen: vi.fn(), openCatchUp: vi.fn(), closeCatchUp: vi.fn(),
    navigate: vi.fn((url) => { app.route = url; }), client: new QueryClient(),
  };
  const sockets: TestSocket[] = [];
  class TestSocket {
    static OPEN = 1;
    readyState = 1;
    send = vi.fn<(message: string) => void>();
    close = vi.fn();
    onopen!: () => void;
    onclose!: () => void;
    onmessage!: (event: {data: string}) => Promise<void>;
    constructor(url: URL) {
      expect(url.href).toBe("wss://kamacu.test/api/frontends/ws");
      sockets.push(this);
    }
    request(command: Command) {
      return this.onmessage({data: JSON.stringify({command, request_id:"id", deadline_ms:7000})});
    }
    last() {
      return JSON.parse(this.send.mock.calls.at(-1)![0]);
    }
  }
  vi.stubGlobal("WebSocket", TestSocket);
  const connected = vi.fn();
  const link = connectFrontend(() => app, connected);
  const socket = sockets[0];
  socket.onopen();
  return { app, sockets, socket, link, connected };
}

it("reports route metadata without query values and reconnects with the same document ID", async () => {
  const { app, sockets, socket, link, connected } = fixture();
  expect(socket.last()).toMatchObject({ type:"state", name:"Desktop", view:"inbox" });
  expect(connected).not.toHaveBeenCalled();
  await socket.onmessage({data:'{"type":"ready"}'});
  expect(connected).toHaveBeenCalledWith(true);
  app.route = "/projects/8/tasks/24";
  app.search = "?draft=do-not-expose";
  link.changed();
  link.changed();
  await Promise.resolve();
  expect(socket.send).toHaveBeenCalledTimes(2);
  expect(socket.last()).toMatchObject({ route:app.route, task_id:24, project_id:8, view:"task" });
  expect(JSON.stringify(socket.last())).not.toContain("do-not-expose");
  socket.onclose();
  expect(connected).toHaveBeenLastCalledWith(false);
  await vi.advanceTimersByTimeAsync(500);
  sockets[1].onopen();
  expect(sockets[1].last().client_id).toBe(app.clientId);
  window.dispatchEvent(new Event("pagehide"));
  expect(sockets[1].close).toHaveBeenCalledOnce();
  await vi.advanceTimersByTimeAsync(30000);
  expect(sockets).toHaveLength(2);
  window.dispatchEvent(new Event("pageshow"));
  expect(sockets).toHaveLength(3);
  link.dispose();
});

it("checks local permission and rejects late commands from suspended tabs or previous sockets", async () => {
  const { app, socket, link } = fixture();
  await socket.request({action:"click", ref:"button"});
  expect(socket.last().error).toMatch(/navigation only/);
  const open = {action:"open", view:"activity"};
  await socket.request(open);
  expect(socket.last()).toMatchObject({type:"result", request_id:"id", route:"/activity"});
  await vi.advanceTimersByTimeAsync(8000);
  await socket.request({action:"open", view:"notifications"});
  socket.onclose();
  await socket.request({action:"open", view:"inbox"});
  expect(app.navigate).toHaveBeenCalledTimes(1);
  link.dispose();
});

it("allows only vertical content scrolling without a ref in navigate mode", async () => {
  const { app, socket, link } = fixture();
  const main = {
    clientHeight: 100, scrollHeight: 600, scrollTop: 200, scrollTo: vi.fn(), closest: () => null,
  };
  Object.assign(document, { querySelector: (selector: string) => selector === "main" ? main : null });
  vi.stubGlobal("getComputedStyle", () => ({ overflowY: "auto" }));
  for (const [value, top] of Object.entries({ up: 120, down: 280, top: 0, bottom: 600 })) {
    await socket.request({ action: "scroll", value });
    expect(socket.last().error).toBeUndefined();
    expect(main.scrollTo).toHaveBeenLastCalledWith({ top, behavior: "instant" });
  }
  await socket.request({ action: "scroll", value: "down", ref: "button" });
  expect(socket.last().error).toMatch(/navigation only/);
  for (const value of ["left", "right", "", undefined]) {
    await socket.request({ action: "scroll", value });
    expect(socket.last().error).toMatch(/Scroll up/);
  }
  expect(main.scrollTo).toHaveBeenCalledTimes(4);
  expect(app.navigate).not.toHaveBeenCalled();
  link.dispose();
});

it("sets the sidebar in navigate mode without changing the route or toggling on retries", async () => {
  const { app, socket, link } = fixture();
  expect(socket.last().sidebar_open).toBe(false);
  await socket.request({ action: "sidebar" });
  expect(socket.last().error).toMatch(/sidebar_open/);
  for (const open of [true, true, false, false]) {
    await socket.request({ action: "sidebar", sidebar_open: open });
    expect(socket.last()).toMatchObject({ type: "result", mode: "navigate", route: "/inbox", sidebar_open: open });
    expect(socket.last().error).toBeUndefined();
  }
  expect(app.setSidebarOpen).toHaveBeenCalledTimes(2);
  expect(app.navigate).not.toHaveBeenCalled();
  link.dispose();
});

it("cancels work waiting for a pane if the tab disconnects", async () => {
  const { app, socket, link } = fixture();
  const pending = socket.request({action:"open", view:"task", project_id:8, task_id:3, tab:"agent"});
  await vi.advanceTimersByTimeAsync(100);
  expect(app.navigate).toHaveBeenCalledWith("/projects/8/tasks/3");
  link.dispose();
  await vi.advanceTimersByTimeAsync(6500);
  await pending;
  expect(socket.send.mock.calls.every(([msg]) => JSON.parse(msg).type === "state")).toBe(true);
});

it("abandons a canceled caller's unfinished navigation when a new command arrives", async () => {
  const { socket, link } = fixture();
  const pending = socket.request({ action: "open", view: "task", project_id: 8, task_id: 3, tab: "agent" });
  await vi.advanceTimersByTimeAsync(100);
  await socket.request({ action: "open", view: "inbox" });
  await vi.advanceTimersByTimeAsync(6500);
  await pending;
  const results = socket.send.mock.calls.map(([data]) => JSON.parse(data)).filter(msg => msg.type === "result");
  expect(results).toHaveLength(1);
  expect(results[0]).toMatchObject({ route: "/inbox" });
  link.dispose();
});

it("keeps local preferences bounded and gives HTTP documents their own valid client ID", () => {
  const saved = vi.fn(() => JSON.stringify({name:"Office",mode:"off"}));
  vi.stubGlobal("localStorage", {getItem:saved});
  expect(readPreferences()).toEqual({name:"Office",mode:"off"});
  saved.mockReturnValue('{"name":"Bogus","mode":"everything"}');
  expect(readPreferences().mode).toBe("navigate");
  vi.stubGlobal("crypto", {getRandomValues: crypto.getRandomValues.bind(crypto)});
  expect(ensureClientId()).toMatch(/^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/);
  expect(ensureClientId()).toBe(ensureClientId());
});
