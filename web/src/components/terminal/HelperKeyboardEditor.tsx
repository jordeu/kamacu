import { useId, useLayoutEffect, useRef, useState } from "react";
import { ArrowDown, ArrowLeft, ArrowLeftToLine, ArrowRight, ArrowUp, Plus, Trash2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { HelperKeyButton } from "./HelperKeyButton";
import { decodeSequence, describeKey, keyGroups, modifiers, type HelperKey } from "./helperKeys";
import { defaultRows, isValidKey, maxLabelLength, maxSequenceLength } from "./helperKeyboardLayout";

export function HelperKeyboardEditor({ initialRows, onSave }: {
  initialRows: HelperKey[][];
  onSave: (rows: HelperKey[][]) => boolean;
}) {
  const [rows, setRows] = useState(initialRows);
  const [selection, select] = useState({ row: initialRows[0].length ? 0 : 1, index: 0 });
  const { row, index } = selection;
  const [failed, setFailed] = useState(false);
  const selected = rows[row][index];
  const selectedButton = useRef<HTMLButtonElement>(null);
  const empty = rows.every((keys) => !keys.length);
  const unfinished = rows
    .map((keys, row) => ({ row, index: keys.findIndex((key) => !isValidKey(key)) }))
    .find(({ index }) => index !== -1);

  useLayoutEffect(() => {
    selectedButton.current?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [selection]);

  function add(target: number) {
    setRows(rows.map((keys, r) => r === target ? [{ key: "" }, ...keys] : keys));
    select({ row: target, index: 0 });
  }

  function move(targetRow: number, targetIndex: number) {
    const next = rows.map((keys) => [...keys]);
    next[row].splice(index, 1);
    next[targetRow].splice(targetIndex, 0, selected);
    setRows(next);
    select({ row: targetRow, index: targetIndex });
  }

  function remove() {
    const next = rows.map((keys, r) => r === row ? keys.toSpliced(index, 1) : keys);
    setRows(next);
    select(next[row].length
      ? { row, index: Math.min(index, next[row].length - 1) }
      : { row: 1 - row, index: 0 });
  }

  function reset() {
    setRows(defaultRows);
    select({ row: 0, index: 0 });
  }

  function update(value: HelperKey) {
    setRows(rows.with(row, rows[row].with(index, value)));
  }

  return (
    <DialogContent className="grid-cols-1 gap-3 sm:max-w-lg">
      <DialogHeader>
        <DialogTitle>Customize keyboard</DialogTitle>
        <DialogDescription>
          Tap a key to edit it or + to add one. This layout applies to all terminals in this browser.
        </DialogDescription>
      </DialogHeader>
      <div className="min-w-0 space-y-1">
        {rows.map((keys, r) => (
          <div key={r} className="flex items-center gap-1" role="group" aria-label={`Edit row ${r + 1}`}>
            <Button
              type="button" variant="outline" size="icon" className="size-11"
              aria-label={`Add key to row ${r + 1}`} title={`Add key to row ${r + 1}`}
              onClick={() => add(r)}
            >
              <Plus />
            </Button>
            <div className="flex min-w-0 gap-1 overflow-x-auto">
              {keys.map((key, i) => {
                const active = r === row && i === index;
                return (
                  <HelperKeyButton
                    key={i}
                    ref={active ? selectedButton : null}
                    shortcut={key}
                    variant={active ? "default" : "secondary"}
                    aria-pressed={active}
                    aria-invalid={!active && !isValidKey(key)}
                    onClick={() => select({ row: r, index: i })}
                  />
                );
              })}
            </div>
          </div>
        ))}
      </div>
      {selected && (
        <>
          <div className="flex items-center justify-between gap-1" role="group" aria-label="Arrange selected key">
            <Button
              type="button" size="icon" variant="outline" disabled={!index}
              aria-label="Move to start" title="Move to start" onClick={() => move(row, 0)}
            >
              <ArrowLeftToLine />
            </Button>
            <Button
              type="button" size="icon" variant="outline" disabled={!index}
              aria-label="Move left" title="Move left" onClick={() => move(row, index - 1)}
            >
              <ArrowLeft />
            </Button>
            <Button
              type="button" size="icon" variant="outline" disabled={index === rows[row].length - 1}
              aria-label="Move right" title="Move right" onClick={() => move(row, index + 1)}
            >
              <ArrowRight />
            </Button>
            <Button
              type="button" size="sm" variant="outline" className="gap-1 px-1 sm:px-2"
              aria-label={`Move to row ${2 - row}`} onClick={() => move(1 - row, 0)}
            >
              {row ? <ArrowUp /> : <ArrowDown />} Row {2 - row}
            </Button>
            <Button
              type="button" size="icon" variant="destructive" className="ml-auto"
              aria-label="Remove key" title="Remove key" onClick={remove}
            >
              <Trash2 />
            </Button>
          </div>
          <KeyEditor value={selected} onChange={update} />
        </>
      )}
      {empty && <p>Add at least one key.</p>}
      {unfinished && isValidKey(selected) && (
        <Button type="button" variant="link" onClick={() => select(unfinished)}>
          Finish the key in row {unfinished.row + 1}
        </Button>
      )}
      {failed && (
        <p role="alert" className="text-sm text-destructive">
          Couldn’t save this layout. Check browser storage and try again.
        </p>
      )}
      <DialogFooter className="flex-row items-center">
        <Button type="button" variant="ghost" className="mr-auto" aria-label="Reset to defaults" onClick={reset}>
          Reset
        </Button>
        <DialogClose asChild><Button type="button" variant="outline">Cancel</Button></DialogClose>
        <Button type="button" disabled={empty || !!unfinished} onClick={() => { if (!onSave(rows)) setFailed(true); }}>
          Save
        </Button>
      </DialogFooter>
    </DialogContent>
  );
}

function KeyEditor({ value, onChange }: { value: HelperKey; onChange: (value: HelperKey) => void }) {
  const sequenceHelp = useId();
  const custom = value.key === "Sequence";
  const invalidSequence = custom && !!value.sequence && decodeSequence(value.sequence) === null;
  const { label, description } = describeKey({ ...value, label: undefined });
  return (
    <div className="min-w-0 space-y-3 border-t border-border pt-3">
      <label className="grid gap-1">
        Key
        <select
          className="h-11 w-full min-w-0 rounded-lg border border-input bg-card px-2 md:h-9"
          value={value.key}
          onChange={(event) => {
            const key = event.target.value;
            onChange(key === "Sequence"
              ? { key, label: value.label, sequence: "" }
              : { key, label: value.label, modifiers: value.modifiers });
          }}
        >
          <option value="" disabled>Choose a key</option>
          <option value="Sequence">Custom sequence</option>
          {Object.entries(keyGroups).map(([group, keys]) => (
            <optgroup key={group} label={group}>
              {keys.map((key) => <option key={key} value={key}>{key}</option>)}
            </optgroup>
          ))}
        </select>
      </label>
      {custom ? (
        <div className="grid gap-1">
          <label className="grid gap-1">
            Sequence
            <Input
              className="h-11 font-mono md:h-9"
              value={value.sequence ?? ""}
              onChange={(event) => onChange({ ...value, sequence: event.target.value })}
              aria-invalid={invalidSequence}
              aria-describedby={sequenceHelp}
              autoCapitalize="off" autoCorrect="off" spellCheck={false} autoComplete="off"
              required
              maxLength={maxSequenceLength}
              placeholder={"\\x18\\x05"}
            />
          </label>
          <span id={sequenceHelp} className="text-xs text-muted-foreground">
            Enter text or use <code>{"\\e"}</code> for Esc, <code>{"\\r"}</code> for Enter,{" "}
            <code>{"\\n"}</code> for newline, <code>{"\\t"}</code> for Tab,{" "}
            <code>{"\\\\"}</code> for backslash or <code>{"\\x00"}</code>–<code>{"\\x7f"}</code> for ASCII.
          </span>
        </div>
      ) : (
        <div className="flex gap-1" role="group" aria-label="Modifiers">
          {modifiers.map((mod) => {
            const current = value.modifiers ?? [];
            const active = current.includes(mod);
            return (
              <Button
                key={mod} type="button" className="flex-1 px-1"
                aria-pressed={active} variant={active ? "default" : "outline"}
                onClick={() => onChange({ ...value, modifiers: active ? current.filter((m) => m !== mod) : [...current, mod] })}
              >{mod}</Button>
            );
          })}
        </div>
      )}
      <label className="grid gap-1">
        {custom ? "Button label" : "Button label (optional)"}
        <Input
          className="h-11 md:h-9"
          value={value.label ?? ""}
          placeholder={label}
          required={custom}
          maxLength={maxLabelLength}
          onChange={(event) => onChange({ ...value, label: event.target.value })}
        />
      </label>
      {!custom && (
        <p className="min-h-10 text-sm text-muted-foreground">
          {description ? description[0].toUpperCase() + description.slice(1) + "." : "Tap one or more modifiers to build a shortcut."}
        </p>
      )}
      {invalidSequence && (
        <p role="alert" className="text-sm text-destructive">Check the escape codes in this sequence.</p>
      )}
    </div>
  );
}
