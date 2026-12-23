import { useState } from "react";
import { Link2, Share2 } from "lucide-react";
import { Link } from "react-router";
import type { Artifact } from "@/api/artifacts";
import { quotaMessage, serverName, useCreateArtifactShare, useSharingOverview } from "@/api/artifactSharing";
import { ArtifactShareList } from "@/components/shared/ArtifactShareList";
import { CopyShareLink } from "@/components/shared/CopyShareLink";
import { KamacuSignIn } from "@/components/shared/KamacuAccount";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Switch } from "@/components/ui/switch";

export function ShareArtifactDialog({ artifact, revision }: { artifact: Artifact; revision: string }) {
  const [open, setOpen] = useState(false);
  const [autoUpdate, setAutoUpdate] = useState(true);
  const overview = useSharingOverview(open, artifact.id, artifact.revision);
  const data = overview.data;
  const target = data?.target;
  const signedOut = !target?.account;
  const limit = quotaMessage(data?.usage);
  const create = useCreateArtifactShare(artifact.task_id, artifact.id);
  const current = revision === artifact.revision;
  const created = create.data && create.variables.target.account === target?.account &&
    create.variables.target.service_url === target?.service_url ? create.data : undefined;

  return <Dialog open={open} onOpenChange={next => {
    if (create.isPending) return;
    if (!next) {
      create.reset();
      setAutoUpdate(true);
    }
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
          Anyone with a link can open the page and its bundled files until you revoke it.
        </DialogDescription>
      </DialogHeader>
      {overview.isError ? <Button variant="outline" onClick={() => void overview.refetch()}>Retry loading sharing settings</Button>
        : !data || !target ? <p role="status">Loading sharing settings…</p>
        : signedOut ? <KamacuSignIn key={target.service_url} server={target.service_url} />
        : <>
          <div className="min-w-0 wrap-anywhere">
            <p className="text-sm font-medium">Share on {serverName(target.service_url)}</p>
            <div className="flex flex-wrap justify-between gap-x-2 text-xs text-muted-foreground">
              <span>{target.account}</span>
              {data.usage && <span>{data.usage.used.links} of {data.usage.limits.links} links in use</span>}
            </div>
          </div>
          {!current && <p role="status">This artifact changed. Reload the preview and review it before sharing the new version.</p>}
          {created && <div className="min-w-0 space-y-2 rounded-lg border bg-muted/40 p-3">
            <p role="status" className="text-sm font-medium">Link <code>{created.id.slice(0, 8)}</code> created</p>
            <div className="flex flex-wrap gap-2"><CopyShareLink id={created.id} target={target} url={created.url} /></div>
            <p className="text-xs text-muted-foreground">You can copy this link again from Share or Settings.</p>
          </div>}
          {(data.shares.length > 0 || data.account_error) && <ArtifactShareList
            key={JSON.stringify(data.target)} overview={data} refreshing={overview.isFetching} onRefresh={() => void overview.refetch()}
            currentRevision={revision} newLinkId={created?.id} onRevoke={id => { if (id === created?.id) create.reset(); }} />}
          {!created && current && !data.account_error && (limit ? <p role="status" className="text-sm">{limit}</p>
            : <div className="grid min-w-0 gap-3 rounded-lg border bg-muted/30 p-3">
              <label className="flex items-center justify-between gap-3 font-medium">
                {data.shares.length ? "Automatic updates for new link" : "Automatic updates"}
                <Switch checked={autoUpdate} onCheckedChange={setAutoUpdate} disabled={create.isPending} />
              </label>
              <p className="text-xs leading-relaxed text-muted-foreground">
                {autoUpdate ? "Future revisions on this device will be uploaded to the same URL while you’re signed in."
                  : "This link will keep the current revision until you choose Update link."}
              </p>
              <Button type="button" disabled={create.isPending || overview.isFetching || !data.usage}
                onClick={() => create.mutate({ revision, target, autoUpdate })}>
                <Link2 /> {create.isPending ? "Uploading…" : data.shares.length ? "Create new link" : "Create link"}
              </Button>
            </div>)}
        </>}
      {create.error && <p role="alert" className="text-sm text-destructive">{create.error.message}</p>}
      {!create.data && <Link className="w-fit text-xs text-muted-foreground underline underline-offset-4 hover:text-foreground"
        to="/settings?section=workspace#artifact-sharing">
        {signedOut ? "Change cloud server" : "Manage sharing settings"}
      </Link>}
    </DialogContent>
  </Dialog>;
}
