# Kamacu Companion for Android

Use Kamacu on a laptop or TV and talk to the [assistant](assistant.md) through your phone, even with the screen locked. The phone supplies the microphone and speakers. You can also [catch up on Inbox messages](#inbox-notifications-and-catch-up) directly on the phone. It has no WebView, terminal, browser registration or controls for other displays. To let the assistant show work on your other screens, [enable Kamacu MCP](agent-integration.md#enable) for the agent on the host.

<p>
  <img src="images/android-companion.png" width="210" alt="Active call with Tap to mute and Keep screen on during calls switched off">
  <img src="images/android-companion-keep-screen-on.png" width="210" alt="Muted call with Keep screen on during calls enabled and a large Tap to unmute button">
  <img src="images/android-companion-notification.png" width="210" alt="Expanded Android notification showing the muted microphone, Unmute and Disconnect">
</p>

## Install a release

Use Android 12 or later (API 31+). Download `kamacu_<version>_android.apk` from the [Kamacu release assets](https://github.com/jordeu/kamacu/releases/latest). Open it on the phone and follow the Android installation prompts. The same release's `checksums.txt` lists the APK's SHA-256 digest alongside the server archives. Then [set up the connection](#connect-for-the-first-time).

**Moving from a private test build?** Private and public APKs use different signing keys. Note your server address and have your proxy token available if you use one. Uninstall the private build once before installing the public APK. This clears local settings. Later public releases can update in place.

## Build and install

On the build machine, install JDK 21, Android SDK Platform 36, Build Tools 36.0.0 and Platform Tools. Set `JAVA_HOME` and `ANDROID_HOME` and add `$ANDROID_HOME/platform-tools` to `PATH`. The [Gradle wrapper](../companion/gradle/wrapper/gradle-wrapper.properties) downloads the build system on first use.

From the repository root, build the private sideload APK.

```sh
cd companion
./gradlew :app:assembleHousehold
```

The installable file is `companion/app/build/outputs/apk/household/app-household.apk` relative to the repository root. Transfer it to the phone and open the file. You can also install it with ADB over USB or Wi-Fi. Debugging is only needed for ADB.

For [wireless debugging](https://developer.android.com/tools/adb#wireless), put both devices on the same Wi-Fi and open **Developer options → Wireless debugging → Pair device with pairing code**. Run `adb pair IP:PAIRING_PORT` on your computer while the dialog is open. Enter the code at the prompt. If the phone is missing from `adb devices -l`, run `adb connect IP:CONNECTION_PORT` using the address on the main **Wireless debugging** screen. Its port can change when Wi-Fi reconnects.

From `companion/`, replace `SERIAL` with the phone's entry from the first command.

```sh
adb devices -l
adb -s SERIAL install -r --no-incremental app/build/outputs/apk/household/app-household.apk
adb -s SERIAL shell am start -n net.jordeu.kamacu.companion/.MainActivity
```

If ADB reports `INSTALL_FAILED_USER_RESTRICTED`, as observed on Xiaomi MIUI 14, copy the file to the phone and use its regular installer. Open **Files → Downloads → Kamacu-Companion.apk** and follow Android's prompts. Leave [Play Protect](https://support.google.com/googleplay/answer/2812853) enabled.

```sh
adb -s SERIAL push app/build/outputs/apk/household/app-household.apk /sdcard/Download/Kamacu-Companion.apk
```

The household build is minified and non-debuggable. It uses the build machine's local Android debug signing key for private installs. Keep that key to install updates over the same package. Use a dedicated release signer for distribution. The debug test app has a separate package ending in `.debug`.

## Connect for the first time

1. On the host, use [a build of Kamacu from this checkout](operations.md#development) with the [Linux audio prerequisites](browser-audio-investigation.md#requirements-and-limits). Sign in to the voice-capable agent and configure **Settings → Agents → Assistant** on your computer. Complete any sign-in or trust prompts there. Choose a working voice startup command such as `/voice call` for Claude Code or `/voice` for Codex. A blank prompt requires manual input.
2. Give the phone access through a [private HTTPS proxy](operations.md#access-through-a-trusted-proxy). For Tailscale Serve, use the machine's tailnet hostname in `--allowed-host` and join the phone to the same tailnet. Run [`tailscale serve status`](https://tailscale.com/docs/reference/tailscale-cli/serve) on the host. Find the HTTPS address whose `/` route points to Kamacu (normally `http://127.0.0.1:7333`). Keep the Kamacu listener on loopback. **Anyone with unrestricted access to Kamacu can use its terminals.**
3. Open **Kamacu Companion → Set up server**. Enter just the origin, for example `https://my-machine.example.ts.net` or `https://kamacu.example.net:8443`. Leave **Proxy bearer token** blank for Tailscale Serve. If your reverse proxy validates bearer tokens, enter its token without the `Bearer` prefix. Never enter Kamacu's MCP or hook token.
4. Leave **Inbox notifications** checked for alerts or turn them off. Choose **Save settings** and allow notifications when prompted. To talk, stop sharing in any other tab or companion. Review the microphone notice, tap **Connect** and allow microphone access. Start the connection with the phone unlocked and the app visible.
5. Wait for the assistant to open its voice streams. You can lock the phone and put it in your pocket, or [keep the call screen on](#keep-the-screen-on-during-calls) for quick access to the microphone. For example, ask the assistant to show work on a [named browser](assistant.md#which-browser-can-the-assistant-control).

**All compatible managed agents on this Kamacu instance can hear the shared mic across workspaces.** The server mixes their replies. Only connect while you trust those agents and the programs they run. The phone shows the number of open streams by direction. A listening agent can send speech to its provider and keep transcripts.

## Controls

| Action | Result |
| --- | --- |
| Tap the large microphone | Mute or unmute all microphone input. You keep hearing replies. |
| **Restart voice call** | Reopen voice in the current assistant conversation. This also works while muted and keeps the mic muted. |
| Expand **Kamacu Companion** in notifications | Mute, unmute or disconnect without opening the app. Android's notification and lock screen settings control visibility. |
| Press the selected headset button once | Toggle mute during a call. If a dropped call [can’t reconnect by itself](#short-connection-drops), reconnect with the microphone on, even if you were muted. **Earphone button** offers **Play/pause**, **Next track**, **Previous track** and **Off**. Play/pause also accepts separate play, pause and headset-hook keys, and the "hang up" that many Bluetooth headsets send during a call. With those headsets the sound cuts out for about half a second on each press. Volume controls keep their normal function. |
| **Disconnect** | Release the mic, speaker, media buttons and connection. The assistant stays running. To end the agent, use **Stop** on the computer. |

The headset button defaults to **Play/pause**. Disconnect before opening **Settings**. **Connect** waits for audio, then starts the configured assistant if stopped. A running assistant is reused without resending the startup command. The app never starts the microphone at boot.

Muting plays two quick falling notes and unmuting plays the same notes rising, whether you use the headset, the notification or the screen. With a Bluetooth headset that sends "hang up", the notes follow the short sound gap.

### Keep the screen on during calls

Use **Keep screen on during calls** on the main screen before or during a call. The switch is off by default and the phone remembers your choice. When it’s on, the screen stays awake even if you mute the mic or [auto-mute](#auto-mute-after-silence) turns it off. Tap the microphone to talk again without unlocking.

The large microphone stays in place as you scroll through the call details. It sits above the details in portrait and beside them in landscape.

<img src="images/android-companion-landscape.png" width="600" alt="Landscape call with a fixed Tap to unmute button on the left and the screen switch and call details on the right">

Keeping the display on uses extra battery. The normal screen timeout applies when you open **Catch up**, leave the app, disconnect or can’t reconnect after a drop. The screen stays on while the app is reconnecting. Return to the connected call to keep the screen on again. You can still lock the phone with the power button. Android controls brightness and lock screen access.

### Short connection drops

If a live call loses its connection, the app reconnects by itself for up to **60 seconds**. The phone vibrates once, you hear one short note, and the app and notification show **Reconnecting…**. This works with the screen locked and with any **Earphone button** setting.

For example, turn on airplane mode for five seconds while muted. The call usually comes back within about ten seconds of the drop, still muted. If the mic was on, it turns on again. Most of that wait is the host noticing that the old connection is gone. Choose **Disconnect** to stop trying.

After 60 seconds the phone vibrates again and shows **Couldn’t reconnect**. The network coming back later does not reopen the mic. The app also stops early when retrying cannot help, for example if another device is sharing audio, the proxy denies access or the assistant was stopped. It never starts a stopped assistant by itself.

### Reconnect from your earphones

If the app can’t reconnect, leave the phone locked. When the network is back, press the selected headset button once. You can also tap **Reconnect** in the app or notification. Listen for these sounds through the call audio.

| Sound | Meaning |
| --- | --- |
| Two falling notes, with a wider drop than for mute | Disconnected without an automatic retry, for example when the voice call ended. The microphone is off. |
| One short note | Reconnecting, by itself or after a press. Presses are ignored until it finishes. |
| Three rising notes | The assistant is listening again. After a button reconnect the microphone is on. After an automatic one it is as you left it. |
| Three low pulses | Couldn’t reconnect. Press to try again. |

After that, the app keeps the call notification, playback and media controls active until you choose **Disconnect**. Restoring the network or speaking does not reconnect the call. The app never listens for speech to wake it up. **Disconnect** releases the controls, so another press cannot start a call. With **Earphone button** set to **Off**, a call that can’t reconnect ends. In that case, or if Android interrupts audio or stops the service, open the app to connect again.

### Auto-mute after silence

Auto-mute is off by default. While disconnected, open **Settings**, check **Auto-mute after silence**, and choose **Save settings**. The timeout starts at **20 seconds**. Change **Silence (seconds)** to any whole number from 1 to 3600. Turning auto-mute off keeps your chosen timeout.

Once the mic is open, your speech or incoming assistant audio starts the countdown over. The phone waits while the assistant is working on a reply. A short double beep in your earphones or phone speaker means the mic has muted. You can still hear replies. Use your headset button, the notification or the mic on screen to unmute and start a fresh countdown. This also works with the screen locked.

Auto-mute uses the same mute state as the manual controls. If a voice call ends while muted, automatic recovery waits until you unmute. If the voice streams disappear first, the countdown starts over when the mic reopens.

### Recover a voice call

When a provider ends voice after silence, the assistant can still be running. Once the phone has seen that assistant listening, it watches for both of its audio streams to disappear for ten seconds. It then asks Kamacu to reopen voice, even with the screen locked. Silence on an open stream, other agents and ongoing playback do not trigger recovery. Automatic recovery waits while the mic is muted or sharing is paused. Choose **Disconnect** to stop recovery.

Tap **Restart voice call** if you connected after the voice call ended or it seems stuck. For an active call, Kamacu uses Claude's displayed hang-up shortcut or Codex's `/voice stop`, then waits for the streams to close. Both automatic and manual recovery use the configured `/voice call` or `/voice` command. Other startup prompts, including blank prompts, require manual input on the computer. Kamacu leaves a busy agent, a draft or a permission dialog alone. If the restart is unconfirmed, check the terminal before trying again.

## Inbox notifications and Catch up

Tap **Catch up** on the main screen to review messages anytime. It works without a call, notification permission or microphone access.

<p>
  <img src="images/android-companion-inbox.png" width="230" alt="Android notification offering Catch up while the call is muted">
  <img src="images/android-companion-catch-up.png" width="230" alt="A trail search question with one choice selected and a separate Confirm button">
</p>

**Inbox notifications** are on by default. Change the setting under **Settings** on the phone. The companion checks for new messages only while a screen in the app is visible or a call is active. Leaving the app without a call stops the checks. Existing messages and messages received while away count as pending when you return, without an alert.

During a call, a new message makes the phone vibrate and plays a short two-note chime through the same earphones or speaker as the assistant. You can hear it during a reply, between replies and with the microphone muted, even with the screen locked. The first message alerts as soon as the phone receives it. Messages arriving in the next three seconds share that alert.

Use the call volume to adjust what you hear. If you hear the chime but feel no vibration, check Android's vibration settings for your current sound mode. On Xiaomi MIUI 14, **Settings → Sound & vibration → Vibrate for calls** also controls notification vibration in normal sound mode.

One notification covers new arrivals and contains no message text or reply controls. If you handle those messages on another device, the notification clears when the last one leaves the queue.

1. Tap a new Inbox notification or **Catch up**. A pass follows the current Inbox queue order. New arrivals wait for the next pass.
2. Read the question, explanation and **Read full context** when available. Choose an option, then tap **Confirm**, or choose **Custom answer**, type a reply and tap **Send reply**. Completion choices can close a session or move its task. A custom completion reply keeps the session open. Handle terminal-only requests on your computer.
3. **Skip for now** leaves the message pending in its original position. **Previous message** returns to the previous item, including your selection or draft. **Dismiss message** asks for confirmation before archiving across devices.
4. Use **Start a new pass** for skipped messages and new arrivals. Back closes the pass and discards unsent drafts. During a call you can use the microphone button in the header or your usual headset and notification controls.

If a message changes, review the new version and select the option again. If delivery is uncertain, check the message and the terminal before trying again. The app never resends an answer automatically. Your [browser notification](inbox.md#browser-notifications) setting is independent.

## If the call is quiet

- **Waiting for a voice call** means the server is connected. Tap **Restart voice call** if the assistant is idle. If the button is missing after connection, update the Kamacu host and the app. If an earlier call is still using the host's devices, end that call and reopen it after connecting the phone. Restart agents that predate Kamacu audio support.
- If the notification is hidden, allow notifications for **Assistant audio** and check Android's lock screen settings. If a button opens a music app, pause the other app and reconnect the companion. Some headsets reserve long presses, call controls or double taps for their own functions.
- If the proxy denies access, check the exact HTTPS hostname, trusted certificate, proxy credentials and WebSocket upgrade support. Browser-based sign-in redirects are unsupported. To remove a saved credential, select **Remove saved token** and save.
- For a local test with Kamacu on the USB-connected computer's default port, run `adb -s SERIAL reverse tcp:7333 tcp:7333` and enter `http://127.0.0.1:7333`. Use a trusted test phone because other local apps could reach that port. Remove the tunnel with `adb -s SERIAL reverse --remove tcp:7333` when finished.

## Design notes

**Android.** The [Kotlin app](../companion/app/src/main/java/net/jordeu/kamacu/companion/) uses AndroidX activities for audio and Catch up, XML views and a non-exported [microphone and media playback foreground service](https://developer.android.com/develop/background-work/services/fgs/service-types#microphone). The service owns the socket, an ongoing notification and a [partial wake lock](https://developer.android.com/develop/background-work/background-tasks/awake/wakelock/best-practices). With the headset mapping enabled, the same service, playback route and [media session](https://developer.android.com/media/legacy/media-buttons#finding-a-media-session) survive a lost connection. A single initial key-down controls the call. Bluetooth headsets often send a hands-free hang-up instead, which Android handles by closing the call audio without a media key. With **Play/pause** selected, [HangupPress](../companion/app/src/main/java/net/jordeu/kamacu/companion/HeadsetButton.kt) treats a drop of the selected headset's call audio that recovers within three seconds as that press. A radio glitch with the same pattern is indistinguishable. Key-up and repeats do nothing. The notification uses immutable actions with a fresh ID for each attempt, so a stale action cannot unmute a later call.

**Access.** Kamacu delegates remote access control to the private proxy. `--allowed-host` and the origin checks alone cannot authenticate anyone. [Server](../companion/app/src/main/java/net/jordeu/kamacu/companion/Server.kt) validates the user-entered address. OkHttp uses Android's TLS verification, refuses redirects and sets the same `Origin` and optional `Authorization: Bearer …` on HTTP and the WebSocket upgrade. Only `127.0.0.1` and `localhost` permit unencrypted HTTP, without tokens. [Settings](../companion/app/src/main/java/net/jordeu/kamacu/companion/Settings.kt) encrypts the token with an [Android Keystore](https://developer.android.com/privacy-and-security/keystore) AES-GCM key and binds it to the saved origin. Changing the origin discards the old token. Preferences are excluded from backup and device transfer.

**Connection.** [AudioConnection](../companion/app/src/main/java/net/jordeu/kamacu/companion/AudioConnection.kt) follows [the web client](../web/src/audio/connection.ts) and [the Go audio service](../internal/audio/service.go).

1. Check availability and exclusive ownership with `GET /api/audio`. Open `wss://HOST/api/audio/ws` and send `{"type":"start","includeExisting":false,"voiceControl":true}`. Wait for `ready`. Its optional `voiceControl` ID enables recovery only for this connection. Send the text `ping` every two seconds and terminate after about nine seconds without incoming messages.
2. After Android grants audio focus and starts playback, check `GET /api/sessions?scope=assistant`. If stopped, send `POST /api/sessions` with `{"kind":"agent","scope":"assistant","headless":true}`. The [host](../internal/session/first_prompt.go) answers startup terminal queries locally while waiting for an untouched composer. A concurrent start triggers a fresh lookup. No prompt is retried and no terminal stream is sent to the phone. While attached, the client periodically checks that the same assistant is still running.
3. Each `state` message sets the listening and playing routes. An unidentified stream pauses both directions. [PhoneAudio](../companion/app/src/main/java/net/jordeu/kamacu/companion/PhoneAudio.kt) uses Android communication mode and the [Android 12 communication device API](https://developer.android.com/develop/connectivity/bluetooth/ble-audio/audio-manager) to prefer wired, USB and Bluetooth headsets before the phone speaker. Independent `AudioRecord` and `AudioTrack` threads carry 20 ms frames of signed, mono 48 kHz PCM16 in little-endian order (960 samples, 1,920 bytes). Each active direction uses about 96 kB/s before transport overhead.
4. The mic opens only while an agent is listening and the phone is unmuted. Mute invalidates the current capture immediately and releases the recorder. An in-progress read cannot be sent after a rapid unmute. Playback, audio focus and heartbeats continue. The client drops late mic frames at three queued frames and keeps at most five pending speaker frames. It writes silence between replies to keep the playback route and media keys active. It never saves or logs audio.

5. [Voice recovery](../companion/app/src/main/java/net/jordeu/kamacu/companion/VoiceRecovery.kt) uses `POST /api/assistant/voice/restart` with `connection`, `session_id` and `force`. The [host](../internal/api/assistant_voice.go) verifies the audio owner, selected conversation and current terminal before writing. A fresh microphone stream confirms recovery. The phone retries a refused automatic request at most twice, ten seconds apart, only when the host confirms it wrote nothing. An uncertain or submitted command is never repeated for the same loss.
6. Loss of the [default network](https://developer.android.com/develop/connectivity/network-ops/reading-network-state), a socket error, a heartbeat timeout or assistant exit detaches the old connection. Local USB tunnels ignore network changes. For a network error, timeout or unavailable host on a live call, [AutoReconnect](../companion/app/src/main/java/net/jordeu/kamacu/companion/AutoReconnect.kt) retries at once, then after 1, 2, 4 and 8 seconds, then every 8 seconds. The 60-second limit covers a 30-second outage, up to 10 seconds for the host to release the old socket and up to 20 seconds for voice to restart. Attempts while offline send nothing. A returning network, including one below a VPN, triggers a retry at once and resets the delays, not the limit. A call that drops again within 10 seconds of recovering continues the same limit. Automatic retries carry over mute, never launch an assistant and never repeat an unconfirmed voice restart. A button reconnect makes one attempt. Every reconnect checks availability again and allows a short wait for the host to release the old socket. It waits for the selected assistant's unpaused listener before opening the mic. If a running assistant has no listener, the phone requests a voice restart once. A newly started assistant already received its startup command.

**Auto-mute.** When enabled, the foreground service checks [speech and silence](../companion/app/src/main/java/net/jordeu/kamacu/companion/AutoMute.kt) on the existing audio frames. It looks for a repeating voice waveform above the ambient level on the mic and checks incoming samples before mixing local cues. Open but silent routes keep counting down. At the deadline the phone checks the assistant session and defers muting while `agentStatus` is `working`. New audio during that check cancels the mute. As with other speech detectors, nearby voices can reset the timer.

**Inbox.** [InboxAlerts](../companion/app/src/main/java/net/jordeu/kamacu/companion/InboxAlerts.kt) shares one cancellable long poll between visible activities and the audio service. It uses a separate Android notification channel and no cloud push provider, scheduled work or additional service. [InboxApi](../companion/app/src/main/java/net/jordeu/kamacu/companion/InboxApi.kt) uses the same server, TLS policy, origin and proxy credentials as audio.

- `GET /api/inbox/pending/changes?snapshot=1&since=0&duration_seconds=0` returns the complete, ordered set of visible pending items. The watcher takes a quiet baseline, then requests snapshots with the returned cursor and a 30-second wait. It compares IDs so edits, reordering and unchanged timeouts stay quiet. A returned message can alert again. Temporary failures keep the last successful set and retry with backoff.
- During a call the Android notification itself stays silent to avoid duplicate sounds. [AudioFrames](../companion/app/src/main/java/net/jordeu/kamacu/companion/AudioFrames.kt) mixes a 240 ms [chime](../companion/app/src/main/java/net/jordeu/kamacu/companion/Chime.kt) into the call playback. It leaves the mic and queued replies untouched. The chime and a 200 ms [notification vibration](https://developer.android.com/reference/android/os/VibratorManager#vibrate(android.os.CombinedVibration,%20android.os.VibrationAttributes)) share a three-second limit per call. The watcher renews a normal long poll immediately on timeout.
- [Catch up](../companion/app/src/main/java/net/jordeu/kamacu/companion/CatchUpModel.kt) takes a separate snapshot of the IDs in queue order. It loads the selected message with `GET /api/inbox/{id}?pending=1` and checks it again before submitting. Only a confirmed response advances the pass. `POST /api/inbox/{id}/answer` carries the reviewed revision and either an option ID or text. `POST /api/inbox/{id}/dismiss` carries only the revision. Drafts stay in memory during the pass and survive rotation. Changing the server address or replacing its credentials clears them.

## Verify changes

From `companion/`, run the JVM protocol, authentication, mute and Inbox tests, lint and package the debug APKs.

```sh
./gradlew :app:testDebugUnitTest :app:lintDebug :app:assembleDebug :app:assembleDebugAndroidTest
```

Use a dedicated emulator with microphone input from the host disabled. The device tests grant permissions to the debug app, change its private settings, and use an on-device loopback server that counts and discards microphone frames. For the lock test, enable **Swipe** screen lock and start unlocked. Replace `SERIAL` below. Omit `-e screenOff true` to test backgrounding without turning off the screen.

```sh
adb -s SERIAL install -r --no-incremental app/build/outputs/apk/debug/app-debug.apk
adb -s SERIAL install -r --no-incremental app/build/outputs/apk/androidTest/debug/app-debug-androidTest.apk
adb -s SERIAL shell am instrument -w -e screenOff true net.jordeu.kamacu.companion.debug.test/androidx.test.runner.AndroidJUnitRunner
```

From the repository root, `go test ./internal/api -run TestHeadlessAssistantPrompt` exercises a CLI that needs a terminal cursor report before accepting its voice command. See the [Linux audio tests](browser-audio-investigation.md#claude-code-and-verification) for the private PipeWire graph.

For a manual Inbox check, leave one pending item before opening the app. Check that the count appears quietly. Create a new message with the app visible, then tap the alert, skip one message and return to it. Disconnect and leave the app, then check that messages arriving while away appear quietly on return.

On a physical phone, connect earphones, start a call and lock the screen. Send a new Inbox message during a spoken reply. Check for one vibration and one chime in the earphones within about a second, with speech still clear. Wait at least three seconds, then send several messages in quick succession and check that they share a single alert. After another three seconds, edit or reorder the pending messages and check that neither cue repeats. Send a new message during a quiet stretch with the mic muted and check for both cues again.

To check **Keep screen on during calls**, set a short Android screen timeout and unplug the phone. With the switch off, connect and let the display sleep. Unlock, turn the switch on and mute. Wait past the timeout, then unmute from the call screen. Rotate the phone and scroll the call details to check that the microphone stays visible. Check that **Catch up**, Home and **Disconnect** each restore the normal timeout. Reopen the app and confirm that the switch is still on.

For auto-mute, enable the 20-second timeout, connect, lock the phone and ask for a reply longer than the timeout. Check that the double beep sounds once about 20 seconds after the last speech, even with steady background noise. Confirm the lock-screen notification says **Microphone muted**. Unmute with the headset and speak just before the deadline to verify the countdown resets. Repeat with a shorter timeout, then with auto-mute off and verify the mic stays open.

For a physical audio check, connect a real headset, ask for a long spoken reply, mute during the reply and lock the phone. Verify that playback continues, the assistant cannot hear new speech until unmute, and a single button press restores input. Repeat with the notification and phone controls. Finally disconnect and confirm that a headset press cannot reopen the mic.

For the reconnect check, start a call, mute it and lock the phone. Drop Wi-Fi and mobile data for more than a minute while keeping the headset connected. Wait for the failure pulses. Press once while offline and listen for the short note and failure pulses. Restore connectivity and verify the mic stays off. Press once, listen for three rising notes, then ask a question without touching the phone. Verify the reply and normal mute controls. Repeat from an unmuted call and try **Disconnect** during a drop.

For the automatic reconnect check, start a call with the mic on and lock the phone. Turn Wi-Fi and mobile data off for about five seconds, then on. Check for one vibration and one short note, then three rising notes without touching the phone, and ask a question. Mute, repeat the drop, and check that the notification returns to **Microphone muted** and the assistant cannot hear you. Turn off Wi-Fi with mobile data on and check that the call moves over. Then stay offline and check for the failure pulses, a second vibration and **Couldn’t reconnect** after 60 seconds. Repeat over Tailscale, with **Earphone button** off, and with **Keep screen on during calls** on and a short screen timeout.
