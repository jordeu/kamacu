import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Settings2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog, DialogTrigger } from "@/components/ui/dialog";
import { HelperKeyButton } from "./HelperKeyButton";
import { helperKeyData, type HelperKey } from "./helperKeys";
import { layoutStorageKey, readLayout, saveLayout } from "./helperKeyboardLayout";
import { HelperKeyboardEditor } from "./HelperKeyboardEditor";

export function HelperKeyboard({ id, disabled, applicationCursorKeys, onInput }: {
  id: string;
  disabled: boolean;
  applicationCursorKeys: () => boolean;
  onInput: (data: string) => void;
}) {
  const [rows, setRows] = useState(readLayout);
  const [editing, setEditing] = useState(false);
  const keyboard = useRef<HTMLDivElement>(null);

  // Newly added keys are placed at the start, even if the user was looking
  // at the far end of a row when they opened the editor.
  useLayoutEffect(() => {
    keyboard.current?.querySelectorAll('[role="group"]').forEach((row) => { row.scrollLeft = 0; });
  }, [rows]);

  // Other terminals can stay mounted in hidden tabs. The native storage
  // event only fires in other windows, so notify this one on save too.
  useEffect(() => {
    const refresh = () => setRows(readLayout());
    const onStorage = (event: StorageEvent) => {
      if (!event.key || event.key === layoutStorageKey) refresh();
    };
    window.addEventListener("storage", onStorage);
    window.addEventListener(layoutStorageKey, refresh);
    return () => {
      window.removeEventListener("storage", onStorage);
      window.removeEventListener(layoutStorageKey, refresh);
    };
  }, []);

  function save(next: HelperKey[][]) {
    if (!saveLayout(next)) return false;
    window.dispatchEvent(new Event(layoutStorageKey));
    setEditing(false);
    return true;
  }

  const visibleRows = rows.filter((row) => row.length);
  return (
    <Dialog open={editing} onOpenChange={setEditing}>
      <div
        ref={keyboard}
        id={id}
        role="group"
        aria-label="Terminal helper keyboard"
        className="max-h-[40%] shrink-0 overflow-y-auto overscroll-contain border-t border-border bg-background p-1"
      >
        <p className="px-1 text-xs text-muted-foreground md:hidden">Swipe rows for more keys</p>
        {visibleRows.map((row, index) => (
          <div key={index} className="flex items-center gap-1">
            <div
              role="group"
              aria-label={`Key row ${index + 1}`}
              className="flex min-w-0 flex-1 gap-1 overflow-x-auto py-1"
            >
              {row.map((key, position) => (
                <HelperKeyButton
                  key={position}
                  shortcut={key}
                  disabled={disabled}
                  // Preserve xterm focus and the native keyboard on touch/mouse.
                  onPointerDown={(event) => event.preventDefault()}
                  onClick={() => onInput(helperKeyData(key, applicationCursorKeys()))}
                />
              ))}
            </div>
            {index === visibleRows.length - 1 && (
              <DialogTrigger asChild>
                <Button
                  type="button"
                  variant="outline"
                  size="icon"
                  className="size-11"
                  aria-label="Customize helper keyboard"
                  title="Customize helper keyboard"
                >
                  <Settings2 />
                </Button>
              </DialogTrigger>
            )}
          </div>
        ))}
      </div>
      {editing && <HelperKeyboardEditor initialRows={rows} onSave={save} />}
    </Dialog>
  );
}
