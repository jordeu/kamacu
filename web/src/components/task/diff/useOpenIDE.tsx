import { useState } from "react";
import { X } from "lucide-react";
import { ApiError, post } from "@/api/client";
import { useSettings, type Settings } from "@/api/settings";
import { ideLinks, localEditor } from "@/lib/ide";

export type IDEActions = ReturnType<typeof useOpenIDE>;

export function useOpenIDE(taskId: number, root: string) {
  const { data: settings, isLoading } = useSettings();
  const links = ideLinks(root, settings);
  const [pending, setPending] = useState(false);
  const [problem, setProblem] = useState<{ settings?: Settings; message: string; url?: string }>();

  function open(file?: string, line = 0) {
    const url = file ? links.file?.(file, line) : links.root;
    if (!url) {
      setProblem({ settings, message: (settings && links.error) || "Couldn’t load editor settings." });
      return;
    }
    setProblem(undefined);
    const editor = localEditor(settings, window.location.hostname);
    if (!editor) {
      window.location.assign(url);
      return;
    }
    setPending(true);
    post(`/api/tasks/${taskId}/open-ide`, { editor, file, line })
      .catch((err) => {
        // A missing file, stale preference or denied path must not be
        // retried through a different launch mechanism.
        const retry = err instanceof ApiError && err.status === 502;
        setProblem({ settings, message: err.message, url: retry ? url : undefined });
      })
      .finally(() => setPending(false));
  }

  return {
    disabled: isLoading || pending,
    openRoot: () => open(),
    openFile: links.file ? open : undefined,
    // Settings can change in another tab while the review stays mounted.
    notice: problem && problem.settings === settings && (
      <div className="review-status" role="status">
        <span>{problem.message}</span>
        {problem.url && (
          <button type="button" data-local-only="" onClick={() => window.location.assign(problem.url!)}>
            Try editor link
          </button>
        )}
        <a href="/settings?section=workspace#open-in-ide" target="_blank" rel="noopener noreferrer" className="underline underline-offset-2">
          Configure editor in Settings
        </a>
        <button type="button" className="ml-auto" aria-label="Dismiss editor setup" onClick={() => setProblem(undefined)}>
          <X />
        </button>
      </div>
    ),
  };
}
