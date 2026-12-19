import { decodeSequence, keyGroups, modifiers, type HelperKey } from "./helperKeys";

const plain = (...keys: string[]): HelperKey[] => keys.map((key) => ({ key }));
const ctrl = (...keys: string[]): HelperKey[] => keys.map((key) => ({ key, modifiers: ["Ctrl"] }));
const shift = (...keys: string[]): HelperKey[] => keys.map((key) => ({ key, modifiers: ["Shift"] }));

// Lead with question navigation and confirmation on a phone. Keep shell
// editing and less frequent agent shortcuts a horizontal swipe away.
export const defaultRows: HelperKey[][] = [
  [
    ...plain("Escape", "Tab", "Left", "Down", "Up", "Right", "Enter", "Backspace"),
    ...plain("Delete", "Home", "End", "Page up", "Page down"),
    ...ctrl("Left", "Right", "A", "E", "W", "U", "K", "Y"),
  ],
  [
    ...shift("Left", "Right", "Tab"), ...plain("Space"), ...shift("Enter"),
    ...ctrl("C", "]"), ...shift("Up", "Down"),
    ...ctrl("T", "O", "R", "G", "J", "B", "S", "L", "D", "Z"),
  ],
];

export const layoutStorageKey = "kamacu.terminal.helperKeys.v1";
export const maxLabelLength = 24;
export const maxSequenceLength = 512;
const keys = new Set(Object.values(keyGroups).flat());

export function isValidKey(value: unknown): value is HelperKey {
  if (!value || typeof value !== "object") return false;
  const { key, modifiers: mods, label, sequence } = value as HelperKey;
  if (label !== undefined && (typeof label !== "string" || label.length > maxLabelLength || /\p{Cc}/u.test(label))) {
    return false;
  }
  if (key === "Sequence") {
    return Boolean(label?.trim()) && mods === undefined && typeof sequence === "string" &&
      sequence.length <= maxSequenceLength && decodeSequence(sequence) !== null;
  }
  if (!keys.has(key) || sequence !== undefined) return false;
  if (mods === undefined) return true;
  return Array.isArray(mods) && mods.every((mod) => modifiers.includes(mod)) && new Set(mods).size === mods.length;
}

export function readLayout(): HelperKey[][] {
  try {
    const saved = localStorage.getItem(layoutStorageKey);
    if (!saved) return defaultRows;
    const rows: unknown = JSON.parse(saved);
    if (
      Array.isArray(rows) && rows.length === defaultRows.length &&
      rows.every((row) => Array.isArray(row) && row.every(isValidKey)) &&
      rows.some((row) => row.length > 0)
    ) return rows;
  } catch {
    // A bad preference or a browser blocking storage must not break input.
  }
  return defaultRows;
}

export function saveLayout(rows: HelperKey[][]): boolean {
  try {
    if (rows === defaultRows) localStorage.removeItem(layoutStorageKey);
    else localStorage.setItem(layoutStorageKey, JSON.stringify(rows));
    return true;
  } catch {
    return false;
  }
}
