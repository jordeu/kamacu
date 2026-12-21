import { describe, expect, it } from "vitest";
import { ideLinks, localEditor, selectedEditor } from "./ide";

function links(editor: string, host = "", template = "", root = "/work/feature #7/") {
  return ideLinks(root, {
    ide_editor: { value: editor, default: "auto" },
    ide_ssh_host: { value: host, default: "" },
    ide_url_template: { value: template, default: "" },
  });
}

describe("Open in IDE", () => {
  it("uses the highest-priority installation by default, and only launches on the local desktop", () => {
    const entry = { value: "auto", default: "auto", detected: ["pycharm", "vscode"], local_launch: true };
    const settings = { ide_editor: entry };
    expect(selectedEditor(entry)).toBe("pycharm");
    expect(ideLinks("/project", settings).root).toBe("jetbrains://pycharm/navigate/reference?project=project");
    expect(localEditor(settings, "localhost")).toBe("pycharm");
    expect(localEditor(settings, "127.0.0.1")).toBe("pycharm");
    expect(localEditor(settings, "home-server")).toBeUndefined();
    expect(localEditor({ ide_editor: { ...entry, local_launch: false } }, "localhost")).toBeUndefined();
    const remote = { ...settings, ide_ssh_host: { value: "home", default: "" } };
    expect(localEditor(remote, "localhost")).toBeUndefined();
    expect(ideLinks("/project", remote).root).toContain("ideHint=PY");
    entry.value = "vscode";
    expect(localEditor(settings, "[::1]")).toBe("vscode");
    entry.value = "zed";
    expect(localEditor(settings, "localhost")).toBeUndefined();
    expect(ideLinks("/project", settings).root).toBe("zed://file/project");
    expect(links("auto").error).toBe("No editor configured.");
  });

  it.each(["vscode", "cursor", "windsurf", "zed"])("opens local folders and lines in %s", (editor) => {
    const { root, file } = links(editor);
    expect(root).toBe(editor + "://file/work/feature%20%237");
    expect(file!("src/ü + ?&%:1.ts", 27)).toBe(root + "/src/%C3%BC%20%2B%20%3F%26%25%3A1.ts:27");
  });

  it.each(["vscode", "cursor", "windsurf"])("uses %s's remote authority and marks even extensionless files as files", (editor) => {
    const { root, file } = links(editor, "dev@build-box");
    expect(root).toBe(editor + "://vscode-remote/ssh-remote+dev@build-box/work/feature%20%237");
    expect(file!("Makefile", 1)).toBe(root + "/Makefile:1");
  });

  it("uses Zed's SSH route", () => {
    const { root, file } = links("zed", "lab");
    expect(root).toBe("zed://ssh/lab/work/feature%20%237");
    expect(file!("src/cache.rs", 9)).toBe(root + "/src/cache.rs:9");
  });

  it.each([["jetbrains", "idea", "IU"], ["goland", "goland", "GO"], ["webstorm", "webstorm", "WS"], ["pycharm", "pycharm", "PY"]])(
    "uses the project name and zero-based line locally, and an absolute project path over SSH for %s",
    (editor, tool, product) => {
      const { root, file } = links(editor);
      expect(root).toBe("jetbrains://" + tool + "/navigate/reference?project=feature%20%237");
      expect(file!("src/a&b.go", 1)).toBe(root + "&path=src%2Fa%26b.go:0");
      const remote = links(editor, "dev@lab");
      expect(remote.root).toBe("jetbrains://gateway/ssh/environment?h=lab&u=dev&launchIde=true&ideHint=" +
        product + "&projectHint=%2Fwork%2Ffeature%20%237");
      expect(remote.file).toBeUndefined();
      expect(links(editor, "lab").root).not.toContain("&u=");
    },
  );

  it("expands every placeholder once and omits the colon and line for a folder", () => {
    const template = "editor://open?host={host}&root={path}&file={file}:{line}&again={line}";
    const { root, file } = links("custom", "me@dev", template);
    expect(root).toBe("editor://open?host=me%40dev&root=/work/feature%20%237&file=/work/feature%20%237&again=");
    expect(file!("a/{host}&x.ts", 5)).toBe("editor://open?host=me%40dev&root=/work/feature%20%237&file=/work/feature%20%237/a/%7Bhost%7D%26x.ts:5&again=5");
    expect(links("custom", "", "editor://open?root={path}").file).toBeUndefined();
  });

  it("asks for configuration instead of silently opening the wrong machine", () => {
    for (const result of [
      ideLinks("/work"), links("none"), links("unrecognized"), links("custom"),
      links("zed", "host/other"), links("custom", "", "editor://{host}{path}"),
      links("custom", "lab", "editor://file{file}"), links("vscode", "", "", ""),
    ]) {
      expect(result.error).toBeTruthy();
      expect(result.root).toBeUndefined();
      expect(result.file).toBeUndefined();
    }
  });

  it.each([
    "javascript:alert('{path}')", "JaVaScRiPt://x/{file}", "data://{path}", "file://{file}",
    "https://example.com/{file}", "bad scheme://{file}", "//example.com/{path}",
    "editor://no-path", "editor://file{file}:{typo}", "editor://file{file}\n", "{file}://{path}",
  ])("rejects invalid or unsafe templates at launch: %s", (template) => {
    expect(links("custom", "", template).root).toBeUndefined();
  });
});
