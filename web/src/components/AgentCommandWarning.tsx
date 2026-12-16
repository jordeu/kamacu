import { TriangleAlert } from "lucide-react";
import { useAgents } from "@/api/queries";
import type { Agent } from "@/api/types";
import { Button } from "@/components/ui/button";

/** Availability is advisory. The server checks again at launch. */
export function AgentCommandWarning({ agent }: { agent: Agent }) {
  const { isFetching, refetch } = useAgents();
  return (
    <div
      role="status"
      className="flex flex-wrap items-center gap-2 rounded-lg border border-amber-400/30 bg-amber-400/5 px-3 py-2 text-sm"
    >
      <TriangleAlert className="size-4 shrink-0 text-amber-400" />
      <p className="min-w-0 flex-1 basis-52 [overflow-wrap:anywhere]">
        Kamacu can’t find the command for {agent.name}. Install the CLI on the server or choose another
        agent.
      </p>
      <Button type="button" variant="outline" size="sm" onClick={() => refetch()} disabled={isFetching}>
        {isFetching ? "Checking…" : "Check again"}
      </Button>
    </div>
  );
}
