import { useState } from "react";
import { RefreshCw } from "lucide-react";
import { useRevokeArtifactShare, type SharingOverview } from "@/api/artifactSharing";
import { Button } from "@/components/ui/button";

export function ArtifactShareList({ overview, refreshing, onRefresh, currentRevision, onRevoke }: {
  overview: SharingOverview;
  refreshing: boolean;
  onRefresh: () => void;
  currentRevision?: string;
  onRevoke?: (id: string) => void;
}) {
  const revoke = useRevokeArtifactShare();
  const [confirm, setConfirm] = useState<string | null>(null);
  const { shares, account_error, target } = overview;

  return <section data-local-only className="min-w-0 space-y-2 border-t pt-4">
    <div className="flex items-center justify-between gap-2">
      <h3 className="text-sm font-medium">{currentRevision ? "Links for this artifact" : "All shared snapshots"}</h3>
      <Button type="button" size="icon-sm" variant="ghost" aria-label="Refresh links" disabled={refreshing} onClick={onRefresh}>
        <RefreshCw className={refreshing ? "animate-spin" : ""} />
      </Button>
    </div>
    {account_error && <p role="alert" className="text-sm text-destructive">{account_error}</p>}
    {!account_error && shares.length === 0 && <p className="text-sm text-muted-foreground">No active links.</p>}
    {!!shares.length && <ul className="max-h-64 divide-y overflow-y-auto">
      {shares.map(share => (
        <li key={share.id} className="flex flex-wrap items-center justify-between gap-2 py-2">
          <div className="min-w-0 flex-1 basis-44 text-xs text-muted-foreground">
            {!currentRevision && <p className="wrap-anywhere text-sm font-medium text-foreground">{share.title}</p>}
            <p>
              <time dateTime={share.created_at}>{new Date(share.created_at).toLocaleString()}</time>
              {" · "}Link <code>{share.id.slice(0, 8)}</code>
            </p>
            <p>{!share.confirmed ? "Upload unconfirmed" : !share.revision ? "Source unavailable on this device" : currentRevision
              ? share.revision === currentRevision ? "Current revision" : "Earlier revision"
              : `Revision ${share.revision.slice(0, 8)}`}</p>
            <p className="break-all">{share.service_url}</p>
          </div>
          {confirm === share.id ? (
            <div className="flex flex-wrap items-center gap-2">
              <Button type="button" size="sm" variant="ghost" disabled={revoke.isPending} onClick={() => setConfirm(null)}>Cancel</Button>
              <Button type="button" size="sm" variant="destructive" disabled={revoke.isPending}
                onClick={() => revoke.mutate({ id: share.id, target }, { onSuccess: () => { setConfirm(null); onRevoke?.(share.id); } })}>
                {revoke.isPending ? "Revoking…" : "Revoke link"}
              </Button>
            </div>
          ) : (
            <Button type="button" variant="outline" size="sm" disabled={revoke.isPending}
              aria-label={`Revoke link ${share.id.slice(0, 8)}`}
              onClick={() => { revoke.reset(); setConfirm(share.id); }}>Revoke</Button>
          )}
          {confirm === share.id && revoke.error && <p role="alert" className="w-full text-xs text-destructive">{revoke.error.message}</p>}
        </li>
      ))}
    </ul>}
  </section>;
}
