package net.jordeu.kamacu.companion

import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.SocketPolicy
import okhttp3.tls.HandshakeCertificates
import okhttp3.tls.HeldCertificate
import okio.ByteString
import okio.ByteString.Companion.toByteString
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.*
import org.junit.Test
import java.net.InetAddress
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLException
import javax.net.ssl.SSLPeerUnverifiedException

class AudioConnectionTest {
    private val backend = MockWebServer()
    private val origin get() = backend.url("/").toString().removeSuffix("/")
    private val changes = LinkedBlockingQueue<Sharing>()
    private val errors = LinkedBlockingQueue<Failure>()
    private val messages = LinkedBlockingQueue<Any>()
    @Volatile private var now = 0L
    private var client = Server.client
    private var token = ""
    private var reconnecting = false
    private var resume: Resume? = null
    private val link by lazy {
        AudioConnection(Server.parse(origin, token)!!, { now }, changes::add, errors::add, client,
            reconnecting = reconnecting, resume = resume)
    }
    private val running = """{"assistant":true,"id":"voice","status":"running"}"""

    @After fun close() {
        link.stop()
        backend.shutdown()
    }

    private fun <T> LinkedBlockingQueue<T>.next(): T =
        poll(3, TimeUnit.SECONDS) ?: error("No event. Failures: $errors, snapshots: $changes")

    private fun request(method: String, path: String) = backend.takeRequest(3, TimeUnit.SECONDS)!!.also {
        assertEquals(method, it.method)
        assertEquals(path, it.path)
        assertEquals(origin, it.getHeader("Origin"))
        assertEquals(if (token.isEmpty()) null else "Bearer $token", it.getHeader("Authorization"))
    }

    private fun json(body: String, code: Int = 200) = backend.enqueue(MockResponse().setResponseCode(code).setBody(body))

    private fun assertHears(cue: Cue) {
        val expected = Chime(cue)
        while (!expected.finished) {
            assertArrayEquals(ByteArray(FRAME_BYTES).also(expected::mixInto), link.frames.nextPlayback())
        }
        assertNull(link.frames.nextPlayback())
    }

