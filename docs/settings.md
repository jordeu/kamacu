# Configure Kamacu

[First run](getting-started.md) · [Visual tour](tour.md) · [Documentation](README.md)

Open **Settings** in the project sidebar. Type a keyword into **Find a setting**, then choose a result or press Enter for the first match. Use the arrow keys to select another result or Escape to clear the search. Try `branch`, `MCP`, `Telegram` or `model profiles`. On narrow screens, use the category picker inside **Agents**.

![Workspace settings with task defaults and Inbox delivery side by side](images/settings.png)

## Task isolation

Open **Settings → Isolation** to try [one SmolVM per Git task](isolation.md) on Linux x86-64. Isolation is off by default. Choose a global default, then override it by workspace or project. Set file rules, available tools and connections per project. Bash can run offline. Isolated agents use a separate model API connection and skip automatic terminal monitoring.

## Which model do I need?

| Job | Where to choose it | When you need it |
| --- | --- | --- |
| Write code in a worktree | **Agents → Coding agents** and the **New task** dialog | Choose an installed CLI. An explicit task model is optional. |
| Recognize questions and completions | **Agents → Terminal monitoring** | Required for host task and Scratchpad agents. The model receives terminal text. |
| Triage GitHub events | **Agents → Notifications** | Optional. Choose a processing model before processing collected events. |
| Respond to eligible messages | **Agents → Inbox automation** | Optional. Automatic replies also need enabled rules. |

