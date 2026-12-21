import { useEffect, useId, useRef, useState } from "react";
import type { ReactNode } from "react";
import { ApiError } from "@/api/client";
import { useSaveSetting } from "@/api/settings";
import type { SettingEntry } from "@/api/settings";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";

interface SettingsFieldProps {
  settingKey: string;
  label: string;
  entry: SettingEntry;
  help: ReactNode;
  mono?: boolean;
  control?: "input" | "select" | "textarea";
  optionLabels?: Record<string, string>;
}

/**
 * One setting with the per-field commit state machine (SET-04):
 * - text inputs commit on blur and Enter; no request when the draft equals
 *   the saved value; Esc reverts the draft and keeps focus
 * - the select commits on change immediately
 * - success shows a 2s muted `Saved` flash; the response value becomes the
 *   new revert target (cache replace in useSaveSetting onSuccess)
 * - `Reset to default` renders only while the saved value differs from the
 *   default; click PUTs the default immediately, no confirmation
 * - a 4xx renders the server's canonical message verbatim inline (replacing
 *   the help line); network/5xx renders the fixed copy; the draft is never
 *   cleared and no other field's state is ever touched
 */
export function SettingsField({
  settingKey,
  label,
  entry,
  help,
  mono = false,
  control = "input",
  optionLabels,
}: SettingsFieldProps) {
  const id = useId();
  const save = useSaveSetting(settingKey);
  // Follow the server value while idle. Never overwrite newer typing when an
  // earlier save finishes or another tab refreshes the settings cache.
  const [edit, setDraft] = useState<string | null>(null);
  const draft = edit ?? entry.value;
  const [error, setError] = useState<string | null>(null);
  const [savedFlash, setSavedFlash] = useState(false);
  const flashTimer = useRef<number | null>(null);

  // Clear any pending Saved-flash timer on unmount.
  useEffect(
    () => () => {
      if (flashTimer.current !== null) window.clearTimeout(flashTimer.current);
    },
    [],
  );

  function commit(value: string) {
    save.mutate(value, {
      onSuccess: () => {
        setDraft(current => current === value ? null : current);
        setError(null);
        setSavedFlash(true);
        if (flashTimer.current !== null) {
          window.clearTimeout(flashTimer.current);
        }
        flashTimer.current = window.setTimeout(
          () => setSavedFlash(false),
          2000,
        );
      },
      onError: (err) => {
        if (err instanceof ApiError && err.status < 500) {
          // Canonical server copy, verbatim.
          setError(err.message);
        } else {
          setError(`Couldn't save. Try again.`);
        }
      },
    });
  }

  function commitDraft() {
    // Ignore blur after Escape or reset, even if a save is still running.
    if (edit === null) return;
    // The user may deliberately restore the old value during a save.
    if (!save.isPending && draft === entry.value) {
      setDraft(null);
      return;
    }
    // Same value already in flight (Enter then blur): don't double-send.
    if (save.isPending && save.variables === draft) return;
    commit(draft);
  }

  function handleKeyDown(e: React.KeyboardEvent<HTMLInputElement>) {
    if (e.key === "Enter") {
      commitDraft();
    } else if (e.key === "Escape") {
      // Revert to the last saved value, keep focus (field-level only).
      e.preventDefault();
      setDraft(null);
      setError(null);
    }
  }

  return (
    <div id={`setting-${settingKey}`} tabIndex={-1} className="flex scroll-mt-28 flex-col gap-1 rounded-md focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-ring">
      <div className="flex items-center gap-2">
        <Label htmlFor={id} className="text-sm font-medium">
          {label}
        </Label>
        {savedFlash && edit === null && (
          <span role="status" className="text-xs text-green-400">{`Saved`}</span>
        )}
        {entry.value !== entry.default && (
          <button
            type="button"
            className="ml-auto text-xs text-muted-foreground hover:text-foreground disabled:pointer-events-none disabled:opacity-50"
            disabled={save.isPending}
            onClick={() => {
              setDraft(null);
              commit(entry.default);
            }}
          >
            {`Reset to default`}
          </button>
        )}
      </div>
      {control === "select" ? (
        <Select
          value={draft}
          onValueChange={(value) => {
            setDraft(value);
            setError(null);
            commit(value);
          }}
        >
          <SelectTrigger id={id} className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {entry.options?.map((option) => (
              <SelectItem key={option} value={option}>
                {optionLabels?.[option] ?? option}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      ) : control === "textarea" ? (
        // Multi-line variant (PR review prompt): same commit-on-blur semantics
        // as the input (no request when the draft equals the saved value), but
        // Enter inserts a NEWLINE (a prompt is multi-line) — only Escape reverts.
        <Textarea
          id={id}
          value={draft}
          onChange={(e) => {
            setDraft(e.target.value);
            setError(null);
          }}
          onBlur={commitDraft}
          onKeyDown={(e) => {
            if (e.key === "Escape") {
              e.preventDefault();
              setDraft(null);
              setError(null);
            }
          }}
          className={cn("min-h-[80px]", mono && "font-mono")}
        />
      ) : (
        <Input
          id={id}
          value={draft}
          onChange={(e) => {
            setDraft(e.target.value);
            setError(null);
          }}
          onBlur={commitDraft}
          onKeyDown={handleKeyDown}
          className={cn(mono && "font-mono")}
        />
      )}
      {error !== null ? (
        <p role="alert" className="text-xs text-destructive">{error}</p>
      ) : (
        <p className="text-xs leading-relaxed text-muted-foreground">{help}</p>
      )}
    </div>
  );
}
