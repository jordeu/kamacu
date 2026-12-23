# Share an artifact by link

[Settings](settings.md) · [Local HTML artifacts](install-mcp.md#html-artifacts) · [MCP tools](mcp.md)

**Anyone with the complete link can open, copy or forward it.** Only the person managing the link needs an account. Creating or viewing a local artifact leaves it private. Sharing uploads the selected revision and its bundled files. A link works while your Kamacu machine is offline.

**Automatic updates are on by default for each new link.** When you or an assistant replaces that artifact, Kamacu uploads the new revision to every link on this host that follows edits. Everyone with those links can see the change. Turn automatic updates off before making edits you want to keep private.

## Choose a server and sign in

**Settings → Workspace → Artifact sharing** shows the **Cloud server URL**. The default is `https://kamacu.dev`. Sharing requires a server that accepts sign-ins and supports the Kamacu Cloud v1 API and viewer. A read-only viewer alone cannot create accounts or links. No Google Cloud account, command-line tools or storage credentials are needed on your laptop.

Registration on `kamacu.dev` is currently restricted to invited addresses. Recipients can open a shared link without registering.

1. Use the default or enter the HTTPS address of a compatible server you trust, such as `https://share.example.org`. Choose **Save server**. Use only a hostname and optional port. Omit paths, usernames, passwords, query strings and fragments. The selected server receives your email, sign-in requests and any snapshots you choose to upload.
2. Check the server name shown above the email field. Choose **Send code**. Enter the eight digits from the most recent email in the same form and choose **Verify and sign in**. On a server allowing registration, this creates your account the first time. You can also sign in from **Share** on an artifact. Keep codes out of chat and MCP.
3. Check your account and its active link, storage and daily upload allowances in Settings. Signing back in resumes pending uploads for links with automatic updates enabled on this host. Unshared artifacts stay local. Opening Settings or the Share dialog while signed in fetches your usage and the current link inventory.

The local Kamacu host keeps the login in `<database path>.artifacts/.kamacu-session.json`. Protect this file like a password and exclude it from backups you share. Browsers and authorized MCP clients using this host can use the current account. The login belongs to one server. **Sign out** before switching. **Use kamacu.dev** restores the default address. If the server is unreachable, Kamacu clears the local login and warns that it could not confirm remote sign-out.

## Create, copy and update links

1. Open a task or Scratchpad artifact. Review the current revision and every bundled file, including files the page never displays. Remove secrets and anything you do not want recipients to see.
2. Choose **Share** and check the server and account. Leave **Automatic updates** on to follow future edits, or turn it off to keep this link on the reviewed revision. Choose **Create link**.
3. Use **Copy link** and send the entire address, including the part after `#`, through a private channel. To get it again, sign in and open **Share** or **Settings → Workspace → Artifact sharing**. Choose **Copy link** beside the link ID. This uses no link or upload allowance.
4. To change one link, use its **Automatic updates** switch. Turning it off leaves the last shared copy online. Turning it back on also uploads a newer local revision if one is waiting.

| Goal after replacing a local artifact | Action |
| --- | --- |
| Keep the URL and publish every edit | Leave **Automatic updates** on. Recipients can reload the original URL after the upload finishes. |
| Keep the URL and choose when to publish | Turn updates off. Open the latest preview and choose **Share → Update link → Update now** beside the earlier revision. |
| Keep the earlier copy and share another version | Turn updates off for the first link **before editing**. After editing, choose **Create new link** and select the new link’s own setting. |
| Stop future access | Choose **Revoke → Revoke link** on the artifact or in Settings. Other links and the local preview stay intact. Recipients can keep downloaded copies. |

Updates run on the host that created the link. Sign-out pauses them. When that host starts or signs back in to the same account and server, it catches up with the most recent revision. The link list shows delays or failures. A failed replacement leaves the previous copy available. If an upload could not be confirmed, refresh the list before trying again.

Deleting a local artifact, signing out or changing servers leaves existing links active. The original account can still copy or revoke them in Settings on another device. Local task titles, IDs and revisions stay on the originating host.

The default allowance is 1,000 active links, 100 uploads per UTC day and 100 MB total storage per account. Each successful creation or replacement counts as one upload per link. A replacement keeps its slot and replaces its previous storage usage. Revocation frees a slot and space. Settings shows the limits enforced by the selected server.

## Bundle limits and browser support

- The local upload limit is 20 MB. The sharing client sends a ZIP of at most 25 MB containing up to 1,000 regular files and 100 MB of extracted data. Include `index.html` at the root. A server may impose lower limits.
- Use relative URLs for assets and include everything the page needs. Shared HTML runs in a sandbox in a browser with JavaScript enabled. It cannot rely on credentials, local Kamacu APIs, external downloads or persistent browser storage.
- The viewer requests that search engines skip the page and browsers avoid caching it. Treat the link as a secret. Reload the original link if a long-running page loses access to assets.

## Use MCP

Use `list_artifacts` to get the current artifact ID and revision. With explicit user approval for that artifact, call `share_artifact` with the task ID (`0` for Scratchpad), artifact ID, exact revision and confirmation.

```json
{"task_id": 1, "artifact_id": "ARTIFACT_ID", "revision": "REVISION", "auto_update": true, "confirm": true}
```

Omitting `auto_update` enables it. Pass `false` to keep this link fixed. Return `url` privately to the user. It can remain in conversation history. Use `list_artifact_shares` with an optional `artifact_id` filter to find IDs, versions and update status. The list excludes usable links. Obtain approval for the specific action.

- `get_artifact_share_url` takes `share_id` and `confirm: true`. Give the URL only to the requester.
- `update_artifact_share` takes `share_id`, `version` from that share, `artifact_id`, current local `revision` and `confirm: true`. The automatic setting stays unchanged.
- `set_artifact_share_auto_update` takes the same arguments plus `enabled`. Enabling can publish pending changes.
- `revoke_artifact_share` takes `share_id` and ends access to that link.

MCP uses the host's current sign-in. Only the local board can change the server, request a code, sign in or sign out.

## Client verification

The client builds independently. These tests use sample HTTP responses and temporary local data.

```sh
go test ./internal/artifact ./internal/kamacuaccount ./internal/api ./internal/mcp -run 'Artifact|Snapshot|ServerURL|SignIn|NormalizeEmail|FixedOrigin|RejectInvalid'
(cd web && npm test && npm run build)
```

To exercise the board with Playwright, install a Chromium browser for Playwright and set `KAMACU_PLAYWRIGHT_PACKAGE` to the installed package path if needed. Run `KAMACU_BROWSER_TEST=1 go test ./internal/api -run '^TestArtifactSharingBrowser$' -count=1`. The test substitutes local responses for both the default and custom cloud servers.
