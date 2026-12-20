# Kamacu assistant

Use the robot icon at the bottom left of Kamacu to talk to a CLI agent while you work. Try “Show me a running session”, “Open the latest artifact for this task in full screen” or “Open Inbox Catch up on Office laptop”.

To leave the interface on your laptop or TV and talk with your phone locked, [set up the Android companion](android-companion.md). Tap **Connect** on the phone to start sharing audio and launch the configured assistant.

## First call

1. Install and sign in to a voice-capable agent on the Kamacu host. For browser audio, use a [supported Linux audio setup](browser-audio-investigation.md#requirements-and-limits) and open Kamacu over private HTTPS or a loopback tunnel.
2. In **Settings → Agents → Kamacu integrations**, [enable Kamacu MCP](agent-integration.md#enable) for the agent if it isn't already registered. This gives it the tools to work with Kamacu. The integration is optional for a plain voice conversation.
3. In **Settings → Agents → Assistant**, choose the agent and its startup prompt. The defaults are `/voice call` for Claude Code and `/voice` for Codex. Other agents start with a blank prompt. Use a command supported by your installed CLI and account. A blank prompt leaves the terminal ready for manual input.
4. Optionally expand [Skills and context](#skills-and-context) to add your own instructions and choose memories and skills.
5. Under **This browser**, enter a name you can say and choose **Save browser**. Repeat on each computer, tablet or phone you want to address.
6. Click the robot, choose **Start**, review who can hear you and allow microphone access. Kamacu connects audio before starting the agent. The terminal stays minimized.

On first use Kamacu prefers the installed default among Claude Code and Codex. **Save assistant** selects an agent for the whole instance and saves that agent's prompt. You can switch back to another agent without losing its saved prompt. Changes apply on the next start.

**Every compatible managed agent across all workspaces can use the shared microphone.** The waveform button shows which sessions are recording or playing when sharing from this browser. Only one browser tab or companion can share audio at a time. Only share while you trust the agents and the programs they run.

## During a call

| Control | Effect |
| --- | --- |
| **Mute** / **Unmute** | Pause or resume this browser's microphone for all connected agents. You can still hear their replies. The same control is available in audio details. |
| **Open terminal** / **Minimize terminal** | Show or hide the floating terminal without leaving your current page or restarting the agent. |
| **Stop** | Stop the assistant and release audio it started. If you shared audio independently first, it stays active. |
| **Stop sharing** | Release the microphone and stop playback while leaving the terminal running. |
| **Connect audio** | Share audio with a running assistant from this tab. Reconnecting audio never resends the startup prompt. |

## Continuing a conversation

One assistant runs per Kamacu instance, independently of Scratchpad and task terminals. **Stop** ends the process. **Start** opens a new terminal, resumes the same agent conversation and submits the voice prompt once. Switching agents keeps separate histories. Switching back resumes the earlier conversation.

Kamacu keeps a private working directory per agent beside the database. Claude Code and Pi reuse a reserved conversation ID, including during first-time setup. Codex and OpenCode supply their own conversation IDs once they save a session. Kamacu checks the agent's private directory if an interrupted process did not report its ID. Conversation history depends on the CLI retaining its local files. For custom agents, use `{{session_id}}` in the launch command to pass a stable ID to a CLI that supports it.

The assistant does not use the task monitoring model. A server restart can reattach a surviving worker without resending the startup prompt. Reloading the tab sharing audio ends that connection. A phone sharing audio through the companion stays connected when you reload a browser. Restarting Kamacu ends audio sharing for either client. Reconnect audio and restart the CLI call if necessary.

When voice ends after silence but the assistant stays running, the [Android companion can reopen the call](android-companion.md#recover-a-voice-call) automatically. You can also tap **Restart voice call** on the phone without restarting the assistant or losing your mute setting.

If you need to sign in or trust a folder, choose **Open terminal → Start without audio**. Complete setup there, stop the assistant, then choose **Start**. Kamacu waits up to 30 seconds for an untouched, ready prompt and never automatically accepts a dialog. If delivery is uncertain, check the terminal before entering a command again. Audio readiness alone doesn't confirm that the provider accepted the call.

## Skills and context

In **Settings → Agents → Assistant**, expand **Skills and context**. Enter instructions such as “Keep spoken updates to two sentences. Use my phone for Catch up and my laptop for reviewing code.”

- **Follow global Always rules** starts with the global memories and skills marked Always in [Task context](settings.md#task-context). Workspace and project sources require an explicit choice.
- Pick individual entries to save a custom selection. Search by skill, description, scope or owner. Choose one version of each skill folder and one memory per scope. **Select none** leaves only your assistant instructions.
- Choose **Save context**. Changes apply to the next start across browsers and agents. Changes to the contents of linked library files are live. If an item disappears, Kamacu skips it and shows it as unavailable in settings. A new project with the same numeric ID cannot inherit the selection.

[Enable the Kamacu integration](agent-integration.md#enable) for the chosen agent. It provides both MCP and the same context loading used by task agents. Selected memories load in global, workspace and project order, followed by `memory/assistant.md` when you supplied assistant instructions. Claude Code also gets its usual private plugin for selected skills with descriptions. Custom launch commands manage their own context. Changing the selection preserves conversation history, including information the agent has already seen.

## Which browser can the assistant control?

Each browser profile saves its name and permission locally for this Kamacu origin. Each open tab has a different ID, including duplicate tabs. The menu shows the browser's name and connection status. The assistant can target a named device even when you are speaking through another one.

For [Kamacu TV](../tv/README.md), open the same server on both devices and start the assistant on your phone. Try “Show the latest report full screen on Kamacu TV.” The TV is a named display. Your microphone and spoken replies stay on the phone.

| MCP control | Access for MCP clients with the instance token |
| --- | --- |
| **Navigation only** (default) | Inspect and scroll the current view or artifact, open pages and sessions, switch tabs, expand or collapse the project sidebar, change full screen and open or close Catch up. |
| **Navigation and interaction** | Also inspect control labels, click controls, fill fields, select options, focus or scroll specific controls and press supported keys. These actions can change data. Enable this only for trusted clients. |
| **Off** | Disconnect this browser from the control service. Ordinary presence updates and other Kamacu MCP tools continue to work. |

These permissions apply to connected Kamacu pages. They grant no browser-wide access, arbitrary script execution or access to other sites. Microphone and browser control permissions stay local. For terminal input and Inbox replies, clients use the dedicated tools with the user's approval. See [the MCP workflow](mcp.md#show-something-in-a-connected-browser).
