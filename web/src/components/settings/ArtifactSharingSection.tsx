import { useState } from "react";
import { defaultCloudServer, useSaveShareTarget, useSharingOverview, useSignOutOfSharing, type SharingOverview } from "@/api/artifactSharing";
import { KamacuAccount } from "@/components/shared/KamacuAccount";
import { ArtifactShareList } from "@/components/shared/ArtifactShareList";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";

function ServerSettings({ info, signOut }: {
  info: SharingOverview;
  signOut: ReturnType<typeof useSignOutOfSharing>;
}) {
  const { service_url: server, account } = info.target;
  const [draft, setDraft] = useState(server);
  const save = useSaveShareTarget();
  const changed = draft.trim() !== server;
  return <>
    <form className="grid min-w-0 gap-2" onSubmit={event => {
      event.preventDefault();
      if (!account && changed && draft.trim()) save.mutate(draft.trim());
    }}>
      <Label htmlFor="sharing-server">Cloud server URL</Label>
      <div className="flex min-w-0 flex-wrap gap-2">
        <Input id="sharing-server" className="min-w-0 flex-1 basis-52" value={draft} required type="url"
          inputMode="url" autoCapitalize="none" autoComplete="off" spellCheck={false} maxLength={272}
          disabled={!!account || save.isPending} placeholder={defaultCloudServer}
          onChange={event => { save.reset(); setDraft(event.target.value); }} />
        {!account && changed && <>
          <Button type="submit" disabled={!draft.trim() || save.isPending}>{save.isPending ? "Saving…" : "Save server"}</Button>
          <Button type="button" variant="outline" disabled={save.isPending}
            onClick={() => { save.reset(); setDraft(server); }}>Cancel</Button>
        </>}
        {!account && !changed && server !== defaultCloudServer &&
          <Button type="button" variant="outline" disabled={save.isPending}
            onClick={() => save.mutate(defaultCloudServer)}>Use kamacu.dev</Button>}
      </div>
      <p className="text-xs text-muted-foreground">
        {account ? "Sign out to change servers. To manage existing links, sign back in to the server that created them."
          : "Use kamacu.dev or a compatible HTTPS server you trust. It receives your sign-in details and only the snapshots you choose to share."}
      </p>
      {save.error && <p role="alert" className="text-sm text-destructive">{save.error.message}</p>}
    </form>
    {!changed && !save.isPending && <KamacuAccount overview={info} pending={signOut.isPending}
      onSignOut={() => signOut.mutate(info.target)} />}
    {signOut.error && signOut.variables.service_url === server &&
      <p role="alert" className="text-sm text-destructive">{signOut.error.message}</p>}
  </>;
}

export function ArtifactSharingSection({ active }: { active: boolean }) {
  // The form remounts when the server or account changes. Keep an offline
  // sign-out warning visible even after the login state has been cleared.
  const signOut = useSignOutOfSharing();
  const overview = useSharingOverview(active);
  const info = overview.data;
  return <section id="artifact-sharing" tabIndex={-1} data-local-only
    className="grid min-w-0 scroll-mt-28 gap-4 rounded-xl border bg-card/60 p-5">
    <div>
      <h2 className="text-lg font-semibold">Artifact sharing</h2>
      <p className="mt-1 text-sm text-muted-foreground">
        Choose <strong>Share</strong> on an artifact to create a link. Anyone with the link can open it.
        New links follow edits automatically unless you turn that off.
      </p>
    </div>
    {overview.isLoading && <p role="status">Loading sharing settings…</p>}
    {overview.isError && <Button variant="outline" onClick={() => void overview.refetch()}>Retry loading sharing settings</Button>}
    {info && <>
      <ServerSettings key={JSON.stringify(info.target)} info={info} signOut={signOut} />
      {info.target.account && <p className="text-xs text-muted-foreground">
        Deleting a local artifact leaves its links active. Revoke a link to prevent future access.
        Recipients can keep copies they already downloaded.
      </p>}
      {(info.target.account || info.account_error) &&
        <ArtifactShareList key={JSON.stringify(info.target)} overview={info}
          refreshing={overview.isFetching} onRefresh={() => void overview.refetch()} />}
    </>}
  </section>;
}
