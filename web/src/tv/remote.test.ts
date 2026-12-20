import { afterEach, expect, it, vi } from "vitest";
import { readPreferences } from "@/frontends/context";
import { directionCost } from "./remote";

afterEach(() => {
  vi.unstubAllGlobals();
});

it("prefers aligned controls and rejects the opposite direction", () => {
  const source = { top: 0, bottom: 40, left: 100, right: 420 };
  const button = { top: 0, bottom: 40, left: 430, right: 455 };
  const below = { top: 55, bottom: 100, left: 360, right: 480 };
  expect(directionCost(source, button, "ArrowRight")).toBeLessThan(directionCost(source, below, "ArrowRight"));
  expect(directionCost(source, button, "ArrowLeft")).toBe(Infinity);
  expect(directionCost(source, below, "ArrowUp")).toBe(Infinity);
  expect(directionCost(source, below, "ArrowDown")).toBeLessThan(Infinity);
});

it("starts as a named navigation-only display and respects saved permissions and names", () => {
  vi.stubGlobal("navigator", { userAgent: "Mozilla/5.0 (Android TV) KamacuTV/1" });
  const getItem = vi.fn<() => string | null>(() => null);
  vi.stubGlobal("localStorage", { getItem });
  expect(readPreferences()).toEqual({ name: "Kamacu TV", mode: "navigate" });
  for (const mode of ["interact", "off", "navigate"]) {
    const saved = { name: "Living room TV", mode };
    getItem.mockReturnValue(JSON.stringify(saved));
    expect(readPreferences()).toEqual(saved);
  }
  getItem.mockReturnValue(null);
  vi.stubGlobal("navigator", { userAgent: "Mozilla/5.0 (Android) KamacuTV/10" });
  expect(readPreferences().name).toMatch(/^Browser /);
});
