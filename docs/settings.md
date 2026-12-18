# Configure Kamacu

[First run](getting-started.md) · [Visual tour](tour.md) · [Documentation](README.md)

Open **Settings** in the project sidebar. Type a keyword into **Find a setting**, then choose a result or press Enter for the first match. Use the arrow keys to select another result or Escape to clear the search. Try `branch`, `MCP`, `Telegram` or `model profiles`. On narrow screens, use the category picker inside **Agents**.

![Workspace settings with task defaults and Inbox delivery side by side](images/settings.png)

## Which model do I need?

| Job | Where to choose it | When you need it |
| --- | --- | --- |
| Write code in a worktree | **Agents → Coding agents** and the **New task** dialog | Choose an installed CLI. An explicit task model is optional. |
| Recognize questions and completions | **Agents → Terminal monitoring** | Required to start an agent. The model receives terminal text. |
| Triage GitHub events | **Agents → Notifications** | Optional. Choose a processing model before processing collected events. |
| Respond to eligible messages | **Agents → Inbox automation** | Optional. Automatic replies also need enabled rules. |

**Agents → Model profiles** stores reusable connections for the last three jobs. Each job has its own selection. [Create your first profile](getting-started.md#choose-a-monitoring-model) using a CLI login, local endpoint or supported API. After saving, follow **Choose a terminal monitoring model** to use it for monitoring.

## Coding agents

Use **Default for new projects → Save default** to change what Kamacu assigns when you add a project. Existing projects keep their assignments. To change one project, open its sidebar **⋯ → Project settings**. You can also follow the workspace default. Change workspace defaults via the workspace name and **Manage workspaces**.

To bring existing conversations into Kamacu after setup, select [**Import recent sessions**](getting-started.md#import-recent-sessions) below the coding agent list.

![Coding agent settings with Import recent sessions below the four built-in CLIs](images/agents.png)

- Use **Check commands** to check executables on the server. **Command found** tells you that the server can locate the executable. Launch the CLI separately to sign in. Worktree-dependent commands are checked when the agent starts.
- Choose **Configure** to edit a launch command. For Claude Code, the server uses `claude` on its PATH or the `--claude-bin` override. The executable field in this dialog controls model discovery. Expand **Advanced launch settings** for extra Claude arguments.
- To show choices in **New task → Model**, enter a model ID or use **Discover models**. Add the suggestions you want and **Save**. Discovery leaves the saved list unchanged until you do so.
- To use a different CLI, choose **New agent**, supply a name and a launch command, and test it on a small task. In **Advanced model settings**, set a model argument such as `--model {{model}}` if the CLI supports it. A discovery command can print a JSON array or one ID per line. Commands run directly without shell evaluation.
- **Agents → Scratchpad** controls the root folder and agent for work outside project tasks. Choose an existing local folder with or without Git, or clone a GitHub repository when GitHub integration is enabled.

![Codex launch command, model list, advanced settings and model discovery](images/configure-agent.png)

### Integrations and context

Choose **Agents → Kamacu integrations** to check which clients Kamacu can find. **Enable** registers Kamacu tools and project guidance for that user account. Start a new agent session afterward. Use **Manage integration** to repair or remove a registration. [Review the affected files and context rules](agent-integration.md) before enabling.

![Integration status, enable and management controls for installed CLIs](images/integrations.png)

## Workspace and prompts

Under **Workspace**, choose the base directory for new task worktrees, the shell for new tabs and the branch template. The default `task/{slug}-{id}` produces a name such as `task/fix-login-42`. Existing worktrees stay in place. Inline text fields save on blur. Press Escape before leaving a field to revert it. Switches apply immediately.

Use **Inbox delivery** for browser notifications and optional [Telegram pairing](inbox.md#telegram-inbox). Telegram sends message content outside Kamacu. Use a dedicated bot and verify the paired chat.

Under **Prompts → Add prompt**, give a frequent instruction a short name such as “Check the patch”. Save a prompt like “Review the diff, run relevant tests and list anything you could not verify.” Select its title from a running task terminal’s **Agent actions** menu to send it immediately.

![Two saved prompts with controls for editing, deleting and creating prompts](images/prompts.png)

## GitHub

1. Install the GitHub CLI on the Kamacu host and run `gh auth login`. Check the account with `gh auth status`.
2. Turn on **Settings → GitHub → GitHub integration**. Optionally edit the PR review prompt. Use `<n>` and `<title>` for substitutions. In a review terminal, choose **Agent actions → Send review prompt** to submit it.
3. For an existing checkout, open the project’s **⋯ → Project settings → GitHub repository** and confirm the detected origin or enter `owner/name`. Save.
4. Use the arrow beside **New task** to import an issue. Use the board’s **Review** column for incoming pull requests.

When you enable GitHub or open its settings while enabled, Kamacu checks the host’s `gh` version, required pull request features and active GitHub account. If reviews stop refreshing, open **Settings → GitHub**. Upgrade `gh` on the Kamacu host if required, or run `gh auth login` there to sign in. Select **Check again**, then refresh the review column. The account check does not verify access to individual repositories.

![Project settings with a coding agent, avatar and GitHub repository](images/project-settings.png)

For event collection, choose **GitHub → Notification sources → Add GitHub source**. Select a model in **Agents → Notifications** before processing events. Use **Automations** for board-specific triage and reply rules. [Learn how processing and replies work](inbox.md#notifications-and-replies).

## Cleanup

**Done session timeout** controls how long idle sessions on completed tasks stay open. The default is `24h`. Use `never` to disable the timeout. Stopping idle sessions leaves worktrees on disk.

![Cleanup settings showing worktree paths, dirty files and unpushed commit warnings](images/cleanup.png)

Refresh the list and review the path, task and warnings. **Dirty** indicates local changes. **Unpushed** means commits may exist only on this computer. Check stashes too. Preserve your work before removing anything.

**Clean eligible** opens a preview. Review the selection and exclusions before confirming. **Remove** targets one worktree. Removing a worktree keeps its branch, but uncommitted files can be lost. **Clear pointer** removes a stale link when the directory is already gone.
