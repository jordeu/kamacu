import { cn } from "@/lib/utils";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import type { AgentStatusEntry } from "@/api/agents";
import { dotMeta } from "@/lib/agentStatus";

/** 8px status dot wrapped in a tooltip trigger span. The wrapper takes
 *  hover; the dot itself is non-interactive and never intercepts card
 *  click/drag (UI-SPEC) — no stopPropagation anywhere. */
export function StatusDot({
  entry,
  className,
}: {
  entry: Pick<
    AgentStatusEntry,
    "status" | "exitCode" | "stopRequested" | "monitor"
  >;
  className?: string;
}) {
  const { className: dotClassName, tooltip } = dotMeta(entry);
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span className={cn("inline-flex shrink-0", className)}>
          <span
            role="img"
            aria-label={`Agent status: ${tooltip.toLowerCase()}`}
            className={cn("size-2 rounded-full shrink-0", dotClassName)}
          />
        </span>
      </TooltipTrigger>
      <TooltipContent>{tooltip}</TooltipContent>
    </Tooltip>
  );
}
