# Browser audio for remote agents

Use the microphone in any terminal header or **Share audio** in Kamacu's
bottom bar to talk to a compatible agent from another computer. Both
controls start and stop the same connection, even during a call. The
browser supplies the microphone and plays the agent's audio. You can
switch tasks, collapse the bar or go full screen while sharing.

For a dedicated voice terminal, use the [Kamacu assistant](assistant.md).
Its **Start** button connects this same audio service before launching the agent.
Choose **Mute** in the assistant menu or **Mute microphone** in audio details
to pause microphone input for every agent while playback continues.

## One global switch

1. Open Kamacu over [private HTTPS](operations.md#access-through-a-trusted-proxy)
   or through a loopback SSH tunnel. The browser needs a
   [secure context for microphone access](https://developer.mozilla.org/en-US/docs/Web/API/MediaDevices/getUserMedia).
2. Click **Share audio** or the crossed-out microphone. If you're upgrading
   with live sessions, review the [option for earlier sessions](#sessions-opened-before-the-upgrade).
   Confirm **Share audio** and allow microphone access.
3. When you see **Ready**, start a voice call or dictation in the agent.
   **If a call was already using the server's devices, hang up and call
   again once.** The agent and its terminal stay open.
4. Click the audio waveform to see who's listening
   or playing sound. **Every compatible agent on this server can use the
   microphone, across all workspaces.** Simultaneous listeners hear the same
   microphone. Playback is mixed. Only share while you trust those agents and
   the programs they run.
5. Click **Stop sharing** or the highlighted microphone to release the
   browser microphone and stop playback. Routed devices stay silent while
   sharing is off. Start sharing again to reconnect.

One browser tab or Android companion at a time owns audio. Stop sharing there to hand it to another
device. Reloading, leaving the page, withdrawing permission or losing the
connection stops sharing. A fresh click is required to reconnect. Kamacu
doesn't store a preference to start the microphone automatically.

| Indicator | What it means |
| --- | --- |
| Ready | Browser microphone permission is active. No agent has opened a stream yet. |
| 1 listening, 2 listening, … | These sessions have active microphone streams. Open the indicator to see which are also playing audio. |
| Playing | At least one agent has a playback stream, with no active microphone stream. |
| Muted | The browser has paused microphone input. Choose **Unmute microphone** to resume. |
| Paused | Kamacu detected a stream it could not associate with a managed agent. Both directions are muted. Close the other stream or stop sharing. |

## Keep the screen on

On a phone, auto-lock can interrupt the microphone. To prevent auto-lock,
select **Keep screen on while sharing** when you start sharing or tap the
sun beside the microphone at any time. This is off by default. Kamacu
remembers your choice in this browser. It never starts sharing automatically.

The sun lights up in amber when the browser is keeping the screen on.
Switching tabs releases the lock. Kamacu requests it again when you return
if sharing and the option are both still on. Tap the sun again or stop
sharing to release it.

The button is disabled if the browser lacks the
[Screen Wake Lock API](https://developer.mozilla.org/en-US/docs/Web/API/Screen_Wake_Lock_API).
A warning triangle means the browser declined or released the lock.
**Pressing the power button to lock your phone can still stop the browser microphone.**
Keep Kamacu visible during the call or use the [Android companion](android-companion.md)
to talk with the screen locked.

## Requirements and limits

- **Linux server** with ALSA, the ALSA PipeWire PCM plugin, PipeWire with
  [pipe tunnels](https://docs.pipewire.org/page_module_pipe_tunnel.html),
  `pw-dump` and WirePlumber with the `policy` profile. The server needs its
  normal private [worker directory](operations.md#runtime-files) and access
  to process metadata under `/proc`. No privileged service is required.
  Tested with PipeWire 1.6.2 and WirePlumber 0.5.13.
- **Browser** with Web Audio, AudioWorklet, WebSocket and microphone access.
  Use your browser's normal input and output device controls. Headphones
  help if the microphone picks up the speakers.
- **Agent** using the default ALSA device and inheriting its launch
  environment. Claude Code on the tested Linux host does both. Programs
  that explicitly choose hardware, connect directly to a desktop audio
  service or discard the launch environment may still use the server's
  devices. The switch doesn't control desktop apps or plain shell tabs.
  Kamacu declines setup if the server already sets `ALSA_CONFIG_PATH`,
  `PIPEWIRE_REMOTE` or `PIPEWIRE_NODE`.
- **Remote access** requires an access-controlled proxy or an SSH tunnel.
  Use the same host for the UI and WebSocket. The normal host and browser
  origin checks apply. The audio endpoint also requires an HTTPS origin or
  loopback HTTP. A trusted hostname alone provides no authentication.

For an SSH tunnel with the default server port, leave this command running
on the browser computer and open [local Kamacu](http://127.0.0.1:7333).
Replace `user@server` with your usual SSH destination.

```sh
ssh -N -L 127.0.0.1:7333:127.0.0.1:7333 user@server
```

## Sessions opened before the upgrade

[Restart the server with the same database](operations.md#restart-with-live-sessions)
and leave the agents running. Their worker processes keep the environment
they started with. To include them, select **Include sessions opened before
the upgrade** when you start sharing. If you skip this, they keep their
original audio devices. Stop sharing and start again to revisit the option.

This optional step creates `$XDG_CONFIG_HOME/alsa/asoundrc` (normally
`~/.config/alsa/asoundrc`) on the server. It loads the private route only
for those sessions' exact `KAMACU_SESSION_ID` values. It takes effect the
next time the agent or its call helper loads ALSA settings.

An agent that already used server audio can keep its ALSA configuration
cached. For each earlier agent that already has the ALSA library loaded,
Kamacu also creates a [PipeWire client rule](https://docs.pipewire.org/page_man_pipewire-client_conf_5.html)
in `$XDG_CONFIG_HOME/pipewire/client.conf.d/99-kamacu-<session ID>.conf`.
It selects the private socket for that process ID and executable name.
Kamacu checks the actual process ancestry again before forwarding audio.

The temporary files stay in place while sharing is off. Kamacu removes
each process rule when that agent exits, then the ALSA file after the last
earlier agent exits. It also checks for offline exits at the next startup.
Only unchanged files that Kamacu created are removed. Existing files or
symlinks are preserved. If an existing configuration blocks setup, restart
just the agents you want to include. New agents only need private files
in the worker directory.

## Audio path and privacy

```text
Browser microphone → audio WebSocket → private PipeWire source → recording agents
Browser speakers   ← audio WebSocket ← private PipeWire sink   ← playing agents
```

The [session manager](../internal/session/manager.go) sets a private
`ALSA_CONFIG_PATH` for newly launched agents. Before first use this loads the
normal system and user settings. On activation the
[Linux backend](../internal/audio/host_linux.go) directs both ALSA defaults to
a private PipeWire socket. The [graph](../internal/audio/pipewire.conf) has
no hardware monitors. The desktop's default devices stay unchanged.

The [monitor](../internal/audio/monitor_linux.go) checks the private server's
peer PID and follows process ancestry to a live agent. New workers report
the PTY leader over their private connection. For earlier workers the monitor
matches the parent's open socket with the managed session. A call helper can
get a new PID on every call. The private graph separates agent audio from
normal desktop use. It is not a security boundary against other programs
running as the same OS user.

The [browser](../web/src/audio/connection.ts) sends microphone frames only
while an identified agent is listening. The separate
[audio WebSocket](../internal/audio/service.go) carries 20 ms frames of
48 kHz mono signed 16-bit PCM, about 96 kB/s per active direction before
transport overhead. Heartbeats run every two seconds. An unresponsive peer
times out after about nine seconds. Bounded queues discard late samples.
Kamacu keeps audio out of the database, terminal replay and logs. A voice
agent can still send speech to its service and write transcripts to its
normal conversation history.

When sharing stops, the [audio pump](../internal/audio/graph_linux.go)
discards playback and supplies silence, so an open call can stay connected
without falling back to the laptop. The private devices are retired after
both the last agent and the sharing browser have disconnected. A server
restart or device failure ends the audio connection. Share again and reopen
the call if necessary. The agents can stay running.

## Claude Code and verification

Claude's [voice dictation](https://code.claude.com/docs/en/voice-dictation)
turns speech into a prompt. A two-way voice call also plays Claude's reply.
During a live call with Claude Code 2.1.353 on Linux, we observed Claude's
`--voice-call-helper` opening both ALSA streams. We inspected process and
device metadata without recording speech. The helper is the local player.
Kamacu supplies no speech synthesis of its own.

The automated tests use generated tones, isolated PipeWire devices and
temporary settings. An additional offline check started two real Claude
Code sessions, one with the original Kamacu worker at `c34f60d` and one
with the updated worker. After reattaching both, Chromium enabled sharing
and included the earlier session. Both input meters responded to the
browser tone during two short push-to-talk cycles and went quiet in
between. Neither agent restarted. We also verified the switch after both
sessions had already used a simulated laptop microphone. Neither used that
microphone again after opting in. The offline checks cannot establish
transcription or a spoken response from Anthropic.

| Check | Coverage |
| --- | --- |
| Go tests | Origin and ownership rules, invalid messages, queue bounds, disconnect, configuration scope and preservation of user settings |
| Linux audio tests | Reattach running workers, start an agent while sharing, remove a virtual device, recover, verify silence and leave unrelated desktop playback alone |
| Chromium test | HTTPS and secure WebSocket, global controls, optional screen wake lock, microphone permission denial, cancellation and revocation, two simultaneous listeners, mixed playback, full screen, narrow screens, navigation, second tab, disconnect and reload |

Run these commands from the repository root. The optional Linux checks
also need `alsa-utils` and `pw-cli`. The cached-device test uses Python 3
to keep ALSA loaded between device opens. The browser check needs a built web
app, Playwright and its Chromium installation. Set
`KAMACU_PLAYWRIGHT_PACKAGE` or `KAMACU_BROWSER_EXECUTABLE` for nonstandard
locations.

```sh
go test ./internal/audio
KAMACU_AUDIO_TEST=1 go test -count=1 ./internal/audio
(cd web && npm ci && npm run build)
(cd web && npm test -- src/audio)
KAMACU_AUDIO_TEST=1 KAMACU_BROWSER_TEST=1 go test -count=1 ./internal/audio -run '^TestBrowserAudio$'
KAMACU_AUDIO_TEST=1 KAMACU_BROWSER_TEST=1 go test -count=1 ./cmd/kamacu -run '^TestAssistantBrowser$'
```
