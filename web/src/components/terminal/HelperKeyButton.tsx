import type { ComponentProps } from "react";
import { Button } from "@/components/ui/button";
import { describeKey, type HelperKey } from "./helperKeys";

// Use the same keycaps and accessible names in the editor and live keyboard.
export function HelperKeyButton({ shortcut, ...props }: ComponentProps<typeof Button> & { shortcut: HelperKey }) {
  const { name, label, description } = describeKey(shortcut);
  const title = description ? `${name}: ${description}` : name;
  const accessibleName = shortcut.label?.trim() || (name.startsWith("Ctrl+") ? title : name);
  return (
    <Button
      type="button"
      variant="secondary"
      aria-label={accessibleName}
      aria-description={accessibleName !== title ? description : undefined}
      title={title}
      className="h-11 min-w-11 touch-manipulation px-1.5 font-mono text-xs focus-visible:ring-inset"
      {...props}
    >
      {/^(⇧ )?[←↓↑→⌫]$/.test(label) ? <span className="text-base">{label}</span> : label}
    </Button>
  );
}
