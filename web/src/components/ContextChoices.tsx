import { useState } from "react";
import type { CatalogEntry } from "@/api/taskContext";
import { Input } from "@/components/ui/input";
import { Checkbox } from "@/components/ui/checkbox";

type Props = {
  items: (CatalogEntry & { owner_name?: string })[];
  selected: string[];
  onChange: (selection: string[]) => void;
  disabled?: boolean;
};

export function ContextChoices({ items, selected, onChange, disabled }: Props) {
  const [filter, setFilter] = useState("");
  const query = filter.trim().toLowerCase();
  const matches = items.filter((item) =>
    [item.display_name, item.name, item.description, item.kind, item.scope, item.owner_name ?? ""].some((value) =>
      value.toLowerCase().includes(query),
    ),
  );
  return (
    <div className="space-y-2">
      <Input
        type="search"
        aria-label="Filter additional context"
        placeholder="Find a skill or memory…"
        className="h-9"
        value={filter}
        onChange={(event) => setFilter(event.target.value)}
      />
      <div className="max-h-56 divide-y overflow-y-auto overscroll-contain rounded-md border">
        {matches.map((item) => (
          <label key={item.id} className="flex items-start gap-3 p-2.5 hover:bg-muted/40">
            <Checkbox
              className="mt-0.5"
              checked={selected.includes(item.id)}
              disabled={disabled}
              aria-label={`Select ${item.display_name}${item.owner_name && item.scope !== "global" ? " from " + item.owner_name : ""}`}
              onCheckedChange={(value) =>
                onChange(value === true ? [...selected, item.id] : selected.filter((id) => id !== item.id))
              }
            />
            <span className="min-w-0 [overflow-wrap:anywhere]">
              <span className="font-medium">{item.display_name}</span>
              <span className="ml-2 text-xs text-muted-foreground capitalize">
                {item.scope}{item.owner_name && item.scope !== "global" ? " · " + item.owner_name : ""} · {item.kind}
              </span>
              {item.description && (
                <span className="mt-0.5 block text-xs text-muted-foreground">{item.description}</span>
              )}
            </span>
          </label>
        ))}
        {!matches.length && <p className="p-3 text-muted-foreground">No matching skills or memories.</p>}
      </div>
    </div>
  );
}
