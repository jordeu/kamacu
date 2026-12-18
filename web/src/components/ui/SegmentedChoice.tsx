import { useId } from "react";
import { cn } from "@/lib/utils";

/** One selection that changes a value rather than opening a tab panel. */
export function SegmentedChoice<T extends string>({
  label,
  value,
  options,
  onChange,
  disabled,
}: {
  label: string;
  value: T;
  options: { value: T; label: string }[];
  onChange: (value: T) => void;
  disabled?: boolean;
}) {
  const name = useId();
  return (
    <div role="radiogroup" aria-label={label} className="flex items-center rounded-lg bg-muted p-1">
      {options.map((option) => (
        <label key={option.value} className="relative flex-1">
          <input
            type="radio"
            className="peer absolute inset-0 size-full cursor-pointer opacity-0 disabled:cursor-default"
            name={name}
            value={option.value}
            checked={value === option.value}
            onChange={() => onChange(option.value)}
            disabled={disabled}
          />
          <span className={cn(
            "flex min-h-11 items-center justify-center rounded-md text-muted-foreground peer-checked:bg-background peer-checked:font-medium peer-checked:text-foreground peer-checked:shadow-sm peer-focus-visible:outline-2 peer-focus-visible:outline-ring peer-disabled:opacity-50 md:min-h-7",
            options.length > 2
              ? "px-1 text-center text-xs sm:whitespace-nowrap sm:px-3 sm:text-sm"
              : "whitespace-nowrap px-3 text-sm",
          )}>
            {option.label}
          </span>
        </label>
      ))}
    </div>
  );
}
