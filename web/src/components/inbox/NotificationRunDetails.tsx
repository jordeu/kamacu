import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { get } from "@/api/client";
import { Button } from "@/components/ui/button";
export function NotificationRunDetails({ id, label = "Processing details" }: { id: string; label?: string }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="mt-3 text-xs">
      <button className="text-left underline" aria-expanded={open} onClick={() => setOpen(!open)}>
        {label}
      </button>
      {open && <Details id={id} />}
    </div>
  );
}
function Details({ id }: { id: string }) {
  const [showInput, setShowInput] = useState(false);
  const q = useQuery({
    queryKey: ["notification-run", id],
    queryFn: () =>
      get<{
        status: string;
        activity_metrics?: {
          new_versions?: number;
          fetched?: number;
          changed?: number;
          unchanged?: number;
          fetched_bytes?: number;
          evidence_bytes?: number;
          github_requests?: number;
          decision_rounds?: number;
        };
        config: {
          profile?: { name: string; model: string };
          settings?: { revision: number };
        };
        snapshot: unknown;
        result: unknown;
        reads: unknown[];
        chunks?: {
          id: string;
          status: string;
          error: string;
          action_count: number;
          notification_count: number;
        }[];
      }>(`/api/notifications/batches/${id}`),
    refetchInterval: (q) =>
      ["queued", "running"].includes(q.state.data?.status ?? "") ? 5000 : false,
  });
  const input = useQuery({
    queryKey: ["notification-run-input", id],
    queryFn: () =>
      get<{ snapshot: unknown }>(`/api/notifications/batches/${id}?input=1`),
    enabled: showInput,
  });
  if (q.isPending) return <p>Loading processing details…</p>;
  if (q.error) return <p role="alert">{q.error.message}</p>;
  const chunks = q.data.chunks ?? [];
  return (
    <div className="mt-2 space-y-2 rounded border p-3">
      <p>
        Model: {q.data.config.profile?.name ?? "Historical run"}{" "}
        {q.data.config.profile?.model}
      </p>
      {chunks.length === 0 && (
        <p>
          {q.data.reads.length} read-only lookups. Rule IDs and source references
          are recorded with each decision.
        </p>
      )}
      {q.data.activity_metrics?.decision_rounds !== undefined && (
        <p>
          {q.data.activity_metrics.new_versions ?? 0} activity versions ·{" "}
          {q.data.activity_metrics.unchanged ?? 0} unchanged items ·{" "}
          {q.data.activity_metrics.github_requests ?? 0} GitHub requests ·{" "}
          {q.data.activity_metrics.decision_rounds} decision rounds.{" "}
          {Math.round((q.data.activity_metrics.evidence_bytes ?? 0) / 1024)} KB
          of current evidence, from{" "}
          {Math.round((q.data.activity_metrics.fetched_bytes ?? 0) / 1024)} KB
          of retrieved text.
        </p>
      )}
      {chunks.length > 0 ? (
        <ul aria-label="Chunk attempts" className="space-y-2">
          {chunks.map((chunk, index) => (
            <li key={chunk.id}>
              <NotificationRunDetails id={chunk.id} label={`Attempt ${index + 1} · ${chunk.status} · ${chunk.notification_count} notifications · ${chunk.action_count} Inbox actions`} />
              {chunk.error && <p className="break-words">{chunk.error}</p>}
            </li>
          ))}
        </ul>
      ) : (
        <pre className="max-h-96 overflow-auto whitespace-pre-wrap break-words">
          {JSON.stringify(q.data.result, null, 2)}
        </pre>
      )}
      <details>
        <summary>{chunks.length > 0 ? "Original batch lookup trace" : "Read-only lookup trace"}</summary>
        <pre className="max-h-96 overflow-auto whitespace-pre-wrap break-words">
          {JSON.stringify(q.data.reads, null, 2)}
        </pre>
      </details>
      <Button
        size="sm"
        variant="outline"
        onClick={() => setShowInput(!showInput)}
      >
        {showInput ? "Hide" : "Show"} frozen input
      </Button>
      {showInput && input.isPending && <p>Loading frozen input…</p>}
      {input.error && <p role="alert">{input.error.message}</p>}
      {showInput && input.data && (
        <pre className="max-h-96 overflow-auto whitespace-pre-wrap break-words">
          {JSON.stringify(input.data.snapshot, null, 2)}
        </pre>
      )}
    </div>
  );
}
