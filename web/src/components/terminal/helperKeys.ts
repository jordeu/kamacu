export const modifiers = ["Ctrl", "Alt", "Shift", "Super"] as const;
type Modifier = typeof modifiers[number];

export interface HelperKey {
  key: string;
  modifiers?: Modifier[];
  label?: string;
  sequence?: string;
}

const cursors: Record<string, string> = {
  Left: "D", Down: "B", Up: "A", Right: "C", Home: "H", End: "F",
};
const editing: Record<string, string> = {
  Escape: "\x1b", Tab: "\t", Enter: "\r", Space: " ", Backspace: "\x7f",
};
const numbered: Record<string, number> = {
  Insert: 2, Delete: 3, "Page up": 5, "Page down": 6,
  F5: 15, F6: 17, F7: 18, F8: 19, F9: 20, F10: 21, F11: 23, F12: 24,
};
const functionKeys: Record<string, string> = { F1: "P", F2: "Q", F3: "R", F4: "S" };
// The picker offers literal symbols as well as Shift on a US keyboard.
const symbols = "1234567890`-=[]\\;',./";
const shifted = "!@#$%^&*()~_+{}|:\"<>?";

export const keyGroups = {
  "Editing and navigation": [
    ...Object.keys(editing), ...Object.keys(cursors), "Insert", "Delete", "Page up", "Page down",
  ],
  Letters: [..."ABCDEFGHIJKLMNOPQRSTUVWXYZ"],
  "Numbers and symbols": [...symbols, ...shifted],
  "Function keys": Array.from({ length: 12 }, (_, i) => `F${i + 1}`),
};

const labels: Record<string, string> = {
  Backspace: "⌫", Left: "←", Down: "↓", Up: "↑", Right: "→",
};

// Hints describe the stock CLI bindings. They never determine the input.
const descriptions: Record<string, string> = {
  "Space": "toggle a selection in Claude Code",
  "Ctrl+C": "interrupt",
  "Ctrl+D": "end of input",
  "Ctrl+Z": "suspend",
  "Ctrl+L": "clear screen",
  "Ctrl+R": "search history",
  "Ctrl+B": "background task or tmux prefix",
  "Ctrl+A": "start of line",
  "Ctrl+E": "end of line",
  "Ctrl+U": "delete to start of line",
  "Ctrl+W": "delete previous word",
  "Ctrl+K": "delete to end of line",
  "Ctrl+Y": "paste deleted text",
  "Ctrl+G": "open external editor",
  "Ctrl+J": "new line",
  "Ctrl+T": "Codex transcript or Claude task list",
  "Ctrl+O": "Codex copy or Claude transcript",
  "Ctrl+S": "Codex history search or Claude prompt stash",
  "Ctrl+]": "skip a Codex question",
  "Ctrl+Left": "move back one word",
  "Ctrl+Right": "move forward one word",
  "Alt+P": "open the Claude Code model picker",
  "Alt+O": "toggle fast mode in Claude Code",
  "Alt+R": "toggle raw output in Codex",
  "Shift+Left": "open the next queued Codex question",
  "Shift+Right": "go back toward the main Codex prompt",
  "Shift+Up": "increase Codex reasoning effort",
  "Shift+Down": "decrease Codex reasoning effort",
  "Shift+Tab": "cycle modes or go to the previous tab",
  "Shift+Enter": "new line",
};

export function describeKey({ key, modifiers: mods = [], label }: HelperKey) {
  const custom = label?.trim();
  if (key === "Sequence") return { name: custom || "Custom sequence", label: custom || "Sequence" };
  if (!key) return { name: "New key", label: "New key" };
  const ordered = modifiers.filter((mod) => mods.includes(mod));
  const arrow = ["Left", "Right", "Up", "Down"].includes(key);
  const plainName = arrow ? `Arrow ${key.toLowerCase()}` : key;
  const name = ordered.length ? [...ordered, key].join("+") : plainName;
  const short = labels[key] ?? key;
  const caption = ordered.length === 1 && ordered[0] === "Shift"
    ? `⇧ ${short}` : [...ordered, short].join("+");
  return { name, label: custom || caption, description: descriptions[name] };
}

// Only unmodified cursor keys follow the mode chosen by the foreground TUI.
// Modified cursors always use CSI, even when plain arrows start with SS3.
export function helperKeyData({ key, modifiers: mods = [], sequence }: HelperKey, applicationMode: boolean): string {
  if (key === "Sequence") return decodeSequence(sequence ?? "") ?? "";
  const shift = mods.includes("Shift");
  const alt = mods.includes("Alt");
  const ctrl = mods.includes("Ctrl");
  const superKey = mods.includes("Super");
  const modifier = 1 + Number(shift) + 2 * Number(alt) + 4 * Number(ctrl) + 8 * Number(superKey);
  const suffix = modifier === 1 ? "" : `;${modifier}`;
  if (cursors[key] || functionKeys[key]) {
    const final = cursors[key] ?? functionKeys[key];
    if (suffix) return `\x1b[1${suffix}${final}`;
    return `\x1b${applicationMode || functionKeys[key] ? "O" : "["}${final}`;
  }
  if (numbered[key]) return `\x1b[${numbered[key]}${suffix}~`;
  if (key === "Tab" && modifier === 2) return "\x1b[Z";

  const character = editing[key] ?? key.toLowerCase();
  const prefix = alt ? "\x1b" : "";
  if (!superKey && !shift && ctrl) {
    if (key === "Space") return prefix + "\x00";
    // ASCII @ through _ map to the C0 controls (including Ctrl+] for Codex).
    if (/^[@-_]$/.test(key)) return prefix + String.fromCharCode(key.charCodeAt(0) - 64);
    if (key === "?") return prefix + "\x7f";
  }
  if (!superKey && !ctrl) {
    if (!shift) return prefix + character;
    if (key.length === 1) return prefix + (shifted[symbols.indexOf(key)] ?? key);
  }
  // CSI u keeps combinations such as Shift+Enter distinct from plain Enter.
  return `\x1b[${character.charCodeAt(0)};${modifier}u`;
}

// Keep escape sequences readable in the editor. Reject unknown or incomplete
// escapes instead of accidentally typing them into the shell. Stdin is UTF-8.
export function decodeSequence(text: string): string | null {
  if (!text || /\p{Cc}/u.test(text)) return null;
  const escapes: Record<string, string> = { e: "\x1b", r: "\r", n: "\n", t: "\t", "\\": "\\" };
  let result = "";
  for (let i = 0; i < text.length; i++) {
    if (text[i] !== "\\") {
      result += text[i];
      continue;
    }
    const escape = text[++i];
    if (escape === "x" && /^[0-7][\da-f]$/i.test(text.slice(i + 1, i + 3))) {
      result += String.fromCharCode(parseInt(text.slice(i + 1, i + 3), 16));
      i += 2;
    } else if (escapes[escape]) {
      result += escapes[escape];
    } else {
      return null;
    }
  }
  return result;
}
