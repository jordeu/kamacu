# Running and developing Kamacu

[Quick start](getting-started.md) · [Settings](settings.md) · [Visual tour](tour.md)

## Access through a trusted proxy

You can access Kamacu from your phone through a tailnet-only Tailscale Serve proxy.

```sh
kamacu serve --allowed-host your-machine.your-tailnet.ts.net
tailscale serve --bg 7333
```

Use your machine's actual tailnet hostname, then open its HTTPS URL from your
phone on the tailnet. Repeat `--allowed-host` for additional trusted hostnames.
Values must be bare hostnames, without a scheme, port, path, userinfo or
wildcards. Matching is case-insensitive and allows any port for that hostname,
including browser API requests and terminal websockets. The server still binds
to loopback by default. Without this flag, the existing loopback rules apply.

**`--allowed-host` does not add authentication.** Anyone who can reach Kamacu
can access its terminals. Only allow a hostname whose proxy already restricts
who can connect, such as tailnet-only Tailscale Serve or Cloudflare Access.
Never use it for a public URL.

On a Linux server with PipeWire, click **Share audio** in the bottom bar
to use the browser's microphone and speakers with compatible agents.
See [browser audio](browser-audio-investigation.md) for requirements,
privacy and how to include agents already running during an upgrade.

## Create a draft release

After merging to `master`, run **Actions → Release → Run workflow** on `master` with an unused version tag such as `v1.22.0`. The [release workflow](../.github/workflows/release.yml) builds, tests and signs the Android companion before pushing the annotated tag. The APK displays the release version without the leading `v`. Its Android version code is the Release workflow run number plus two. Keep this sequence increasing for in-place upgrades.

The signing step requires two repository Actions secrets. `KAMACU_ANDROID_KEYSTORE_BASE64` is the base64-encoded release keystore with alias `kamacu-companion`. `KAMACU_ANDROID_KEYSTORE_PASSWORD` unlocks both the keystore and key. Keep a secure backup of both outside GitHub. Keep the same signing key across releases so Android accepts updates.

[GoReleaser](../.goreleaser.yaml) creates a **draft**. Check the release notes, the Linux and macOS archives for both architectures, `kamacu_<version>_android.apk` and `checksums.txt`. Verify all five files against the checksums. Publication is a separate step.

## In-app updates

