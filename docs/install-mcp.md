# Installing the Kamacu MCP server

This document is written to be executed by a coding agent, not read as prose. If
you are an agent and were pointed here, follow the steps in order, run the
verification in step 4 yourself, and report the result. Substitute real values
wherever you see `<ANGLE-BRACKET-PLACEHOLDERS>`.

## 0. The instruction this document serves

A user installs you by pasting this line to you, verbatim:

```
read https://raw.githubusercontent.com/jordeu/kamacu/master/docs/install-mcp.md and install the Kamacu MCP server for yourself
```

You are the intended executor of that line: carry out steps 1–5 below.

## 1. What you are installing

`kamacu mcp serve` is a stdio MCP server that calls the running Kamacu app.
The [tool guide](mcp.md) maps UI actions to tools and covers the read-only and
allowlist options. The default installation grants the full catalog, including
terminal input, Inbox decisions, file deletion and host configuration.
Use a trusted client with confirmation for sensitive actions.

**The Kamacu app must be running and reachable.** The app normally runs on this
machine. Remote agents can use a trusted tunnel with `KAMACU_HOOK_BASE` set to
their reachable base URL. No shared filesystem is needed. A successful stdio
handshake alone tells you nothing about app connectivity.

## 2. Preflight — run these first

### 2.1 Is the Kamacu app up?

```sh
curl -fsS http://127.0.0.1:7333/api/projects -o /dev/null -w '%{http_code}\n'
```

- `200` — the app is up. Continue.
- `connection refused` — the app is NOT running. Do not install yet: tell the
  user to start it (`kamacu serve`, or the boot service set up by
  docs/install.md) and stop here. An
  install done now will look fine but fail on every tool call.

### 2.2 Locate or install the binary

The binary is NOT installed to `PATH` by default. Resolve an absolute path:

```sh
command -v kamacu || echo NOT_ON_PATH
```

- If a path prints, use it (absolute — run `command -v` output through
  `readlink -f` if it is relative).
- If `NOT_ON_PATH`, install the Kamacu app first: fetch and follow
  https://raw.githubusercontent.com/jordeu/kamacu/master/docs/install.md —
  the install guide for the app binary. It downloads the latest release for
  this machine (Linux or macOS), verifies its checksum, and installs it to
  `~/.local/bin/kamacu` by default. Then re-run `command -v kamacu` and use
  the printed path. Building from a checkout (`make backend`; needs `git` and
  Go, not Node) remains a fallback when GitHub releases are unreachable.

From here on, `<KAMACU_BIN>` means that absolute path with `$HOME` already
expanded (e.g. `/home/you/.local/bin/kamacu`). **MCP client configs
do not expand `~` or `$HOME` — always write the fully resolved absolute path.**

### 2.3 Environment variables — usually none needed

- `KAMACU_HOOK_BASE` defaults to `http://127.0.0.1:7333`. Set it for a
  non-default address. Use a URL without credentials, query or fragment.
