package net.jordeu.kamacu.companion

import android.Manifest
import android.app.KeyguardManager
import android.app.Notification
import android.app.NotificationManager
import android.content.Context
import android.graphics.Rect
import android.media.AudioAttributes
import android.media.AudioManager
import android.os.Build
import android.os.ParcelFileDescriptor
import android.os.PowerManager
import android.os.SystemClock
import android.view.KeyEvent
import android.view.View
import android.widget.CheckBox
import android.widget.CompoundButton
import android.widget.EditText
import android.widget.ScrollView
import android.widget.Spinner
import androidx.lifecycle.Lifecycle
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import okhttp3.mockwebserver.SocketPolicy
import okio.ByteString
import okio.ByteString.Companion.toByteString
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import java.net.InetAddress
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicReference

// Run on a dedicated test emulator. Count microphone packets locally and
// discard them. No provider, external server or real headset is involved.
@RunWith(AndroidJUnit4::class)
class CompanionTest {
    private val instrumentation = InstrumentationRegistry.getInstrumentation()
    private val context = instrumentation.targetContext
    private val settings = Settings(context)
    private val notifications = context.getSystemService(NotificationManager::class.java)
    private val audio = context.getSystemService(AudioManager::class.java)
    private val mic = AtomicInteger()
    private val pings = AtomicInteger()
    private val launches = AtomicInteger()
    private val connections = AtomicInteger()
    @Volatile private var offline = false
    @Volatile private var listening = true
    private val restarts = AtomicInteger()
    private val automatic = AtomicInteger()
    private val inboxReady = AtomicInteger()
    private val peer = AtomicReference<WebSocket>()
    private val reply = AtomicReference(ByteArray(FRAME_BYTES) { if (it % 48 >= 24) 2 else 0 }.toByteString())
    private val ticker = Executors.newSingleThreadScheduledExecutor()
    private var backend: MockWebServer? = null
    private var activity: ActivityScenario<MainActivity>? = null

    private fun shell(command: String): String =
        ParcelFileDescriptor.AutoCloseInputStream(instrumentation.uiAutomation.executeShellCommand(command))
            .bufferedReader().use { it.readText() }

    private fun await(description: String, timeout: Long = 8_000, condition: () -> Boolean) {
        val deadline = SystemClock.elapsedRealtime() + timeout
        while (!condition()) {
            if (SystemClock.elapsedRealtime() >= deadline) fail("Timed out waiting for $description. ${AudioService.calls.value}")
            Thread.sleep(50)
        }
    }

    private fun start(button: ButtonMapping, autoMute: AutoMuteSettings = AutoMuteSettings()): ActivityScenario<MainActivity> {
        val automation = instrumentation.uiAutomation
        automation.grantRuntimePermission(context.packageName, Manifest.permission.RECORD_AUDIO)
        if (Build.VERSION.SDK_INT >= 33) {
            automation.grantRuntimePermission(context.packageName, Manifest.permission.POST_NOTIFICATIONS)
        }
        val server = MockWebServer()
        backend = server
        server.dispatcher = testAssistant()
        server.start(InetAddress.getByName("127.0.0.1"), 0)
        ticker.scheduleAtFixedRate({ peer.get()?.send(reply.get()) }, 0, 20, TimeUnit.MILLISECONDS)
        settings.inboxAlerts = false
        settings.save("http://127.0.0.1:${server.port}", "", true, button, autoMute = autoMute)
        val screen = ActivityScenario.launch(MainActivity::class.java)
        activity = screen
        screen.onActivity { it.findViewById<View>(R.id.connect).performClick() }
        checkLive()
        assertEquals(1, launches.get())
        return screen
    }

