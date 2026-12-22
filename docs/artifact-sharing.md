# Share an artifact by link

[Settings](settings.md) · [Local HTML artifacts](install-mcp.md#html-artifacts) · [MCP tools](mcp.md)

A share is a snapshot of one revision. It works while your Kamacu machine is offline. **Anyone with the complete link can open, copy or forward it.** Only the person creating and managing links needs an account. Publishing, replacing or viewing an artifact locally never uploads it to the cloud.

## Choose a server and sign in

**Settings → Workspace → Artifact sharing** shows the **Cloud server URL**. The default is `https://kamacu.dev`. Sharing requires a server that accepts sign-ins and supports the Kamacu Cloud v1 API and viewer. A read-only viewer alone cannot create accounts or links. No Google Cloud account, command-line tools or storage credentials are needed on your laptop.

1. Use the default or enter the HTTPS address of a compatible server you trust, such as `https://share.example.org`. Choose **Save server**. Use only a hostname and optional port. Omit paths, usernames, passwords, query strings and fragments. The selected server receives your email, sign-in requests and any snapshots you choose to upload.
2. Check the server name shown above the email field. Choose **Send code**. Enter the eight digits from the most recent email in the same form and choose **Verify and sign in**. On a server allowing registration, this creates your account the first time. You can also sign in from **Share** on an artifact. Keep codes out of chat and MCP.
3. Check your account and its active link, storage and daily upload allowances in Settings. Signing in sends no artifact files. Opening Settings or the Share dialog while signed in fetches your usage and the current link inventory.

The local Kamacu host keeps the login in `<database path>.artifacts/.kamacu-session.json`. Protect this file like a password and exclude it from backups you share. Browsers and authorized MCP clients using this host can use the current account. The login belongs to one server. **Sign out** before switching. **Use kamacu.dev** restores the default address. If the server is unreachable, Kamacu clears the local login and warns that it could not confirm remote sign-out.

## Create and revoke links

1. Open a task or Scratchpad artifact. Review the current revision and every bundled file, including files the page never displays. Remove secrets and anything you do not want recipients to see.
2. Choose **Share**, check the server and account, then **Create link**. Only this snapshot and its bundled files are sent.
3. Choose **Copy link** before closing the dialog. Send the entire address, including the part after `#`, through a private channel. Kamacu only shows the URL once. If you lose it, revoke the link and create another.
4. Choose **Revoke → Revoke link** on the artifact or in Settings to stop future requests. Each link has its own ID and creation time. Revocation leaves the local preview and other links intact. It cannot remove a copy a recipient already downloaded.

Editing or deleting a local artifact, signing out or changing servers leaves existing links active. To revoke one, sign back in to the original server and account. Settings lists links from other devices, including those whose original tasks are unavailable here. Task titles, IDs and revisions stay on the originating device. Refresh to see changes made elsewhere. If an upload could not be confirmed, check the inventory and revoke the entry before trying again.

## Bundle limits and browser support

- The local upload limit is 20 MB. The sharing client sends a ZIP of at most 25 MB containing up to 1,000 regular files and 100 MB of extracted data. Include `index.html` at the root. A server may impose lower limits.
- Use relative URLs for assets and include everything the page needs. Shared HTML runs in a sandbox in a browser with JavaScript enabled. It cannot rely on credentials, local Kamacu APIs, external downloads or persistent browser storage.
- The viewer requests that search engines skip the page and browsers avoid caching it. Treat the link as a secret. Reload the original link if a long-running page loses access to assets.

## Use MCP

Use `list_artifacts` to get the current artifact ID and revision. With explicit user approval for that artifact, call `share_artifact` with the task ID (`0` for Scratchpad), artifact ID, exact revision and confirmation.

```json
{"task_id": 1, "artifact_id": "ARTIFACT_ID", "revision": "REVISION", "confirm": true}
```

Return `url` privately to the user. It can remain in conversation history. Use `list_artifact_shares` with an optional `artifact_id` filter to retrieve metadata and revocation IDs. With user approval, call `revoke_artifact_share` with `{"share_id": "SHARE_ID"}`. MCP uses the host's current sign-in. Only the local board can change the server, request a code, sign in or sign out.

## Client verification

The client builds independently. These tests use sample HTTP responses and temporary local data.

```sh
go test ./internal/artifact ./internal/kamacuaccount ./internal/api ./internal/mcp -run 'Artifact|Snapshot|ServerURL|SignIn|NormalizeEmail|FixedOrigin|RejectInvalid'
(cd web && npm test && npm run build)
```

To exercise the board with Playwright, install a Chromium browser for Playwright and set `KAMACU_PLAYWRIGHT_PACKAGE` to the installed package path if needed. Run `KAMACU_BROWSER_TEST=1 go test ./internal/api -run '^TestArtifactSharingBrowser$' -count=1`. The test substitutes local responses for both the default and custom cloud servers.
