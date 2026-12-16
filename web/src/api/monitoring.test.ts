import { describe, expect, it } from "vitest";
import { needsMonitoring } from "./monitoring";

const config = {
  profiles: [],
  default_profile_id: null,
  workspaces: [
    { id: 1, name: "Personal", profile_id: null },
    { id: 2, name: "Work", profile_id: 8 },
  ],
};

describe("terminal monitoring setup", () => {
  it("waits for the saved configuration before offering setup", () => {
    expect(needsMonitoring(undefined, 1)).toBe(false);
  });
  it("applies an override only to its own workspace", () => {
    expect(needsMonitoring(config, 1)).toBe(true);
    expect(needsMonitoring(config, 2)).toBe(false);
    expect(needsMonitoring(config, 3)).toBe(true);
  });
  it("requires a global selection for Scratchpad and uses it for unassigned workspaces", () => {
    expect(needsMonitoring(config)).toBe(true);
    const assigned = { ...config, default_profile_id: 4 };
    expect(needsMonitoring(assigned)).toBe(false);
    expect(needsMonitoring(assigned, 1)).toBe(false);
  });
});
