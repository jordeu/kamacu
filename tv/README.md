# Kamacu TV

Kamacu TV opens the normal Kamacu web app in an Android TV WebView. Start the [Kamacu assistant](../docs/assistant.md) on your phone and ask “Show the nightly report full screen on Kamacu TV.” Your phone handles the conversation. The TV displays the requested page and accepts D-pad input.

## Connect once

1. Use a Kamacu server and MCP installation with [named browser control](../docs/mcp.md#show-something-in-a-connected-browser). Serve Kamacu through a [private HTTPS proxy](../docs/operations.md#access-through-a-trusted-proxy) reachable from both devices. The proxy must support WebSockets, and the TV must trust its certificate. External sign-in redirects are blocked.
2. [Install the APK](#build-and-install) and launch **Kamacu TV**. Select **Find servers** if the server advertises its address, or enter an origin such as `https://kamacu.example.net`. Omit paths, credentials, query strings and fragments. Check the address and choose **Connect**. The app remembers the server after a successful load.
3. On the TV, open **Settings → Agents → Assistant → This browser**. The default name is **Kamacu TV**. If you have multiple screens, give each a distinct name such as **Living room TV**. Choose **Save browser** after changing the name or permission.
4. On your phone, open the same Kamacu instance, [enable MCP for your assistant](../docs/agent-integration.md#enable) and [start the assistant](../docs/assistant.md#first-call). Say the TV’s name when asking for a page. You can try “On Living room TV, show task 17’s diff full screen” or “Show the running agent’s terminal on Living room TV.”

**Navigation only** lets MCP clients inspect and scroll the current view, open pages, switch tabs, expand or collapse the project sidebar and change full screen. **Navigation and interaction** also allows clicks, typing into supported fields and scrolling specific controls. It can change data. **Off** disconnects this display from remote control. These settings are local to the TV for each server.

The first Kamacu build with named browser control works with manual URL entry and its standard web layout. Use a matching Kamacu server and MCP binary built with `make build` for artifact scrolling, sidebar control, the TV toolbar, D-pad focus cues and optional server discovery. To pick up an updated server on the TV, hold **OK** and choose **Reload Kamacu**. In the TV toolbar, select the screen name to go straight to its settings.

**Anyone with the remote can use your terminals.** Keep the server private and use a trusted TV. Hold **OK** and choose **Change server** → **Forget server** to remove the saved address and clear cookies and web storage.

## Find servers

On a trusted local network, add `--tv-discovery` to the server's normal startup command. Replace the example hostname with the hostname of your private HTTPS proxy.

```sh
kamacu serve --allowed-host your-machine.your-tailnet.ts.net --tv-discovery
```

With one allowed host the server advertises HTTPS on port 443. For a different port or multiple allowed hosts, specify the origin explicitly. Its hostname must match one of the allowed hosts.

```sh
kamacu serve --allowed-host kamacu.example.net --tv-discovery=https://kamacu.example.net:8443
```

On the TV, select **Find servers**, press **Down** to highlight an address you recognize, then press **OK** to fill in the URL. Select **Connect** to open it. **Back** cancels the search and keeps any address you typed. After 12 seconds you can still select a result or choose **Search again**.

Discovery is off by default. It announces the proxy hostname and port to devices on the LAN using [DNS-SD over multicast DNS](https://developer.android.com/develop/connectivity/wifi/use-nsd) (`_kamacu._tcp`). It leaves the Kamacu listener and access controls unchanged. Anyone on the LAN can advertise a result, so check the full HTTPS address before connecting.

If no servers appear, check that the updated Kamacu server logged `Kamacu TV discovery enabled` and that the server and TV share a local network that allows multicast. You can always type the URL. The TV needs access to the private proxy even when discovery succeeds. For Tailscale Serve, [sign the TV into the same tailnet](https://tailscale.com/docs/install/android).

## Use the remote

| Button | Action |
| --- | --- |
| Arrows | Move between controls and cards. Hold Up or Down to page through long lists. In a full-screen report, Up and Down scroll immediately. |
| Page Up / Down or Channel Up / Down | Scroll the current content, including in pointer mode, if the TV passes these keys to the app. |
| OK | Activate a control. Select a text field to open the keyboard or a terminal to start sending it keys. |
| Back | Leave pointer mode, a preview, an editor or terminal. Close a dialog, exit full screen, go back or leave the app. |
| Hold OK | Return to navigation, use a pointer, reload, change servers or exit. |
| Arrows in pointer mode | Move the cursor. Keep pressing Up or Down at the edge to scroll. OK taps. Hold OK while moving to drag. |

Use **Views** to switch pages. In a full-screen report or picture, **OK** reveals the controls. **Back** leaves a focused preview or exits full screen. On a terminal, Up and Down scroll local history until you press **OK** to send keys. **Back** returns to navigation.

## Control the display through MCP

Use the same [browser tools](../docs/mcp.md#show-something-in-a-connected-browser) as on a laptop. Call `list_frontends` and match the requested name and visibility. Use the exact `client_id` for that tab. A reload gives it a new ID. Check the result with `get_frontend` when needed. The TV reports `audio: "off"` even while another device is talking to the assistant.

For `control_frontend`, replace the placeholders below with IDs from Kamacu. The server resolves the owning task or Scratchpad for a published artifact or running session.

```jsonl
{"client_id":"…","action":"open","view":"task","task_id":17,"tab":"diff","fullscreen":true}
{"client_id":"…","action":"open","view":"session","session_id":"…","fullscreen":true}
{"client_id":"…","action":"open","view":"artifact","artifact_id":"…","fullscreen":true}
{"client_id":"…","action":"scroll","value":"down"}
{"client_id":"…","action":"scroll","value":"bottom"}
{"client_id":"…","action":"close"}
{"client_id":"…","action":"sidebar","sidebar_open":false}
{"client_id":"…","action":"sidebar","sidebar_open":true}
```

Try “Scroll down on Kamacu TV” or “Go to the top of the report on Kamacu TV.” Use `up`, `down`, `top` or `bottom` without a `ref`. The current page, artifact or terminal history scrolls while your phone stays on the call.

Try “Collapse the sidebar on Kamacu TV” or “Expand the sidebar on Kamacu TV.” The `sidebar` action sets the left project sidebar to the requested state without changing pages. The result reports `sidebar_open`. Use `false` for the icon rail and `true` for the full project list.

## Build and install

Use the Gradle wrapper in this directory with Android SDK 36, Platform Tools and JDK 21. Set `ANDROID_HOME`, put its `platform-tools` directory on `PATH` and set `ANDROID_SERIAL` to the paired Streamer shown by `adb devices -l`. From this directory run

```sh
./gradlew :app:testDebugUnitTest :app:lintDebug :app:assembleHousehold
adb -s "$ANDROID_SERIAL" install -r --no-incremental app/build/outputs/apk/household/app-household.apk
adb -s "$ANDROID_SERIAL" shell am start -n net.jordeu.kamacutv/.MainActivity
```

The household build targets Android 16 and requires Android 9 or later with an up-to-date System WebView. Like GuimTV's private sideloads, it uses the developer machine's Android debug keystore for updates. Preserve that signing key. The installed build is minified and non-debuggable. Use a dedicated release signer for store distribution.

## Verify changes

The debug APK uses a separate application ID. Its device tests serve disposable local pages, check saved browser preferences and exercise Select, long press, pointer, Back, reopening, search cancellation and retry. Run from this directory on a paired test TV.

```sh
./gradlew :app:assembleDebug :app:assembleDebugAndroidTest
adb -s "$ANDROID_SERIAL" install -r --no-incremental app/build/outputs/apk/debug/app-debug.apk
adb -s "$ANDROID_SERIAL" install -r --no-incremental app/build/outputs/apk/androidTest/debug/app-debug-androidTest.apk
adb -s "$ANDROID_SERIAL" shell am instrument -w net.jordeu.kamacutv.testtv.test/androidx.test.runner.AndroidJUnitRunner
```

To test multicast on a trusted LAN, run `KAMACU_DISCOVERY_TEST=1 go test -count=1 -run '^TestTVDiscovery' ./cmd/kamacu` from the repository root. To test the full picker on the TV, use a disposable server from the repository root with the reserved test hostname below. Stop it with Ctrl+C after the test.

```sh
test_home="$(mktemp -d)"
HOME="$test_home" TMUX_TMPDIR="$test_home" ./bin/kamacu serve --addr 127.0.0.1:0 --no-integration-sync \
  --db "$test_home/db" --allowed-host kamacu-discovery.example.test \
  --tv-discovery=https://kamacu-discovery.example.test:8443
```

Run the device tests in a second terminal with the additional flag. The test selects the address, checks that the app focuses **Connect** and verifies that the address stays unsaved. It never opens the test hostname.

```sh
adb -s "$ANDROID_SERIAL" shell am instrument -w -e discovery true net.jordeu.kamacutv.testtv.test/androidx.test.runner.AndroidJUnitRunner
```

For manual development only, `adb -s "$ANDROID_SERIAL" reverse --no-rebind tcp:17335 tcp:17335` lets the TV open `http://127.0.0.1:17335`. Only forward a disposable Kamacu instance. Other apps on the TV could reach the forwarded port. Remove it afterward with `adb -s "$ANDROID_SERIAL" reverse --remove tcp:17335`. Cleartext HTTP is restricted to `localhost` and `127.0.0.1`.

From the repository root with the built frontend, Playwright and Chromium installed, run

```sh
(cd web && npm test && npm run lint)
go test ./...
export KAMACU_BROWSER_TEST=1
export KAMACU_PLAYWRIGHT_PACKAGE=/absolute/path/to/node_modules/playwright
go test -count=1 -run '^TestTVBrowser$' ./internal/api
```

Set `KAMACU_BROWSER_EXECUTABLE` for a custom Chromium path. The browser test checks the TV’s name, local permissions, D-pad navigation, full-screen panes and disconnection. The [assistant tests](../cmd/kamacu/assistant_browser_linux_test.go) also exercise a separate named display during a simulated call.
