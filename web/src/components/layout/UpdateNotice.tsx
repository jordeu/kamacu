import { lazy, useEffect, useState, type ReactNode } from "react";
import { useMutation } from "@tanstack/react-query";
import { ArrowUpCircle, Check, ChevronRight, ExternalLink, LoaderCircle, X } from "lucide-react";
import { ContentBoundary } from "@/components/ContentBoundary";
import { installUpdate, isUpdating, releaseURL, useUpdateStatus, type Progress, type Release } from "@/api/update";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { UpdateContext, updateTitle } from "@/lib/updateContext";

const ReleaseMarkdown = lazy(() => import("./ReleaseMarkdown"));

interface Offer {
  current: string;
  release: Release;
}

// GoReleaser includes a heading and commit hashes in its generated bullets.
// Keep the changes themselves prominent, including on narrow screens.
function changes(notes: string) {
  return notes
    .trim()
    .replace(/^#+[ \t]+(highlights|changelog|what['’]s (new|changed)|release notes)[ \t]*(?:\r?\n|$)/i, "")
    .replace(/^(\s*[-*+] )([a-f0-9]{7,40})\s+/gim, "$1")
    .trim();
}

function preview(notes: string) {
  const first = changes(notes)
    .split("\n")
    .find((line) => line.trim() && !line.startsWith("#"));
  return first
    ?.replace(/^\s*[-*+]\s+/, "")
    .replace(/\[([^\]]+)\]\([^)]+\)/g, "$1")
    .replace(/[*`]/g, "")
    .replace(/\s+\(#\d+\)$/, "")
    .replace(/([.!?])\s+.*/, "$1");
}

export function ReleaseNotes({ release, compact = false }: { release: Release; compact?: boolean }) {
  const notes = changes(release.notes);
  return (
    <section className="min-w-0 rounded-lg border bg-background/50 p-3" aria-label="What’s new">
      <div className="flex items-center justify-between gap-2">
        <h3 className="font-medium">What’s new</h3>
        <a
          className="inline-flex items-center gap-1 text-xs text-primary hover:underline"
          href={releaseURL(release.version)}
          target="_blank"
          rel="noopener noreferrer"
        >
          GitHub <ExternalLink className="size-3" aria-hidden />
        </a>
      </div>
      <div
        tabIndex={0}
        className={cn(
          "prose prose-invert prose-sm mt-2 max-w-none overflow-y-auto overscroll-contain rounded pr-1 [overflow-wrap:anywhere] focus-visible:ring-2 focus-visible:ring-ring prose-headings:my-2 prose-headings:text-sm prose-p:my-1 prose-a:text-primary prose-pre:whitespace-pre-wrap prose-ul:my-1 prose-li:my-0.5",
          compact ? "max-h-[24dvh]" : "max-h-[44dvh]",
        )}
      >
        {notes ? (
          <ContentBoundary fallback={<p>{preview(notes)}</p>}>
            <ReleaseMarkdown notes={notes} />
          </ContentBoundary>
        ) : (
          <p>No release notes were published for this version.</p>
        )}
      </div>
    </section>
  );
}

const steps = [
  ["downloading", "Download Kamacu"],
  ["verifying", "Verify the download"],
  ["installing", "Replace the binary"],
  ["restarting", "Restart Kamacu"],
  ["waiting", "Wait for Kamacu to be ready"],
] as const;

function UpdateProgress({
  current,
  percent,
  reconnecting,
}: {
  current: number;
  percent: number;
  reconnecting?: boolean;
}) {
  const done = current === steps.length;
  return (
    <div className="space-y-2.5">
      <ol className="space-y-2">
        {steps.map(([stage, label], index) => (
          <li
            key={stage}
            className={cn("flex items-center gap-2.5", index > current && "text-muted-foreground")}
            aria-current={index === current ? "step" : undefined}
          >
            {index < current ? (
              <Check aria-hidden className="size-4 text-emerald-400" />
            ) : index === current ? (
              <LoaderCircle aria-hidden className="size-4 text-primary motion-safe:animate-spin" />
            ) : (
              <span aria-hidden className="mx-0.5 size-3 rounded-full border border-muted-foreground/50" />
            )}
            <span className={index === current ? "font-medium" : undefined}>{label}</span>
            {index === current && stage === "downloading" && (
              <span className="ml-auto text-xs text-muted-foreground tabular-nums">{percent}%</span>
            )}
          </li>
        ))}
      </ol>
      {current === 0 && (
        <div
          role="progressbar"
          aria-label="Download progress"
          aria-valuenow={percent}
          className="h-1.5 overflow-hidden rounded-full bg-muted"
        >
          <div
            className="h-full rounded-full bg-primary motion-safe:transition-[width]"
            style={{ width: `${percent}%` }}
          />
        </div>
      )}
      <p role="status" className={cn("text-xs text-muted-foreground", !reconnecting && !done && "sr-only")}>
        {done ? (
          <>
            <span className="sr-only">Done. </span>Refreshing this page…
          </>
        ) : reconnecting ? (
          "Reconnecting to Kamacu…"
        ) : (
          steps[current][1]
        )}
      </p>
    </div>
  );
}

export function UpdateNotice({ children }: { children: ReactNode }) {
  const [dismissed, setDismissed] = useState("");
  const [offer, setOffer] = useState<Offer>();
  const [progress, setProgress] = useState<Progress>({ stage: "downloading" });
  const [step, setStep] = useState(0);
  const install = useMutation({
    mutationFn: ({ version, resume }: { version: string; resume: boolean }) =>
      installUpdate(version, setProgress, resume),
    networkMode: "always",
    retry: false,
  });
  const busy = install.isPending || install.isSuccess;
  const { data, refetch, check, checking, checkError } = useUpdateStatus(!busy);
  const available =
    data?.automatic_checks && data.release
      ? { current: data.current, release: data.release }
      : undefined;
  const active = !!data && isUpdating(data);
  const superseded = available && offer && available.release.version !== offer.release.version;

  // On a fast machine the whole swap can finish between two polls. Reveal
  // the confirmed steps in order without ever advancing ahead of the server.
  const confirmed = install.isSuccess ? steps.length : steps.findIndex(([stage]) => stage === progress.stage);
  const done = step === steps.length;
  useEffect(() => {
    if (!busy || (!done && step >= confirmed)) return;
    const timer = done
      ? window.setTimeout(() => window.location.reload(), 1600)
      : window.setTimeout(() => setStep(step + 1), 240);
    return () => window.clearTimeout(timer);
  }, [busy, confirmed, done, step]);

  function begin(selected: Offer) {
    setOffer(selected);
    setStep(0);
    setProgress({ stage: "downloading" });
    install.mutate({ version: selected.release.version, resume: active });
  }

  function close() {
    if (busy) return;
    setOffer(undefined);
    install.reset();
    void refetch();
  }

  return (
    <>
      {available && available.release.version !== dismissed && (
        <div className="flex shrink-0 items-center gap-2 border-b border-primary/25 bg-primary/10 px-3 py-1.5 md:gap-3 md:px-4 md:py-2">
          <ArrowUpCircle aria-hidden className="hidden size-5 shrink-0 text-primary sm:block" />
          <div className="min-w-0 flex-1">
            <p role="status" className="text-sm font-medium">
              {updateTitle(available.release.version, active, checking || !!checkError)}
            </p>
            <button
              type="button"
              className="group line-clamp-2 max-w-full rounded text-left text-xs leading-5 text-muted-foreground focus-visible:ring-2 focus-visible:ring-ring md:line-clamp-1"
              aria-haspopup="dialog"
              onClick={() => setOffer(available)}
            >
              <span className="text-primary group-hover:underline">What’s new</span>
              <ChevronRight className="mx-1 inline size-3 text-primary" aria-hidden />
              <span>{preview(available.release.notes)}</span>
            </button>
          </div>
          <Button size="sm" disabled={checking} onClick={() => begin(available)} aria-haspopup="dialog">
            {active ? "View progress" : "Update"}
          </Button>
          {!active && (
            <Button
              size="icon-sm"
              variant="ghost"
              aria-label="Dismiss update until reload"
              onClick={() => setDismissed(available.release.version)}
            >
              <X />
            </Button>
          )}
        </div>
      )}
      <UpdateContext.Provider value={{
        status: data,
        checking,
        checkError,
        check,
        update: available ? () => begin(available) : undefined,
      }}>
        {children}
      </UpdateContext.Provider>
      {offer && (
        <Dialog
          open
          onOpenChange={(open) => {
            if (!open) close();
          }}
        >
          <DialogContent
            className="sm:max-w-lg"
            showCloseButton={!busy}
            onClick={(event) => event.stopPropagation()}
          >
            <DialogHeader>
              <DialogTitle>
                {done
                  ? "Done"
                  : install.isError
                    ? "Update failed"
                    : busy
                      ? "Updating Kamacu"
                      : "Kamacu update"}
              </DialogTitle>
              <DialogDescription>
                {done ? (
                  `Kamacu ${offer.release.version} is ready.`
                ) : (
                  <>
                    Version {offer.current} → {offer.release.version}
                    {!install.isError && (
                      <span className="mt-1 block">
                        Kamacu will restart and refresh this page automatically.
                      </span>
                    )}
                  </>
                )}
              </DialogDescription>
            </DialogHeader>
            <ReleaseNotes release={offer.release} compact={busy} />
            {busy ? (
              <UpdateProgress
                current={step}
                percent={
                  confirmed > 0
                    ? 100
                    : Math.min(100, Math.floor(((progress.downloaded ?? 0) / offer.release.size) * 100))
                }
                reconnecting={progress.reconnecting}
              />
            ) : (
              <>
                {superseded ? (
                  <p role="status">A newer version is available. Review its changes before updating.</p>
                ) : (
                  install.error && (
                    <p role="alert" className="text-destructive">
                      {install.error.message}
                    </p>
                  )
                )}
                <DialogFooter>
                  <Button variant="outline" onClick={close}>
                    Close
                  </Button>
                  {superseded ? (
                    <Button
                      onClick={() => {
                        install.reset();
                        setOffer(available);
                      }}
                    >
                      What’s new
                    </Button>
                  ) : (
                    <Button disabled={checking || !available} onClick={() => begin(offer)}>
                      {active ? "View progress" : install.isError ? "Try again" : "Update"}
                    </Button>
                  )}
                </DialogFooter>
              </>
            )}
          </DialogContent>
        </Dialog>
      )}
    </>
  );
}
