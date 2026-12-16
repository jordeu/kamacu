import { ChevronDown, TriangleAlert } from "lucide-react";
import { useSettings } from "@/api/settings";
import { Link } from "react-router";
import { useNotificationSources, useNotificationStatus } from "@/api/notifications";

interface Failure {
  id: string;
  title: string;
  message: string;
  to: string;
  action: string;
}

export function AutomationFailures() {
  const status = useNotificationStatus();
  const settings = useSettings();
  const sources = useNotificationSources();
  const run = status.data?.processing;
  const failures: Failure[] = [];

  if (run?.status === "failed" && status.data?.failed_batch_pending !== false && status.data?.pending_count) {
    failures.push({
      id: run.id,
      title: "Notification triage failed",
      message: run.error || "Pending notifications were kept.",
      to: "/notifications",
      action: "Review pending notifications",
    });
  }

  for (const source of sources.data ?? []) {
    if (!source.enabled || (source.provider === "github" && settings.data?.github_integration?.value === "off")) continue;
    if (source.last_error) {
      failures.push({
        id: "collection-" + source.id,
        title: `Notification source failed · ${source.name}`,
        message: source.last_error,
        to: "/settings?section=github",
        action: "Check source settings",
      });
    }
    if (source.processing_error && source.processing_error !== run?.error) {
      failures.push({
        id: "processing-" + source.id,
        title: `Notification processing failed · ${source.name}`,
        message: source.processing_error,
        to: "/notifications",
        action: "Review pending notifications",
      });
    }
  }

  if (!failures.length) return null;
  return (
    <details className="group shrink-0 border-b border-destructive/40 bg-destructive/10 text-sm">
      <summary className="flex cursor-pointer items-center gap-2 px-4 py-2 [&::-webkit-details-marker]:hidden">
        <TriangleAlert className="size-4 shrink-0 text-destructive" aria-hidden />
        <span role="alert" className="min-w-0 break-words font-medium">
          {failures.length === 1 ? failures[0].title : `${failures.length} automation failures`}
        </span>
        <span className="ml-auto text-xs">Details</span>
        <ChevronDown className="size-4 shrink-0 group-open:rotate-180" aria-hidden />
      </summary>
      <ul className="max-h-[30dvh] divide-y divide-destructive/20 overflow-y-auto px-4">
        {failures.map((failure) => (
          <li key={failure.id} className="space-y-1 break-words py-2">
            {failures.length > 1 && <strong>{failure.title}</strong>}
            <p>{failure.message}</p>
            <Link className="inline-block font-medium underline underline-offset-4" to={failure.to}>
              {failure.action}
            </Link>
          </li>
        ))}
      </ul>
    </details>
  );
}
