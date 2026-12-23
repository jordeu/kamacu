# Terminal monitoring and inbox

Kamacu monitors each running agent’s terminal, including custom agents and Scratchpad. The working indicator follows terminal activity. A model detects questions, permission dialogs, blocking errors and completed responses. Start with the [visual guide to answering a question](tour.md#answer-a-question).

The Inbox shows a short headline for each message. Expand one to see the agent’s request, its reasoning and what needs a decision. For pull requests this may include the description from the terminal. If the explanation looks incomplete, choose **Open task** and read the original output before replying. **Catch up** shows the stored details without an extra model call.

## Setup

See the [illustrated first run](getting-started.md#choose-a-monitoring-model) for a walkthrough.

1. Open **Settings → Agents → Model profiles → Add model profile**.
2. Choose **Installed Claude Code login** or **Installed Codex login** to reuse the CLI's authentication on the Kamacu server. Sign in using that CLI first. Leave Model empty to use its default, or specify a model available to your account. Kamacu invokes the unmodified CLI; it does not copy OAuth tokens. Existing environment authentication overrides and provider subscription limits still apply.
3. Alternatively choose **OpenAI-compatible API or local endpoint**, or **Anthropic API**. Enter a base URL including its API version, such as `http://localhost:11434/v1` or `https://api.anthropic.com/v1`, and a model ID. For authenticated endpoints, name an environment variable containing the API key on the Kamacu server. Leave it empty for unauthenticated local endpoints. Keys are not stored in these settings or returned to the browser.
4. Use **Test connection**, save, then select the global default under **Settings → Agents → Terminal monitoring**. Scratchpad uses this default. Choose a workspace override under **Workspace overrides** or **Manage workspaces → Monitoring model**.

A model must be configured before starting new agents. A workspace without an override inherits the global default. A failing explicit override stays unavailable; Kamacu never silently sends its terminal text to another provider. Changes apply to running sessions. The selected model receives rendered terminal text, so choose its endpoint accordingly.

OpenAI-compatible endpoints must support Chat Completions with JSON-schema response formatting. Compatibility varies by server/model; test the actual endpoint. Monitoring is independent of the coding agent's provider.

## Inbox agent

**Settings → Agents** groups the monitoring, notification and inbox agents. Each
has an independent model selection. Notification source connections remain under
**Settings → GitHub**. Existing monitoring settings links still open Agents.

The Inbox agent is the final step of monitoring and notification processing,
before a new message becomes visible. It has its own editable, numbered text
rules and model limits. Automatic replies require a model and at least one
enabled rule. Saving rules does not process the existing backlog. Content refreshes
to an already published pending message do not replay the Inbox agent.

When a snooze ends or you choose **Reactivate**, the configured Inbox model checks
the message against current source evidence and related work. The message stays
in Snoozed during the check. The Inbox agent archives it only when the evidence
shows the whole request has already been handled or no longer applies. Archived
messages show the reason. If the check fails, the evidence is uncertain, or an
Inbox model is unavailable, the message returns to Pending. This check can only
archive a message. Reply rules and actions remain part of the publication flow.

A rule must clearly authorize both the case and the response. Specify the exact
repository/project, author, relevant evidence and permitted response or action.
For example, a rereview rule can require evidence that the logged-in user
previously approved the PR; release rules should name the exact author, project
and release criteria. These examples are not installed as automatic policies.
Ambiguous matches, unknown facts and conflicting rules leave the message in
Pending. Native terminal permission dialogs are never answered automatically.

Prior approval is a historical fact, separate from whether an approval is still
valid. When GitHub dismisses an approval after new commits, Kamacu can recover
the original APPROVED state from its recorded GitHub activity versions, matched
to the same viewer, PR and review ID. The current state stays DISMISSED. A
dismissal without recorded approval evidence means the earlier verdict is
unknown. The same facts are supplied to notification and review-session Inbox
questions; a rereview still has to check the new commits before approving again.

The agent can send text or select an existing action button. It cannot invent
buttons or execute independent tools. Notification evidence is refreshed before
assessment and checked again before a response, independently of collection
cursors and retrieval caches. Saved rules, model revisions,
message revisions and terminal input guards are rechecked before authorization.
Existing notification actions retain their durable execution and recovery checks.
If a proposal fails only the exact-quote evidence check, one read-only correction
call may replace its evidence quotes. It cannot change the selected rule or
response. The correction shares the assessment deadline and context budget;
failed corrections keep the message pending with its attempted response, rule
and original rejected proposal available for inspection.

Successful replies are published directly to Archived, labelled **Automatically
answered**, with the exact response, explanation and triggering rule text at its
saved revision. They never enter the visible pending queue or trigger a browser
notification for that queue. Assessment and delivery failures remain visible in
Pending with the attempted response and error. Uncertain terminal delivery is
never automatically repeated; inspect the terminal before sending further input.
Notification task-execution failures use the existing pending recovery notice.
Interrupted publication is recovered visibly after restart without rerunning the
Inbox model or resending a response. Full assessment inputs, model settings and
decisions are retained separately for audit.

## Android notifications

The [Android companion](android-companion.md#inbox-notifications-and-catch-up) can notify you while the app is visible or a call is active, including with the phone locked during a call. Tap a notification or **Catch up** in the companion to review and answer messages on the phone. You can use Catch up without starting a call.

## Browser notifications

Browser notifications for new inbox messages are enabled by default. Choose
**Allow notifications** in Kamacu's prompt and approve the browser's permission
request. Configure them under **Settings → Workspace → Browser notifications**.
If permission is blocked, allow notifications for the site in your browser settings.

Kamacu must remain open in a supported browser over HTTPS or localhost; background
tabs also check for messages. Clicking a notification opens that inbox message.
The existing backlog on startup and messages received while notifications are off
or permission is missing do not trigger notifications later.
Reenabling notifications starts with a fresh baseline. An archived message that
returns to the pending queue can notify again. In browsers with Web Locks, one
tab handles delivery and another takes over when it closes. Changing the setting
in one tab also updates other open tabs.

## Telegram inbox

In **Settings → Workspace → Telegram inbox**, paste the token for a dedicated
bot created with [BotFather](https://t.me/BotFather), then turn on **Send inbox
messages to Telegram**. Choose **Pair in Telegram** and press **Start** in
your private chat. The link is single-use, expires after ten minutes, and
grants its holder access to future inbox items. Keep it private.

Newly visible Pending items appear while the Kamacu server is running, even
with the browser closed. The integration uses outbound HTTPS long polling.
It sends the item’s title, question, and explanation to a Telegram cloud chat.
Reply directly to a question or tap a displayed answer. New revisions get a
fresh message. GitHub review requests show the same saved review choices as
the web inbox, including individual PRs, grouped reviews, and the option to
leave the updates alone when offered. Tapping a review choice queues the
selected PRs for Kamacu’s usual review workflow. On upgrade, a previously
delivered review request that is still pending gets a fresh message with
its review buttons. Use the new copy.

You can reply to completed work with a follow-up. Session closure,
board moves, other GitHub workflow actions, native permission dialogs, and oversized
questions direct you to Kamacu. Check the bot’s acknowledgement
before assuming an answer reached Kamacu. Telegram retains incoming updates
for up to 24 hours. If Telegram receives a notification but its confirmation
is lost, a retry can produce a second copy. Reply to the latest copy.
If Telegram rejects an individual item, Settings shows the delivery issue.
Kamacu retries that item after five minutes and continues sending later items.

Answering in the web inbox cancels any queued Telegram delivery for that
question. A notification already being sent may still arrive, and a delivered
copy stays visible. Late replies receive a notice that the item is no longer
pending.

Turn off the switch to pause both sending and answering immediately. Turning it
back on keeps your pairing and starts with newly visible items. Old Telegram
messages cannot be used to submit answers after a pause. **Disconnect and
forget bot** also removes the pairing and the owner-only token file beside
the instance database. To rotate a token, disconnect, revoke the token in
BotFather, and pair again.

## Catch up

Choose **Catch up** in the inbox sidebar (including its collapsed rail) or on the
Inbox page. It opens a full-page overlay without navigating or remounting the
current page. Close it or press Escape to return to the same page, scroll
position and draft, with focus restored to the opening button. Sidebar message
titles no longer open the old message dialog. While Catch up covers a terminal,
that terminal is not reported as being viewed, so new questions are not suppressed.
Task-page completion scans are paused and cancelled while covered; returning to
the task starts a fresh scan.

Each pass captures the entire pending queue in its current order. **Skip for
now** advances within that pass without dismissing, answering or reordering the
message. **Previous** restores the message's reply draft and selected choice.
New arrivals wait for the next pass. Successful answers and dismissals advance;
failed or stale requests keep the message visible. A changed message revision
requires reviewing the updated context before submitting a retained draft.

The message header shows compact project and repository/PR references. Hover or
focus a PR reference to preview its title, CI, human reviews and bot feedback.
The adjacent status button pins the preview for touch or keyboard use; the link
still opens GitHub. Previews load on demand and share the full PR section’s cache.
Catch up uses the event headline as its highlighted title, with the actual question above the response options. It shows the decision explanation as its main text, with **Read full context** for the fuller response. Older messages without an explanation show their existing context. The current message is not repeated in history; earlier messages remain newest first. Response
choices sit beside it on desktop and below it on mobile; choices require an
explicit confirmation. **Custom answer** is always visible alongside the choices and opens a short text field, including for completed work. Switching to a predefined choice keeps the custom draft but sends only the selected choice. Custom completion replies send follow-up instructions without moving the task or closing its session. Terminal-only prompts offer **Custom answer in terminal**, linking to the originating task or Scratchpad.

**How we got here** shows earlier messages from newest to oldest. History follows explicit task/notification associations,
excludes hidden and later messages, and loads older records on request. Related
task briefs show current state separately. The PR section uses the task view's
read-only description and shared status details: lifecycle, author, branches,
commit count, CI checks, human review requests/decisions, bot feedback, and status
freshness. The first PR starts expanded; other PRs load only when expanded,
and their caches are scoped to the repository as well as the project/PR number.
PRs can load before a task exists; unavailable information has separate
retry states. These are read-only lookups and never create workspaces or PR links.

## GitHub notification scope

The GitHub source collects the authenticated account’s notification feed across all repositories, including repositories that are not Kamacu projects. It includes read and unread threads and all subscription reasons, including watched-repository activity. It does not scan every accessible repository. Only updates since the source was enabled are imported. Existing source checkpoints are preserved; previously dropped notifications are not automatically backfilled and can reappear on a subsequent thread update.

The default has no repository or reason filter: assignments, mentions, review requests and watched discussions can all contain relevant feedback. For high-volume organization watches, use notification rules to exclude repositories or routine updates (with explicit mention exceptions if desired), or adjust GitHub watch subscriptions. Rules suppress Inbox messages after collection; they do not reduce collection/enrichment cost. Collection is paginated and bounded to 100 pages per poll; overflow retains the checkpoint for retry.

The processing agent receives an explicit `repository_registered` flag and can read GitHub context for unregistered repositories. It can link activity to existing tasks across projects, or surface an Inbox message asking whether to register the repository. Large task candidate lists are paged from the frozen batch so they do not crowd out source evidence. Starting reviews and creating tasks require a registered project; repositories are never automatically registered. Registration must be completed in Projects; an Inbox reply cannot register a repository.

### Mute a project or workspace

In the left sidebar, open **⋯** next to a project and choose **Mute project
notifications**. To mute every project in the active workspace, open the
workspace switcher and choose **Mute workspace notifications**. A crossed-out
bell shows where a mute applies. Use the same menu to unmute.

Kamacu archives pending and incoming GitHub notifications for the linked
repositories as **Ignored while muted**. They skip triage and create no Inbox
messages. Existing Inbox messages, agent questions and completions stay
available. Unmuting resumes new updates without replaying the archive. To revisit
one skipped update, open **Notifications → Archived** after unmuting and choose
**Move to pending**.

Workspace mutes apply to projects that join the workspace, too. Unmuting a
workspace leaves individual project mutes in place. If several projects share
one GitHub repository, its notifications stay muted until all applicable mutes
are off.

## Notifications and replies

- The inbox sidebar and Pending tab list messages in queue order, oldest first. New messages join the end, and monitoring updates preserve a message's position. **Move to end** puts a pending message at the back of the queue without answering or dismissing it. Queue order survives refreshes and restarts. Archived messages remain newest first.
- Watching a terminal suppresses its notifications, while status continues updating. Viewing means that exact terminal is selected in a visible, focused browser window. Any fresh window viewing it counts.
- An unanswered question appears after leaving, without requiring more terminal output. Returning hides its card and attention count; leaving restores the same card. Dismissal is permanent for that episode.
- A completion produced while watching is considered seen, even if inference finishes after leaving. Unrelated screen repaints preserve the evidence's original time.
- Explicit choices in conversational questions appear as clickable answer buttons. When no choices are offered, the monitor suggests two or three relevant replies based on the question and context. Suggestions do not invent missing user information. They are sent automatically only when an explicitly configured Inbox agent rule clearly authorizes the response. Clicking one sends its displayed text; you can also write your own answer. Updated choices invalidate older buttons.
- Ordinary conversational answers are saved and sent as plain terminal text. Recognized Claude Code single-select question dialogs show the original choices and descriptions as buttons. Choosing one navigates with arrow keys, checks the rendered selection after each step, and presses Enter. Multi-question dialogs can advance one question at a time; additional review screens require terminal interaction. Multi-select, preview, free-text entry and unrecognized layouts use Open task / Open Scratchpad. Native approval menus offer **Open task** / **Open Scratchpad** so the user handles them in the terminal.
- Replies check the screen revision and input generation before writing. If delivery is uncertain, the saved answer remains in Archived for manual recovery. After a server restart, interrupted delivery is explicitly marked uncertain. Other message writers and keyboard input cannot interleave between a reply’s paste and submit key. Kamacu never automatically resends it: a successful PTY write is not proof that the agent processed it.
- Completion cards always offer **Close session**, Open task (or Open Scratchpad), and Dismiss. Manual tasks also offer every legal forward board move: **Move to review and close session** from Todo/In progress, and **Move to done and close session** from Todo/In progress/Review. These controls are available even when the model makes no recommendation. Model recommendations are labeled **Recommended** using the scoped objective, project/repository, and terminal evidence. Scratchpad, PR-review sessions, and tasks already Done still offer Close session, without board moves. Closing alone leaves the task status unchanged.
- Published reviews complete review sessions even when they include nonblocking comments or optional follow-up offers. A resolved Renovate batch can recommend Done without waiting for informational post-merge CI; explicitly required validation or extra requested work remains outstanding and is explained in the message.
- Completion actions run when clicked or explicitly authorized by a clearly matching Inbox agent rule. Kamacu rechecks terminal freshness before closing. For a board move, it also rechecks the message and task status, saves the move and message answer together, and then closes the originating session. Failed or stale moves leave the session open. Open task and Dismiss archive the message and keep the session running. Inbox/MCP exits do not open another task-status dialog; only an exit from the actively viewed agent terminal offers that dialog.

The sidebar and full Inbox share pending counts. Hidden cards do not count. Model rewording updates the same attention episode rather than reopening a dismissed card. Fresh request evidence after user input starts a new episode, even if the question text repeats. Questions superseded by observed progress and questions belonging to stopped sessions are archived as unanswered, without inventing a user response. Existing inbox history and compatibility tools remain available for recovering older messages; there is no legacy status-monitoring mode.

Presence updates on terminal selection, navigation, focus, and visibility, with five-second heartbeats. Each document has its own identity and ordered beacons, so duplicated tabs and delayed requests cannot overwrite a newer viewing state. Page departure sends an explicit away beacon. If a browser disappears without a final update, its presence expires after fifteen seconds.

## Queued Codex questions

Codex can ask for input while it keeps working. Each queued question appears in the Inbox with its suggested answers. Choose **Open task** or **Open Scratchpad**, then press **Shift+←** in the terminal to open the queue. Submit your answer there. A normal prompt can clear other queued questions, so these cards offer no direct or automatic replies.

Answering a question archives its card and leaves the other questions pending. Kamacu also clears the card when you skip a question with **Ctrl+]** in the visible Codex editor, send a new prompt, interrupt the turn, or the turn ends. Dismissing a card in Kamacu only hides that Inbox message.

For local Codex CLI sessions, Kamacu checks new records under `$CODEX_HOME/sessions` (normally `~/.codex/sessions`) every second. It matches the running process or resume ID when available. Otherwise it requires an unambiguous rollout for the launch directory and time. Terminal monitoring still runs when the rollout is missing or ambiguous. The queue reader stores the question and choices in the Inbox and records that a reply arrived without copying the reply text.

## Operation

The Go server renders terminal bytes continuously, independently of browser attachment. Input and screen revisions guard delayed model results and replies. The renderer uses bounded screen/history storage and preserves split UTF-8/ANSI sequences. It matches terminal dimensions down to a single cell; terminals larger than 300 columns or 100 rows show monitoring unavailable rather than trusting clipped output. Resize invalidates pending replies. History compacts contiguous scroll overlap and single-line repaints, retaining original timestamps. More complex changes keep the full earlier screen so headings, repeated choices and code remain in context. The rendered evidence budget stays at 24,000 bytes, with at most 256 historical excerpts; unrelated excerpts are never joined into a single evidence quote. Rendering is synchronous to avoid dropped bytes; model inference runs outside the PTY/session locks.

The monitor sends the full current screen unchanged. After comparing the original lines for overlap, it removes trailing ASCII spaces from historical lines in the prompt. Each retained excerpt has a matching `history_age_ms` entry measured in whole milliseconds before the snapshot time `at`. A missing or inconsistent time gives `null`. The digest and precise history timestamps stay in memory. Kamacu checks quotes against the original text and dates them using the original line times. A multiline quote that matches only the compact prompt cannot support a work update or PR link.

The [Haiku history evaluation](monitoring-history-evaluation.md) covers the evidence replay, measured token usage and changes in classification.

The scheduler checks once a second, debounces stable output for two seconds, and limits attempts to at most one per session every five seconds. Continuously changing output is reconsidered after ten seconds. Four workers prioritize the oldest attempt. User input or model configuration changes cancel obsolete calls; changed screens reject old results. Each attempt has a thirty-second timeout, bounded input/output, and provider failures back off. Stable unchanged screens require no repeated calls. There is no spending cutoff.

Conversational approval requests such as whether to publish a review accept text
replies. They are distinct from native terminal permission dialogs. For a known
ready Claude text prompt with an unanswered question and explicit numbered
replies, classification must preserve all displayed choices in text mode. An
inconsistent result gets at most one correction call on the same frozen screen
and within the same thirty-second deadline. Both calls retain their own usage
and diagnostic records. A second failure does not publish an empty-choice card.
Native menus, uncertain input, plans, and quoted lists are not automatically
converted into reply buttons. No reply is selected or sent by classification.

The active-session bar lists open agent terminals until their processes exit, independently of classification. Meaningful terminal output or user input marks an agent working immediately, with a 15-second activity window. Identical repaints and resizing do not count as activity. Without recent activity, the terminal is idle; this does not mean the task is complete. A current model decision can identify waiting, errors, or an idle prompt. New activity invalidates that decision. This works for every agent engine, including custom agents. Provider/auth/quota failures remain monitoring diagnostics and do not hide sessions or introduce an unknown status. Settings show calls, failures, timeouts, last latency, and tokens when the adapter receives usage data; these counters reset on server restart. Codex's current final-text adapter does not expose token counts.

Installed-login inference uses a fresh temporary directory, disables project instructions, action tools, hooks and MCP, and removes inherited Kamacu task identity. It runs outside the ordinary session manager so the monitor cannot monitor itself. API adapters have no tools. Terminal contents are treated as untrusted data and model decisions must cite current visible evidence.

On upgrade, new agent launches stop injecting Claude status hooks or selecting the Codex hook profile. Unchanged former Kamacu Codex/OpenCode hook files are retired; user-edited files are preserved with a diagnostic. Optional artifact/MCP tools and user configuration remain available. Restart agents to load updated MCP configuration.

## Recovery and current limits

[Restarting the server](operations.md#restart-with-live-sessions) reconnects each live agent before the Inbox checks for stopped sessions. The worker preserves the rendered screen, evidence timestamps and input generation. Pending questions stay associated with the same agent. A changed screen or new input still invalidates an old reply. A new agent cannot inherit another session’s pending decision.

Claude retains its explicit conversation ID. OpenCode retains its existing session-list discovery. Codex's normal exit footer supplies its resume ID without hooks, and saved IDs resume directly. If no ID was saved, Resume asks Codex for the latest interactive session in the task worktree or Scratchpad root. If several conversations share that directory, Codex may select a different one; if none exists, Codex reports that it cannot resume. The Resume option can therefore appear for a configured Codex directory even before a conversation exists.

Strict screen-generation checks favor avoiding stale notifications. A continuously repainting UI or a slow/limited provider can exceed the intended 10–15 second response time. The implementation has synthetic installed-login checks and a recorded Codex renderer replay; broad live-terminal accuracy and 1/5/10-session load benchmarks remain necessary before treating that latency as a production guarantee.

## Verification

`make test` runs the real Codex queue check without caching when `codex` is on the path. After a CLI upgrade, run `make test-codex-queue` for just this check. The dedicated target fails if Codex is missing. A plain `go test ./...` also includes the check when Codex is installed, subject to Go's test cache.

The test starts the installed CLI in a Kamacu terminal with a temporary home and a local mock model. It checks three Inbox cards and alerts, opens the editor with **Shift+←** and verifies that the model receives the selected answer. It then skips the second question and interrupts the turn, checking that each card resolves independently. It needs no login, API key or paid model call.

```sh
npm ci --prefix web
npm run build --prefix web
npm test --prefix web
make test
# Against a local Vite preview, using isolated API fixtures:
KAMACU_PLAYWRIGHT_PACKAGE=/absolute/path/to/playwright \
  node scripts/catch-up-browser-check.cjs http://127.0.0.1:4173
KAMACU_MONITOR_CORPUS=1 go test ./internal/monitor -run TestInstalledLoginCorpus -v
KAMACU_MONITOR_MESSAGES=1 go test ./internal/monitor -run '^TestInstalledLoginExplanationQuality$' -v
KAMACU_BROWSER_TEST=1 KAMACU_PLAYWRIGHT_PACKAGE=/absolute/path/to/playwright \
  go test ./internal/api -run '^TestInboxBrowser$' -count=1
```

The live corpus is opt-in and submits only synthetic fixtures to the current Claude/Codex logins. The explanation quality check uses Claude Sonnet with synthetic reviews, implementation results, troubleshooting, completions, permissions, errors and simple questions. It checks that decisive facts survive, short requests stay short, and internal routing details stay out of the message. The deterministic PTY test covers question → deferred inbox → plain reply → completion, including completion inference finishing after departure. Browser checks cover desktop/mobile inbox, task and Scratchpad navigation, model selection/inheritance, and optional integrations. Set `KAMACU_BROWSER_EXECUTABLE` to an installed Chromium executable if needed. Race detection additionally requires a C compiler and `CGO_ENABLED=1`.

## External notification sources

Add a source under **Settings → GitHub → Notification sources**. Collection uses the server's bound
`gh` account and repositories linked to registered projects. Polling, collection,
and manual archiving do not invoke a model or change GitHub read state.

The **Pending** list, counts and processing runs include only notifications from
active sources. Pausing a source keeps its checkpoint and holds its notifications
until you resume it. Turning off the GitHub integration also holds GitHub
notifications. Disconnecting a source keeps its history. Reconnecting creates
a new source and leaves the old source's notifications out of future runs.

Choose a notification processing model independently of terminal monitoring.
**Process pending** captures the pending event revisions, rules and Inbox history.
The Notifications page also offers automatic processing every 5, 10, 20 (the default
interval when enabling), or 40 minutes. Automatic processing is off until enabled.
The saved interval applies in the background while the server runs, even with the
view closed. Changing the interval or restarting the server starts a fresh wait;
turning it off leaves any active run to finish. Empty queues are skipped and active
runs are reused rather than duplicated. A notification model must be configured.
One batch agent reads the plain numbered rules and context, with bounded read-only
lookups when needed. It decides relevance, grouping, task ownership and wording
in one workflow. Rules have stable IDs and save directly; there is no compiler,
held category, or automatic uncertainty-rule bypass. Preview runs the same agent
without publishing messages or starting work.

The Notifications page uses the full available width for its processing panel.
While a batch runs, it shows the current stage, completed discussion counts for
retrieval and freshness checks, GitHub requests, analysis passes, context lookups,
and elapsed time. Model work has an activity indicator rather than an estimated
percentage. Progress is live telemetry exposed by the regular status poll; it
does not add database writes or authorize actions. Saved batch status and audit
records remain the authority for completion and failures.

The configured model call deadline applies separately to each model response
and read-only lookup. Source retrieval and earlier responses do not consume a
later response's allowance. Processing and previews also have an overall
deadline of `(2 × max_reads + 6) × timeout_seconds`, covering the bounded model
turns, lookups, setup and freshness check. Parent cancellation still stops the
workflow. A model or lookup timeout leaves notifications pending and does not
trigger another model call. Failed lookups remain in the diagnostic trace.
Single-call operations such as model connection tests
retain a single configured deadline.

When gathering source evidence, Kamacu gives each thread 30 seconds to load
saved activity and read GitHub. On a first scan, it finds earlier batches by
source and thread URL before reading their saved decisions. To diagnose a
timeout, compare the `activity_bootstrap` and `github_request` stage durations
for the same batch in the server log. Several threads can run at once, so their
durations can overlap.

A new approval from another reviewer on the user's open, non-draft PR can
require a merge decision even when it contains no requested fixes. Subject to
explicit exclusion rules, the agent asks whether to merge and proposes a task
handoff to check prerequisites before merging. Earlier findings already routed
to that task do not cover the later approval; an existing Inbox decision about
the same approval or merge request does. Own replies in the discussion are
evaluated separately. Approval does not by itself establish passing CI or
mergeability, and notification processing never performs the merge.

Before publishing, Kamacu checks whether any source discussion changed during
processing. It refreshes only changed discussions and supplies them as final
notes alongside the previous proposal and existing read results. The agent can
revise the complete response once, preserving unaffected work. Routine bot
updates do not themselves require feedback. This check does not restart the
batch repeatedly; saved actions still validate current state when executed.
Refreshed evidence receives new IDs; obsolete source reads cannot be cited in
the final response. Large source bodies appear once in the prompt. The batch
trace retains the refreshed evidence, original reads and previous proposal,
including when the final revision fails.

### Saved notification inputs and downgrades

Kamacu keeps a batch's original task descriptions and recent work even after
the tasks change or disappear. Use `get_notification_batch` with `input: true`
or `GET /api/notifications/batches/{id}?input=1` to read that input. Each
chunk has its own batch ID. Ordinary detail requests omit the input.

After a request and its chunks finish and all Inbox cards have published,
a background worker shares identical task objects across completed and failed
batches. It verifies the reconstructed bytes before committing each batch.
Interrupted work resumes on restart. Unrecognized inputs stay in their
original form. SQLite can reuse the freed pages, so the file may stay the
same size until a separate rebuild.

Before switching to a binary that predates migration 77, stop the server
and back up the database. Allow space for the expanded JSON and SQLite
write-ahead log. With the **new** binary, run this against the offline file.

```sh
kamacu expand-notification-snapshots --db /path/to/offline/kamacu.db
```

The command requires migration 77 to be the latest applied migration. It
checks the length and checksum of each packed input and restores all the
original JSON in one transaction. If it fails, keep using the newer binary
until the rollback succeeds. Starting the newer server again reapplies the
migration and resumes packing.

### Saved option actions

Each actionable notification option carries its own versioned sequence of typed
application operations. Different buttons can target different PR subsets or
existing tasks. The browser sends only the option ID and question revision;
Kamacu atomically saves that exact option action with the answer. Selecting a
button does not invoke the orchestration model. Clarification choices are marked
as replies and are interpreted like free text.

Supported operations are `start_reviews`, `run_recurring_task`, `continue_task`,
`create_investigation`, `send_to_session`, `close_session`, `complete_task`,
`update_task`, `associate_pr`, `ignore`, and `open_task`. Sequences have 1–10
operations and up to 20 PRs per operation. A task reference can refer to an earlier
task-producing operation instead of inventing an ID. Operations cannot execute
arbitrary MCP tools, shell commands, or GitHub mutations. Task-agent instructions
are saved and previewable before the user selects an option.

Review actions open or reuse proper PR review tasks, verify current PR state and
account identity, resolve the configured review prompt, start/resume an agent if
needed, wait for its input readiness, and submit the prompt with bracketed paste
followed by a separate Enter key. Existing initialized review agents receive the
saved follow-up context; initial prompts with uncertain delivery are never resent.
Starting an agent is not counted as successful handoff until submission succeeds.

Task continuation and recurring operations reuse current task sessions or resume
stored conversations and deliver the saved instructions. Investigation operations
create a task and deliver their instructions. Completion operations stop only the
explicit captured session, check for new input or replacement sessions, and use
the board's existing transactional move/recurrence behavior. Ignore and navigation
require no model or source enrichment.

### Free text, progress and recovery

A free-text reply uses one bounded notification-model planning call to produce the
same typed operations, or a focused clarification. The executor then runs without
further model calls. It does not ask a model to choose each tool, inspect tool
success, or write a final completion message. Task agents still use their own
models for actual work.

The action worker is separate from collection and triage. Each execution records
its exact action, resolved task/session IDs, per-step intent, arguments and result.
**Execution steps** in the Inbox exposes the durable trace. Failed/blocked actions
create a visible pending follow-up with task links and the original execution
trace. Failure notices are recorded durably and delivered after restart or a
transient publication failure, without replacing another pending question. When every attempted mutation
has a definite outcome, **Retry unfinished steps** reuses recorded successes
without another model call. Uncertain writes offer inspection instead of retry. Grouped reviews track
independent PR handoffs without a model-step ceiling. Overall outcomes include
succeeded, blocked, failed, partial and uncertain; submission means PTY delivery,
not completion of the task agent's work.

Before side effects, Kamacu checks current identity/source gates, rule revision,
task roles and relevant session/task/prompt preconditions. Busy sessions wait for an idle input prompt by default. An explicitly labelled
“send now, even if working” alternative can submit to a working input surface;
permission/choice dialogs are never answered automatically. Changed targets
produce specific attention/progress states instead of guessing or interrupting
work. Completed steps are reusable after restart. Interrupted mutations remain
uncertain and are never automatically repeated; interrupted reads are blocked for
inspection. Task and session links survive partial execution.

Migration preserves old history and uncertain executions, retires older pending
notification cards, and returns unexecuted inputs to pending for regeneration.
It does not replay previously answered or uncertain work.

When a saved action cannot finish, its notice names the stopped step and affected
tasks, distinguishes prompts that were sent from those still pending, and gives
concrete recovery instructions. Readiness failures offer **Retry sending review
prompts** (or instructions) when safe, reusing recorded setup and successful handoffs.
If retry is unavailable, the notice asks for inspection and new instructions.
Uncertain mutations require inspection and never offer automatic retry.
**Dismiss this notice** closes the notice without cancelling existing work.

The task's recorded agent startup can advance its own `todo` guard to
`in_progress` when the same agent session still owns the task. A completed,
deleted or otherwise changed target of unfinished work invalidates the saved action; retrying the
unchanged action is not offered. For a completed recurring task, a uniquely
matching pending instance can be proposed with a fresh saved action, requiring
an explicit choice before switching tasks.

Failures without a clear deterministic explanation receive one read-only model
diagnosis using the saved action, journal and current task state. Diagnosis
cannot execute work or override guards. Its result is persisted so publishing a
notice again does not repeat inference, and is not reused for another failed
run. If diagnosis is unavailable, the notice shows the concrete recorded error
in its visible text instead of a generic "action could not finish" question.

Retry guards apply to unfinished operations; a completed task does not block
unrelated remaining work. A session started by the action retains its input
guard, so manually entered instructions cannot be followed by a duplicate
handoff on retry. After entering input in its terminal, provide fresh instructions
instead of retrying the old sequence. Optional recurrence metadata cannot hide
the underlying failure notice.

### Automatic recording recovery

A readiness check or other read-only operation cannot create uncertain side
effects. Temporary database failures retry the same journal write before any
work is repeated. Lost read results can be read again. Successful side effects
are reused, while unconfirmed side effects remain blocked for inspection.

Recovery uses persisted attempts and backoff (five automatic resumptions), and
updates the original message's execution progress without creating a question.
Task, session and input guards are checked again before continuing. Startup
reconciles older read-only recording failures only when all mutations are known
and the user has not handled the failure notice or started a retry. Superseded
notices are archived while recovery runs and refreshed if a real problem remains.

If the database remains unavailable, the final notice is an **Operational
issue**, with no required reply or free-text answer form. A bounded read-only
model diagnosis can explain the failure, but cannot authorize a repeated side
effect. Execution history is derived from the journal; a history-cache or UI
progress failure does not invalidate confirmed work.

Database diagnostics report connection-pool waits and journal transaction time
separately. Agent-status polling releases its database cursor before inspecting
transcripts and scans the transcript tree once per request.

### Pending instruction reconciliation

When an Inbox action cannot establish a safe agent input prompt, Kamacu records
its exact unsent instruction, task, session, input generation, blocker and terminal
snapshot separately from the execution journal. Session lifecycle changes wake a
reconciliation worker; a five-second poll also discovers terminal and work-summary
changes. Evidence must settle for two seconds. Assessments are at least 30 seconds
apart per handoff, and the same evidence is assessed at most once, including after
restart. Redraw counters and summary timestamps alone do not trigger another call.
The worker uses the notification model, independently of notification collection
and action execution. Assessment inputs, results and errors are retained for audit.

A read-only assessment distinguishes work already handled, work underway, a
specific decision, an outstanding instruction and insufficient evidence. Completion
requires a quote from current terminal/work evidence, rather than task status or
an input counter. New evidence invalidates a response produced against an older
snapshot. No assessment submits input, answers an agent question or changes a task.

Work already handled closes the notice as **Reconciled**. Work underway appears in
history as **Work in progress** and remains tracked. A later relevant decision
reopens that same notice with its concrete question. Outstanding instructions can
be offered as an explicit, freshly guarded handoff to the same session (review
handoffs retain the review workflow and PR checks). Unknown outcomes offer task
inspection, not a broad retry. Multi-task requests stay visible while any handoff
needs attention. Answers and dismissed notices remain immutable history.
Existing pending readiness notices are imported; handled notices are not reopened.

### Incremental GitHub notification evidence

Notification collection still polls GitHub threads and durably saves their raw
versions before advancing the collection checkpoint. Processing now keeps a
separate activity cache per registered source/account and PR or issue. The cache
stores immutable, monotonically numbered versions of comments and reviews. Body
or review-state changes create a version; a timestamp-only update does not.
Restoring an older body after another edit creates a new version too.

Ordinary comments and inline review comments use `since` with a five-minute
overlap after a complete fetch. The review catalog is compared against saved
versions because GitHub's REST review-list endpoint has no `since` parameter.
That same catalog supplies current approval facts within the read scope. Every
newly submitted review brings in its inline comments, including comments drafted
before the checkpoint. Current PR state, head, reviewers and approval facts stay
in every processing input. Complete reconciliation scans occur when processing a
subject whose last full scan is at least 24 hours old.

Fetched and processed checkpoints are independent. Complete fetches may advance
the retrieval cursor before inference succeeds because all undecided versions
remain in the durable cache. Cached undecided entries absent from a later delta
are revalidated using their individual GitHub resource endpoints. Deleted or
inaccessible entries are represented as availability metadata; their old text is
not replayed as a current request. Deleted latest-comment pointers do not block
processing when the authoritative comment and review streams are complete.
First scans use the source registration time as the unseen-activity boundary,
not the latest notification timestamp. Existing descriptions and activity before
that boundary remain context. Legacy snapshots seed only each resource's latest
acknowledged content; restoring an earlier body remains new activity.

The model receives new activity, the current description, parent context when
cached, related work and Inbox history. Large generated coverage tables from
`github-actions[bot]` are represented by their coverage header and all text outside
the table. Reports with a direct mention are kept in full. All original versions
remain available through the read-only `read_activity` tool. No bot category is
automatically ignored: the numbered text rules still determine relevance.

The compact index budgets evidence across the whole batch and includes all new
activity inline before asking the model for a decision. When needed, it omits
older discussion context, which remains available through read-only lookups.
Mandatory evidence does not compete for the optional lookup allowance. If the
new activity and index cannot fit the input budget (half the context budget,
reserving space for prompts and later lookups), processing fails before a model
call and keeps notifications pending. The same preflight runs after a source
refresh. Use a larger context budget or a smaller selection for oversized inputs.

Review streams and ordinary comment streams have independent retrieval limits,
instead of competing for one 96 KB allowance. Missing required pages, resources
or exceeded retrieval limits leave notifications pending with a processing error.
A manifest lists every new activity version. Each must be assigned exactly once
to a model decision. A compact index preserves required activity text; older
context can be retrieved through complete read pages when needed.
Current evidence membership comes from the durable delta, not proximity to the
GitHub notification timestamp.

Inbox publication, raw-notification archiving and acknowledgement of the exact
activity versions share one transaction. Newer fetched versions are not marked
processed by an older result. The bounded final freshness pass merges additional
activity even if the PR metadata timestamp did not change. Processing details
record new/unchanged items, retrieved text bytes, current evidence bytes, actual
GitHub requests, decision rounds and read-only lookups. Decision rounds count
application-level model requests, not retries internal to a model provider.

**Check for missed notifications** previews the latest ignored decisions made
with incomplete evidence in the last seven days. Nothing is changed by that
preview. Select specific entries and choose **Move selected to pending**, then
use **Process pending** to reassess them. Repair revalidates the preview revisions,
forces a complete retrieval, preserves past messages/decisions, and widens the
activity window so older missed feedback is not treated as baseline history.
No task, terminal action or model call starts merely by queuing a repair.
The corresponding endpoints are `GET /api/notifications/repair` and
`POST /api/notifications/repair` with the selected preview objects in `items`.

Explicitly moving an archived notification back to pending and running a rule
preview deliberately replays the selected activity window, including handled
versions. These inputs are labelled `activity_delta.replay`; prior receipts and
Inbox history are preserved. New issue bodies and release announcements remain
activity, so direct mentions in their primary content are not lost as historical
description context. Bootstrap widens its window when recent legacy decisions
have recorded retrieval gaps; explicit repair can promote previously unseen
context without replaying versions already acknowledged by completed decisions.

`read_thread` provides older cached discussion, optionally limited to one review.
Its pages and full `read_activity` lookups are restricted to batch subjects and
versions present at the scan receipt; a concurrent later edit cannot enter an
earlier decision through a history lookup. Historical results are explicitly
labelled, and source refresh invalidates older thread/activity read results.

## Workflow automations

Open **Automations** at the bottom of the right sidebar (in mobile navigation on
small screens). **Activity** groups notification triage, the Inbox assessment and
delivery around one message. Open the message for its choices, source, linked
tasks and execution details. Opening Automations reads existing activity. Select
**All boards** to include unassigned notifications. The sidebar shows whether
automatic replies are enabled for the selected board. **Process all pending** runs
the shared notification queue from any board.

**Triage notifications** controls the schedule and rules for turning source
activity into Inbox messages. Turning the schedule off leaves collection and
manual processing available. Under **Handle inbox messages**, automatic replies
and snooze rechecks have separate controls and share the configured Inbox model.
Existing configurations retain their settings and existing rules apply across all
boards until edited.

Choose **Add rule** to configure either automation manually. While responding to
an Inbox message or reviewing a raw notification, use **More rule actions (⋯)**
to open the same editor with a source example. A typed answer or selected
Catch up choice becomes an editable draft. Choose a board or **All boards**,
describe the condition and action, then optionally preview against the example
or recent activity. A board preview uses examples that belong unambiguously to
that board. Previews use the configured model when an assessment is needed.
If settings change while you are editing, you can review the latest settings
and keep your draft. Saving leaves your current reply available to send.

A triage edit preserves pending threads' captured rules and existing message
actions. A later update to the same thread uses the policy for its newest
collected event. Explicitly returning an archived notification to Pending
requests a fresh evaluation. Board-scoped reply rules require one unambiguous
board. Uncertain or conflicting instructions leave the message pending with
the assessment reason available for inspection.
