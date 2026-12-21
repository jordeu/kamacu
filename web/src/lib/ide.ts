import type { SettingEntry, Settings } from "@/api/settings";

export const editorLabels: Record<string, string> = {
  auto: "Automatic",
  none: "Not configured",
  vscode: "VS Code",
  cursor: "Cursor",
  windsurf: "Windsurf",
  jetbrains: "IntelliJ IDEA",
  pycharm: "PyCharm",
  goland: "GoLand",
  webstorm: "WebStorm",
  phpstorm: "PhpStorm",
  rubymine: "RubyMine",
  clion: "CLion",
  rider: "Rider",
  rustrover: "RustRover",
  datagrip: "DataGrip",
  dataspell: "DataSpell",
  zed: "Zed",
  custom: "Custom URL template",
};

export const jetBrainsProducts: Record<string, string> = {
  jetbrains: "IU", pycharm: "PY", goland: "GO", webstorm: "WS", phpstorm: "PS",
  rubymine: "RM", clion: "CL", rider: "RD", rustrover: "RR", datagrip: "DB", dataspell: "DS",
};

export function selectedEditor(entry?: SettingEntry) {
  return entry?.value === "auto" ? entry.detected?.[0] : entry?.value;
}

// Proxies may rewrite the Host header that the server sees. Require both
// sides to agree on a local desktop and give an explicit SSH host priority.
export function localEditor(settings: Settings | undefined, hostname: string) {
  const entry = settings?.ide_editor;
  const editor = selectedEditor(entry);
  if (!editor || !entry?.local_launch || settings?.ide_ssh_host?.value) return;
  if (!["localhost", "127.0.0.1", "[::1]"].includes(hostname)) return;
  if (entry.detected?.includes(editor)) return editor;
}

interface IDELinks {
  root?: string;
  file?: (path: string, line: number) => string;
  error?: string;
}

function encodePath(path: string) {
  return path.split("/").map(encodeURIComponent).join("/");
}

// Build links synchronously so that launching a desktop app stays within
// the click's user gesture. The browser's hostname can be a proxy or tunnel.
export function ideLinks(worktree: string, settings?: Settings): IDELinks {
  if (!worktree) return { error: "No worktree path available." };
  const editor = selectedEditor(settings?.ide_editor);
  const host = settings?.ide_ssh_host?.value ?? "";
  const template = settings?.ide_url_template?.value ?? "";
  const root = worktree.replace(/\/+$/, "") || "/";
  const folder = encodePath(root);
  const absolute = (file: string) => (folder === "/" ? "" : folder) + "/" + encodePath(file);

  if (host.length > 255 || (host && !/^([a-zA-Z0-9_][a-zA-Z0-9._-]*@)?[a-zA-Z0-9_][a-zA-Z0-9._-]*$/.test(host))) {
    return { error: "Check the SSH host for your editor." };
  }
  switch (editor) {
    case "vscode":
    case "cursor":
    case "windsurf":
    case "zed": {
      const prefix = !host ? editor + "://file"
        : editor === "zed" ? "zed://ssh/" + host
        : editor + "://vscode-remote/ssh-remote+" + host;
      return {
        root: prefix + folder,
        // VS Code distinguishes remote files from folders by this suffix.
        file: (file, line) => prefix + absolute(file) + ":" + line,
      };
    }
    case "custom": {
      if (!template) return { error: "Add a custom editor URL template." };
      if (template.includes("{host}") && !host) return { error: "Set an SSH host for this template." };
      if (host && !template.includes("{host}")) return { error: "Include {host} in the template or clear the SSH host." };
      // Validate at the navigation boundary too, including settings read
      // from an older database or changed through MCP.
      const scheme = /^([a-z][a-z0-9+.-]*):\/\//i.exec(template)?.[1].toLowerCase();
      if (
        !scheme || /^(javascript|vbscript|data|blob|file|http|https|ftp|about|shell|command)$/.test(scheme) ||
        new TextEncoder().encode(template).length > 2048 ||
        /[\s\\{}\p{Cc}]/u.test(template.replace(/\{(path|file|line|host)\}/g, "")) ||
        !/\{(path|file)\}/.test(template)
      ) return { error: "Check your custom editor URL template." };

      function expand(file?: string, line?: number) {
        const values: Record<string, string> = {
          path: folder, file: file ? absolute(file) : folder, line: line ? String(line) : "", host: encodeURIComponent(host),
        };
        // Drop the whole :line suffix for a folder. A single substitution
        // pass keeps placeholder-like characters in filenames literal.
        return (file ? template : template.replaceAll(":{line}", "")).replace(
          /\{(path|file|line|host)\}/g, (_, key) => values[key],
        );
      }
      const url = expand();
      if (!URL.canParse(url)) return { error: "Check your custom editor URL template." };
      return { root: url, file: template.includes("{file}") ? expand : undefined };
    }
    default: {
      if (!editor || !Object.hasOwn(jetBrainsProducts, editor)) return { error: "No editor configured." };
      if (host) {
        const [user, hostname] = host.includes("@") ? host.split("@") : ["", host];
        const product = jetBrainsProducts[editor];
        // Toolbox's SSH link targets a project, not a file in that project.
        return {
          root: "jetbrains://gateway/ssh/environment?h=" + hostname +
            (user ? "&u=" + user : "") + "&launchIde=true&ideHint=" + product +
            "&projectHint=" + encodeURIComponent(root),
        };
      }
      // Toolbox looks up an open/recent project by name. Its navigation
      // protocol uses relative paths and zero-based logical positions.
      const tool = editor === "jetbrains" ? "idea" : editor;
      const project = "jetbrains://" + tool + "/navigate/reference?project=" + encodeURIComponent(root.split("/").at(-1)!);
      return {
        root: project,
        file: (file, line) => project + "&path=" + encodeURIComponent(file) + ":" + (line - 1),
      };
    }
  }
}