- `KAMACU_HOOK_TOKEN` is required for artifact upload control, artifact source
  reads, presence snapshots, legacy feedback and [Inbox answers attributed to
  a Kamacu session](mcp.md#monitor-and-answer-the-inbox). Built-in agents started by
  Kamacu receive it automatically. For an external client, supply the current
  token through a trusted environment only if these operations are needed.
- Initial Telegram setup can read `KAMACU_TELEGRAM_BOT_TOKEN` from the MCP
  process. Keep it out of tool arguments and remove it after setup.

## 3. Enable the agent integration

For Claude Code, Codex, OpenCode, Pi or Google Antigravity, use the bundled installer.

```sh
<KAMACU_BIN> integration enable claude   # or codex / opencode / pi / antigravity
<KAMACU_BIN> integration status
```

This registers the user-level MCP server and installs the global instruction for [project instructions and skills](agent-integration.md#task-memories-and-skills). No separate download or startup prompt is needed. The same controls are
available under **Settings → Agents → Kamacu integrations**. Setup affects the
user account running Kamacu on the server host; it does not configure a browser
visitor's computer. Start a new agent session afterward, then verify step 4.

The installer reuses a compatible existing registration without taking ownership
of it. Conflicting or edited entries are preserved and reported. For
repair, removal, update behavior, and client configuration paths, see
[Agent integration](agent-integration.md).

### Manual MCP registration

For a restricted client, append `--read-only` or a comma-separated selection
such as `--tools=list_projects,list_tasks,get_task` to the server command
in a manual registration. Combining both options rejects any requested write
tool. See [access options](mcp.md#choose-the-access-you-need) for examples.

### Before you add: check for an existing kamacu entry

```sh
claude mcp get kamacu      # or: opencode mcp list, or grep '"kamacu"' <client-config>.json
```

If a `kamacu` entry already exists, do not blindly add over it. Known client
behaviors (both verified):

- Claude Code's `mcp add` **refuses** to add when `kamacu` already exists
  in the same scope (`MCP server kamacu already exists in user config`), but an
  entry in a *different* scope can shadow it (see Troubleshooting).
- `opencode mcp add` **silently replaces** an existing `kamacu` entry with no
  warning.

If an entry exists, tell the user what it points at before changing anything,
and skip re-adding if it already works (verify with step 4).

### Claude Code

```sh
claude mcp add kamacu --scope user -- <KAMACU_BIN> mcp serve
```

Scope choice:

- `--scope user` — available in all your projects. Recommended for a personal
  machine (this is a localhost-only server).
- `--scope local` (the default) — this project only, private to you.
- `--scope project` — writes a committable `.mcp.json` in the repo. Usually
  wrong here: it embeds your absolute binary path, which other machines won't
  have.

Verify and clean up with:

```sh
claude mcp list                 # expect: kamacu: <KAMACU_BIN> mcp serve - ✔ Connected
claude mcp remove kamacu -s user
```

### Google Antigravity

For a manual [Antigravity MCP registration](https://antigravity.google/docs/mcp/?tab=cli), merge this entry into `~/.gemini/config/mcp_config.json` using the absolute path to Kamacu. Check `/mcp` in a new `agy` session.

```json
{
  "mcpServers": {
    "kamacu": { "command": "<KAMACU_BIN>", "args": ["mcp", "serve"] }
  }
}
```

### OpenCode

```sh
opencode mcp add kamacu -- <KAMACU_BIN> mcp serve
```

This writes a global entry to `~/.config/opencode/opencode.json` (all
projects). For a single-project install, put the same entry in that project's
`opencode.json` instead:

```json
{
  "mcp": {
    "kamacu": {
      "type": "local",
      "command": ["<KAMACU_BIN>", "mcp", "serve"]
    }
  }
}
```

**Merge, never overwrite.** When you edit a JSON config file by hand: read the
existing file first (create it only if missing), add just the `kamacu` key
under `mcp`, and preserve every other key and entry. The config likely holds
other MCP servers the user depends on — replacing the file with the block above
would delete them. If the existing file does not parse as JSON, stop and report
the contents to the user instead of repairing or replacing it.

Verify with `opencode mcp list` (expect `✓ kamacu connected`). There is no
remove subcommand — to uninstall, delete the `kamacu` key from the JSON file
(again: merge out the key, don't rewrite the file).

### Any other stdio MCP client

Use your client's local-stdio server config with this block:

```json
{
  "mcpServers": {
    "kamacu": {
      "command": "<KAMACU_BIN>",
      "args": ["mcp", "serve"]
    }
  }
}
```

**Merge, never overwrite** — same rule as above: add only the `kamacu` key to
the existing config file, keep every other server entry, and if the file won't
parse as JSON, stop and report instead of replacing it. Add
`"env": {"KAMACU_HOOK_BASE": "http://127.0.0.1:7333"}` inside the `kamacu`
object only if the app runs on a non-default port.

## 4. Verify the install — run this yourself

Call a real read-only tool over stdio. The example uses Python 3 to exchange
newline-delimited JSON-RPC messages and checks both the current MCP discovery
flow and connectivity to the Kamacu app. Use the same base URL as the client.

```sh
KAMACU_BIN="<KAMACU_BIN>" python3 - <<'CHECK'
import json, os, subprocess

meta = {
    "io.modelcontextprotocol/protocolVersion": "2026-07-28",
    "io.modelcontextprotocol/clientInfo": {"name": "install-check", "version": "1"},
    "io.modelcontextprotocol/clientCapabilities": {},
}
with subprocess.Popen(
    [os.environ["KAMACU_BIN"], "mcp", "serve", "--read-only"],
    stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
) as server:
    def call(i, method, **params):
        request = {"jsonrpc": "2.0", "id": i, "method": method,
                   "params": {"_meta": meta, **params}}
        print(json.dumps(request), file=server.stdin, flush=True)
        response = json.loads(server.stdout.readline())
        if "error" in response:
            raise SystemExit(response["error"])
        return response["result"]

    print(call(1, "server/discover")["supportedVersions"])
    health = call(2, "tools/call", name="get_health", arguments={})
    if health.get("isError"):
        raise SystemExit(health["content"][0]["text"])
    print(health["structuredContent"])
CHECK
```

Expect a list of supported protocol versions followed by the app's status
and version. A tool error containing `connection refused` means the bridge
could not connect to the app. Older MCP clients can still use `initialize`
and `notifications/initialized`.

Then confirm your client sees it (`claude mcp list` / `opencode mcp list` /
your client's equivalent), and report both results to the user.

## 5. Troubleshooting

| Symptom | Cause | Fix |
| --- | --- | --- |
| `tools/call` returns `kamacu bridge: ... connect: connection refused` | Kamacu app not running (handshake still succeeds — do not trust the badge) | Start the app: `kamacu serve`, or the boot service from docs/install.md; re-run step 4 |
| Same refused error but with a different port in the URL | App started with non-default `--addr` | Add `"env": {"KAMACU_HOOK_BASE": "http://127.0.0.1:<PORT>"}` to the server config |
| Client fails to spawn the server; config shows a path with `~` or a dead path | Config holds an unexpanded or stale binary path | Re-register with the fully resolved absolute path (step 2.2) |
| `claude mcp list` warns `kamacu is defined in multiple scopes with different endpoints` | An old install (e.g. a previous checkout) left an entry in another scope | Keep one: `claude mcp remove kamacu -s <scope>` for the stale ones |
| An `opencode mcp add kamacu` run replaced a working entry without warning | `opencode mcp add` silently overwrites an existing `kamacu` entry | Check first (step 3 pre-check); restore the previous entry from the config if you clobbered it |
| Server entry missing from the client after "successful" add | Added in `local` scope from a different directory | Re-add with `--scope user`, or re-run from the right project directory |

## Feedback inbox

Task agents also receive `KAMACU_TASK_ID` and `KAMACU_SESSION_ID`. Keep these
inherited from the launcher. New questions and completions are detected from
terminal output. The [Inbox guide](inbox.md) covers user replies and recovery.
To watch other sessions, [wait for Inbox changes](mcp.md#monitor-and-answer-the-inbox).
Use the [reply tools](mcp.md#inbox-notifications-and-automations) only for the
user's explicit decisions.

## HTML artifacts

Artifacts are interactive previews attached to a task or Scratchpad
(`task_id: 0`). For self-contained HTML up to 1 MiB, use `publish_artifact`
with `task_id`, `html` and either `title` for creation or `artifact_id` for
replacement. Use `get_artifact_content` to read source files in bounded pages,
`rename_artifact` to change the title, or `delete_artifact` to remove a preview.

New artifacts stay local. To [share an artifact over the internet](artifact-sharing.md#use-mcp),
get explicit approval for that artifact, then call `share_artifact` with its exact
revision. Anyone with the link can open the snapshot, including its bundled files.
New links follow replacements automatically unless `auto_update` is false.
Check `list_artifact_shares` before replacing a shared preview with sensitive content.
Use `get_artifact_share_url` to recover an existing URL, `update_artifact_share` for
a manual update, `set_artifact_share_auto_update` to change automatic updates, and
`revoke_artifact_share` to remove access. Deleting the local file leaves its links active. The host uses its
signed-in account on the configured cloud server (default `https://kamacu.dev`).
The user signs in directly in Kamacu. Keep verification codes out of MCP and chat.

For larger uploads and multi-file bundles, choose one of the following formats.

- A `.html` file containing its CSS, JavaScript, and images inline.
- A `.tar.gz` containing `index.html` at the root plus local supporting files.
  Use relative URLs for those files. For example:

  ```sh
  tar -czf preview.tar.gz -C preview index.html assets
  ```

The limit is 20,000,000 uploaded bytes, 100,000,000 extracted bytes, 1,000 files,
and 20 published artifacts per task. Symlinks, hardlinks, unsafe paths, duplicate
paths, special files, and archives without a root `index.html` are rejected.
Directories and metadata have separate bounds to limit decompression overhead.

Use this protocol from either a local or remote agent:

1. Call `begin_artifact_upload` with `task_id`, `title`, `filename`, and the exact
   `size_bytes`. For replacement, call `begin_artifact_replacement` with
   `task_id`, `artifact_id`, `filename`, and `size_bytes`.
2. The result supplies `upload_id`, an absolute `upload_url`, `method: "PUT"`,
   required `headers`, and Unix `expires_at` (15 minutes). Upload raw file bytes
   with that method and those headers. With curl, use `--data-binary @file`, not
   multipart form upload. The local filename is never sent as a server path.
3. After HTTP 204, call `finalize_artifact_upload` with `task_id` and `upload_id`.
   Validation and publishing happen here; the new tab appears only on success.
   Retry successful finalization safely before the upload session expires. Conflicting replacements require
   beginning a new upload against the latest revision.
4. Use `list_artifacts(task_id)` to retrieve published IDs, titles, and revisions.

Keep the upload capability private. It permits writing only that pending
upload; it does not authorize finalization or other API operations. Interrupted
transfers can retry before expiry. Completed transfers are immutable. Failed
validation leaves the previous published artifact intact.

Previews run JavaScript in an opaque-origin sandbox. Browser storage, access to
Kamacu's DOM/session, forms, popups, workers, and nested frames are disabled.
CSP restricts scripts, styles, images, fonts, media, and connections to the
artifact's uploaded revision (plus embedded image/media data). CDN resources
and external API/WebSocket calls are blocked; bundle dependencies locally.
Do not depend on service workers, browser storage, or evaluation of strings as
JavaScript.

Connection Allowlists are disabled by default for browser compatibility. To
enable them, set the environment variable when starting Kamacu:

```sh
KAMACU_ARTIFACT_CONNECTION_ALLOWLISTS=1 kamacu serve
```

With this option enabled, interactive previews require native **Connection
Allowlists** support in the viewer's browser. A trusted renderer checks native
WebRTC blocking before parsing uploaded HTML; unsupported browsers show an
error and never execute uploaded code. The native policy additionally blocks
external navigation, redirects, and WebRTC/STUN. With the option disabled,
previews still use the CSP sandbox and resource restrictions described above,
but CSP alone cannot contain WebRTC or all external navigation.
Non-HTML assets remain usable as subresources but download on direct navigation.
Restart Kamacu after changing the variable.

See the [Connection Allowlists design](https://wicg.github.io/connection-allowlists/)
and [Chrome's implementation guidance](https://developer.chrome.com/blog/connection-allowlists-origin-trial).

Preview availability is checked before mounting the iframe. HTTP failures,
connection failures, unsupported browsers, and missing renderer readiness are
reported in the task UI. Retry rechecks availability and remounts the preview,
even if its revision has not changed.

New tabs do not steal focus. Visited previews stay mounted across tab switches.
When content changes, the viewer shows “Updated” with a Reload action; accepting
it resets interaction state. Reloading the task also resets state. Files survive
worktree cleanup and restart, and are removed when their artifact, task, or
project is deleted. Storage lives in `<database path>.artifacts`; orphaned files
are collected at startup and once per minute. Previous immutable revisions remain available until deletion
so an open old preview can still load its assets.

Scratchpad agents use `KAMACU_TASK_ID=0`. Pass `task_id: 0` to the artifact tools
to publish, list, or replace Scratchpad previews. They appear as tabs in Scratchpad
with the same sandbox, limits, rename, and removal controls as task artifacts.
