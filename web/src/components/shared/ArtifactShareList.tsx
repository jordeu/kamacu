import { useState } from "react";
import { RefreshCw, Upload } from "lucide-react";
import {
  quotaMessage, useEditArtifactShare, useRevokeArtifactShare, type ArtifactShare, type SharingOverview,
} from "@/api/artifactSharing";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { CopyShareLink } from "./CopyShareLink";

interface ListProps {
  overview: SharingOverview;
  refreshing: boolean;
  onRefresh: () => void;
  currentRevision?: string;
  newLinkId?: string;
  onRevoke?: (id: string) => void;
}

function ShareItem({ share, overview, currentRevision, newLinkId, onRevoke }: ListProps & { share: ArtifactShare }) {
  const revoke = useRevokeArtifactShare();
  const edit = useEditArtifactShare();
  const [confirm, setConfirm] = useState<"revoke" | "update" | "enable" | null>(null);
  const { target } = overview;
  const { id, source_revision: source, auto_update: auto, sync_error: error } = share;
  const shortId = id.slice(0, 8);
  const canEdit = !!(source && share.version && share.confirmed);
  const outdated = source && source !== share.revision;
  const reviewed = !currentRevision || source === currentRevision;
  const busy = edit.isPending || revoke.isPending;
  const pending = share.updating || (auto && outdated && !error);
  const reason = quotaMessage(overview.usage, true);
  const label = !share.confirmed ? "Upload unconfirmed"
    : !source ? "Source unavailable on this device"
    : pending ? "Updating…"
    : !share.revision ? "Remote copy changed"
    : outdated ? "Earlier revision" : "Current revision";

  function choose(action: typeof confirm) {
    revoke.reset();
    edit.reset();
    setConfirm(action);
  }

  function apply() {
    if (confirm === "revoke") {
      revoke.mutate({ id, target }, { onSuccess: () => { setConfirm(null); onRevoke?.(id); } });
    } else {
      edit.mutate({ share, target, enabled: confirm === "enable" ? true : undefined }, { onSuccess: () => setConfirm(null) });
    }
  }

  return <li className="grid min-w-0 gap-2 py-3 text-xs" aria-label={`Link ${shortId}`}>
    {!currentRevision && <p className="wrap-anywhere text-sm font-medium">{share.title}</p>}
    <div className="flex flex-wrap items-center justify-between gap-1">
      <span className="font-medium">Link <code>{shortId}</code></span>
      <span className="text-muted-foreground">{label}</span>
    </div>
    <p className="text-muted-foreground">
      <time dateTime={share.created_at}>{new Date(share.created_at).toLocaleString()}</time>
    </p>
    {canEdit && <label className="flex w-fit items-center gap-2">
      <Switch aria-label={`Auto-update link ${shortId}`} checked={auto}
        disabled={busy || (!auto && (!reviewed || !!share.updating))}
        onCheckedChange={enabled => {
          if (enabled && outdated) choose("enable");
          else {
            choose(null);
            edit.mutate({ share, target, enabled });
          }
        }} />
      Automatic updates
    </label>}
    {error && <p role="status" className="text-muted-foreground">{error}</p>}
    {confirm ? <div className="grid gap-2 rounded-md bg-muted p-3">
      <p>{confirm === "revoke" ? "Stop anyone from opening this link? Downloaded copies will remain."
        : confirm === "enable" ? "Upload this revision and all future edits to this link?"
        : "Replace the shared files with this revision? Everyone with the link will see the change."}</p>
      <div className="flex flex-wrap justify-end gap-2">
        <Button type="button" size="sm" variant="ghost" disabled={busy} onClick={() => choose(null)}>Cancel</Button>
        <Button type="button" size="sm" variant={confirm === "revoke" ? "destructive" : "default"}
          disabled={busy || (confirm !== "revoke" && !reviewed)} onClick={apply}>
          {busy ? "Working…" : confirm === "revoke" ? "Revoke link" : confirm === "enable" ? "Enable and update" : "Update now"}
        </Button>
      </div>
    </div> : <div className="flex flex-wrap items-center gap-2">
      {share.confirmed && share.version && id !== newLinkId && <CopyShareLink id={id} target={target} />}
      {canEdit && outdated && reviewed && !pending && <Button type="button" size="sm" disabled={busy || !!reason}
        onClick={() => choose("update")}><Upload /> Update link</Button>}
      <Button type="button" size="sm" variant="ghost" className="ml-auto text-destructive" disabled={busy}
        aria-label={`Revoke link ${shortId}`} onClick={() => choose("revoke")}>Revoke</Button>
    </div>}
    {(revoke.error || edit.error) && <p role="alert" className="text-destructive">{(revoke.error || edit.error)?.message}</p>}
  </li>;
}

export function ArtifactShareList(props: ListProps) {
  const { overview: { shares, account_error }, currentRevision, refreshing, onRefresh } = props;
  const [filter, setFilter] = useState("");
  const [page, setPage] = useState(0);
  const size = currentRevision ? 5 : 10;
  const term = filter.trim().toLowerCase();
  const items = [...shares].reverse().filter(s => !term || s.title.toLowerCase().includes(term) || s.id.includes(term));
  const pages = Math.ceil(items.length / size);
  const index = Math.max(0, Math.min(page, pages - 1));
  return <section data-local-only className="min-w-0 space-y-2 border-t pt-3">
    <div className="flex items-center justify-between gap-2">
      <h3 className="text-sm font-medium">{currentRevision ? "Links for this artifact" : "All shared snapshots"}</h3>
      <Button type="button" variant="ghost" size="icon-sm" aria-label="Refresh links" disabled={refreshing} onClick={onRefresh}>
        <RefreshCw className={refreshing ? "animate-spin" : ""} />
      </Button>
    </div>
    {account_error && <p role="alert" className="text-sm text-destructive">{account_error}</p>}
    {(shares.length > size || filter) && <Input type="search" aria-label="Filter links" placeholder="Find by title or link ID" value={filter}
      onChange={event => { setFilter(event.target.value); setPage(0); }} />}
    {!account_error && !items.length && <p className="text-sm text-muted-foreground">{shares.length ? "No matching links." : "No active links."}</p>}
    {!!items.length && <ul className="max-h-80 divide-y overflow-y-auto">
      {items.slice(index * size, (index + 1) * size).map(share => (
        <ShareItem key={`${share.id}/${share.version}/${share.source_revision}`} {...props} share={share} />
      ))}
    </ul>}
    {pages > 1 && <div className="flex items-center justify-between gap-2 text-xs">
      <Button size="sm" variant="outline" type="button" disabled={!index} onClick={() => setPage(index - 1)}>Previous</Button>
      {index + 1} / {pages}
      <Button size="sm" variant="outline" type="button" disabled={index >= pages - 1} onClick={() => setPage(index + 1)}>Next</Button>
    </div>}
  </section>;
}
