import { useState } from "react";
import { RefreshCw } from "lucide-react";
import { notifySettingsChanged, useSettings, type Settings } from "@/api/settings";
import { Button } from "@/components/ui/button";
import { editorLabels, jetBrainsProducts, localEditor, selectedEditor } from "@/lib/ide";
import { SettingsField } from "./SettingsField";

export function IDESection({ settings }: { settings: Settings }) {
  const { refetch, isFetching } = useSettings();
  const [scanned, setScanned] = useState(false);
  const entry = settings.ide_editor;
  const detected = entry.detected ?? [];
  const editor = selectedEditor(entry);
  const toolbox = editor && Object.hasOwn(jetBrainsProducts, editor)
    && !localEditor(settings, globalThis.location?.hostname ?? "");
  const labels = { ...editorLabels };
  if (detected.length) {
    labels.auto = `Automatic (${labels[detected[0]]})`;
    for (const id of detected) labels[id] += " · detected";
  }
  const choices = [...new Set(["auto", ...detected, ...(entry.options ?? [])])];
  return (
    <section
      id="open-in-ide"
      tabIndex={-1}
      className="grid min-w-0 scroll-mt-28 gap-4 border-t pt-5 focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-ring"
    >
      <div>
        <div className="flex items-center justify-between gap-2">
          <h2 className="text-lg font-semibold">Open in IDE</h2>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={isFetching}
            onClick={() => {
              setScanned(false);
              void refetch().then(({ isSuccess }) => {
                if (isSuccess) {
                  setScanned(true);
                  notifySettingsChanged();
                }
              });
            }}
          >
            <RefreshCw className={isFetching ? "animate-spin" : ""} /> Detect
          </Button>
        </div>
        <p className="mt-1 text-sm" role="status">
          {scanned && !isFetching && "Scan complete. "}
          {detected.length
            ? `Found ${new Intl.ListFormat("en").format(detected.map(id => editorLabels[id]))} on the Kamacu server.`
            : "No editor detected on the Kamacu server."}
        </p>
        <p className="mt-1 text-sm text-muted-foreground">
          Diff uses the automatic choice unless you pick an editor. This setting applies to all projects and devices.
        </p>
      </div>
      <SettingsField
        settingKey="ide_editor"
        entry={{ ...entry, options: choices }}
        control="select"
        optionLabels={labels}
        label="Preferred editor"
        help={toolbox
          ? "Toolbox finds local projects by folder name. Open each worktree once in the IDE first. Over SSH, Toolbox opens the project only."
          : "You can also choose an editor installed on the device running your browser."}
      />
      {editor !== "none" && (
        <SettingsField
          settingKey="ide_ssh_host"
          entry={settings.ide_ssh_host}
          label="SSH host (optional)"
          mono
          help="Leave blank if the worktree is local. For a remote server, use an SSH alias or user@host that works from this device."
        />
      )}
      {editor === "custom" && (
        <SettingsField
          settingKey="ide_url_template"
          entry={settings.ide_url_template}
          label="Editor URL template"
          mono
          help={<>
            Try <code>vscode-insiders://file{"{file}:{line}"}</code>. Use <code>{"{path}"}</code> for the worktree,
            {" "}<code>{"{file}"}</code> for the absolute file or worktree, <code>{"{line}"}</code> for the line
            and <code>{"{host}"}</code> for the SSH host. Omit <code>{"{file}"}</code> for project-only links.
          </>}
        />
      )}
    </section>
  );
}
