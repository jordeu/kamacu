# Kamacu

**Run coding agents in parallel and see which ones need you.** Kamacu pairs a local task board with real CLI terminals. Start a project in an empty folder or use a Git repository, where separate task worktrees let you review one change while another agent works.

[Website](https://jordeu.github.io/kamacu/) · [Get started](docs/getting-started.md) · [Visual tour](docs/tour.md) · [Settings guide](docs/settings.md) · [Download a release](https://github.com/jordeu/kamacu/releases/latest)

![Kamacu project board with two working agents and one waiting for input](docs/images/board.png)

## Install

On **macOS or Linux** (Intel/AMD x86-64 or ARM64), install **Git 2.36 or later** and sign in to a coding CLI. You can use Claude Code, Codex, OpenCode or a custom terminal agent. The current source also supports Pi and keeps agents and plain shells running across [server restarts](docs/operations.md#restart-with-live-sessions). Install `tmux` only if you choose it as your shell.

For GitHub integration, install [GitHub CLI](https://cli.github.com/) (**`gh` 2.63.0 or later**) and run `gh auth login`. Ubuntu’s default `apt` packages can be too old for Kamacu. Check `git --version` and, if you use GitHub, `gh --version` on the machine running the server.

Run the [installer](scripts/install.sh) to download the latest stable binary, check its SHA-256 against the release manifest and install it under `~/.local/bin`.

```sh
installer=$(mktemp) &&
  curl -qfsSL --proto '=https' https://raw.githubusercontent.com/jordeu/kamacu/master/scripts/install.sh -o "$installer" &&
  sh "$installer" &&
  rm -f "$installer" &&
  "$HOME/.local/bin/kamacu" serve
```

Open [127.0.0.1:7333](http://127.0.0.1:7333). Leave the server running while you work.

When Kamacu offers a newer release, open **What’s new** to read the changes or select **Update** to install it. Kamacu restarts the server and refreshes the page automatically. [How updates work](docs/operations.md#in-app-updates)

Prefer a [manual download, update or source build](docs/getting-started.md#installation-options)? An [agent-assisted install](docs/install.md) also covers starting Kamacu at login.

## Your first task

> **Installed 1.15.0?** Follow the [steps for this release](docs/getting-started.md#release-1150). Choose your agent in **Project settings**. Use **⋯ → Insert description**, review the text and press **Enter**.

The steps and screenshots below show the [current source build](docs/operations.md#development) with sample projects.

1. **Set up monitoring.** Add a model profile, test it, save it and select it for terminal monitoring. You can reuse a Claude Code or Codex login. The selected model receives terminal text to detect questions and completed work. [See the setup screens](docs/getting-started.md#choose-a-monitoring-model).
2. Select **Add project → [From scratch](docs/getting-started.md#start-a-project-from-scratch)** and enter a name, or choose **Local folder** for an existing Git checkout. Choose **New task** or press **N**. Describe the outcome and select an installed agent.
3. **Create & Start** opens the terminal. Check **Send description on Create & Start** to submit your first prompt when the CLI is ready. Otherwise, type it yourself or use **Agent actions → Send description**.
4. **Review the result.** Answer questions in the Inbox, inspect the files in the shared folder or the **Diff** in a Git worktree, and move the card to Done when you’re satisfied.

## From a question to a reviewed change

![A coding agent asking about offline maps alongside the Inbox with two possible replies](docs/images/sidebar.png)

| When you want to… | Open |
| --- | --- |
| Talk to an agent and ask it to show work on a named browser | [Kamacu assistant](docs/assistant.md) |
| Talk with the phone locked, mute from a headset or catch up on Inbox messages | [Android companion](docs/android-companion.md) |
| Show tasks, reports and terminals on Android TV from your phone | [Kamacu TV](tv/README.md) |
| Find a blocked task or switch between running terminals | [Project board and sessions](docs/tour.md#find-the-next-task) |
| Track work across repositories and review incoming PRs | [Workspace overview](docs/tour.md#review-work-across-projects) |
| Check a patch file by file, run tests or share an HTML preview | [Task workspace](docs/tour.md#work-in-a-task) |
| Reply from a phone, snooze a question or catch up on completions | [Inbox](docs/tour.md#answer-a-question) |
| Turn repeated decisions into rules | [Automations](docs/tour.md#handle-repeated-decisions) |
| Pick agent models, reuse prompts or free disk space | [Settings](docs/settings.md) |
| Give agents project instructions and skills | [Agent integration](docs/agent-integration.md) |
| Use Kamacu from an MCP client and restrict its access | [MCP tool guide](docs/mcp.md) |

## Where your work lives

Kamacu is a single-user Go server with an embedded web app. By default it listens on loopback and keeps project and task data in SQLite under `~/.kamacu`. Agents run as your OS user. Their providers, the monitoring model and optional integrations such as GitHub or Telegram can receive data.

**Keep the server private.** Anyone who can reach it can use its terminals. See [trusted proxy access and diagnostics](docs/operations.md) before connecting from another device.

[Documentation](docs/README.md) · [Apache 2.0 license](LICENSE)
