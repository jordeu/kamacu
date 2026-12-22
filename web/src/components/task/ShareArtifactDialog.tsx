import { useRef, useState } from "react";
import { Check, Copy, Link2, Share2 } from "lucide-react";
import { Link } from "react-router";
import type { Artifact } from "@/api/artifacts";
import { quotaMessage, serverName, useCreateArtifactShare, useSharingOverview } from "@/api/artifactSharing";
import { ArtifactShareList } from "@/components/shared/ArtifactShareList";
import { KamacuSignIn } from "@/components/shared/KamacuAccount";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";

function NewLink({ id, url }: { id: string; url: string }) {
  const field = useRef<HTMLInputElement>(null);
  const [copy, setCopy] = useState<"ready" | "copied" | "manual">("ready");

  async function copyLink() {
    try {
      await navigator.clipboard.writeText(url);
      setCopy("copied");
    } catch {
      field.current?.select();
      setCopy("manual");
    }
  }

  return <div className="min-w-0 space-y-2 rounded-lg border bg-muted/40 p-3">
    <p role="status" className="text-sm font-medium">Link <code>{id.slice(0, 8)}</code> created</p>
    <div className="flex flex-wrap gap-2">
      <Input ref={field} readOnly aria-label="Share URL" autoComplete="off" className="flex-1 basis-40 font-mono"
        value={url} onFocus={event => event.currentTarget.select()} />
      <Button type="button" size="sm" onClick={() => void copyLink()}>
        {copy === "copied" ? <><Check /> Copied</> : <><Copy /> Copy link</>}
      </Button>
    </div>
    <p className="text-xs text-muted-foreground">
      {copy === "manual" ? "Select and copy the URL manually. " : ""}Copy it before closing. Kamacu only shows this URL once.
    </p>
  </div>;
}

export function ShareArtifactDialog({ artifact, revision }: { artifact: Artifact; revision: string }) {
  const [open, setOpen] = useState(false);
  const overview = useSharingOverview(open, artifact.id);
  const data = overview.data;
  const target = data?.target;
  const signedOut = !target?.account;
  const limit = quotaMessage(data?.usage);
  const create = useCreateArtifactShare(artifact.task_id, artifact.id);
  const current = revision === artifact.revision;

  return <Dialog open={open} onOpenChange={next => {
    if (create.isPending) return;
    if (!next) create.reset();
    setOpen(next);
  }}>
    <DialogTrigger asChild>
      <Button type="button" size="sm" variant="ghost" className="ml-auto" data-local-only>
        <Share2 /> Share
      </Button>
    </DialogTrigger>
    <DialogContent data-local-only className="w-[calc(100vw_-_2rem)] sm:max-w-lg" showCloseButton={!create.isPending}>
      <DialogHeader className="min-w-0">
        <DialogTitle className="wrap-anywhere pr-6">Share “{artifact.title}”</DialogTitle>
        <DialogDescription>
          Anyone with the link can open this snapshot and all its bundled files. Later edits stay local.
          Links stay active until you revoke them, even if you delete the original.
        </DialogDescription>
      </DialogHeader>
      {create.data && target && create.variables.target.account === target.account && create.variables.target.service_url === target.service_url ? <NewLink {...create.data} />
        : overview.isError ? <Button variant="outline" onClick={() => void overview.refetch()}>Retry loading sharing settings</Button>
        : !data || !target ? <p role="status">Loading sharing settings…</p>
        : signedOut ? <KamacuSignIn key={target.service_url} server={target.service_url} />
        : !current ? <p role="status">This artifact changed. Reload the preview and review it before creating a link.</p>
        : limit ? <p role="status" className="text-sm">{limit}</p>
        : <div className="flex min-w-0 flex-wrap items-center justify-between gap-3">
          <div className="min-w-0 flex-1 basis-44 wrap-anywhere">
            <p className="text-sm font-medium">Share on {serverName(target.service_url)}</p>
            <p className="text-xs text-muted-foreground">{target.account}</p>
            {data.usage && <p className="mt-1 text-xs text-muted-foreground">
              {data.usage.used.links} of {data.usage.limits.links} links in use
            </p>}
          </div>
          <Button type="button" disabled={create.isPending || overview.isFetching || !data.usage}
            onClick={() => create.mutate({ revision, target })}>
            <Link2 /> {create.isPending ? "Uploading…" : "Create link"}
          </Button>
        </div>}
      {!create.data && <Link className="w-fit text-xs text-muted-foreground underline underline-offset-4 hover:text-foreground"
        to="/settings?section=workspace#artifact-sharing">
        {signedOut ? "Change cloud server" : "Manage sharing settings"}
      </Link>}
      {create.error && <p role="alert" className="text-sm text-destructive">{create.error.message}</p>}
      {data && (!signedOut || data.shares.length > 0 || data.account_error) &&
        <ArtifactShareList key={JSON.stringify(data.target)} overview={data} refreshing={overview.isFetching} onRefresh={() => void overview.refetch()}
          currentRevision={artifact.revision} onRevoke={id => { if (id === create.data?.id) create.reset(); }} />}
    </DialogContent>
  </Dialog>;
}
