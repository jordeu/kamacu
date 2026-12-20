import { useEffect, useState } from "react";
import { Check, Copy } from "lucide-react";
import { Button } from "@/components/ui/button";

export function CopyPath({
  path,
  target = "worktree",
}: {
  path: string;
  target?: "worktree" | "project folder";
}) {
  const [state, setState] = useState<"idle" | "copied" | "manual">("idle");
  useEffect(() => {
    if (state !== "copied") return;
    const reset = window.setTimeout(() => setState("idle"), 2000);
    return () => window.clearTimeout(reset);
  }, [state]);

  if (state === "manual") {
    return (
      <input
        readOnly
        autoFocus
        value={path}
        aria-label={target === "project folder" ? "Project folder path" : "Worktree path"}
        className="w-40 min-w-0 rounded border bg-card p-1 font-mono text-xs"
        onFocus={(event) => event.currentTarget.select()}
        onBlur={() => setState("idle")}
      />
    );
  }
  return (
    <Button
      type="button"
      variant="ghost"
      size="xs"
      className="text-muted-foreground"
      data-local-only=""
      aria-label={state === "copied" ? "Copied" : `Copy path to ${target}`}
      title={`Copy ${target} path`}
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(path);
          setState("copied");
        } catch {
          setState("manual");
        }
      }}
    >
      {state === "copied" ? <Check /> : <Copy />}
      <span role="status" className={state === "copied" ? undefined : "max-md:sr-only"}>
        {state === "copied" ? "Copied" : "Copy path"}
      </span>
    </Button>
  );
}
