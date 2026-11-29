import { useState } from "react";
import { AlarmClock } from "lucide-react";
import {
  SNOOZE_PRESETS,
  isFutureSnoozeTime,
  localDateTimeValue,
  parseCustomSnoozeTime,
  snoozeTime,
} from "@/lib/snooze";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
} from "@/components/ui/dropdown-menu";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from "@/components/ui/dialog";

export function SnoozeControl({
  label,
  description,
  until,
  disabled,
  compact = false,
  onChange,
}: {
  label: string;
  description: string;
  until?: string | number | null;
  disabled?: boolean;
  compact?: boolean;
  onChange: (until: Date | null) => Promise<unknown>;
}) {
  const [customOpen, setCustomOpen] = useState(false);
  const [customTime, setCustomTime] = useState("");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const snoozed = until != null;

  async function handleSnooze(next: Date | null) {
    setError("");
    if (next && !isFutureSnoozeTime(next)) {
      setError("Choose a future date and time.");
      return;
    }
    setSaving(true);
    try {
      await onChange(next);
      setCustomOpen(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Couldn’t update the snooze.");
    } finally {
      setSaving(false);
    }
  }

  return (
    <div
      className={snoozed ? "mt-1 flex flex-wrap items-center gap-1 text-xs" : "shrink-0"}
      onClick={(event) => event.stopPropagation()}
      onPointerDown={(event) => event.stopPropagation()}
      onKeyDown={(event) => event.stopPropagation()}
    >
      {snoozed ? (
        <>
          <span className="text-muted-foreground" title={new Date(until).toLocaleString()}>
            Until {new Date(until).toLocaleString(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" })}
          </span>
          <Button variant="ghost" size="sm" disabled={saving || disabled} onClick={() => handleSnooze(null)}>
            Reactivate
          </Button>
        </>
      ) : (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" size={compact ? "icon-sm" : "sm"} aria-label={label} title={label} disabled={saving || disabled}>
              <AlarmClock className="size-4" />
              {!compact && "Snooze"}
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            {SNOOZE_PRESETS.map((preset) => (
              <DropdownMenuItem key={preset} onSelect={() => handleSnooze(snoozeTime(preset))}>{preset}</DropdownMenuItem>
            ))}
            <DropdownMenuItem onSelect={() => {
              setError("");
              setCustomTime(localDateTimeValue(snoozeTime("In 1 hour")));
              setCustomOpen(true);
            }}>Custom...</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      )}
      {error && !customOpen && (
        <p role="alert" className="text-xs text-destructive">{error}</p>
      )}
      <Dialog open={customOpen} onOpenChange={setCustomOpen}>
        <DialogContent>
          <form
            className="grid gap-4"
            onSubmit={(event) => {
              event.preventDefault();
              const until = parseCustomSnoozeTime(customTime);
              if (!until) {
                setError("Choose a valid local date and time.");
                return;
              }
              handleSnooze(until);
            }}
          >
            <DialogHeader>
              <DialogTitle>{label}</DialogTitle>
              <DialogDescription>{description} Times use your local timezone.</DialogDescription>
            </DialogHeader>
            <label className="grid gap-2 text-sm">
              Reactivate at
              <Input type="datetime-local" required value={customTime} min={localDateTimeValue(new Date())} onChange={(event) => setCustomTime(event.target.value)} />
            </label>
            {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setCustomOpen(false)}>Cancel</Button>
              <Button type="submit" disabled={saving || disabled}>{saving ? "Snoozing…" : "Snooze"}</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  );
}
