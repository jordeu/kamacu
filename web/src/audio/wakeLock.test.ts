import { afterEach, expect, it, vi } from "vitest";
import { holdScreenWakeLock } from "./wakeLock";

afterEach(() => vi.unstubAllGlobals());

function sentinel() {
  const lock = Object.assign(new EventTarget(), {
    released: false,
    release: vi.fn(async () => {
      lock.released = true;
      lock.dispatchEvent(new Event("release"));
    }),
  });
  return lock;
}

function browser() {
  const page = Object.assign(new EventTarget(), { visibilityState: "visible" });
  const request = vi.fn(async () => sentinel());
  vi.stubGlobal("document", page);
  vi.stubGlobal("navigator", { wakeLock: { request } });
  function visibility(state: DocumentVisibilityState) {
    page.visibilityState = state;
    page.dispatchEvent(new Event("visibilitychange"));
  }
  return { request, visibility, report: vi.fn() };
}

it("holds one screen lock while visible, reacquires on return and stops listening on cleanup", async () => {
  const { request, visibility, report } = browser();
  const stop = holdScreenWakeLock(report);
  visibility("visible");
  expect(request).toHaveBeenCalledExactlyOnceWith("screen");
  const first = await request.mock.results[0].value;
  expect(report).toHaveBeenLastCalledWith("held");
  visibility("hidden");
  expect(first.release).toHaveBeenCalledOnce();
  expect(report).toHaveBeenLastCalledWith("idle");
  visibility("visible");
  const second = await request.mock.results[1].value;
  expect(report).toHaveBeenLastCalledWith("held");
  stop();
  expect(second.release).toHaveBeenCalledOnce();
  visibility("hidden");
  visibility("visible");
  expect(request).toHaveBeenCalledTimes(2);
});

it("waits for visibility and handles denial and a browser release without a retry loop", async () => {
  const { request, visibility, report } = browser();
  visibility("hidden");
  request.mockRejectedValueOnce(new DOMException("Low battery", "NotAllowedError"));
  const stop = holdScreenWakeLock(report);
  expect(request).not.toHaveBeenCalled();
  visibility("visible");
  await Promise.resolve();
  expect(report).toHaveBeenLastCalledWith("unavailable");
  visibility("hidden");
  visibility("visible");
  const lock = await request.mock.results[1].value;
  expect(report).toHaveBeenLastCalledWith("held");
  await lock.release();
  expect(report).toHaveBeenLastCalledWith("unavailable");
  expect(request).toHaveBeenCalledTimes(2);
  stop();
  expect(lock.release).toHaveBeenCalledOnce();
});

it("releases a late grant after sharing stops without reporting it as held", async () => {
  const { request, report } = browser();
  const stop = holdScreenWakeLock(report);
  stop();
  const lock = await request.mock.results[0].value;
  expect(lock.release).toHaveBeenCalledOnce();
  expect(report).not.toHaveBeenCalledWith("held");
});

it("keeps the new lock when a request from before the tab was hidden finishes last", async () => {
  const { request, visibility, report } = browser();
  const stale = sentinel();
  let grant!: () => void;
  request.mockReturnValueOnce(new Promise(resolve => { grant = () => resolve(stale); }));
  const stop = holdScreenWakeLock(report);
  visibility("hidden");
  visibility("visible");
  const active = await request.mock.results[1].value;
  grant();
  await Promise.resolve();
  expect(stale.release).toHaveBeenCalledOnce();
  expect(active.release).not.toHaveBeenCalled();
  expect(report).toHaveBeenLastCalledWith("held");
  stop();
  expect(active.release).toHaveBeenCalledOnce();
});
