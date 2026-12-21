# Agent integration

Session status and inbox notifications come from terminal monitoring. Configure
its model in **Settings → Agents → Terminal monitoring**. See [the inbox guide](inbox.md).

The optional MCP integration provides the [Kamacu tool catalog](mcp.md), including
terminal input, Inbox decisions, GitHub reviews, automations and settings.
Use a trusted client with confirmation for sensitive actions. For an inspection-only
client, use a manual registration with `kamacu mcp serve --read-only`.
Agents ask questions and show completion reports normally in the terminal.

## Enable

Open **Settings → Agents → Kamacu integrations** and choose **Enable**
for Claude Code, Codex, OpenCode, Pi or Google Antigravity. This creates a user-level `kamacu mcp serve`
registration and adds a project context instruction to the agent’s global guidance. The client must be installed on the host and available on Kamacu's
PATH. Integration is opt-in.

The equivalent commands are included in the binary:

```sh
kamacu integration enable claude
kamacu integration enable codex
kamacu integration enable opencode
kamacu integration enable pi
kamacu integration enable antigravity
kamacu integration status
```

Enable only the clients you use. Commands return JSON status. The server must be
running for MCP tools to work, but registration itself needs no network connection
or running Kamacu server. Start a new agent session after setup or repair.

Setup changes configuration for the account running Kamacu, on the server host.
It does not configure the computer viewing a remote Kamacu page. Custom engines
can use a manual MCP registration; see [MCP setup](install-mcp.md).

## Files and scope

| Client | MCP registration |
| --- | --- |
| Claude Code | User entry in `~/.claude.json` |
| Codex | Codex's `mcp add` command edits its user configuration |
| OpenCode | `~/.config/opencode/opencode.json` or existing `opencode.jsonc` |
| Pi | `~/.pi/agent/mcp.json` |
| Google Antigravity | `~/.gemini/config/mcp_config.json` |

`CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `XDG_CONFIG_HOME`, and `PI_CODING_AGENT_DIR` are respected for the
corresponding client configurations. The installer preserves unrelated settings
and comments. OpenCode configuration with both JSON and JSONC files requires
consolidation before automated setup. Project-specific configuration can shadow
these user-level MCP entries; check it if a newly started client still connects
to a different Kamacu server.

Task identity and connection credentials remain in the runtime environment.
Kamacu forwards the variables to Codex and uses environment references in Pi's
MCP registration.

## Google Antigravity

1. Install [Antigravity CLI](https://antigravity.google/docs/cli/) **1.6.0 or later** on the Kamacu host. Make sure `agy` is on the server’s PATH. Run `agy login` as the same user, or `agy login --no-browser` over SSH. Check with `agy login --status`.
2. Select **Google Antigravity** for a project or task. To choose a model, open **Settings → Agents → Coding agents → Configure → Discover models**. Kamacu reads `agy models` and passes the saved model ID with `--model`. **Agent default** uses the CLI’s own selection. The [Google Gemini usage panel](operations.md#provider-usage) already reads the Gemini quota from `agy usage --json`.
3. Start the task. Review any folder trust or tool permissions in the terminal. If a trust screen prevented automatic delivery, trust the folder only if appropriate, then use **Agent actions → Send description** once the empty prompt appears.

Kamacu runs [interactive `agy`](https://antigravity.google/docs/cli/reference/) in the worktree with `--no-server`, so each terminal and its MCP children use that task’s environment. The CLI also offers `-i` for an initial interactive prompt and `-p` for headless use. Kamacu submits the description through the terminal when the editor is ready. This keeps prompts out of process arguments. Configure [terminal monitoring](inbox.md) separately to receive conversational questions and completion reports.

On a fresh launch Kamacu sets a [session-only terminal title](https://antigravity.google/docs/cli/title/) to capture the first conversation ID. The CLI’s exit message provides a fallback. **Resume** uses `--conversation <id>` for that specific conversation, even in a shared folder. Use Kamacu’s reset action to track a new conversation. Switching conversations inside `agy` leaves the original link in place.

**Import recent sessions** reads `~/.gemini/antigravity-cli/conversation_summaries.db` and checks for `conversations/<id>.db`. It uses the first workspace directory and skips subagents. If available, the preview extracts the first explicit user request from `brain/<id>/.system_generated/logs/transcript.jsonl`. Keep the native conversation files in place for resume.

For optional MCP tools and selected task context, enable the integration above. Check `/mcp` inside a new session. Kamacu adds its guidance to `~/.gemini/config/AGENTS.md`. Antigravity also reads [workspace rules](https://antigravity.google/docs/rules/?tab=cli) in `AGENTS.md` and `GEMINI.md` and discovers [project skills](https://antigravity.google/docs/customization-discovery/?tab=cli) in `.agents/skills/`. Kamacu passes the selected memories and skills through `KAMACU_PROJECT_CONTEXT` without creating files in the checkout.

## Pi sessions and models

Install Pi 1.6.1 or later on the Kamacu host, sign in to the provider through
Pi, and select Pi in the project, task, or Scratchpad settings. To offer model
choices on tasks, open **Settings → Agents → Coding agents**, choose **Configure** for Pi, then discover or add
provider-qualified IDs such as `provider/model-id`. Save the models you want
in the task picker. Use **Agent default** to leave the choice to Pi. For models
registered by extensions, supply a discovery command that lists those models.

The selected task model applies the next time the agent starts or resumes.
Kamacu tracks the conversation it launches. Use Kamacu's Reset to start a
new tracked conversation. Pi's own `/new` and `/resume` can still switch
conversations within the terminal. Kamacu keeps saved Pi transcripts in a
private directory alongside its database and offers Resume after Pi has
written the conversation there.

## Task memories and skills

Each task has a folder of links to its selected guidance. Edit the source files
in the following locations under `~/.kamacu/` when using the default database.

| Scope | Optional memory | Skill directories |
| --- | --- | --- |
| Global | `memory.md` | `skills/<name>/` |
| Workspace | `workspaces/<id>/context/memory.md` | `workspaces/<id>/context/skills/<name>/` |
| Project | `projects/<id>/context/memory.md` | `projects/<id>/context/skills/<name>/` |

Open **Context** next to **Diff** on a task to inspect its saved selection,
even before creating a worktree. Filter skills by name, description, path or
scope. Expand a skill or memory to preview the first 256 KiB of the current
file. Linked skill directories are supported. The preview skips file links
that lead outside the source directory. **Refresh** checks the links again without
repairing them. The tab doesn’t track which files the agent has read.

Give each skill a `SKILL.md` with a name and a description of when to use it.
Supporting files can sit alongside it. Use a Markdown heading to describe a memory.

### Choose the inclusion rules

Use [Settings → Task context](settings.md#task-context) to edit the rules.
With the default database, each scope has an optional `inclusion.yaml` beside
its `skills/` directory. Custom database instances keep their rules in their
own instance directory, including the global rule file for that instance.
The shared global library still lives under `~/.kamacu/`. The editor rewrites
a single scope’s file atomically when you save. Keep explanatory notes
elsewhere because saving normalizes YAML formatting and removes comments.

For example, a workspace can require a review workflow and offer a specialist
lookup only when relevant.

```yaml
version: 1
memory: always
skills:
  review: always
  storage-pricing: dynamic
