import { afterEach, describe, expect, it, vi } from "vitest";
import { decodeSequence, describeKey, helperKeyData, keyGroups, type HelperKey } from "./helperKeys";
import { defaultRows, isValidKey, layoutStorageKey, readLayout, saveLayout } from "./helperKeyboardLayout";

const defaults = new Map(defaultRows.flat().map((key) => [describeKey(key).name, key]));

describe("terminal helper input", () => {
  it.each([
    ["Arrow up", "A"],
    ["Arrow down", "B"],
    ["Arrow right", "C"],
    ["Arrow left", "D"],
    ["Home", "H"],
    ["End", "F"],
  ])("encodes %s for shells and application cursor mode", (key, code) => {
    expect(helperKeyData(defaults.get(key)!, false)).toBe(`\x1b[${code}`);
    expect(helperKeyData(defaults.get(key)!, true)).toBe(`\x1bO${code}`);
  });

  it.each([
    ["Escape", "\x1b"], ["Tab", "\t"], ["Shift+Tab", "\x1b[Z"],
    ["Enter", "\r"], ["Shift+Enter", "\x1b[13;2u"], ["Space", " "],
    ["Backspace", "\x7f"], ["Delete", "\x1b[3~"], ["Page up", "\x1b[5~"], ["Page down", "\x1b[6~"],
    ["Shift+Left", "\x1b[1;2D"], ["Shift+Right", "\x1b[1;2C"],
    ["Shift+Up", "\x1b[1;2A"], ["Shift+Down", "\x1b[1;2B"],
    ["Ctrl+Left", "\x1b[1;5D"], ["Ctrl+Right", "\x1b[1;5C"],
    ["Ctrl+]", "\x1d"], ["Ctrl+J", "\n"], ["Ctrl+T", "\x14"], ["Ctrl+O", "\x0f"],
  ])("sends the default %s in either cursor mode", (name, data) => {
    for (const applicationMode of [true, false]) {
      expect(helperKeyData(defaults.get(name)!, applicationMode)).toBe(data);
    }
  });

  it("uses control bytes for all Ctrl+letter shortcuts", () => {
    for (const key of keyGroups.Letters) {
      expect(helperKeyData({ key, modifiers: ["Ctrl"] }, false)).toBe(String.fromCharCode(key.charCodeAt(0) - 64));
    }
  });

  it.each<[HelperKey, string]>([
    [{ key: "P", modifiers: ["Alt"] }, "\x1bp"],
    [{ key: "C", modifiers: ["Alt", "Ctrl"] }, "\x1b\x03"],
    [{ key: "Up", modifiers: ["Alt"] }, "\x1b[1;3A"],
    [{ key: "Right", modifiers: ["Ctrl", "Alt", "Shift"] }, "\x1b[1;8C"],
    [{ key: "End", modifiers: ["Super"] }, "\x1b[1;9F"],
    [{ key: "Space", modifiers: ["Ctrl"] }, "\x00"],
    [{ key: "Tab", modifiers: ["Ctrl"] }, "\x1b[9;5u"],
    [{ key: "Enter", modifiers: ["Alt"] }, "\x1b\r"],
    [{ key: "V", modifiers: ["Shift", "Ctrl"] }, "\x1b[118;6u"],
    [{ key: "Backspace", modifiers: ["Alt"] }, "\x1b\x7f"],
    [{ key: "Delete", modifiers: ["Ctrl"] }, "\x1b[3;5~"],
    [{ key: "1", modifiers: ["Shift"] }, "!"],
    [{ key: "A", modifiers: ["Shift"] }, "A"],
    [{ key: "A" }, "a"],
    [{ key: "?" }, "?"],
    [{ key: "F2" }, "\x1bOQ"],
    [{ key: "F4", modifiers: ["Shift"] }, "\x1b[1;2S"],
    [{ key: "F7" }, "\x1b[18~"],
    [{ key: "F12", modifiers: ["Alt"] }, "\x1b[24;3~"],
    [{ key: "Sequence", label: "Editor", sequence: "\\x18\\x05" }, "\x18\x05"],
  ])("encodes %j", (key, data) => {
    expect(isValidKey(key)).toBe(true);
    expect(helperKeyData(key, false)).toBe(data);
  });

  it("uses the key definition even when the user gives it a new label", () => {
    const key: HelperKey = { key: "Left", modifiers: ["Shift"], label: "Question" };
    expect(describeKey(key)).toMatchObject({ name: "Shift+Left", label: "Question" });
    expect(helperKeyData(key, true)).toBe("\x1b[1;2D");
  });

  it("decodes literal text and explicit escapes once, without appending Enter", () => {
    expect(decodeSequence("café 🚀\\e[1;2D\\r\\n\\t\\\\x03\\x00\\x7F")).toBe("café 🚀\x1b[1;2D\r\n\t\\x03\x00\x7f");
    for (const invalid of ["", "\\x", "\\x1", "\\xff", "\\xzz", "x\\", "x\\a", "\n"]) {
      expect(decodeSequence(invalid)).toBeNull();
    }
  });
});

describe("helper keyboard preferences", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("offers a working key for every item in the picker and unique defaults", () => {
    for (const key of Object.values(keyGroups).flat()) {
      expect(isValidKey({ key })).toBe(true);
      expect(helperKeyData({ key }, false)).toBeTruthy();
    }
    expect(defaultRows.flat().every(isValidKey)).toBe(true);
    expect(defaults.size).toBe(defaultRows.flat().length);
  });

  it("persists a custom layout, including an empty row, and removes the preference on reset", () => {
    const storage = new Map<string, string>();
    vi.stubGlobal("localStorage", {
      getItem: (key: string) => storage.get(key),
      setItem: (key: string, value: string) => storage.set(key, value),
      removeItem: (key: string) => storage.delete(key),
    });
    const rows: HelperKey[][] = [[], [{ key: "F1" }, { key: "End", modifiers: ["Alt"] }, { key: "Sequence", label: "Esc twice", sequence: "\\e\\e" }]];
    expect(saveLayout(rows)).toBe(true);
    expect(readLayout()).toEqual(rows);
    expect(saveLayout(defaultRows)).toBe(true);
    expect(storage.has(layoutStorageKey)).toBe(false);
    expect(readLayout()).toBe(defaultRows);
  });

  it("falls back to usable defaults for damaged or stale preferences", () => {
    for (const raw of ["{", "null", "[[],[]]", "[{}]", "[[],[null]]", ...[
      { key: "constructor" }, { key: "Tab", modifiers: ["bad"] }, { key: "Right", modifiers: ["Alt", "Alt"] },
      { key: "Sequence", label: "Wrong", sequence: "\\x1" }, { key: "Sequence", sequence: "\\e" },
      { key: "Left", label: 5 }, { key: "Enter", sequence: "hidden" },
    ].map((key) => JSON.stringify([[key], []]))]) {
      vi.stubGlobal("localStorage", { getItem: () => raw });
      expect(readLayout()).toBe(defaultRows);
    }
  });

  it("survives blocked browser storage and reports a failed save", () => {
    const blocked = () => { throw new Error("blocked"); };
    vi.stubGlobal("localStorage", { getItem: blocked, setItem: blocked });
    expect(readLayout()).toBe(defaultRows);
    expect(saveLayout([[{ key: "Tab" }], []])).toBe(false);
  });
});
