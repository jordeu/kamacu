import { QueryClient } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { checkForUpdates, installUpdate, type Progress } from "./update";

const version = "1.10.0";
const downloading = {
  current: "1.9.9",
  release: { version, notes: "One change", size: 200 },
  stage: "downloading",
};
const next = { current: version, stage: "checking" };
const ready = { status: "ok", version };
const fetchMock = vi.fn<typeof fetch>();
const report = vi.fn<(p: Progress) => void>();

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.resetAllMocks();
  vi.useRealTimers();
});

it("refreshes the shared update status once and cancels an older poll without installing", async () => {
  const client = new QueryClient();
  const queryKey = ["update"];
  const cached = { current: "1.9.9", automatic_checks: true, stage: "idle" };
  const checking = { ...cached, stage: "checking" };
  client.setQueryData(queryKey, cached);
  const poll = client.fetchQuery({
    queryKey,
    queryFn: () => new Promise<never>(() => {}),
  }).catch(() => undefined);
  fetchMock.mockResolvedValueOnce(Response.json(checking));

  await checkForUpdates(client);
  await poll;
  expect(fetchMock).toHaveBeenCalledTimes(1);
  expect(fetchMock).toHaveBeenCalledWith("/api/update?refresh=1", expect.objectContaining({ cache: "no-store" }));
  expect(fetchMock.mock.calls[0][1]?.method ?? "GET").toBe("GET");
  expect(client.getQueryData(queryKey)).toEqual(checking);
  client.clear();
});

it("preserves the cached offer on a failed request and lets the user retry", async () => {
  const client = new QueryClient();
  const cached = { ...downloading, stage: "idle", automatic_checks: true };
  client.setQueryData(["update"], cached);
  fetchMock.mockRejectedValueOnce(new TypeError("disconnected")).mockResolvedValueOnce(Response.json(next));
  await expect(checkForUpdates(client)).rejects.toThrow("disconnected");
  expect(client.getQueryData(["update"])).toEqual(cached);
  await checkForUpdates(client);
  expect(client.getQueryData(["update"])).toEqual(next);
  expect(fetchMock).toHaveBeenCalledTimes(2);
  client.clear();
});

it("posts the offered version once, survives a restart and waits for the correct healthy version", async () => {
  fetchMock
    .mockResolvedValueOnce(Response.json(downloading))
    .mockResolvedValueOnce(Response.json({ ...downloading, downloaded: 100 }))
    .mockResolvedValueOnce(Response.json({ ...downloading, stage: "verifying" }))
    .mockResolvedValueOnce(Response.json({ ...downloading, stage: "installing" }))
    .mockResolvedValueOnce(Response.json({ ...downloading, stage: "restarting" }))
    .mockRejectedValueOnce(new TypeError("disconnected"))
    .mockResolvedValueOnce(new Response("restarting", { status: 502 }))
    .mockResolvedValueOnce(Response.json(next))
    .mockResolvedValueOnce(Response.json({ status: "ok", version: "1.9.9" }))
    .mockResolvedValueOnce(Response.json(next))
    .mockResolvedValueOnce(Response.json({ status: "starting", version }))
    .mockResolvedValueOnce(Response.json(next))
    .mockResolvedValueOnce(Response.json(ready));

  const result = installUpdate(version, report, false);
  await vi.runAllTimersAsync();
  await result;
  const calls = fetchMock.mock.calls;
  expect(calls.filter(([, init]) => init?.method === "POST")).toHaveLength(1);
  expect(calls[0]).toEqual([
    "/api/update",
    expect.objectContaining({ method: "POST", body: JSON.stringify({ version }) }),
  ]);
  expect(calls.filter(([url]) => url === "/api/healthz")).toHaveLength(3);
  for (const [, init] of calls.slice(1)) expect(init?.cache).toBe("no-store");
  expect(report).toHaveBeenCalledWith({ stage: "downloading", downloaded: 100 });
  expect(report).toHaveBeenCalledWith(expect.objectContaining({ stage: "restarting", reconnecting: true }));
  expect(report).toHaveBeenLastCalledWith({ stage: "waiting" });
});

it("resumes a running update after the start response was lost", async () => {
  fetchMock
    .mockRejectedValueOnce(new TypeError("disconnected"))
    .mockResolvedValueOnce(Response.json(downloading))
    .mockResolvedValueOnce(Response.json(next))
    .mockResolvedValueOnce(Response.json(ready));
  const result = installUpdate(version, report, false);
  await vi.runAllTimersAsync();
  await result;
  expect(fetchMock).toHaveBeenCalledTimes(4);
  expect(fetchMock.mock.calls[1][1]?.method).toBeUndefined();
});

it("joins the same update started by another tab without sending a second request", async () => {
  fetchMock
    .mockResolvedValueOnce(Response.json({ error: "Already updating" }, { status: 409 }))
    .mockResolvedValueOnce(Response.json(downloading))
    .mockResolvedValueOnce(Response.json(next))
    .mockResolvedValueOnce(Response.json(ready));
  const result = installUpdate(version, report, false);
  await vi.runAllTimersAsync();
  await result;
  expect(fetchMock.mock.calls.filter(([, init]) => init?.method === "POST")).toHaveLength(1);
  expect(report).toHaveBeenLastCalledWith({ stage: "waiting" });
});

it("does not install a different version if the offer changed", async () => {
  const error = "This update is no longer available.";
  fetchMock
    .mockResolvedValueOnce(Response.json({ error }, { status: 409 }))
    .mockResolvedValueOnce(Response.json({ ...downloading, stage: "idle", release: { version: "2.0.0" } }));
  const result = expect(installUpdate(version, report, false)).rejects.toThrow(error);
  await vi.runAllTimersAsync();
  await result;
  expect(fetchMock).toHaveBeenCalledTimes(2);
  expect(report).not.toHaveBeenCalled();
});

it("shows a verified installation error without retrying or polling health", async () => {
  const error = "The download failed SHA-256 verification.";
  fetchMock
    .mockResolvedValueOnce(Response.json(downloading))
    .mockResolvedValueOnce(Response.json({ ...downloading, stage: "failed", error }));
  const result = expect(installUpdate(version, report, false)).rejects.toThrow(error);
  await vi.runAllTimersAsync();
  await result;
  expect(fetchMock).toHaveBeenCalledTimes(2);
});

it("does not mistake the previous version returning after rollback for success", async () => {
  fetchMock
    .mockResolvedValueOnce(Response.json({ ...downloading, stage: "restarting" }))
    .mockResolvedValueOnce(Response.json({ current: "1.9.9", stage: "idle" }));
  const result = expect(installUpdate(version, report, true)).rejects.toThrow("Version 1.9.9 is running");
  await vi.runAllTimersAsync();
  await result;
  expect(fetchMock.mock.calls.some(([, init]) => init?.method === "POST")).toBe(false);
});

it("eventually releases the dialog if the server never returns", async () => {
  fetchMock.mockRejectedValue(new TypeError("offline"));
  const result = expect(installUpdate(version, report, true)).rejects.toThrow("hasn’t confirmed");
  await vi.advanceTimersByTimeAsync(9 * 60_000);
  await result;
});
