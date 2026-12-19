import { useContext } from "react";
import { ArrowUpCircle, CircleCheck, ExternalLink, LoaderCircle, RefreshCw } from "lucide-react";
import { isUpdating, releaseURL } from "@/api/update";
import { ReleaseNotes } from "@/components/layout/UpdateNotice";
import { Button } from "@/components/ui/button";
import { UpdateContext, updateTitle, type UpdateControls } from "@/lib/updateContext";

function CheckResult({ status, checking, checkError }: UpdateControls) {
  if (checking) return <p role="status">Checking GitHub for the latest stable release…</p>;
  if (checkError) return <p role="alert" className="text-destructive">{checkError}</p>;
  if (!status) return <p role="status">Loading update status…</p>;
  if (status.release) return null;
  if (!status.latest_version) return <p>Check GitHub to see the latest stable release.</p>;
  if (!status.automatic_checks) {
    return (
      <p role="status">
        Latest stable release{" "}
        <a
          className="inline-flex items-center gap-1 font-medium text-primary hover:underline"
          href={releaseURL(status.latest_version)}
          target="_blank"
          rel="noopener noreferrer"
        >
          Kamacu {status.latest_version} on GitHub <ExternalLink aria-hidden className="size-3.5" />
        </a>
      </p>
    );
  }
  return (
    <p role="status" className="flex items-center gap-2 font-medium">
      <CircleCheck aria-hidden className="size-4 text-emerald-400" />
      Kamacu is up to date.
    </p>
  );
}

export function UpdatesSection() {
  const updates = useContext(UpdateContext);
  if (!updates) throw new Error("UpdatesSection requires UpdateNotice");
  const { status, checking, checkError, check, update } = updates;
  const active = !!status && isUpdating(status);
  const release = status?.release;

  return (
    <section
      id="updates"
      tabIndex={-1}
      aria-labelledby="updates-heading"
      className="@container grid min-w-0 scroll-mt-28 gap-5 rounded-xl border bg-card/60 p-5"
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 id="updates-heading" className="text-lg font-semibold">Kamacu updates</h2>
        <Button
          variant={release ? "outline" : "default"}
          disabled={checking || active || (!status && !checkError)}
          onClick={() => check()}
          className="@max-md:w-full"
        >
          {checking ? <LoaderCircle aria-hidden className="motion-safe:animate-spin" /> : <RefreshCw aria-hidden />}
          {checking ? "Checking…" : checkError ? "Try again" : "Check for updates"}
        </Button>
      </div>
      {status && (
        <dl className="grid gap-3 @xl:grid-cols-3">
          <div className="flex flex-wrap justify-between gap-x-3 gap-y-1 @xl:flex-col">
            <dt className="text-muted-foreground">Server version</dt>
            <dd className="font-mono font-medium [overflow-wrap:anywhere]">{status.current || "Unknown"}</dd>
          </div>
          <div className="flex flex-wrap justify-between gap-x-3 gap-y-1 @xl:flex-col">
            <dt className="text-muted-foreground">Automatic checks</dt>
            <dd>{status.automatic_checks ? "Enabled · Hourly" : "Disabled"}</dd>
          </div>
          <div className="flex flex-wrap justify-between gap-x-3 gap-y-1 @xl:flex-col">
            <dt className="text-muted-foreground">Last checked</dt>
            <dd>
              {status.last_checked_at ? (
                <time dateTime={status.last_checked_at}>
                  {new Date(status.last_checked_at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "medium" })}
                </time>
              ) : "Never"}
            </dd>
          </div>
        </dl>
      )}
      <div className="grid min-w-0 gap-3 border-t pt-4">
        {status?.disabled_reason && <p className="text-muted-foreground">{status.disabled_reason}</p>}
        <CheckResult {...updates} />
        {release && update && (
          <>
            <p role="status" className="flex items-center gap-2 font-medium">
              <ArrowUpCircle aria-hidden className="size-4 shrink-0 text-primary" />
              {updateTitle(release.version, active, checking || !!checkError)}
            </p>
            <ReleaseNotes release={release} />
            {status.stage === "failed" && <p role="alert" className="text-destructive">{status.error}</p>}
            <div className="flex flex-wrap items-center justify-between gap-3">
              <p className="text-xs text-muted-foreground">Kamacu will restart and refresh this page automatically.</p>
              <Button className="@max-md:w-full" disabled={checking} onClick={update} aria-haspopup="dialog">
                {active ? "View progress" : "Update"}
              </Button>
            </div>
          </>
        )}
      </div>
    </section>
  );
}