    private fun connect(): WebSocket {
        json("""{"available":true,"busy":false}""")
        val incoming = LinkedBlockingQueue<WebSocket>()
        backend.enqueue(MockResponse().withWebSocketUpgrade(object : WebSocketListener() {
            override fun onMessage(webSocket: WebSocket, text: String) {
                if (text.startsWith("{")) incoming.add(webSocket)
                messages.add(text)
            }
            override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
                messages.add(bytes)
            }
        }))
        link.start()
        request("GET", "/api/audio")
        request("GET", "/api/audio/ws")
        val ws = incoming.next()
        val hello = JSONObject(messages.next() as String)
        assertEquals("start", hello.getString("type"))
        assertFalse(hello.getBoolean("includeExisting"))
        return ws
    }

    private fun ready(ws: WebSocket) {
        ws.send("""{"type":"ready"}""")
        assertTrue(changes.next().assistantPending)
        assertEquals(2, backend.requestCount)
        link.phoneReady()
        request("GET", "/api/sessions?scope=assistant")
    }

    @Test fun cancelBeforePhonePlaybackIsReadyCannotLaunchAnAssistant() {
        val ws = connect()
        link.phoneReady()
        ws.send("""{"type":"ready"}""")
        assertEquals(Sharing(ready = true, assistantPending = true), changes.next())
        now = 6_000
        link.tick()
        assertEquals("ping", messages.next())
        link.stop()
        link.phoneReady()
        assertNull(link.frames.capture)
        assertEquals(2, backend.requestCount)
    }

    private fun useHttps(trusted: Boolean) {
        val cert = HeldCertificate.Builder().addSubjectAlternativeName("localhost")
            .addSubjectAlternativeName("127.0.0.1").build()
        val server = HandshakeCertificates.Builder().heldCertificate(cert).build()
        backend.useHttps(server.sslSocketFactory(), false)
        if (trusted) {
            val known = HandshakeCertificates.Builder().addTrustedCertificate(cert.certificate).build()
            client = client.newBuilder().sslSocketFactory(known.sslSocketFactory(), known.trustManager).build()
        }
        token = "test-proxy-token"
    }

    @Test fun httpsIncludesAuthorizationAndOriginOnEveryRequestAndUpgrade() {
        useHttps(trusted = true)
        val ws = connect()
        json("[]")
        json(running, 201)
        ready(ws)
        request("POST", "/api/sessions")
        assertEquals(Sharing(ready = true), changes.next())
    }

    @Test fun untrustedCertificatesStopBeforeSendingRequests() {
        useHttps(trusted = false)
        // MockWebServer binds the first localhost address. On dual-stack hosts,
        // a refused connection to the other address can mask the TLS failure.
        client = client.newBuilder().dns { listOf(InetAddress.getByName(it)) }.build()
        link.start()
        assertEquals(Failure.CERTIFICATE, errors.next())
        assertEquals(0, backend.requestCount)
        assertNull(link.frames.capture)
    }

    private fun voiceReady(ws: WebSocket) {
        ws.send("""{"type":"ready","voiceControl":"current"}""")
        assertTrue(changes.next().assistantPending)
        json("[$running]")
        link.phoneReady()
        request("GET", "/api/sessions?scope=assistant")
        assertEquals(VoiceStatus.READY, changes.next().voice)
    }

    @Test fun reconnectWaitsForAssistantIdentityEvenIfAStreamOpensFirst() {
        reconnecting = true
        val ws = connect()
        link.onMessage(ws, """{"type":"ready","voiceControl":"current"}""")
        assertEquals(Reconnect.RECONNECTING, changes.next().reconnect)
        link.onMessage(ws, """{"type":"state","listening":["voice"]}""")
        assertEquals(ButtonAction.IGNORE, changes.next().buttonAction)
        link.toggleMute()
        assertNull(link.frames.capture)
        json("[$running]")
        link.phoneReady()
        request("GET", "/api/sessions?scope=assistant")
        assertEquals(Reconnect.RECONNECTING, changes.next().reconnect)
        link.micReady(link.frames.capture!!)
        val live = changes.next()
        assertEquals(Reconnect.NONE, live.reconnect)
        assertFalse(live.muted)
        assertEquals(ButtonAction.TOGGLE_MUTE, live.buttonAction)
        assertNotNull(link.frames.capture)
        assertEquals(3, backend.requestCount)
        assertTrue(errors.isEmpty())
    }

    @Test fun reconnectRestartsOnlyAfterTheFirstRouteAndRequiresTheAssistantToListen() {
        reconnecting = true
        val ws = connect()
        voiceReady(ws)
        assertEquals(3, backend.requestCount)
        json("""{"prompt_delivery":"submitted"}""")
        val other = """{"type":"state","listening":["other"]}"""
        link.onMessage(ws, other)
        assertEquals(Reconnect.RECONNECTING, changes.next().reconnect)
        assertEquals(VoiceStatus.RESTARTING, changes.next().voice)
        val body = JSONObject(request("POST", "/api/assistant/voice/restart").body.readUtf8())
        assertTrue(body.getBoolean("force"))
        assertEquals("current", body.getString("connection"))
        assertEquals("voice", body.getString("session_id"))
        link.onMessage(ws, other)
        link.tick()
        assertTrue(changes.isEmpty())
        assertNull(link.frames.capture)
        link.onMessage(ws, """{"type":"state","listening":["voice"]}""")
        assertEquals(Reconnect.RECONNECTING, changes.next().reconnect)
        link.micReady(link.frames.capture!!)
        val live = changes.next()
        assertEquals(Reconnect.NONE, live.reconnect)
        assertFalse(live.muted)
        assertNotNull(link.frames.capture)
        assertEquals(4, backend.requestCount)
    }

    private fun retry(muted: Boolean, voiceRequested: Boolean = false) {
        reconnecting = true
        resume = Resume(muted, voiceRequested)
    }

    @Test fun automaticRetryStaysMutedWithoutEverOpeningTheMic() {
        retry(muted = true)
        val ws = connect()
        voiceReady(ws)
        assertFalse(link.live)
        link.onMessage(ws, """{"type":"state","listening":["voice"]}""")
        val live = changes.next()
        assertEquals(Reconnect.NONE, live.reconnect)
        assertTrue(live.muted)
        assertTrue(link.live)
        assertNull(link.frames.capture)
        link.toggleMute()
        assertFalse(changes.next().muted)
        assertNotNull(link.frames.capture)
        assertEquals(3, backend.requestCount)
    }

    @Test fun automaticRetryNeverLaunchesAStoppedAssistant() {
        retry(muted = false)
        val ws = connect()
        ws.send("""{"type":"ready","voiceControl":"current"}""")
        changes.next()
        json("[]")
        link.phoneReady()
        request("GET", "/api/sessions?scope=assistant")
        assertEquals(Failure.EXITED, errors.next())
        assertEquals(3, backend.requestCount)
        assertNull(link.frames.capture)
    }

    @Test fun nextRetryRemembersMuteAndAnUnconfirmedVoiceRestart() {
        retry(muted = true)
        val ws = connect()
        voiceReady(ws)
        assertEquals(Resume(muted = true, voiceRequested = false), link.next)
        json("""{"prompt_delivery":"submitted"}""")
        link.onMessage(ws, """{"type":"state"}""")
        request("POST", "/api/assistant/voice/restart")
        link.stop()
        assertEquals(Resume(muted = true, voiceRequested = true), link.next)
    }

    @Test fun automaticRetryDoesNotRepeatAVoiceRestartUntilTheAssistantListens() {
        retry(muted = false, voiceRequested = true)
        val ws = connect()
        voiceReady(ws)
        link.onMessage(ws, """{"type":"state"}""")
        assertEquals(3, backend.requestCount)
        assertTrue(link.next.voiceRequested)
        link.onMessage(ws, """{"type":"state","listening":["voice"]}""")
        link.micReady(link.frames.capture!!)
        assertEquals(Resume(muted = false, voiceRequested = false), link.next)
        assertEquals(3, backend.requestCount)
    }

    @Test fun tlsReadErrorOnALiveSocketIsANetworkDrop() {
        val ws = connect()
        link.onFailure(ws, SSLException("Read error: Software caused connection abort"), null)
        assertEquals(Failure.NETWORK, errors.next())
    }

    @Test fun rejectedCertificateStaysFinalWhileRetrying() {
        retry(muted = false)
        val ws = connect()
        link.onFailure(ws, SSLPeerUnverifiedException("wrong host"), null)
        assertEquals(Failure.CERTIFICATE, errors.next())
    }

    @Test fun staleRecorderCannotConfirmAReconnectAfterAPause() {
        reconnecting = true
        val ws = connect()
        voiceReady(ws)
        val route = """{"type":"state","listening":["voice"]}"""
        link.onMessage(ws, route)
        val first = link.frames.capture!!
        assertEquals(Reconnect.RECONNECTING, changes.next().reconnect)
        link.onMessage(ws, """{"type":"state","listening":["voice"],"warning":"unknown"}""")
        assertTrue(changes.next().routes.paused)
        assertNull(link.frames.capture)
        link.onMessage(ws, route)
        assertEquals(Reconnect.RECONNECTING, changes.next().reconnect)
        link.micReady(first)
        assertTrue(changes.isEmpty())
        link.micReady(link.frames.capture!!)
        assertEquals(Reconnect.NONE, changes.next().reconnect)
    }

    @Test fun refusedReconnectFailsWithoutReplayingOrOpeningTheMic() {
        reconnecting = true
        val ws = connect()
        voiceReady(ws)
        json("""{"prompt_delivery":"not_ready"}""")
        link.onMessage(ws, """{"type":"state"}""")
        assertEquals(Failure.VOICE, errors.next())
        link.onMessage(ws, """{"type":"state","listening":["voice"]}""")
        link.tick()
        assertNull(link.frames.capture)
        assertEquals(4, backend.requestCount)
    }

    @Test fun reconnectDoesNotReplayStartupAndTimesOutWithoutAListenerEvenWithHeartbeats() {
        reconnecting = true
        val ws = connect()
        link.onMessage(ws, """{"type":"ready","voiceControl":"current"}""")
        changes.next()
        link.onMessage(ws, """{"type":"state"}""")
        json("[]")
        json(running, 201)
        link.phoneReady()
        request("GET", "/api/sessions?scope=assistant")
        request("POST", "/api/sessions")
        assertEquals(Reconnect.RECONNECTING, changes.next().reconnect)
        now = 20_000
        link.onMessage(ws, """{"type":"heartbeat"}""")
        json("[$running]")
        link.tick()
        assertEquals(Failure.VOICE, errors.next())
        assertNull(link.frames.capture)
        assertTrue(backend.takeRequest(100, TimeUnit.MILLISECONDS)?.method != "POST")
    }

    @Test fun lostListenerWithStuckPlaybackCannotBeMaskedByOtherAgentsOrHeartbeats() {
        val ws = connect()
        voiceReady(ws)
        link.onMessage(ws, """{"type":"state","listening":["voice"],"playing":["voice"]}""")
        changes.next()
        link.onMessage(ws, """{"type":"state","listening":["other"],"playing":["voice"]}""")
        assertTrue(changes.isEmpty())
        now = 10_000
        link.onMessage(ws, """{"type":"heartbeat"}""")
        json("[$running]")
        link.tick()
        val dropped = changes.next()
        assertEquals(Reconnect.DISCONNECTED, dropped.reconnect)
        assertEquals(ButtonAction.RECONNECT, dropped.buttonAction)
        assertNull(link.frames.capture)
        request("GET", "/api/sessions?scope=assistant")
        assertEquals(4, backend.requestCount)
    }

    @Test fun heartbeatsCannotMaskAStalledRecorderButMuteStopsTheWatchdog() {
        val ws = connect()
        voiceReady(ws)
        link.onMessage(ws, """{"type":"state","listening":["voice"]}""")
        changes.next()
        link.micReady(link.frames.capture!!)
        link.mute(true)
        now = 15_000
        link.onMessage(ws, """{"type":"heartbeat"}""")
        json("[$running]")
        link.tick()
        request("GET", "/api/sessions?scope=assistant")
        assertTrue(errors.isEmpty())
        link.mute(false)
        link.micReady(link.frames.capture!!)
        now += 10_000
        link.onMessage(ws, """{"type":"heartbeat"}""")
        link.tick()
        assertEquals(Failure.TIMEOUT, errors.next())
        assertNull(link.frames.capture)
    }

    @Test fun automaticRestartTargetsTheAssistantEvenWhenOtherAgentsKeepListening() {
        val ws = connect()
        voiceReady(ws)
        link.onMessage(ws, """{"type":"state","listening":["voice"],"playing":["voice"]}""")
        assertEquals(Routes(1, 1), changes.next().routes)
        link.onMessage(ws, """{"type":"state","listening":["other"],"playing":["other"]}""")
        val dropped = changes.next()
        assertEquals(Reconnect.DISCONNECTED, dropped.reconnect)
        assertEquals(ButtonAction.RECONNECT, dropped.buttonAction)
        assertNull(link.frames.capture)
        now = 6_000
        json("[$running]")
        link.tick()
        request("GET", "/api/sessions?scope=assistant")
        assertTrue(changes.isEmpty())
        now = 10_000
        link.onMessage(ws, """{"type":"heartbeat"}""")
        json("""{"prompt_delivery":"submitted"}""")
        link.tick()
        val body = JSONObject(request("POST", "/api/assistant/voice/restart").body.readUtf8())
        assertEquals(3, body.length())
        assertEquals("current", body.getString("connection"))
        assertEquals("voice", body.getString("session_id"))
        assertFalse(body.getBoolean("force"))
        assertEquals(VoiceStatus.RESTARTING, changes.next().voice)
        link.onMessage(ws, """{"type":"state","listening":["voice"],"playing":["voice"]}""")
        assertEquals(VoiceStatus.READY, changes.next().voice)
        assertNotNull(link.frames.capture)
        assertTrue(errors.isEmpty())
    }

    @Test fun manualRestartPreservesMuteAndPlaybackAndAnErrorDoesNotDisconnectOrReplay() {
        useHttps(trusted = true)
        val ws = connect()
        voiceReady(ws)
        link.mute(true)
        changes.next()
        assertHears(Cue.MUTED)
        link.onMessage(ws, """{"type":"state","listening":["voice"],"playing":["voice"]}""")
        changes.next()
        backend.enqueue(MockResponse().setResponseCode(503).addHeader("Retry-After", "0")
            .setHeadersDelay(250, TimeUnit.MILLISECONDS))
        link.restartVoice()
        link.restartVoice()
        assertTrue(JSONObject(request("POST", "/api/assistant/voice/restart").body.readUtf8()).getBoolean("force"))
        assertEquals(VoiceStatus.RESTARTING, changes.next().voice)
        val result = changes.next()
        assertTrue(result.muted)
        assertEquals(VoiceStatus.CHECK_TERMINAL, result.voice)
        val frame = ByteArray(FRAME_BYTES) { 4 }
        link.onMessage(ws, frame.toByteString())
        assertArrayEquals(frame, link.frames.nextPlayback())
        assertNull(link.frames.capture)
        assertEquals(4, backend.requestCount)
        assertTrue(errors.isEmpty())
    }

    @Test fun oldServerRetainsAudioWithoutVoiceControls() {
        val ws = connect()
        json("[$running]")
        ready(ws)
        assertEquals(VoiceStatus.UNAVAILABLE, changes.next().voice)
        link.restartVoice()
        assertEquals(3, backend.requestCount)
        assertTrue(changes.isEmpty())
    }

    @Test fun pausedOrDisconnectedCallsCannotRestartVoice() {
        val ws = connect()
        link.restartVoice()
        voiceReady(ws)
        link.onMessage(ws, """{"type":"state","warning":"unknown"}""")
        assertTrue(changes.next().routes.paused)
        link.restartVoice()
        link.stop()
        link.restartVoice()
        assertEquals(3, backend.requestCount)
        assertTrue(changes.isEmpty())
    }

    @Test fun invalidListenerIdCannotEnableRecording() {
        val ws = connect()
        ws.send("""{"type":"ready"}""")
        changes.next()
        ws.send("""{"type":"state","listening":[null]}""")
        assertEquals(Failure.INVALID, errors.next())
        assertNull(link.frames.capture)
        assertTrue(changes.isEmpty())
    }

    @Test fun earlyMuteSurvivesFirstRouteAndSharingWarnings() {
        val ws = connect()
        link.mute(true)
        assertTrue(changes.next().muted)
        ws.send("""{"type":"ready"}""")
        assertEquals(Sharing(ready = true, muted = true, assistantPending = true), changes.next())
        ws.send("""{"type":"state","listening":["test"],"playing":["test"]}""")
        assertEquals(Routes(1, 1), changes.next().routes)
        assertNull(link.frames.capture)
        ws.send("""{"type":"state","listening":["test"],"warning":"unknown"}""")
        assertTrue(changes.next().routes.paused)
        link.mute(false)
        assertFalse(changes.next().muted)
        assertNull(link.frames.capture)
        ws.send("""{"type":"state","listening":["test"]}""")
        assertEquals(Routes(1, 0), changes.next().routes)
        assertNotNull(link.frames.capture)
    }

    private val quiet = ShortArray(FRAME_BYTES / 2)
    private val cues = LinkedBlockingQueue<Unit>()
    private fun record(capture: AudioFrames.Capture = link.frames.capture!!) {
        if (capture.silence == null) capture.silence = AutoMuteSettings(enabled = true).timer { cues.add(Unit) }
        capture.observe(quiet)
    }
    private val streams = """{"type":"state","listening":["voice"],"playing":["voice"]}"""

    private fun openMic(): WebSocket {
        val ws = connect()
        voiceReady(ws)
        link.onMessage(ws, streams)
        assertEquals(Routes(1, 1), changes.next().routes)
        record()
        return ws
    }

    @Test fun silentPlaybackAllowsAutoMuteButRepliesResetItAndContinueWhileMuted() {
        val ws = openMic()
        val first = link.frames.capture!!
        val reply = ByteArray(FRAME_BYTES) { 4 }
        now = 19_500
        link.onMessage(ws, reply.toByteString())
        assertArrayEquals(reply, link.frames.nextPlayback())
        now = 39_499
        record(first)
        assertEquals(3, backend.requestCount)
        assertTrue(changes.isEmpty())
        now++
        link.onMessage(ws, ByteArray(FRAME_BYTES).toByteString())
        json("[$running]")
        record(first)
        request("GET", "/api/sessions?scope=assistant")
        assertTrue(changes.next().muted)
        assertNull(link.frames.capture)
        assertEquals(Unit, cues.next())
        assertArrayEquals(ByteArray(FRAME_BYTES), link.frames.nextPlayback())
        assertTrue(cues.isEmpty())
        link.onMessage(ws, reply.toByteString())
        assertArrayEquals(reply, link.frames.nextPlayback())
        link.toggleMute()
        assertFalse(changes.next().muted)
        assertHears(Cue.UNMUTED)
        now += 60_000
        record(first)
        record()
        assertNotSame(first, link.frames.capture)
        assertTrue(changes.isEmpty())
        assertEquals(4, backend.requestCount)
    }

    @Test fun workingAssistantDefersAutoMuteUntilIdleWithoutPollingOnEveryFrame() {
        val ws = openMic()
        now = 20_000
        json("[${JSONObject(running).put("agentStatus", "working")}]")
        record()
        request("GET", "/api/sessions?scope=assistant")
        awaitAssistantCheck()
        assertTrue(changes.isEmpty())
        repeat(100) {
            now += 20
            record()
        }
        assertEquals(4, backend.requestCount)
        now = 26_000
        link.onMessage(ws, """{"type":"heartbeat"}""")
        json("[${JSONObject(running).put("agentStatus", "idle")}]")
        link.tick()
        request("GET", "/api/sessions?scope=assistant")
        assertTrue(changes.next().muted)
    }

    private fun awaitAssistantCheck() {
        val deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(3)
        while (client.dispatcher.runningCalls().any { it.request().url.encodedPath == "/api/sessions" }) {
            if (System.nanoTime() > deadline) fail("Assistant check did not finish")
            Thread.sleep(5)
        }
        assertTrue(errors.isEmpty())
    }

    @Test fun replyOrNewCaptureWhileCheckingTheDeadlineCancelsAutoMute() {
        val ws = openMic()
        now = 20_000
        record()
        request("GET", "/api/sessions?scope=assistant")
        link.onMessage(ws, ByteArray(FRAME_BYTES) { 3 }.toByteString())
        json("[$running]")
        awaitAssistantCheck()
        assertTrue(changes.isEmpty())
        assertNotNull(link.frames.nextPlayback())
        now += 20_000
        record()
        request("GET", "/api/sessions?scope=assistant")
        link.mute(true)
        assertTrue(changes.next().muted)
        link.mute(false)
        assertFalse(changes.next().muted)
        record()
        json("[$running]")
        awaitAssistantCheck()
        assertTrue(changes.isEmpty())
        assertTrue(cues.isEmpty())
    }

    @Test fun lostVoiceRecoversBeforeANewCountdownAndAutoMuteDefersFurtherRestarts() {
        val ws = openMic()
        now = 19_000
        link.onMessage(ws, """{"type":"state"}""")
        assertEquals(Routes(), changes.next().routes)
        now = 25_000
        json("[$running]")
        link.tick()
        request("GET", "/api/sessions?scope=assistant")
        awaitAssistantCheck()
        assertTrue(changes.isEmpty())
        now = 29_000
        link.onMessage(ws, """{"type":"heartbeat"}""")
        json("""{"prompt_delivery":"submitted"}""")
        link.tick()
        assertFalse(JSONObject(request("POST", "/api/assistant/voice/restart").body.readUtf8()).getBoolean("force"))
        assertEquals(VoiceStatus.RESTARTING, changes.next().voice)
        link.onMessage(ws, streams)
        assertEquals(VoiceStatus.READY, changes.next().voice)
        record()
        now += 19_999
        record()
        assertTrue(changes.isEmpty())
        now++
        json("[$running]")
        record()
        request("GET", "/api/sessions?scope=assistant")
        assertTrue(changes.next().muted)
        link.onMessage(ws, """{"type":"state"}""")
        assertTrue(changes.next().muted)
        now += 70_000 // Also past recovery's one-minute cooldown.
        link.onMessage(ws, """{"type":"heartbeat"}""")
        json("[$running]")
        link.tick()
        request("GET", "/api/sessions?scope=assistant")
        awaitAssistantCheck()
        assertTrue(changes.isEmpty())
        assertEquals(7, backend.requestCount)
    }

    @Test fun oversizedHttpResponseCannotStartSharing() {
        json("""{"available":true,"busy":false}""" + " ".repeat(300_000))
        link.start()
        assertEquals(Failure.INVALID, errors.next())
        assertEquals(1, backend.requestCount)
    }

    @Test fun startupWaitsForReadyAndDoesNotRelaunchOnExit() {
        val ws = connect()
        assertEquals(2, backend.requestCount)
        json("[]")
        json(running, 201)
        ready(ws)
        val start = JSONObject(request("POST", "/api/sessions").body.readUtf8())
        assertEquals("agent", start.getString("kind"))
        assertEquals("assistant", start.getString("scope"))
        assertTrue(start.getBoolean("headless"))
        assertEquals(Sharing(ready = true), changes.next())
        json("[]")
        now = 6_000
        link.tick()
        request("GET", "/api/sessions?scope=assistant")
        assertEquals(Failure.EXITED, errors.next())
        assertEquals(5, backend.requestCount)
        assertNull(link.frames.capture)
    }

    @Test fun attachesToRunningAssistantAndStillPingsAndPlaysWhileMuted() {
        val ws = connect()
        json("[$running]")
        ready(ws)
        assertEquals(Sharing(ready = true), changes.next())
        assertNull(link.frames.capture)
        ws.send("""{"type":"state","listening":["voice"],"playing":["voice"]}""")
        assertEquals(Routes(1, 1), changes.next().routes)
        val capture = link.frames.capture!!
        val data = ByteArray(1920) { 17 }
        capture.submit(data)
        assertEquals(data.toByteString(), messages.next())
        link.mute(true)
        assertTrue(changes.next().muted)
        assertHears(Cue.MUTED)
        link.mute(true) // already muted
        assertNull(link.frames.nextPlayback())
        capture.submit(data)
        ws.send(data.toByteString())
        ws.send("""{"type":"state","playing":["voice"]}""")
        assertEquals(0, changes.next().routes.listening)
        assertArrayEquals(data, link.frames.nextPlayback())
        now = 2_000
        link.tick()
        assertEquals("ping", messages.next())
        assertEquals(3, backend.requestCount)
        link.toggleMute()
        assertFalse(changes.next().muted)
        assertHears(Cue.UNMUTED)
        assertNull(link.frames.capture)
        ws.send("""{"type":"state","listening":["voice"]}""")
        assertEquals(1, changes.next().routes.listening)
        assertNotSame(capture, link.frames.capture)
        now += 10_000
        link.tick()
        assertEquals(Failure.TIMEOUT, errors.next())
        assertNull(link.frames.capture)
    }

    @Test fun ambiguousStartResponseIsNeverAutomaticallyReplayed() {
        val ws = connect()
        json("[]")
        backend.enqueue(MockResponse().setResponseCode(503).addHeader("Retry-After", "0"))
        json(running, 201)
        ready(ws)
        request("POST", "/api/sessions")
        assertEquals(Failure.UNAVAILABLE, errors.next())
        assertEquals(4, backend.requestCount)
    }

    @Test fun handlesSimultaneousStartWithoutRetryingThePrompt() {
        val ws = connect()
        json("[]")
        json("""{"error":"already running"}""", 409)
        json("[$running]")
        ready(ws)
        request("POST", "/api/sessions")
        request("GET", "/api/sessions?scope=assistant")
        assertEquals(Sharing(ready = true), changes.next())
    }

    @Test fun reportsUncertainPromptWithoutResubmitting() {
        val ws = connect()
        json("[]")
        json(JSONObject(running).put("prompt_delivery", "uncertain").toString(), 201)
        ready(ws)
        request("POST", "/api/sessions")
        assertTrue(changes.next().checkTerminal)
        assertEquals(4, backend.requestCount)
    }

    @Test fun busyPreflightDoesNotOpenAnyAudioDeviceOrStartAnAgent() {
        json("""{"available":true,"busy":true}""")
        link.start()
        assertEquals(Failure.BUSY, errors.next())
        assertEquals(1, backend.requestCount)
    }

    @Test fun reconnectUsesAFreshNetworkConnectionAndWaitsForTheOldAudioOwner() {
        reconnecting = true
        json("{}")
        client.newCall(Server.parse(origin)!!.request("/api/audio").build()).execute().use { it.body!!.string() }
        request("GET", "/api/audio")
        json("""{"available":true,"busy":true}""")
        json("""{"available":true,"busy":false}""")
        backend.enqueue(MockResponse().setResponseCode(503))
        link.start()
        assertEquals(0, request("GET", "/api/audio").sequenceNumber)
        // The socket on the previous network may still own audio until its
        // heartbeat expires. Only poll the read-only availability endpoint.
        now = 2_000
        val deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(3)
        while (backend.requestCount < 3 && System.nanoTime() < deadline) {
            link.tick()
            Thread.sleep(10)
        }
        request("GET", "/api/audio")
        request("GET", "/api/audio/ws")
        assertEquals(Failure.UNAVAILABLE, errors.next())
        assertNull(link.frames.capture)
        assertEquals(4, backend.requestCount)
    }

    @Test fun redirectsAreNeverFollowed() {
        backend.enqueue(MockResponse().setResponseCode(302).setHeader("Location", "$origin/login"))
        link.start()
        assertEquals(Failure.ACCESS, errors.next())
        assertEquals(1, backend.requestCount)
    }

    @Test fun protocolErrorsCannotStartAssistant() {
        val ws = connect()
        ws.send("""{"type":"state","listening":["should not start"]}""")
        assertEquals(Failure.INVALID, errors.next())
        assertNull(link.frames.capture)
        assertEquals(2, backend.requestCount)
    }

    @Test fun cancellationWhileWaitingForAssistantLookupCannotLaunchIt() {
        val ws = connect()
        backend.enqueue(MockResponse().setSocketPolicy(SocketPolicy.NO_RESPONSE))
        ready(ws)
        link.stop()
        // A read already in flight must not be able to restore capture.
        link.onMessage(ws, """{"type":"state","listening":["voice"]}""")
        assertNull(link.frames.capture)
        assertTrue(changes.isEmpty())
        assertTrue(errors.isEmpty())
        assertEquals(3, backend.requestCount)
    }
}