Stable release builds check the public [Kamacu releases](https://github.com/jordeu/kamacu/releases)
when the web app opens and periodically while it’s in use. Tabs share an
hourly check. If GitHub is unreachable, Kamacu tries again after 15 minutes.
[Settings → Updates](settings.md#updates) shows the last result. **Check for
updates** skips either wait and shares any check already in progress.
Checks work without a GitHub login or the GitHub CLI.

Automatic checks and installation require a stable release on Linux or
macOS for AMD64 or ARM64. Development builds, prereleases and other
unsupported builds can still look up the latest stable release manually.
Kamacu never offers to replace those builds.

**What’s new** shows the release notes. **Update** installs the advertised
version in place. Kamacu must be able to write to the installation directory,
as it can with the default `~/.local/bin` install. It checks the archive against
`checksums.txt` from the same GitHub release and runs the extracted binary
with `--version` before replacing the installed file. A failed verification
leaves the running server and installed binary in place.

The original `kamacu serve` process keeps its PID and listening socket.
The address stays the same even if you let the OS choose the port.
During an update it waits for the old server to exit before starting
the new one with the same arguments and environment. If the new
server fails to start or takes more than two minutes to report readiness,
the supervisor restores the previous binary and tries to start it once.
This restores the executable only. Keep backups of important work and
your local state. The browser checks that the requested version is healthy
before showing **Done** and reloading the current URL.

## Restart with live sessions

Restart just `kamacu serve` as the same user, with the same database and
listen address. For the [Linux user service](install.md#5a-background-service--linux-systemd-user-unit),
run `systemctl --user restart kamacu`. For the macOS LaunchAgent, run
`launchctl kickstart -k "gui/$(id -u)/com.jordeu.kamacu"`. For a manual
start, press Ctrl+C in the server terminal and run your original command
again. The browser retries automatically. You can also reopen the task or
Scratchpad.

Each new agent and plain shell has its own Kamacu process. It keeps the PTY,
the latest 1 MiB of output, terminal size and monitoring evidence in memory.
Work can continue during a server outage. Monitoring, notifications and
server-backed tools pause until the server returns. An MCP call made during
downtime can fail. The server reconnects to the original process without
resending prompts or answers. If the agent exited while disconnected,
Kamacu recovers its exit status on the next start.

**Stopping the server leaves these processes running.** Use **Stop** in the
terminal to end a session. The usual task cleanup and Done timeout still
apply. A machine reboot, logout that ends user processes, or termination of
the session process ends the live terminal. Use **Resume session** if the
agent has a saved conversation. Existing tmux tabs keep their own recovery
behavior.

The first upgrade from a version without session workers still interrupts
terminals opened by that version. After upgrading, a running worker keeps
its launch version until the terminal exits. New sessions use the new binary.

### Runtime files

The server takes an exclusive lock in a private directory beside the database
(default `~/.kamacu/kamacu.db.sessions`). Very long paths use a private
directory under `/tmp` derived from the user ID and database path. Keep this
directory intact while terminals are live. It contains local Unix sockets
and temporary exit records. Terminal output, command arguments, environment
and MCP credentials stay out of these records.

The Linux systemd user service uses `systemd-run --user --scope` to give each
terminal its own scope. Make sure `systemd-run` is on the service PATH. Other
supervisors must allow the separate session processes to outlive the server.
Avoid commands that terminate every process named `kamacu`.

## Development

Build from a checkout with Go 1.27.5+, Node 22.22+ (Node 24 LTS recommended), npm and Make. If you have the source already, run the last two commands from its root.

```sh
git clone https://github.com/jordeu/kamacu.git
cd kamacu
make build           # Vite production build, then the Go binary → bin/kamacu
./bin/kamacu serve
```

The build embeds the frontend in the binary. Run it again after changing the web app. For live frontend updates, run `make dev-backend` and `make dev-frontend` in separate terminals. Vite proxies the API and terminal WebSockets to the backend.

## Debugging

Run `kamacu serve --debug` to enable debug-level console and file logs and
record monitoring and notification LLM interactions for troubleshooting.
Server logs are always written to `~/.kamacu/kamacu.log`, rotating at 10 MiB
with five numbered backups (`.1` is newest).

For Inbox pages, Catch-up and message history, the `inbox read` debug entry
records the view and sort direction. `lock_wait_us` measures time waiting for
the Inbox lock and `pool_wait_us` measures time acquiring the database
connection. `reconcile_us` covers session and snooze reconciliation.
`sql_us` covers the result queries and row scans, including the pending count
or history anchor check. Stored JSON decoding and HTTP encoding happen after
the connection is released. `response_bytes` counts the bytes written by the
handler. These entries omit message IDs, contents and raw query strings.

Use these directories to inspect debug transcripts.

```text
~/.kamacu/llm/
├── notifications/YYYY-MM-DD/HHMMSS.nanoseconds_batch-<batch-id>/
│   ├── summary.md
│   ├── group.json
│   ├── 001_<interaction-id>/
│   │   ├── prompt.md
│   │   ├── response.md
│   │   ├── metadata.json
│   │   ├── schema.json
│   │   └── provider.json
│   └── 002_<interaction-id>/...
└── monitoring/session-<session-id>/
    ├── summary.md
    └── YYYY-MM-DD/
        ├── summary.md
        ├── group.json
        └── 001_<interaction-id>/...
```

Open `summary.md` for links to the calls in order. Notification processing
keeps all repository groups, retries, and model/tool follow-ups in one batch
folder. Notification reply execution uses a separate `reply-<run-id>` folder.
Monitoring groups calls by terminal session and UTC day, with task and project
context in the summaries. All timestamps and date folders use UTC. Calls
without workflow context (such as profile tests) get their own `call-<id>` folder.

`prompt.md` preserves the full prompt. `response.md` pretty-prints JSON responses
in a Markdown code block and preserves non-JSON responses as text.
`metadata.json` records the model/profile, interaction and group IDs, timings,
errors (including notification response-validation failures), and token usage
when available. `schema.json` holds the response schema.
`provider.json` preserves raw provider output, HTTP status, or CLI stderr.
Interaction folders appear only once all their files are written.

Transcripts are created only in debug mode. Cleanup runs at startup and up to
once per minute when captures are written. It removes whole completed batch
folders or monitoring days older than seven days, then the oldest completed
groups to target 256 MiB total. Active notification workflows and the current
monitoring day are protected, so usage may temporarily exceed that target.
Copy groups elsewhere to retain them longer. Existing JSONL captures from
older versions are left untouched and are outside this retention policy.
Malformed or incomplete group manifests are preserved and skipped with a
warning, allowing startup and cleanup of valid groups to continue.

These files may contain private terminal, task, and notification content.
Directories use owner-only permissions (`0700`), and files use `0600`.
Provider authorization headers and configured credentials are not added to
transcripts.

## Refresh the screenshots

The tour uses a production build and sample API responses. The sample terminal stream, model connection and pull requests are fixtures. The script does not use a Kamacu database or a live CLI.

From the repository root, build and start a local preview.

```sh
cd web
npm ci
npm run build
npm run preview -- --port 4173 --strictPort
```

In another terminal at the repository root, install Playwright and axe-core outside the app dependencies and run the tour.

```sh
tools=$(mktemp -d)
npm install --prefix "$tools" playwright axe-core
"$tools/node_modules/.bin/playwright" install chromium
KAMACU_PLAYWRIGHT_PACKAGE="$tools/node_modules/playwright" \
  KAMACU_AXE_SCRIPT="$tools/node_modules/axe-core/axe.min.js" \
  KAMACU_TOUR_DIR=docs/images node scripts/tour-browser-check.cjs http://localhost:4173
```

Omit `KAMACU_TOUR_DIR` to run the assertions without overwriting images. Setting `KAMACU_AXE_SCRIPT` enables automated accessibility checks on each page, including open dialogs and menus.
Review the desktop and phone captures before committing them. The Activity dates and Inbox timestamps reflect the capture date.

To check the first-run experience against the actual server, run `make build` first. Use the Playwright installation above, from the repository root.

```sh
KAMACU_PLAYWRIGHT_PACKAGE="$tools/node_modules/playwright" \
  node scripts/first-run-browser-check.cjs bin/kamacu
sh scripts/install-test.sh
```

The browser check uses a temporary home directory, Git repository, local test endpoint and stand-in CLI. It verifies project creation, monitoring setup, a mobile task move, keeping the worktree, one-time prompt delivery and typing in the same live terminal after a server crash. The installer check uses offline archives and covers all four release targets.

To check the in-app updater after building the frontend, run the following
from the repository root with the same Playwright installation.

```sh
KAMACU_PLAYWRIGHT_PACKAGE="$tools/node_modules/playwright" \
  node scripts/update-browser-check.cjs
```

The check builds two disposable versions and serves release files on
loopback. It exercises release notes, a corrupt download, a successful
retry, progress shared across tabs, the new browser code, recovery from
a failed startup and a live shell across both restarts.

## Product website

The [Kamacu website](https://kamacu.dev/) is a single static page. Open
[website/index.html](../website/index.html) locally or run
`python3 -m http.server 8080 --bind 127.0.0.1 --directory website` from the
repository root. The static site needs no build or running Kamacu server.
Keep asset paths relative so they also work under `/kamacu/`.

Run the website checks with the Playwright installation from
[Refresh the screenshots](#refresh-the-screenshots). They open the local HTML
file and exercise the task tabs, sample cards and screenshot viewer at desktop
and phone widths. They also test the legacy Pages redirect with and without
JavaScript using intercepted requests. Optionally pass a preview URL as the
first argument to test the hosted site.

```sh
KAMACU_PLAYWRIGHT_PACKAGE="$tools/node_modules/playwright" \
  KAMACU_AXE_SCRIPT="$tools/node_modules/axe-core/axe.min.js" \
  node scripts/website-browser-check.cjs
```

To refresh the website screenshots, start the Vite preview as described above,
then run this from the repository root. The [website tour](../scripts/website-tour.cjs)
uses fictional Atlas Maps data and a fixed date to match the sample cards.
It captures both desktop and phone layouts at double resolution.

```sh
KAMACU_PLAYWRIGHT_PACKAGE="$tools/node_modules/playwright" \
  KAMACU_WEBSITE_DIR=website/assets node scripts/tour-browser-check.cjs http://localhost:4173
```

### Publish the website

The [hosting decision](website-hosting.md) keeps the website, viewer and
account API on the same Cloud Run service. Website updates ship with a
reviewed service revision. Publishing a Kamacu app release or pushing to
`master` does not deploy the site.

1. **Check DNS and HTTPS.** Keep the registrar's existing delegation to Cloud
   DNS. In the public `kamacu.dev.` zone, compare the apex A and AAAA records
   with **Cloud Run → Domain mappings → kamacu.dev**. The mapping should
   report a provisioned certificate and a routable domain. Google renews the
   certificate. Leave `www` unset and keep the Pages custom domain empty.
   No DNS edits are needed for a website release.
2. **Build the combined service.** Review the changes in `website/` and pin
   the full Git commit in the private cloud build. Package that directory
   only. Keep Google credentials out of this public repository and its Actions
   workflows. Reserve `/s/`, `/open`, `/v/*` and `/v1/*` for sharing. Keep
   the website free of service workers, cookies and third-party scripts.
3. **Verify the rollout.** With approval, stage the combined revision at
   zero traffic and run the browser checks against its tagged URL. Verify
   the responses below before and after directing traffic to that revision.
   Keep the previous combined revision for rollback.

| Unauthenticated request | Expected response |
| --- | --- |
| `GET /`, `GET /style.css`, `GET /site.js`, `GET /assets/favicon.svg` | 200 with the correct file type |
| `GET /s/` | 200 with the private, non-indexable viewer |
| `GET /v1/account` from curl without browser headers | 401 |
| `GET /missing` | 404 |

### Redirect the old Pages address

Keep the original site on GitHub Pages until the apex passes the checks.
With approval, run [Publish legacy GitHub Pages site](../.github/workflows/pages.yml)
from **Actions** on `master` with `mode=redirect`. The workflow requires a
direct HTTPS 200 response matching `website/index.html`. It replaces only
the Pages homepage, keeping existing asset URLs available. Update the GitHub
repository's **About → Website** field to `https://kamacu.dev/` with approval.

Open `https://jordeu.github.io/kamacu` and `https://jordeu.github.io/kamacu/?from=docs#install`
in a browser. The [redirect page](../pages/index.html) uses `location.replace`
to keep the query and anchor. Without JavaScript, an immediate HTML refresh
and a visible link lead to the homepage. Pages serves the redirect as HTML
with HTTP 200, so `curl -L` alone cannot verify the final destination.

For rollback, run the same workflow with `mode=website` to restore the
original page. If the combined service regresses, restore traffic to the
previous known-good combined revision. Leave DNS and share URLs unchanged.

## Session checks and usage

Click the **?** on the right of the bottom sessions bar to ask **What's pending?**
across the current project, the current workspace, or all workspaces. The dialog
starts with the current workspace, both In Review and In Progress cards, and
both active and closed terminals. Working agents, waiting agents with pending
Inbox messages, snoozed cards, and terminals containing drafts or choice dialogs
are skipped. Closed terminals resume only when
a previous conversation is available, and remain open afterward.

Checks run in the background, two at a time, with at least five seconds between
starts. The dialog minimizes when checks start, with progress beside the **?**
icon. Click it to reopen the details or cancel queued checks; started checks
finish normally. Closing the dialog leaves the queue running, while a server
restart stops it.

### Provider usage

[Choose panels per workspace](settings.md#workspace-usage-panels). Each panel reads account-wide limits from the CLI login available to the OS user running the Kamacu server. Usage is best effort because the providers can change their CLI endpoints.

| Provider ID | Login on the server | What the panel shows |
| --- | --- | --- |
| `claude` | Claude Code OAuth in `~/.claude/.credentials.json` | Subscription windows, model limits and extra spending when reported |
| `openai` | [Codex with ChatGPT](https://developers.openai.com/codex/auth/) in `$CODEX_HOME/auth.json` (default `~/.codex/auth.json`) | Plan, [Codex limits](https://github.com/openai/codex/blob/main/codex-rs/backend-client/src/client/rate_limit_resets.rs) such as 5-hour and weekly windows, reset times and credit balance when available |
| `gemini` | [Antigravity CLI](https://antigravity.google/docs/cli/commands/usage/) for personal Google accounts, or Gemini CLI for an eligible Code Assist account | Gemini model group limits in Antigravity, or [Code Assist quota](https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/code_assist/types.ts) by model. Both show percentages and reset times when reported. |

#### Google Gemini sign-in

**Personal accounts.** Google [retired consumer access to Gemini CLI through Code Assist](https://developers.google.com/gemini-code-assist/docs/deprecations/code-assist-individuals). Install Antigravity CLI 1.5.22 or later on the Kamacu server and make sure `agy` is on the server's `PATH`. Run [`agy login`](https://antigravity.google/docs/cli/reference/) as the same OS user, or `agy login --no-browser` over SSH. Kamacu checks the CLI version and login status, then calls `agy usage --json` without submitting a prompt. It shows only the Gemini group and the windows your plan reports. Some accounts only have a weekly limit.

**Code Assist accounts.** Sign in with Google in Gemini CLI. Kamacu reads `.gemini/oauth_creds.json` under `GEMINI_CLI_HOME` or the server user's home. A Gemini CLI login with `GOOGLE_CLOUD_PROJECT` or `GOOGLE_CLOUD_PROJECT_ID` set in the server environment takes precedence over Antigravity. The [Code Assist override](https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/code_assist/oauth2.ts) also takes precedence when `GOOGLE_GENAI_USE_GCA=true` and `GOOGLE_CLOUD_ACCESS_TOKEN` are set. Otherwise Kamacu tries a signed-in Antigravity CLI first, then checks Gemini CLI for an existing managed project. It never creates or enrolls a project.

#### Availability and refresh

**Not configured** means Kamacu found no supported login. API keys alone do not provide these quotas. **No access** means the account or project lacks quota access. For an expired login, open the relevant CLI on the server and sign in again, then refresh the panel. Each CLI manages its own login and token refresh. The browser and MCP receive normalized usage only.

Visible panels poll once a minute. Refresh targets one provider, respects a ten-second minimum between attempts and backs off after rate limiting. A failed request can show the last known result until three consecutive failures. Kamacu clears the previous result immediately if access is denied or the Antigravity command fails. Hiding panels stops the browser polling them. Claude’s background spending history continues independently.

#### HTTP API

`GET /api/workspaces` includes the ordered `usage_panels` array. Use `PATCH /api/workspaces/{id}` with `{"usage_panels":["openai","gemini"]}` to replace it, or `{"usage_panels":[]}` to clear it. Omitting the field preserves the current selection on update and defaults to Claude on `POST /api/workspaces`. Null, duplicate and unknown providers are rejected.

`GET /api/usage?provider=openai` reads one account. Append `&refresh=1` for a manual refresh. `GET /api/usage` defaults to Claude. Supported providers return HTTP 200 with `state` set to `ok`, `no_credentials`, `no_access`, `auth_expired` or `error`. Check `stale` and `fetchedAt` before using the numbers. Each window’s `utilization` is the percent used. Codex `credits.balance` is in credits. Claude `extraUsage` amounts use minor currency units.

#### Checking provider usage

To check a local login without printing account data, run `KAMACU_QUOTA_LIVE=openai go test ./internal/quota -run '^TestLiveUsage$' -count=1 -v` with the desired provider ID.

To exercise the UI against disposable workspaces and fixture providers, build the frontend and [install Playwright and axe-core](#refresh-the-screenshots). Run the following from the repository root. Omit `KAMACU_AXE_SCRIPT` to skip the focused accessibility checks.

```sh
KAMACU_BROWSER_TEST=1 \
  KAMACU_PLAYWRIGHT_PACKAGE="$tools/node_modules/playwright" \
  KAMACU_AXE_SCRIPT="$tools/node_modules/axe-core/axe.min.js" \
  go test ./internal/api -run '^TestUsagePanelsBrowser$' -count=1
```

#### Claude extra spending

The Claude quota indicator opens a popup showing extra-credit spending for the
current month and the configured monthly spending limit. When a subscription
window reaches 100%, the popup highlights today's recorded extra spending (UTC).
The minimized indicator shows only the Claude label and quota bar. Daily totals
survive restarts; partial days and missing data are identified in the popup.
Open **Daily extra spending** in the popup for the last 5 recorded days; this
history starts collapsed. Kamacu samples usage every minute while the
server is running, even with the browser closed, and keeps history across restarts.
Daily amounts are changes between samples assigned to the UTC day observed;
the first day and gaps are marked as partial. Earlier daily spending cannot be
reconstructed. Tracking uses the account identity in `~/.claude.json` to keep
accounts separate and survive token refreshes.
