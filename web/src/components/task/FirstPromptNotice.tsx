import { useState } from "react";
import { Check, Loader2, TriangleAlert, X } from "lucide-react";
import type { TermSession } from "@/api/sessions";
import { Button } from "@/components/ui/button";

const states = {
  pending:
    "Waiting for the agent to accept the description. Check the terminal for any setup questions.",
  delivered: "Description sent. The agent has started working.",
  not_ready: "Description not sent. Once the agent is ready, choose Agent actions → Send description.",
  uncertain: "Delivery unconfirmed. Check the terminal before sending the description again.",
};

export function FirstPromptNotice({
  delivery,
}: {
  delivery: NonNullable<TermSession["prompt_delivery"]> | "pending";
}) {
  const [dismissed, setDismissed] = useState(false);
  if (dismissed) return null;

  const warning = delivery === "not_ready" || delivery === "uncertain";
  return (
    <div
      role={warning ? "alert" : "status"}
      className="mb-2 flex shrink-0 items-center gap-2 rounded-lg border bg-card px-3 py-1.5 text-sm"
    >
      {warning ? (
        <TriangleAlert className="size-4 shrink-0 text-amber-400" />
      ) : delivery === "pending" ? (
        <Loader2 className="size-4 shrink-0 animate-spin motion-reduce:animate-none" />
      ) : (
        <Check className="size-4 shrink-0 text-green-400" />
      )}
      <span className="flex-1">{states[delivery]}</span>
      {delivery !== "pending" && (
        <Button
          size="icon-sm"
          variant="ghost"
          aria-label="Dismiss description status"
          onClick={() => setDismissed(true)}
        >
          <X />
        </Button>
      )}
    </div>
  );
}
