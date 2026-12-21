# Install Kamacu and run your first task

[Documentation](README.md) · [Visual tour](tour.md) · [Settings](settings.md)

You’ll start a project, run a coding agent, and check its work. You can start with just a project name. A GitHub account is optional.

## Installation options

Use macOS or Linux on x86-64 or ARM64. Install Git and a terminal coding agent, then launch that agent once in a terminal to complete sign-in. Install `tmux` only if you choose it as your shell. Kamacu runs the CLI as your user, so choose a repository and agent you trust.

**Install the latest stable release** with [scripts/install.sh](../scripts/install.sh). It needs `curl`, `tar`, and either `sha256sum` or `shasum`. Only the binary goes into your user bin directory. The script leaves startup services and shell files alone.

```sh
installer=$(mktemp) &&
  curl -qfsSL --proto '=https' https://raw.githubusercontent.com/jordeu/kamacu/master/scripts/install.sh -o "$installer" &&
  sh "$installer" &&
  rm -f "$installer"
```

From a clone of this repository, you can run `sh scripts/install.sh` directly. To choose another destination, set `KAMACU_INSTALL_DIR` to an absolute directory before running the script.

| Other ways to install | How |
| --- | --- |
| Download manually | On the [releases page](https://github.com/jordeu/kamacu/releases/latest), get the archive below and `checksums.txt`. Verify and extract as described below. |
| Ask your coding agent | Paste the instruction in [the agent installer guide](install.md#0-the-instruction-this-document-serves). It checks existing installs and offers a login service for Linux or macOS. |
| Try the current source | With Go 1.27.5+ and Node 22.22+, run `make build` and `./bin/kamacu serve` in the repository. See [development](operations.md#development). |

<details>
<summary>Choose and verify a release archive</summary>

Run `uname -sm` to identify your machine.

| System | Processor | Archive ending |
| --- | --- | --- |
| Darwin (macOS) | Apple Silicon | `darwin_arm64.tar.gz` |
| Darwin (macOS) | Intel | `darwin_amd64.tar.gz` |
| Linux | aarch64 or arm64 | `linux_arm64.tar.gz` |
| Linux | x86_64 | `linux_amd64.tar.gz` |

In a new directory containing only the downloaded archive and `checksums.txt`, run `shasum -a 256 kamacu_*.tar.gz` or `sha256sum kamacu_*.tar.gz`. Compare the entire hash to the line for that exact filename in `checksums.txt`. Stop if it differs or is missing. Once it matches, extract and install the binary.

```sh
tar -xzf kamacu_*.tar.gz kamacu
mkdir -p "$HOME/.local/bin"
install -m 755 kamacu "$HOME/.local/bin/kamacu"
```

The checksum checks the archive against the published manifest. Both files come from the same GitHub release.

</details>

## Start the server

```sh
"$HOME/.local/bin/kamacu" --version
"$HOME/.local/bin/kamacu" serve
```

Leave this terminal open and go to [http://127.0.0.1:7333](http://127.0.0.1:7333). If you already configured a background service, just open the URL. You can use `kamacu` by itself as the command name once `~/.local/bin` is on your PATH.

Check the version printed above. If you [built from source](operations.md#development), go straight to [First launch](#first-launch).

### Release 1.15.0

1. Open **Settings → Monitoring → Add monitoring model**. Name the profile. For an existing login, choose **Installed Claude Code login** or **Installed Codex login**. You can leave **Model** and **Executable** blank. The monitoring provider will receive terminal text. Choose a provider you trust with your code.
2. Select **Test connection**, then **Save**. Choose the saved model under **Global default (including Scratchpad)**.
3. Use **Add project → Local folder**. If GitHub integration is off, the path field appears immediately. Enter the path printed by `git rev-parse --show-toplevel` in your local repository and select **Add project**. Next to the project in the sidebar, open **⋯ → Project settings → Agent**, choose your installed CLI and select **Save changes**.
4. Choose **New task**, give it a title and description, and select **Create & Start**. When the CLI is ready, select **⋯ → Insert description**. This pastes the text into the prompt. Review it and press **Enter** to submit.
5. Inspect the changes in **Diff** and preserve any work you want to keep. Drag the card to **Done** on the board. **Keep worktree** defers removal until [automatic cleanup](settings.md#cleanup).

### First launch

On a fresh install, **Welcome to Kamacu** opens a two-step setup wizard. Choose **Skip setup** to [start from scratch](#start-a-project-from-scratch) or [add a repository](#add-a-repository). You can also bring your existing conversations onto the board.

The wizard shows which desktop editor **Diff → Open in IDE** will use. Kamacu detects installed editors automatically, even if you skip setup. If you connect from a different computer, see [Open in IDE](settings.md#open-in-ide) to set an SSH host.

1. **Choose a default coding agent.** Kamacu looks for Claude Code, Codex, OpenCode, Pi and [Google Antigravity](agent-integration.md#google-antigravity) (`agy`) on the server’s PATH and checks their local history. **Last used** shows the last activity found, even for an older session. **History** defaults to seven days. Kamacu suggests the installed agent with the most conversations in the selected period.

   ![Kamacu detects three installed CLIs and suggests Codex based on 12 recent sessions](images/setup-agents.png)

2. **Select Review sessions.** Choose a workspace for new projects or name a new workspace. Expand a project to check each conversation’s first prompt, summary, last activity, folder and branch. Check a whole project or individual sessions, then select **Import**. The scan is local. Import saves prompt excerpts on the selected tasks and leaves the full transcripts with their CLIs.

   ![Review with two projects selected and 12 sessions ready to import](images/import-sessions.png)

If a command is missing, install it on the machine running Kamacu. Restart the server if you changed its PATH, then use **Rescan**. You can import a saved conversation before installing its CLI. Sign in through the CLI and [choose a monitoring model](#choose-a-monitoring-model) before resuming.

### Import recent sessions

To import after setup, open **Settings → Agents → Coding agents** and select **Import recent sessions** below the agent list. In the importer, select **Agents** to review the detected CLIs.

Kamacu skips conversations already linked to a task or the Scratchpad. It also skips folders that are missing or outside a Git checkout. For Claude, Codex and Pi the history window uses transcript modification times. For OpenCode and Antigravity it uses the local database’s session update time.

Kamacu groups sessions by GitHub origin when present and by local Git repository otherwise. Linked worktrees share a project. An existing project stays in its workspace. A new project uses the local checkout, so import needs no clone or GitHub login.

Each selected conversation gets its own **To Do** task, even on the same branch. Open a task marked **Original folder** and choose **Resume session**. Kamacu starts the original agent with its saved session ID in the same folder and moves the task to **In Progress**. It leaves external terminals alone. Close any other copy of the conversation first.

**Tasks in the same checkout share files and uncommitted changes.** If the branch has changed since the conversation, review the warning before importing. Kamacu uses the checked-out branch without switching it. Completing or deleting an imported task leaves the original checkout and branch in place. Worktree cleanup also protects that folder after the task is gone.

<details>
<summary>Import or attach a conversation through MCP</summary>

With [Kamacu MCP](install-mcp.md), call `list_recent_sessions` with an optional `days` value from 1 to 365. The result includes prompt excerpts, so use a trusted client. The default page size is 50. Pass each `next_offset` as `offset` to read the next page before importing.

Pass an `engine` and `session_id` from the result to `import_session`. You can include `workspace_id` or `workspace_name` for new projects. To attach the conversation to an existing manual task in the same repository, pass `task_id` instead. Close its terminals first and choose a task without a saved conversation. Its previous worktree stays on disk. Repeating the import returns the existing task ID.

</details>

### Start with an empty board

After skipping setup, use **Configure agents** to check CLI commands. The screenshots below show the current source build with sample projects.

![Empty board after skipping setup, with Add project, Configure agents and a monitoring setup prompt](images/welcome.png)

## Choose a monitoring model

Your **coding agent** edits files. A **monitoring model** reads terminal output to recognize questions, errors and completed work. Kamacu needs a monitoring model before it can start an agent. You can still add projects and save tasks before choosing one.

Choose a provider you trust with the text shown in your terminal, including any code or secrets printed there. Provider charges and usage limits may apply. You can use a local endpoint.

1. Select **Set up monitoring → Add model profile**. From Settings, the same editor is under **Agents → Model profiles**.
2. Name the profile. For an existing CLI login, choose **Installed Claude Code login** or **Installed Codex login**. Leave **Model** and **Executable** blank to use the CLI defaults. For an API or local model, use the [endpoint setup guide](inbox.md#setup).
3. Select **Test connection**, wait for success, then **Save**.

![Model profile editor using an installed Codex login with a successful connection test](images/profile.png)

4. Select the saved profile under **Global monitoring model (including Scratchpad)**. Saving a profile alone leaves monitoring unassigned. For one workspace only, expand **Workspace overrides** and select its model instead.
5. Choose **Done**. You can change this later in **Settings → Agents → Terminal monitoring**.

![Global monitoring model set to the saved Codex profile](images/monitoring.png)

## Start a project from scratch

Select **Add project → From scratch**, enter a name and choose **Add project**. Kamacu creates a new, empty folder under `~/.kamacu/projects/` on the computer running the server. You can find its full path in **Project settings** or use **Copy path** beside **Shared folder** in a task.

**Tasks share files in this folder.** Agents and shells see each other’s edits immediately. Avoid having two agents edit the same file at once. Completing a task or deleting the project leaves your files on disk.

To use Git later, run `git init` in the project folder and commit the files you want new tasks to see. After the first commit, new tasks get separate Git worktrees and a **Diff** tab. Earlier tasks continue in the shared folder.

## Add a repository

Find the full path by running this command inside your checkout.

```sh
git rev-parse --show-toplevel
```

Choose **Add project → Local folder**, paste the path into **Repository path** and check the suggested name. Use a path on the computer running Kamacu. Under **Coding agent**, choose the CLI you signed in to or follow the workspace default. Select **Add project** to open its board.

![Adding a local checkout with the display name Atlas Maps](images/project.png)

Tasks created with **New task** use separate working directories. Commit the files you want the agent to see first. Uncommitted edits in your original checkout won’t follow a new task. For an empty Git repository, Kamacu can create an initial empty commit when provisioning the first worktree.

To clone a repository instead, sign in with `gh auth login`, enable [GitHub integration](settings.md#github) and use **GitHub repo** with an `owner/name` reference.

## Start a task and verify it

Press **N** on the board or click **New task**. In an empty project, try “Draft a README” and describe what you want to build. In an existing repository, try “Document how to run tests” with this description.

> Add a “Running tests” section to the README. Check the command against the project’s build files. Show me the diff and leave the changes uncommitted.

![New task with an outcome, acceptance criteria, project agent and model selectors](images/new-task.png)

1. Select an installed **Agent**. **Agent default** lets the CLI pick its model. This choice is independent of monitoring.
2. To use your description as the first prompt, check **Send description on Create & Start**. It starts unchecked and resets if you change the agent or model. **Create task** always saves the task for later. **Create & Start** opens the agent terminal. Pressing Enter in the title field also starts the agent when setup is complete.
3. If you checked the box, watch for the delivery status. Kamacu waits for an empty prompt and attempts to send the description once. If delivery is unconfirmed, check the terminal before sending it again. For a manual start, type your prompt or choose **Agent actions → Send description** to submit the saved text immediately.
4. Use **+** for a shell in the task’s folder or **Copy path** to open it in your editor. For a Git worktree, open **Diff** to read the changed lines and run `git status --short` to confirm which files changed.
5. Commit or otherwise preserve changes you want to keep. Use the status menu under the task title or drag the card to **Done** on the board. For Git tasks, **Keep worktree** defers removal until [automatic cleanup](settings.md#cleanup).

The **Agent actions** menu is at the top right of the terminal. On a phone, look for **⋯**. On [release 1.15.0](#release-1150), use **⋯ → Insert description** and press **Enter** after reviewing the text.

![Agent actions menu with Send description, two saved prompts and Stop](images/agent-actions.png)

[Continue to the visual tour →](tour.md)

## Update and troubleshoot

When a newer stable release is available, a notice at the top of the app shows the version and a preview of the changes. Open **What’s new** for the release notes. Select **Update** when you’re ready for this page to refresh.

Kamacu downloads and verifies the release, replaces the binary and restarts the server. Your running agents and plain shells stay open. Once the new version is ready, the dialog shows **Done** and the same page reloads with the new web app. [How updates work](operations.md#in-app-updates)

For older releases without the update notice, run the installer again for the same destination and [restart the server](operations.md#restart-with-live-sessions). Finish any terminals started by a version without session workers first. If you installed elsewhere, check `command -v kamacu` and use the [update guide](install.md) to avoid a second copy. Keep `~/.kamacu` when replacing the binary.

| What you see | What to check |
| --- | --- |
| The browser can’t connect | Keep `kamacu serve` running. Check its terminal and `~/.kamacu/kamacu.log`. For a busy port, use `kamacu serve --addr 127.0.0.1:7444` and open that port. |
| A profile exists but startup still asks for monitoring | Select the profile as the global default or for this workspace. Test the connection using the server account. |
| CLI missing or signed out | Run the CLI from the same shell you use for Kamacu. Login services can have a different PATH. Check the launch command in [Agents](settings.md#coding-agents). |
| Worktree creation failed | Check the task’s error, the repository path, branch name and permissions on the worktree directory. Fix the cause and retry on the existing task. |
| GitHub features missing | Check `gh auth status` on the host and the project’s repository link. Local folder projects work without GitHub. |

Kamacu has **no built-in authentication**. Keep it on loopback. For phone access, see [trusted proxy access](operations.md#access-through-a-trusted-proxy).
