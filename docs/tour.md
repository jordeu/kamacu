# A visual tour of Kamacu

[Quick start](getting-started.md) · [Settings](settings.md) · [Documentation](README.md)

These screenshots show Kamacu running with sample projects, pull requests and terminal output. Follow **Atlas Maps**, a team building offline trail maps, from the first task to a reviewed change.

## Find the next task

Open a project in the left sidebar. Each card shows its task number and assigned coding agent. On this board, two agents are working and one needs a decision about offline storage. Select **Needs input** to narrow the list to agents waiting for you or reporting an error. Open a card to return to its terminal.

![Atlas Maps board with the active sessions bar expanded to show tasks across repositories](images/sessions.png)

- **Find a task** by title, branch name or task ID in the search box. Search includes older Done tasks. You can combine search and **Needs input**. Select **Clear filters** to return to the board and reorder cards.
- **Filter Done** by completion date. The column defaults to **Last week** (7 days). Choose **Last 24h** or **Last month** (30 days) in its header. Your browser remembers the choice for each project.
- **Track progress** by dragging a card between columns. With the keyboard, focus a card and press **Enter** to open it. To move it, press **Space**, use the arrow keys, then press **Space** to drop or **Esc** to cancel. Press **N** to add work. Starting an agent on a To Do task moves it into progress.
- **Set work aside** with **Snooze** on an In Progress or In Review task. Look under **Snoozed** in To Do until it returns. For repeated work, choose **⋯ → Make task recurrent**. Moving that task to Done creates its successor.
- **Switch sessions** with the bottom bar. Expand the counts to see live agents across projects. Use **What’s pending?** to ask eligible agents for a progress update. This sends prompts and can resume conversations. [Read the selection rules](operations.md#session-checks-and-usage).
- **Explore an idea** in **Scratchpad** when you don’t need a project task. Check its root directory in Settings first. The agent runs directly there.

## See active sessions

Expand the session counts in the bottom bar and select **Maximize**. The page shows live task agents across workspaces, with errors and requests for input first. You can also bookmark `/active-sessions` or [open it on another screen with MCP](mcp.md#show-something-in-a-connected-browser).

![Six task agents with their current status, runtime, branch and recent work. One is waiting for an answer about offline maps.](images/active-sessions.png)

The clock shows how long the session has been open. A monitor summary has its own timestamp and can describe earlier work. Select a highlighted question to answer it in the Inbox. **Terminal** opens the Agent tab, **Task** opens the description, and **Stop** asks for confirmation before ending that agent.

Select **Minimize** or press **Esc** to return to the previous page with the bar expanded. If you opened a bookmark, you’ll return to your workspace. See the [TV layout](images/tv-active-sessions.png) and [phone layout](images/mobile-active-sessions.png).

## Work in a task

The **Agent** tab is a live terminal. Use your CLI’s usual commands, answer permission prompts and come back later. Closing a browser tab leaves the session on the server. Use **Agent actions → Stop** when you intend to stop the process.

![A sample agent session awaiting a choice about offline map downloads](images/terminal.png)

| Control | What to do |
| --- | --- |
| **Description** | Record the goal and acceptance checks. Stop a running agent before changing its agent or model. |
| **Agent actions** (⋯ on a phone) | Submit the saved description, a configured prompt or a review prompt. These commands send immediately. |
| **+** | Open a shell alongside the agent. Run tests or inspect the Git status in the same worktree. |
| **Context** | Inspect the instructions and skills selected for this task. Expand an entry to read it. |
| **Diff** | Compare changed files to the base branch and track what you’ve reviewed. |

### Give the agent project knowledge

In this example, the project memory tells the agent to use a mock tile server. A project skill explains how to test on a slow connection. Check the guidance at the top of **Context** to see whether the selected agent receives these files. Install the [agent integration](agent-integration.md#enable) to pass them on start or resume.

![Expanded project memory with global, workspace and project skill support](images/context.png)

### Try an interactive preview

With the optional MCP integration, an agent can publish an [HTML artifact](install-mcp.md#html-artifacts). Try asking it to build a small calculator for a decision you’re making.

> Create a self-contained HTML page comparing offline storage for 1 to 10 trips. Each route uses 0.8 MB and its map tiles add 40 MB. Add a slider for the number of trips. Publish it as a task artifact called Storage estimate.

Select **Storage estimate** in the tab strip. Move the slider to compare the options. Use the expand button for a full-screen view. To rename the preview, double-click the tab title or focus the tab and press **F2**.

![An HTML preview comparing storage for five saved routes with and without downloadable map tiles](images/artifact.png)

## Answer a question

Open **Inbox** on the right, or use the Inbox link on a phone. Expand a pending message and check the decision context. Here, offline map tiles are much larger than route lines. Choose **Use Wi-Fi only** to send that choice immediately, or type a different policy and select **Send answer**.

![Inbox showing the decision, storage costs, two reply choices and a free-text answer](images/inbox.png)

**Open task** takes you to the source. **Snooze** puts the message aside until later. Use **Catch up** to go through pending work in sequence. For completed work, choose the next action offered, such as moving the task to review and closing its session. See [Inbox behavior and delivery limits](inbox.md).

### From a phone

Swipe between board columns. Press and hold a card before dragging it. Open the navigation menu for projects and Settings. For access from another device, use a [private proxy](operations.md#access-through-a-trusted-proxy) or set up [Telegram](inbox.md#telegram-inbox).

In the **Agent** tab, tap **Full screen terminal**. Scroll through terminal history with two fingers. Tap **Show helper keyboard** and swipe either row sideways for more keys. Each button sends its whole shortcut in one tap. **⇧** means **Shift**.

<p>
  <img src="images/mobile.png" width="260" alt="Phone board with search and Needs input">
  <img src="images/mobile-inbox.png" width="260" alt="A pending Inbox question and reply options on a phone">
  <img src="images/mobile-terminal.png" width="260" alt="Full-screen agent terminal with a helper keyboard on a phone">
</p>

### Answer questions with the helper keyboard

| To do this | Tap |
| --- | --- |
| Open a queued Codex question | **⇧ ←**. Use **↑** and **↓** to choose, then **Enter** to answer. **⇧ →** goes back and **Ctrl+]** skips the question. |
| Select multiple answers in Claude Code | Move with **↑** and **↓**. Tap **Space** to toggle each choice. |
| Change mode or move to the previous tab | **⇧ Tab** |
| Change reasoning effort in Codex | **⇧ ↑** or **⇧ ↓** |
| Start a new line in a prompt | **⇧ Enter** or **Ctrl+J** |
| Search prompt history or edit a prompt in an external editor | **Ctrl+R** to search or **Ctrl+G** to edit |
| View the transcript | **Ctrl+T** in Codex or **Ctrl+O** in Claude Code |

These are common [Codex](https://github.com/openai/codex/blob/main/codex-rs/tui/src/keymap.rs) and [Claude Code](https://code.claude.com/docs/en/keybindings) defaults. The active dialog and your CLI keybindings determine what each key does.

### Customize the helper keyboard

Tap the sliders at the right of the keyboard. Tap **+** beside a row to add a key, or select a key to relabel, move or remove it. Combine **Ctrl**, **Alt**, **Shift** and **Super** with a key. For example, choose **P** and tap **Alt** to add [Claude Code’s model picker](https://code.claude.com/docs/en/interactive-mode#general-controls). Some combinations require the running program to support extended keyboard input.

Tap **Save** to use the layout in all terminals in this browser. **Reset** followed by **Save** restores the defaults.

For several keystrokes on one button, select **Custom sequence** and give it a label. For example, `\x18\x05` sends **Ctrl+X** followed by **Ctrl+E**. Text and escape codes go straight to the terminal when you tap the saved button. Include `\r` only if you intend to press Enter.

## Review the patch

Open **Diff** to compare the worktree with the task base. Choose **Code** to read the implementation first, then check **Tests**, **Markdown**, **Config** and **Others**. **Others** includes binaries and unrecognized file types. Each file belongs to exactly one type, so the five counts add up to **All**. For example, `cache.test.ts` counts only under **Tests**.

For more room to read the code, select **Full screen diff** next to **Refresh diff**. Press **Esc** or select **Exit full screen** to return to the task. Your filters and draft notes stay in place.

Select **Open in IDE** to open the worktree in your [automatically detected editor](settings.md#open-in-ide). The arrow in a text file’s header opens the first visible line on the new side, or the first change if collapsed. To pick an exact line, open the full file, choose **New**, enter the line, press **Go**, then choose **Open line … in IDE**. Deleted files, binary files and project-only editor links have no IDE file action.

**Open on GitHub** opens a new tab when the project has a GitHub remote or a linked repository. Kamacu looks for the task branch in the checkout’s remote-tracking refs. If it can’t find a pushed branch, it opens the task’s pull request or the default branch. Hover over the action to see which destination it will use. After a push, refresh the diff to pick up the new ref.

Use the GitHub icon on a file, in the full-file reader, or beside a review note’s line range. Old lines and deleted files open at the merge base. For a pull request, the link opens the corresponding side in **Files changed**. Local edits may shift line numbers. Newly added files without a published copy become available after you push them.

Open **Customize** to show only certain extensions or hide them. For example, choose **Code**, **Only** and `.go` to skip Go tests. You can enter several extensions separated by commas, including a suffix like `.test.ts`. If XML describes screens in your project, move `.xml` from Config to Code for this task. **Reset** clears the filters and restores the default file types.

Filter paths in the file tree or open **Find in patch** to search the visible files, including collapsed ones. Reveal lines above or below a change, open the full file at your reading position, or switch to **Split** when there’s room. Mark a file **Viewed** when you finish and use the down arrow to jump to the next unviewed file. On a phone, use the file picker and look for the review filters under the funnel.

![Diff showing a local cache lookup and its offline regression test](images/diff.png)

### Send feedback to the task agent

Select an old or new line number, adjust the range if needed and save a question or change request. Use the note button in a file header for feedback on the whole file, including a binary. Drafts and filters survive tab switches in this task. Send or copy your notes before leaving the task or reloading the page.

Open the draft count to review the combined prompt and its destination. If a file changed or moved, check the original quote and reattach or remove the outdated note. **Send to agent** submits one prompt to the idle task agent. **Copy** also works while the agent is busy or disconnected. If delivery is uncertain, check the terminal before sending again.

After the agent responds, refresh **Diff** and choose **Updated**. This compares the whole patch with the last successful submission, including files hidden by filters when you sent it. Open **Last feedback** to see your original notes and paths that left the patch. **Show all files** returns to the full comparison. A change to the base or merge base resets the comparison. Copying a prompt leaves the comparison unchanged.

### Finish the review

Run the tests and use Git or your agent to commit, push or open a pull request. When you’re ready for review, choose the current status under the task title and select **In Review**. This changes the card on the board without closing the terminal.

![The task status menu with In Progress selected and In Review available](images/task-status.png)

Once you’re satisfied, choose **Done**. If the task still has a worktree, Kamacu asks about cleanup. **Keep worktree** defers removal. [Automatic cleanup](settings.md#cleanup) can still reclaim a clean, idle worktree while the task stays in Done.

### Check a linked pull request

The **Export a route as GPX** card has a linked pull request. Select the PR number to open GitHub. Hover over the adjacent status icon or select it to inspect checks, human reviews and bot feedback in Kamacu. In this example the checks passed and a reviewer approved, but the bot still has two open findings.

![Pull request overview showing passing checks, approval and two open bot findings](images/pull-request.png)

## Review work across projects

Choose **Workspace overview** in the sidebar. It brings together tasks in progress, tasks in review and incoming GitHub review requests. Click a project badge to focus on one repository, or use search and sort. A task’s status menu lets you move it without opening its terminal. **Undo** is available after a move.

![Workspace overview across maps, routes and notes with GitHub review requests on the right](images/overview.png)

On a [linked project](settings.md#github), select a PR in **Review** to open its own review worktree. **In Review** holds your task cards. **Review** holds incoming requests. Use the external link to visit GitHub. **Hide PR** clears a request from the default views without changing GitHub. To bring it back, choose **Hidden PRs → Restore PR** on the project board.

## Handle repeated decisions

Open **Automations**. Choose the board first, then select **Triage notifications** for incoming events or **Handle inbox messages** for replies. Start with a narrow rule and preview an example when available. Choose **Edit** to adjust or disable it. Review **Activity** here to see what happened to each message.

![Automation rules with one enabled and one disabled example](images/automations.png)

Reply automation needs a model and an enabled rule. Rules can send replies or take available actions on your behalf. Review [scope, permissions and examples](inbox.md#workflow-automations) before turning one on.

## Look back at completed work

Select **Activity** in the bottom bar. Choose a workspace or project and switch between **Week** and **Month**. Hover over a bar for daily counts. Review the cycle time and time spent in each stage, then open a completed task or follow a review link.

![Activity chart with task and review totals, time statistics and completed work](images/activity.png)