**Agents → Model profiles** stores reusable connections for the last three jobs. Each job has its own selection. [Create your first profile](getting-started.md#choose-a-monitoring-model) using a CLI login, local endpoint or supported API. After saving, follow **Choose a terminal monitoring model** to use it for monitoring.

## Voice assistant

Open **Agents → Assistant** to choose a CLI and save its startup prompt. Expand **Skills and context** to give the assistant instructions and select skills and memories from the task library. Each built-in agent resumes its own conversation. The bottom-left robot opens the [assistant controls](assistant.md). Set the browser name and MCP permission separately on each device. The assistant can run without a terminal monitoring model.

To talk from your phone, search Settings for `Android` or `APK`. Under **Android companion app**, choose **Download APK** for your server version. If that link is missing, open **Latest release on GitHub** and download the `.apk` file under **Assets**. [Install and connect Kamacu Companion](android-companion.md#install-a-release) on Android 12 or later.

<picture>
  <source media="(max-width: 600px)" srcset="images/mobile-android-companion-settings.png">
  <img src="images/android-companion-settings.png" alt="Android companion app below Voice session in Assistant settings, with links to the matching APK and latest GitHub release">
</picture>

## Coding agents

Use **Default for new projects → Save default** to change what Kamacu assigns when you add a project. Existing projects keep their assignments. To change one project, open its sidebar **⋯ → Project settings**. You can also follow the workspace default. Change workspace defaults via the workspace name and **Manage workspaces**.

To bring existing conversations into Kamacu after setup, select [**Import recent sessions**](getting-started.md#import-recent-sessions) below the coding agent list.

![Coding agent settings with Import recent sessions below the built-in CLIs](images/agents.png)

- Use **Check commands** to check executables on the server. **Command found** tells you that the server can locate the executable. Launch the CLI separately to sign in. Worktree-dependent commands are checked when the agent starts.
- Choose **Configure** to edit a launch command. For Claude Code, the server uses `claude` on its PATH or the `--claude-bin` override. The executable field in this dialog controls model discovery. Expand **Advanced launch settings** for extra Claude arguments.
- To show choices in **New task → Model**, enter a model ID or use **Discover models**. Add the suggestions you want and **Save**. Discovery leaves the saved list unchanged until you do so.
- [Google Antigravity](agent-integration.md#google-antigravity) uses `agy` 1.6.0 or later. Sign in with `agy login` and select **Google Gemini** in workspace usage panels to see Gemini quota.
- To use a different CLI, choose **New agent**, supply a name and a launch command, and test it on a small task. In **Advanced model settings**, set a model argument such as `--model {{model}}` if the CLI supports it. A discovery command can print a JSON array or one ID per line. Commands run directly without shell evaluation.
- **Agents → Scratchpad** controls the root folder and agent for work outside project tasks. Choose an existing local folder with or without Git, or clone a GitHub repository when GitHub integration is enabled.

![Codex launch command, model list, advanced settings and model discovery](images/configure-agent.png)

### Integrations and context

Choose **Agents → Kamacu integrations** to check which clients Kamacu can find. **Enable** registers Kamacu tools and project guidance for that user account. Start a new agent session afterward. Use **Manage integration** to repair or remove a registration. [Review the affected files and context rules](agent-integration.md) before enabling.

![Integration status, enable and management controls for installed CLIs](images/integrations.png)

## Workspace usage panels

Open the workspace name in the sidebar, choose **Manage workspaces**, then select the gear beside a workspace. Under **Usage panels**, check **Claude**, **OpenAI / Codex** or **Google Gemini** in any combination. Each change saves immediately. Clear all three to hide usage.

New and upgraded workspaces start with Claude selected. The selection applies to every project board and task in that workspace, regardless of the coding agent. A moved project follows its destination workspace. Scratchpad keeps its separate Claude indicator when it uses Claude.

Hover over a panel or tap it on a touch screen to see usage, remaining quota and reset times. Each provider shows the account signed in on the Kamacu server. Workspaces sharing a provider see the same account totals. If you see **Not configured**, check the [CLI login and quota requirements](operations.md#provider-usage).

## Task context

Open **Settings → Task context**. You can also use **Manage workspaces → workspace gear → Task context** or **Project settings → Task context**.

1. Choose **Global**, **Workspace** or **Project** and select the owner. Check **Always include** for each skill or memory that every new task at this scope needs. Leave specialist items unchecked so the task creator can choose them.
2. Select an item’s name to inspect its effect. A locked item comes from a wider scope. Use its **Edit** link to change that requirement. You can require an optional workspace skill in just one project. Its files stay in the workspace.
3. Choose **Review changes**. Check the affected projects and what a new task would receive with no additions. **Save changes** applies the displayed edit. To undo it, preview and save the inverse edit.
4. Update any custom task creators to use [dynamic discovery](mcp.md#choose-task-context). For an edited `new-task`, choose **Compare instructions** to see a read-only diff with the bundled copy. Merge the changes you want in your skill file. In **Project**, turn on **Dynamic selection**, review the changes and save. Repeat for each project you want to enable. Projects start in legacy mode, so you can prepare global and workspace rules first.

**New task → Additional context** starts with nothing checked. Search by name, purpose, scope or kind. Leave the picker untouched to receive just the Always items. Collapsing the picker preserves your choices. If no optional items exist, the picker disappears. Check the task’s **Context** tab to see what was saved.

To make a skill available to fewer projects, move its source to the appropriate scope after checking existing references. Changing its inclusion setting affects how creators choose it. [Source locations and recurring tasks](agent-integration.md#task-memories-and-skills) explains how to preserve saved selections.

## Workspace and prompts

Under **Workspace → Artifact sharing**, use the default `https://kamacu.dev` or enter a trusted, compatible HTTPS server. Sign in with an email code to check usage, search your links, copy a URL or revoke access. New links follow edits by default. Turn off **Automatic updates** for any link you want to keep on its current revision. Signing out pauses updates and lets you change servers. [Learn how to share and update an artifact](artifact-sharing.md).

Under **Workspace**, choose the base directory for new task worktrees, the shell for new tabs and the branch template. The default `task/{slug}-{id}` produces a name such as `task/fix-login-42`. Existing worktrees stay in place. Inline text fields save on blur. Press Escape before leaving a field to revert it. Switches apply immediately.

Use **Inbox delivery** for browser notifications and optional [Telegram pairing](inbox.md#telegram-inbox). Telegram sends message content outside Kamacu. Use a dedicated bot and verify the paired chat.

Under **Prompts → Add prompt**, give a frequent instruction a short name such as “Check the patch”. Save a prompt like “Review the diff, run relevant tests and list anything you could not verify.” Select its title from a running task terminal’s **Agent actions** menu to send it immediately.

![Two saved prompts with controls for editing, deleting and creating prompts](images/prompts.png)

## Open in IDE

Select **Open in IDE** in a task’s [Diff tab](tour.md#review-the-patch) to open the worktree. **Automatic** is the default. Kamacu checks the server’s PATH, JetBrains Toolbox scripts and apps, Snap and Flatpak launchers, standalone installs under `/opt` and `~/.local`, and macOS application bundles. It doesn’t run editors during detection.

If several editors are installed, Kamacu prefers a recognized launcher in `VISUAL`, then `EDITOR`, then IntelliJ IDEA, VS Code and the remaining presets in menu order. Go to **Settings → Workspace → Open in IDE** and select **Detect** to rescan after installing an editor. A manual selection stays in effect until you switch back to **Automatic**. The choice and SSH host apply to all projects and devices.

### Local or remote

- **Same desktop.** Leave **SSH host** empty. With a direct localhost connection and a graphical session, Kamacu starts the detected launcher for the selected editor. This can open a new project in standalone IntelliJ IDEA without Toolbox. If the launcher fails to start, use **Try editor link**.
- **Different machines.** Detection sees the Kamacu server. If only your laptop has the editor, choose it from the full list. Enter an SSH alias such as `home-box` or `dev@home-box` that works from the laptop. For a nonstandard port, configure an alias in `~/.ssh/config`. Set the host even when you reach Kamacu through a localhost tunnel. Kamacu cannot infer the SSH destination from a proxy or a tunnel.

Remote connections use the browser’s registered editor URL handler. The browser may ask for permission to open it. Install [Remote – SSH](https://code.visualstudio.com/docs/remote/ssh) for VS Code, the matching SSH support for Cursor or Windsurf, or use Zed’s built-in SSH support. For JetBrains editors, [Toolbox SSH links](https://www.jetbrains.com/help/toolbox-app/gettings-started-with-ssh.html) open the project only and require compatible remote development support. Local JetBrains **browser links** look up the worktree folder name among open or recent projects. Open the folder once in the IDE first if you use those links.

### Custom links

For another desktop handler, choose **Custom URL template**. Try `vscode-insiders://file{file}:{line}` or `vscode-insiders://vscode-remote/ssh-remote+{host}{file}:{line}`. Use a trusted desktop scheme with `://`. Web URLs, scripts, shell commands and unknown placeholders are rejected. Keep passwords and tokens out of these global settings.

| Placeholder | Substitution |
| --- | --- |
| `{path}` | Absolute worktree root |
| `{file}` | Absolute target file, or the worktree root for the toolbar action |
| `{line}` | One-based file line. For the worktree it is empty, and a `:{line}` suffix is removed. |
| `{host}` | SSH host. Include this placeholder exactly when the SSH host setting is filled. |

Kamacu URL-encodes values and keeps path separators. Include `{file}` for file actions or use `{path}` alone for project-only links.

The same settings are available through [MCP](mcp.md#common-workflows) and `GET /api/settings`. The `ide_editor` entry lists `options` and, when available, `detected` IDs in preference order. To override one setting, send a JSON body such as `{"value":"vscode"}` to `PUT /api/settings/ide_editor`. The other keys are `ide_ssh_host` and `ide_url_template`. Reset a key by saving its `default`.

## GitHub

1. Install the GitHub CLI on the Kamacu host and run `gh auth login`. Check the account with `gh auth status`.
2. Turn on **Settings → GitHub → GitHub integration**. Optionally edit the PR review prompt. Use `<n>` and `<title>` for substitutions. In a review terminal, choose **Agent actions → Send review prompt** to submit it.
3. For an existing checkout, open the project’s **⋯ → Project settings → GitHub repository** and confirm the detected origin or enter `owner/name`. Save.
4. Use the arrow beside **New task** to import an issue. Use the board’s **Review** column for incoming pull requests.

When you enable GitHub or open its settings while enabled, Kamacu checks the host’s `gh` version, required pull request features and active GitHub account. If reviews stop refreshing, open **Settings → GitHub**. Upgrade `gh` on the Kamacu host if required, or run `gh auth login` there to sign in. Select **Check again**, then refresh the review column. The account check does not verify access to individual repositories.

![Project settings with a coding agent, avatar and GitHub repository](images/project-settings.png)

For event collection, choose **GitHub → Notification sources → Add GitHub source**. Select a model in **Agents → Notifications** before processing events. Use **Automations** for board-specific triage and reply rules. [Learn how processing and replies work](inbox.md#notifications-and-replies).

## Cleanup

Kamacu checks completed tasks at startup and every 10 minutes. **Done session timeout** measures time since the task entered Done. At the next check after the timeout, Kamacu stops the task’s agents and terminals, including detached tmux sessions. The default is `24h`. Use a shorter duration such as `15m` to release sessions sooner, or `never` to leave them open. Moving a task out of Done cancels the timeout.

Worktree cleanup runs separately. As soon as a Done task has no running sessions, Kamacu can remove its clean, unlocked worktree on a named branch. It keeps the task, saved conversation IDs, Git branches and repository stashes. **Keep worktree** in the Done dialog defers immediate removal. Move the task out of Done or lock the worktree in Git if you need it to stay on disk.

Deleting a task also stops its sessions and attempts the same safe worktree cleanup before removing the task record. Imported directories are always protected.

If Kamacu can’t verify terminal sessions, check that the server can run tmux. If cleanup is blocked by file permissions, check the owner and permissions of the directory shown, then refresh the list. Kamacu checks ignored directories too, including caches created in containers.

![Cleanup settings showing worktree paths, dirty files and unpushed commit warnings](images/cleanup.png)

**Dirty** means there are uncommitted changes or untracked files. **Unpushed** means some commits are missing from both the base and all locally known remote branches. A pushed feature branch can qualify even after a squash merge. Kamacu checks local Git references, so fetching an out-of-date remote can clear a warning. A shared stash never blocks Done cleanup.

**Clean eligible** opens a preview. Uncheck any worktrees you want to keep. Review orphan paths carefully, including worktrees created outside Kamacu. Running sessions, Git locks and detached checkouts block bulk cleanup. Including dirty worktrees discards uncommitted changes and untracked files. Git-ignored files can be lost even in a clean worktree.

**Remove** targets one worktree. Save any commits on a detached HEAD before forcing removal. **Clear pointer** clears a stale task link. Folders with missing or broken Git metadata appear separately for manual inspection. Kamacu can’t verify their contents and never deletes them through this list.

## Updates

Open **Settings → Updates** or search for `version` to see which version the server is running, whether automatic checks are enabled and when the last check finished. **Check for updates** asks GitHub for the latest stable release immediately. If the check fails, choose **Try again**. Checking never installs anything.

If a newer release is available, review **What’s new** and choose **Update** when you’re ready. You can return here after dismissing the banner. Kamacu [verifies the download, restarts and reloads the page](operations.md#in-app-updates).

On a development build (`dev`), a manual check shows the latest stable version with a link to GitHub. Kamacu leaves your local binary in place. The panel also explains why automatic checks and installation are disabled on other unsupported builds.