    private fun testAssistant(): Dispatcher {
        val running = """{"assistant":true,"id":"test","status":"running"}"""
        val streams = """{"type":"state","listening":["test"],"playing":["test"]}"""
        val socket = object : WebSocketListener() {
            override fun onMessage(webSocket: WebSocket, text: String) {
                if (text == "ping") {
                    pings.incrementAndGet()
                    return
                }
                peer.set(webSocket)
                webSocket.send("""{"type":"ready","voiceControl":"current"}""")
                if (launches.get() > 0) webSocket.send(if (listening) streams else """{"type":"state"}""")
            }

            override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
                if (bytes.size == FRAME_BYTES) mic.incrementAndGet()
            }
        }
        return object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                if (request.path?.startsWith("/api/inbox/pending/changes?") == true) {
                    val cursor = request.requestUrl!!.queryParameter("since")!!.toInt()
                    if (request.requestUrl!!.queryParameter("duration_seconds") == "30") Thread.sleep(250)
                    val revision = inboxReady.get()
                    val changed = cursor != revision
                    val items = if (changed) """[{"id":"q"}]""" else "[]"
                    return MockResponse().setBody("""{"changed":$changed,"next_cursor":$revision,"items":$items}""")
                }
                return when ("${request.method} ${request.path}") {
                    "GET /api/inbox/q?pending=1" ->
                        MockResponse().setBody("""{"id":"q","status":"pending","revision":1,"question":"Ready?"}""")
                    "GET /api/audio" -> {
                        connections.incrementAndGet()
                        if (offline) MockResponse().setSocketPolicy(SocketPolicy.NO_RESPONSE)
                        else MockResponse().setBody("""{"available":true,"busy":false}""")
                    }
                    "GET /api/audio/ws" -> MockResponse().withWebSocketUpgrade(socket)
                    "GET /api/sessions?scope=assistant" ->
                        MockResponse().setBody(if (launches.get() == 0) "[]" else "[$running]")
                    "POST /api/sessions" -> {
                        launches.incrementAndGet()
                        peer.get().send(streams)
                        MockResponse().setResponseCode(201).setBody(running)
                    }
                    "POST /api/assistant/voice/restart" -> {
                        val body = JSONObject(request.body.readUtf8())
                        if (body.getString("connection") != "current" || body.getString("session_id") != "test") {
                            return MockResponse().setResponseCode(409)
                        }
                        if (!body.getBoolean("force")) automatic.incrementAndGet()
                        restarts.incrementAndGet()
                        peer.get().send("""{"type":"state"}""")
                        Thread.sleep(250)
                        listening = true
                        peer.get().send(streams)
                        MockResponse().setBody("""{"prompt_delivery":"submitted"}""")
                    }
                    else -> MockResponse().setResponseCode(404)
                }
            }
        }
    }

    private fun notification() = notifications.activeNotifications
        .find { it.notification.channelId == AudioService.CHANNEL }?.notification

    private fun action(label: Int): Notification.Action {
        fun find() = notification()?.actions?.find { it.title == context.getString(label) }
        await(context.getString(label)) { find() != null }
        return find()!!
    }

    private fun checkMuted() {
        await("muted service") { AudioService.calls.value?.sharing?.muted == true }
        action(R.string.unmute)
        await("recorder release") { audio.activeRecordingConfigurations.isEmpty() }
        Thread.sleep(250) // allow frames already on the wire to arrive
        val before = mic.get()
        Thread.sleep(450)
        assertEquals(before, mic.get())
        assertTrue(audio.activePlaybackConfigurations.any {
            it.audioAttributes.usage == AudioAttributes.USAGE_VOICE_COMMUNICATION
        })
    }

    private fun checkLive() {
        val before = mic.get()
        // AudioManager can publish the new recording configuration after
        // the first packets have already arrived, especially on reconnect.
        await("active recorder and fresh microphone frames") {
            mic.get() >= before + 10 && audio.activeRecordingConfigurations.isNotEmpty()
        }
        action(R.string.mute)
    }

    private fun mediaButton(code: Int) {
        // Ask Android to select the target session, as with a headset.
        // The Android 12 shell's media_session dispatch lacks a package name.
        val down = KeyEvent(KeyEvent.ACTION_DOWN, code)
        audio.dispatchMediaKeyEvent(down)
        audio.dispatchMediaKeyEvent(KeyEvent.changeAction(down, KeyEvent.ACTION_UP))
    }

    private fun background(screen: ActivityScenario<MainActivity>, test: () -> Unit) {
        screen.moveToState(Lifecycle.State.CREATED)
        val lock = InstrumentationRegistry.getArguments().getString("screenOff") == "true"
        try {
            if (lock) {
                shell("input keyevent SLEEP")
                await("screen off and keyguard") {
                    !context.getSystemService(PowerManager::class.java).isInteractive &&
                        context.getSystemService(KeyguardManager::class.java).isKeyguardLocked
                }
            }
            test()
        } finally {
            if (lock) {
                shell("input keyevent WAKEUP")
                shell("wm dismiss-keyguard")
            }
        }
    }

    private fun checkDropped(expected: Reconnect = Reconnect.DISCONNECTED, timeout: Long = 14_000) {
        await("$expected and recorder release", timeout) {
            AudioService.calls.value?.sharing?.reconnect == expected && audio.activeRecordingConfigurations.isEmpty()
        }
        action(R.string.reconnect)
        assertTrue(audio.activePlaybackConfigurations.any {
            it.audioAttributes.usage == AudioAttributes.USAGE_VOICE_COMMUNICATION
        })
    }

    private fun drop() = peer.get().close(1000, "connection dropped")

    private fun awaitRetrying() = await("automatic retry", 14_000) {
        AudioService.calls.value?.sharing?.reconnect == Reconnect.RECONNECTING
    }

    // The socket stays up, so only the user can bring voice back.
    private fun loseVoice() {
        listening = false
        peer.get().send("""{"type":"state"}""")
        checkDropped()
    }

    @Test fun shortDropRecoversWhileLockedAndKeepsTheMuteState() {
        background(start(ButtonMapping.OFF)) {
            val call = AudioService.calls.value!!.id
            offline = true
            drop()
            awaitRetrying()
            await("a second attempt", 20_000) { connections.get() >= 3 }
            assertTrue(audio.activeRecordingConfigurations.isEmpty())
            offline = false
            await("recovery", 20_000) { AudioService.calls.value?.sharing?.reconnect == Reconnect.NONE }
            checkLive()
            assertEquals(false, AudioService.calls.value?.sharing?.muted)
            action(R.string.mute).actionIntent.send()
            checkMuted()
            val before = connections.get()
            drop()
            await("muted recovery") {
                connections.get() > before && AudioService.calls.value?.sharing?.reconnect == Reconnect.NONE
            }
            checkMuted()
            action(R.string.unmute).actionIntent.send()
            checkLive()
            assertEquals(call, AudioService.calls.value?.id)
            assertEquals(1, launches.get())
            assertEquals(0, restarts.get())
        }
    }

    @Test fun headsetReconnectsAfterALongOutageEndsTheRetriesWhileLocked() {
        background(start(ButtonMapping.PLAY_PAUSE)) {
            val oldMute = action(R.string.mute).actionIntent
            offline = true
            drop()
            awaitRetrying()
            mediaButton(KeyEvent.KEYCODE_HEADSETHOOK)
            checkDropped(Reconnect.FAILED, AutoReconnect.WINDOW_MS + 5_000)
            val before = mic.get()
            val attempts = connections.get()
            mediaButton(KeyEvent.KEYCODE_MEDIA_NEXT)
            Thread.sleep(300)
            assertEquals(attempts, connections.get())
            mediaButton(KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE)
            await("one reconnect attempt") {
                AudioService.calls.value?.sharing?.reconnect == Reconnect.RECONNECTING && connections.get() == attempts + 1
            }
            checkDropped(Reconnect.FAILED)
            assertEquals(Failure.TIMEOUT, AudioService.calls.value?.failure)
            offline = false
            Thread.sleep(AudioConnection.HEARTBEAT_MS + 250)
            assertEquals(attempts + 1, connections.get())
            assertEquals(before, mic.get())
            assertTrue(audio.activeRecordingConfigurations.isEmpty())
            mediaButton(KeyEvent.KEYCODE_HEADSETHOOK)
            checkLive()
            oldMute.send()
            checkLive()
            assertEquals(attempts + 2, connections.get())
            assertEquals(1, launches.get())
            assertEquals(0, restarts.get())
            mediaButton(KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE)
            checkMuted()
            mediaButton(KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE)
            checkLive()
        }
    }

    @Test fun headsetReopensMissingAssistantAndUnmutesAfterALossWhileMuted() {
        background(start(ButtonMapping.NEXT)) {
            mediaButton(KeyEvent.KEYCODE_MEDIA_NEXT)
            checkMuted()
            listening = false
            peer.get().send("""{"type":"state","listening":["another"]}""")
            checkDropped()
            mediaButton(KeyEvent.KEYCODE_MEDIA_NEXT)
            checkLive()
            assertEquals(1, restarts.get())
            assertEquals(0, automatic.get())
            assertEquals(1, launches.get())
            assertEquals(false, AudioService.calls.value?.sharing?.muted)
        }
    }

    @Test fun stalledStreamReconnectsButExplicitDisconnectEndsButtonControl() {
        background(start(ButtonMapping.PLAY_PAUSE)) {
            peer.set(null) // stop all incoming frames without closing the socket
            awaitRetrying()
            checkLive()
            offline = true
            drop()
            awaitRetrying()
            await("a retry in progress") { connections.get() == 3 }
            action(R.string.disconnect).actionIntent.send()
            await("service removed") { AudioService.calls.value?.sharing == null && notification() == null }
            assertFalse(shell("cmd media_session list-sessions").contains(context.packageName))
            mediaButton(KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE)
            offline = false
            Thread.sleep(10_000) // longer than the longest delay between retries
            assertEquals(3, connections.get())
            assertTrue(audio.activeRecordingConfigurations.isEmpty())
        }
    }

    @Test fun reconnectSurvivesRecreationAndCanBeCanceledFromTheNotification() {
        val screen = start(ButtonMapping.PLAY_PAUSE)
        loseVoice()
        screen.recreate()
        screen.onActivity {
            val retry = it.findViewById<View>(R.id.mic)
            assertEquals(context.getString(R.string.reconnect), retry.contentDescription)
            retry.performClick()
        }
        checkLive()
        offline = true
        drop()
        awaitRetrying()
        screen.recreate()
        await("ongoing reconnect notification") {
            notification()?.extras?.getString(Notification.EXTRA_TITLE) == context.getString(R.string.reconnecting)
        }
        action(R.string.disconnect).actionIntent.send()
        await("retry canceled") { notification() == null && AudioService.calls.value?.sharing == null }
        assertTrue(audio.activeRecordingConfigurations.isEmpty())
        assertFalse(shell("cmd media_session list-sessions").contains(context.packageName))
    }

    @Test fun automaticRestartInBackgroundAndManualRestartWhileMuted() {
        val screen = start(ButtonMapping.OFF)
        val original = AudioService.calls.value!!.id
        background(screen) {
            peer.get().send("""{"type":"state"}""")
            await("call resumed automatically", 18_000) {
                automatic.get() == 1 && AudioService.calls.value?.sharing?.voice == VoiceStatus.READY
            }
            checkLive()
        }
        screen.moveToState(Lifecycle.State.RESUMED)
        action(R.string.mute).actionIntent.send()
        checkMuted()
        screen.onActivity {
            val button = it.findViewById<View>(R.id.restartVoice)
            assertTrue(button.isShown && button.isEnabled)
            button.performClick()
        }
        await("manual restart") { restarts.get() == 2 && AudioService.calls.value?.sharing?.voice == VoiceStatus.READY }
        checkMuted()
        assertEquals(1, automatic.get())
        assertEquals(1, launches.get())
        assertEquals(original, AudioService.calls.value!!.id)
        action(R.string.unmute).actionIntent.send()
        checkLive()
    }

    @Test fun callSurvivesRecreationAndBackgroundAndAllMuteControls() {
        val screen = start(ButtonMapping.PLAY_PAUSE)
        screen.onActivity { it.findViewById<View>(R.id.mic).performClick() }
        checkMuted()
        screen.recreate()
        checkMuted()
        screen.onActivity { it.findViewById<View>(R.id.mic).performClick() }
        checkLive()
        background(screen) {
            action(R.string.mute).actionIntent.send()
            checkMuted()
            val before = pings.get()
            await("heartbeats while muted") { pings.get() >= before + 2 }
            action(R.string.unmute).actionIntent.send()
            checkLive()
            mediaButton(KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE)
            checkMuted()
            mediaButton(KeyEvent.KEYCODE_HEADSETHOOK)
            checkLive()
            action(R.string.disconnect).actionIntent.send()
            await("notification and service removal") {
                notification() == null && AudioService.calls.value?.sharing == null
            }
            assertEquals(1, launches.get())
            assertFalse(shell("cmd media_session list-sessions").contains(context.packageName))
        }
    }

    @Test fun keepScreenOnFollowsTheForegroundCallEvenWhenMuted() {
        context.getSharedPreferences("companion", Context.MODE_PRIVATE).edit().remove("keep_screen_on").apply()
        val screen = start(ButtonMapping.PLAY_PAUSE)
        val version = settings.serverVersion
        screen.onActivity {
            val toggle = it.findViewById<CompoundButton>(R.id.keepScreenOn)
            val mic = it.findViewById<View>(R.id.mic)
            assertTrue(toggle.isShown)
            assertFalse(toggle.isChecked)
            assertFalse(mic.keepScreenOn)
            toggle.performClick()
            assertTrue(Settings(it).keepScreenOn)
            assertTrue(mic.keepScreenOn)
            mic.performClick()
        }
        checkMuted()
        screen.recreate()
        screen.onActivity {
            assertTrue(it.findViewById<CompoundButton>(R.id.keepScreenOn).isChecked)
            assertTrue(it.findViewById<View>(R.id.mic).keepScreenOn)
            // Force overflow even on a tall emulator.
            it.findViewById<View>(R.id.detail).minimumHeight = it.resources.displayMetrics.heightPixels
        }
        screen.moveToState(Lifecycle.State.CREATED)
        screen.onActivity { assertFalse(it.findViewById<View>(R.id.mic).keepScreenOn) }
        screen.moveToState(Lifecycle.State.RESUMED)
        screen.onActivity {
            val details = it.findViewById<ScrollView>(R.id.callDetails)
            details.scrollTo(0, details.getChildAt(0).height)
            assertTrue(details.scrollY > 0)
            val mic = it.findViewById<View>(R.id.mic)
            val visible = Rect()
            assertTrue(mic.keepScreenOn)
            assertTrue(mic.getGlobalVisibleRect(visible))
            assertEquals(mic.width, visible.width())
            assertEquals(mic.height, visible.height())
            assertEquals(context.getString(R.string.unmute), mic.contentDescription)
            mic.performClick()
        }
        checkLive()
        screen.onActivity {
            it.findViewById<View>(R.id.keepScreenOn).performClick()
            assertFalse(it.findViewById<View>(R.id.mic).keepScreenOn)
            assertFalse(Settings(it).keepScreenOn)
            assertEquals(version, settings.serverVersion)
        }
    }

    @Test fun savedScreenPreferenceSurvivesAutoMuteButReleasesOnDropAndDisconnect() {
        settings.keepScreenOn = true
        val screen = start(ButtonMapping.PLAY_PAUSE, AutoMuteSettings(enabled = true, seconds = 2))
        reply.set(ByteArray(FRAME_BYTES).toByteString())
        checkMuted()
        screen.onActivity { assertTrue(it.findViewById<View>(R.id.mic).keepScreenOn) }
        val before = connections.get()
        offline = true
        drop()
        await("retry") { connections.get() > before }
        screen.onActivity { assertTrue(it.findViewById<View>(R.id.mic).keepScreenOn) }
        offline = false
        await("muted recovery", 20_000) { AudioService.calls.value?.sharing?.reconnect == Reconnect.NONE }
        checkMuted()
        loseVoice()
        screen.onActivity {
            val mic = it.findViewById<View>(R.id.mic)
            assertFalse(mic.keepScreenOn)
            mic.performClick()
        }
        checkLive()
        screen.onActivity {
            assertTrue(it.findViewById<View>(R.id.mic).keepScreenOn)
            it.findViewById<View>(R.id.connect).performClick()
        }
        await("disconnect") { AudioService.calls.value?.sharing == null }
        screen.onActivity {
            assertFalse(it.findViewById<View>(R.id.mic).keepScreenOn)
            assertTrue(it.findViewById<CompoundButton>(R.id.keepScreenOn).isChecked)
        }
    }

    @Test fun inboxArrivalAndCatchUpKeepTheSameCallAndMuteControls() {
        val main = start(ButtonMapping.PLAY_PAUSE)
        val session = AudioService.calls.value!!.id
        main.onActivity {
            settings.inboxAlerts = true
            InboxAlerts.sync(it)
        }
        await("Inbox watch ready") { InboxAlerts.pending.value == 0 }
        background(main) {
            inboxReady.set(1)
            await("alert during the background call") {
                notifications.activeNotifications.any { it.id == InboxAlerts.ALERT }
            }
            checkLive()
        }
        main.moveToState(Lifecycle.State.RESUMED)
        ActivityScenario.launch(CatchUpActivity::class.java).use { screen ->
            screen.onActivity { it.findViewById<View>(R.id.mic).performClick() }
            checkMuted()
            mediaButton(KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE)
            checkLive()
        }
        assertEquals(session, AudioService.calls.value!!.id)
        assertEquals(1, launches.get())
        main.close()
        action(R.string.disconnect).actionIntent.send()
        await("call stopped") { AudioService.calls.value?.sharing == null }
        await("no watch after the background call ends") { InboxAlerts.pending.value == null }
    }

    @Test fun disabledMappingDoesNotRegisterAMediaSession() {
        val screen = start(ButtonMapping.OFF)
        assertFalse(shell("cmd media_session list-sessions").contains(context.packageName))
        screen.onActivity { it.findViewById<View>(R.id.connect).performClick() }
        await("disconnect") { AudioService.calls.value?.sharing == null }
        screen.onActivity {
            it.findViewById<View>(R.id.settings).performClick()
            val mapping = it.findViewById<Spinner>(R.id.earphone)
            assertEquals(ButtonMapping.OFF.ordinal, mapping.selectedItemPosition)
            mapping.setSelection(ButtonMapping.PREVIOUS.ordinal)
            it.findViewById<View>(R.id.save).performClick()
            assertEquals(ButtonMapping.PREVIOUS, settings.button)
        }
    }

    @Test fun onlyTheSelectedHeadsetButtonTogglesTheMic() {
        start(ButtonMapping.NEXT)
        mediaButton(KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE)
        checkLive()
        mediaButton(KeyEvent.KEYCODE_MEDIA_NEXT)
        checkMuted()
        mediaButton(KeyEvent.KEYCODE_MEDIA_PREVIOUS)
        checkMuted()
        mediaButton(KeyEvent.KEYCODE_MEDIA_NEXT)
        checkLive()
    }

    @Test fun notificationFromAnEarlierCallCannotUnmuteOrDisconnectANewCall() {
        val screen = start(ButtonMapping.OFF)
        val first = AudioService.calls.value!!.id
        action(R.string.mute).actionIntent.send()
        checkMuted()
        val oldUnmute = action(R.string.unmute).actionIntent
        val oldDisconnect = action(R.string.disconnect).actionIntent
        oldDisconnect.send()
        await("first disconnect") { notification() == null && AudioService.calls.value?.sharing == null }

        screen.onActivity { it.findViewById<View>(R.id.connect).performClick() }
        checkLive()
        assertEquals(1, launches.get())
        val second = AudioService.calls.value!!.id
        assertNotEquals(first, second)
        action(R.string.mute).actionIntent.send()
        checkMuted()
        oldUnmute.send()
        oldDisconnect.send()
        checkMuted()
        assertEquals(second, AudioService.calls.value!!.id)
        action(R.string.unmute).actionIntent.send()
        checkLive()
    }

    @Test fun autoMuteSettingDefaultsValidatesAndRemembersTheTimeoutWhenDisabled() {
        settings.save("http://127.0.0.1:7333", "", true, ButtonMapping.NEXT, alerts = false)
        context.getSharedPreferences("companion", Context.MODE_PRIVATE).edit()
            .remove("auto_mute").remove("auto_mute_seconds").apply()
        val version = settings.serverVersion
        val screen = ActivityScenario.launch(MainActivity::class.java)
        activity = screen
        screen.onActivity {
            it.findViewById<View>(R.id.settings).performClick()
            val enabled = it.findViewById<CheckBox>(R.id.autoMute)
            val seconds = it.findViewById<EditText>(R.id.autoMuteSeconds)
            assertFalse(enabled.isChecked)
            assertFalse(seconds.isShown)
            enabled.performClick()
            assertTrue(seconds.isShown)
            assertEquals(20, seconds.text.toString().toInt())
            for (invalid in listOf("", "0", "3601")) {
                seconds.setText(invalid)
                it.findViewById<View>(R.id.save).performClick()
                assertNotNull(seconds.error)
                assertEquals(AutoMuteSettings(), settings.autoMute)
            }
            seconds.setText("37")
            it.findViewById<View>(R.id.save).performClick()
            assertEquals(AutoMuteSettings(true, 37), Settings(it).autoMute)
        }
        screen.recreate()
        screen.onActivity {
            it.findViewById<View>(R.id.settings).performClick()
            val enabled = it.findViewById<CheckBox>(R.id.autoMute)
            assertTrue(enabled.isChecked)
            assertEquals(37, it.findViewById<EditText>(R.id.autoMuteSeconds).text.toString().toInt())
            enabled.performClick()
            it.findViewById<View>(R.id.save).performClick()
            assertEquals(AutoMuteSettings(false, 37), Settings(it).autoMute)
            assertEquals(version, settings.serverVersion)
            assertEquals(ButtonMapping.NEXT, settings.button)
        }
    }

    @Test fun autoMuteReleasesRecorderInBackgroundAndHeadsetResumesTheCall() {
        val screen = start(ButtonMapping.PLAY_PAUSE, AutoMuteSettings(enabled = true))
        val original = AudioService.calls.value!!.id
        screen.moveToState(Lifecycle.State.CREATED)
        val lock = InstrumentationRegistry.getArguments().getString("screenOff") == "true"
        try {
            if (lock) {
                shell("input keyevent SLEEP")
                await("screen off and keyguard") {
                    !context.getSystemService(PowerManager::class.java).isInteractive &&
                        context.getSystemService(KeyguardManager::class.java).isKeyguardLocked
                }
            }
            val start = SystemClock.elapsedRealtime()
            reply.set(ByteArray(FRAME_BYTES).toByteString()) // Both routes stay open.
            await("auto-mute after silence", 23_000) { AudioService.calls.value?.sharing?.muted == true }
            assertTrue(SystemClock.elapsedRealtime() - start >= 19_500)
            checkMuted()
            mediaButton(KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE)
            checkLive()
            assertEquals(original, AudioService.calls.value!!.id)
            assertEquals(0, restarts.get())
            action(R.string.disconnect).actionIntent.send()
            await("disconnect") { AudioService.calls.value?.sharing == null }
        } finally {
            if (lock) {
                shell("input keyevent WAKEUP")
                shell("wm dismiss-keyguard")
            }
        }
    }

    @Test fun shortTimeoutWaitsForPlaybackAndHasNoEffectWhenDisabled() {
        val screen = start(ButtonMapping.OFF, AutoMuteSettings(enabled = true, seconds = 2))
        Thread.sleep(2_500)
        checkLive() // The server is still sending audible frames.
        reply.set(ByteArray(FRAME_BYTES).toByteString())
        checkMuted()
        action(R.string.disconnect).actionIntent.send()
        await("disconnect") { AudioService.calls.value?.sharing == null }
        settings.save(settings.address, "", false, settings.button, autoMute = AutoMuteSettings(false, 2))
        screen.onActivity { it.findViewById<View>(R.id.connect).performClick() }
        checkLive()
        Thread.sleep(2_500)
        checkLive()
    }

    @Test fun savedTokenIsEncryptedAndNeverFollowsAnAddressChange() {
        val secret = "sample-token"
        val first = "https://first.example"
        settings.save(first, secret, false, ButtonMapping.OFF)
        val prefs = context.getSharedPreferences("companion", Context.MODE_PRIVATE)
        assertFalse(prefs.all.values.any { it.toString().contains(secret) })
        settings.save(first, "", false, ButtonMapping.NEXT)
        assertEquals("Bearer $secret", settings.server()!!.request("/api/audio").build().header("Authorization"))
        settings.save("https://second.example", "", false, ButtonMapping.NEXT)
        assertFalse(settings.hasToken)
        assertNull(settings.server()!!.request("/api/audio").build().header("Authorization"))
        settings.save(first, secret, false, ButtonMapping.OFF)
        settings.save(first, "", true, ButtonMapping.OFF)
        assertFalse(settings.hasToken)
    }

    @After fun close() {
        settings.inboxAlerts = false
        settings.keepScreenOn = false
        context.stopService(android.content.Intent(context, AudioService::class.java))
        activity?.close()
        ticker.shutdownNow()
        backend?.shutdown()
    }
}