```

An unlisted skill starts as Dynamic, except for the two global bundled names
`find-project` and `new-task`. A present `memory.md` starts as Always. Each
memory is independent. A workspace or project can add a requirement for an
inherited source in `require` using the full catalog ID. The editor saves this reference
without copying files. Only project files support `enabled: true` for dynamic
task creation. Missing files use version 1 defaults.

The most specific available skill with a given directory name wins, in
project, workspace and global order. A requirement at any applicable scope
applies to the winning version. A child cannot remove a parent’s requirement.
Local requirements survive a parent rule being added and removed again.
When an explicitly required source disappears or a workspace transfer makes
it inaccessible, restore it or clear the original requirement. Dynamic
creation stops until required sources are available. Review malformed YAML
in the named scope before retrying.

### Create and resume tasks

Discover the mode using `list_project_context` with `project_id` and
`view: "dynamic"`. See the [MCP request examples](mcp.md#choose-task-context).

| Project mode | If the creator sends no context fields | Explicit empty list |
| --- | --- | --- |
| Legacy | Every available memory and the winning version of each skill | `context: []` gives an empty selection |
| Dynamic | Always items when there are no options. Otherwise a `selection_required` conflict returns the choices | `dynamic_context: []` with the current `context_revision` keeps Always items |

In dynamic mode issue imports, new PR reviews, session imports and notification
investigations receive Always items without an interactive question. A task’s
**Context** tab shows the saved distinction between automatic and selected
items even after settings change. Inclusion makes a skill available to the
agent. Its instructions determine when to invoke it.

### Recurring tasks

Dynamic series retain the optional source IDs. Each successor resolves the
current Always rules and adds those exact IDs once. When a selected item
becomes mandatory, **Review future context** lets you choose whether to
keep requesting it if it becomes optional again. If a selected ID vanishes
or is overridden, completing the task pauses with a conflict. Use
**Context → Review future context** to inspect the difference, adjust future
choices and retry the move. A template continues to use dynamic rules if the
project later returns to legacy creation.

Existing series keep their old behavior until explicitly converted. A series
using legacy defaults follows current legacy defaults. An exact array pins
the selection across runs and transfers, even if it matches all current
defaults or is empty. Selections saved before Kamacu tracked this choice
stay pinned. After enabling a project, use **Convert future runs** to opt a
series into dynamic selection. A conversion leaves the current and earlier
runs intact.

### Start and resume

Start and Resume pass the task folder to opted-in agents in
`KAMACU_PROJECT_CONTEXT`. The agent reads selected files in `memory/` in
global, workspace, project order. More specific guidance takes precedence.
It discovers linked skills under `skills/`. Edits to selected sources are live.
Adding a source changes the catalog for future tasks. Start and Resume repair
links from the saved selection. If a selected skill or memory disappears, the agent
starts with the remaining links. The server logs a warning and the task’s
`context_error` lists each unavailable source. Restoring a source at its saved
location reinstates its link on the next Start or Resume. Once all sources are
available, the warning clears. Errors that prevent provisioning the task folder
still block launch. Scratchpad, shell tabs and custom agents
receive no context variable.

The [Kamacu assistant](assistant.md#skills-and-context) uses a separate selection from the same library. Integrated agents also read the assistant's own instructions from `memory/assistant.md` when present. Its selection is independent of the currently displayed task.

### Claude Code skill discovery

On Start and Resume, Kamacu gives Claude Code a private
[session plugin](https://code.claude.com/docs/en/plugins) via `--plugin-dir`.
The plugin links to selected skills with an explicit, nonempty `description`
in their YAML front matter. Claude can match later prompts against the skill
names and descriptions, including after `/compact`. It loads instructions on
invocation. For example, you can invoke a selected `task-status` skill as
`/context:task-status`.

[Claude can use the first body line](https://code.claude.com/docs/en/skills)
when a description is missing. To keep body text out of the list, skills without
usable descriptions remain available through `KAMACU_PROJECT_CONTEXT` only.
The plugin contains no memories or hooks. Kamacu removes the temporary links
when the session exits and writes nothing to the worktree.

Codex, OpenCode, Pi and Google Antigravity discover skills through the project context
instructions.

### Bundled skills and upgrades

Startup installs the bundled `find-project` and `new-task` skills in the global
library. Compare custom `new-task` instructions with the bundled copy using the
[review tools](mcp.md#review-skills-and-inclusion-rules). Startup upgrades
unchanged copies of `new-task` and preserves local
edits and custom skill links. Creation alone leaves the task unstarted.

When the user asks to start work on a newly created task, `new-task` calls
`start_task_agent` with `task_id` and `send_description: true`. This option
requires a fresh start and a nonblank saved description. An already running
agent returns HTTP 409 and receives no input. Omitting the option preserves
the usual start or resume behavior.

Kamacu waits up to 30 seconds for an empty prompt, submits the description
once, and watches for up to 10 seconds for a generation indicator. The
session row includes `prompt_delivery` when the option is enabled.

- `delivered` means Kamacu observed the agent generating after submission.
- `not_ready` means Kamacu could not verify a safe first prompt and sent no input.
- `uncertain` means a write was attempted but Kamacu could not confirm delivery.
  This can happen when an agent finishes quickly or has an unrecognized
  progress display. Inspect the returned session before taking further action.
  Never resend automatically.

Existing tasks receive defaults once during upgrade. Project `instructions.md` becomes `memory.md`, with the old name
available to running agents. If both files exist, startup reports the conflict
and keeps both. The task catalog uses `memory.md`.

The integration installs its block in Claude’s user `CLAUDE.md`, Codex’s
`AGENTS.md` (or active `AGENTS.override.md`), OpenCode’s or Antigravity’s global `AGENTS.md`,
or the active global context file in Pi’s agent directory. For a fresh Pi
profile, it creates `AGENTS.md`. Pi’s `--no-context-files` flag skips the
managed block along with other context files.
If OpenCode uses Claude’s global file as a fallback, the integrations share
the block. Repair preserves edits to the block and surrounding guidance.
Disable removes unchanged managed instructions when the last owner releases them.

Deleting a project or workspace archives its authored context under
`archive/projects/<id>/<generation>/context/` or
`archive/workspaces/<id>/<generation>/context/`. Existing tasks in a transferred
project continue to read their original workspace sources, including after
archival. Deleting a task removes its generated folder. Custom databases use
`~/.kamacu/instances/<hash>/` for workspace, project, task, and archive folders.
The hash is the lowercase SHA-256 of the absolute, symlink-resolved database
path. All instances share the host-global library.

## Updates, repair, and removal

For opted-in clients, server startup checks the MCP integration and updates
unchanged managed command paths. The settings page reports missing registrations,
user edits, and configuration conflicts. Use **Repair** or:

```sh
kamacu integration repair claude
```

Repair restores missing MCP registrations and refreshes unchanged managed
entries. It never forces an overwrite of user edits. For an edited MCP entry,
preserve the desired settings and remove or correct that entry through the
client's configuration tools before repairing.

Use **Remove** or:

```sh
kamacu integration remove claude
```

Removal disables future managed updates and removes only unchanged MCP
registrations installed by Kamacu. User-edited entries and compatible
registrations that predated setup are retained.

Ownership hashes and opt-in state live in `~/.kamacu/integrations.json`; no
credentials or copies of client configuration are stored there. Partial setups
can be repaired or removed. File writes are atomic and integration operations
share a lock across the server and CLI. Updates must not be performed concurrently
with manual edits to the same client configuration.

## Verification

The settings page verifies the global registration, not an end-to-end client
connection or project-level overrides. Use the live tool check in
[MCP setup](install-mcp.md#4-verify-the-install--run-this-yourself) to verify
connectivity.

Tests cover opt-in, upgrades, idempotency, missing-registration repair, independent
client registrations, user edits, configuration conflicts, JSONC comments, removal,
and browser origin protection. An optional real Codex configuration test uses a
disposable home:

```sh
KAMACU_CODEX_TEST=1 go test ./internal/integration -run TestRealCodexRegistration
```
