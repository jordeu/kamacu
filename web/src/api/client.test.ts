import { afterEach, expect, it, vi } from "vitest";
import { post } from "./client";

afterEach(() => vi.unstubAllGlobals());

it("accepts a terminal stop with no body and still decodes accepted JSON jobs", async () => {
  vi.stubGlobal("fetch", vi.fn()
    .mockResolvedValueOnce(new Response(null, { status: 202 }))
    .mockResolvedValueOnce(new Response(null, { status: 202, headers: { "Content-Type": "application/json" } }))
    .mockResolvedValueOnce(Response.json({ state: "running" }, { status: 202 })));
  await expect(post("/api/sessions/id/stop")).resolves.toBeUndefined();
  await expect(post("/api/sessions/id/stop")).resolves.toBeUndefined();
  await expect(post("/api/pending")).resolves.toEqual({ state: "running" });
});
