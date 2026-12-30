package net.jordeu.kamacu.companion

import okhttp3.Call
import okhttp3.Callback
import okhttp3.ConnectionPool
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString
import okio.ByteString.Companion.toByteString
import org.json.JSONArray
import org.json.JSONException
import org.json.JSONObject
import java.io.IOException
import java.security.cert.CertificateException
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLException
import javax.net.ssl.SSLPeerUnverifiedException

data class Sharing(
    val ready: Boolean = false,
    val muted: Boolean = false,
    val routes: Routes = Routes(),
    val assistantPending: Boolean = false,
    val checkTerminal: Boolean = false,
    val voice: VoiceStatus = VoiceStatus.UNAVAILABLE,
    val reconnect: Reconnect = Reconnect.NONE,
)

enum class Reconnect { NONE, DISCONNECTED, RECONNECTING, FAILED }

enum class Failure {
    NETWORK, CERTIFICATE, ACCESS, BUSY, UNAVAILABLE, INVALID, TIMEOUT, ASSISTANT, EXITED, VOICE,
    MICROPHONE, SPEAKER, AUDIO_FOCUS, SETTINGS, START,
}

// One instance per connection attempt. Callbacks post snapshots to the service's
// main thread. Cancel, mute, HTTP and WebSocket events are serialized here.
class AudioConnection(
    private val server: Server,
    private val now: () -> Long,
    private val changed: (Sharing) -> Unit,
    private val failed: (Failure) -> Unit,
    client: OkHttpClient = Server.client,
    val frames: AudioFrames = AudioFrames(),
    private val reconnecting: Boolean = false,
    private val resume: Resume? = null, // set on automatic retries
) : WebSocketListener() {
    // Pooled HTTP connections can survive an airplane-mode cycle but still
    // point at the old network. Keep the TLS and one-shot request policy.
    private val client = if (reconnecting) client.newBuilder().connectionPool(ConnectionPool()).build() else client
    private var stopped = false
    private var opened = false
    private var pending: Call? = null
    private val started = now()
    private var lastReceived = started
    private var waitingForOwner = false
    private var state = Sharing(
        muted = resume?.muted == true,
        reconnect = if (reconnecting) Reconnect.RECONNECTING else Reconnect.NONE,
    )
    private var assistantId: String? = null
    private var lastCheck = 0L
    private var voiceControl: String? = null
    private var recovery: VoiceRecovery? = null
    private var voiceCall: Call? = null
    private var listeners = emptySet<String>()
    private var players = emptySet<String>()
    private var receivedRoutes = false
    private var voiceRequested = resume?.voiceRequested == true
    private var listenerDeadline: Long? = null

    val ready @Synchronized get() = state.ready
    val live @Synchronized get() = state.ready && !state.assistantPending && state.reconnect == Reconnect.NONE

    // Read after stop(), which freezes the state. An unconfirmed restart must
    // not be repeated by the next attempt.
    val next @Synchronized get() = Resume(
        state.muted,
        voiceRequested || state.voice !in listOf(VoiceStatus.READY, VoiceStatus.UNAVAILABLE),
    )

    @Volatile private var socket: WebSocket? = null
    @Volatile private var lastMicFrame = -1L

    private fun send(frame: ByteArray) {
        val ws = socket
        if (ws != null && ws.queueSize() < 3 * FRAME_BYTES && ws.send(frame.toByteString())) {
            lastMicFrame = now()
        }
    }

    @Synchronized
    fun start() {
        if (stopped || pending != null || socket != null) return
        waitingForOwner = false
        http(server.request("/api/audio").build()) { _, body ->
            val capabilities = JSONObject(body)
            when {
                !capabilities.getBoolean("available") -> fail(Failure.UNAVAILABLE)
                // A network drop can leave our old socket on the host until
                // its nine-second heartbeat timeout. Only repeat this GET.
                capabilities.getBoolean("busy") -> {
                    if (state.reconnect != Reconnect.RECONNECTING || now() - started >= 10_000) {
                        return@http fail(Failure.BUSY)
                    }
                    waitingForOwner = true
                    lastReceived = now()
                }
                else -> {
                    lastReceived = now()
                    socket = client.newWebSocket(server.request("/api/audio/ws").build(), this)
                }
            }
        }
    }

    @Synchronized
    fun stop() {
        if (stopped) return
        stopped = true
        frames.detach()
        pending?.cancel()
        pending = null
        voiceCall?.cancel()
        voiceCall = null
        frames.observeMic = null
        socket?.cancel()
        socket = null
    }

    @Synchronized
    fun mute(muted: Boolean) {
        if (stopped || state.reconnect != Reconnect.NONE) return
        // Before the first route there is no speaker to confirm the press.
        if (state.ready && state.muted != muted) frames.cue(if (muted) Cue.MUTED else Cue.UNMUTED)
        update(state.copy(muted = muted))
    }

    @Synchronized
    fun toggleMute() = mute(!state.muted)

    // The recorder already wakes every 20 ms while the mic is open, including
    // with the screen locked. Check the assistant again at the deadline in
    // case it started working since the last periodic status check.
    @Synchronized
    private fun observeMic(capture: AudioFrames.Capture, samples: ShortArray) {
        if (stopped || frames.capture !== capture || state.assistantPending || state.voice == VoiceStatus.RESTARTING) return
        val timer = capture.silence ?: return
        val time = now()
        timer.microphone(time, samples)
        if (pending == null && timer.needsCheck(time, lastCheck)) checkAssistant()
    }

    // The host sends ready before Android requests audio focus and opens
    // the speaker. Only start an assistant after both steps have succeeded.
    @Synchronized
    fun phoneReady() {
        if (!stopped && state.assistantPending && pending == null) {
            frames.observeMic = ::observeMic
            checkAssistant()
        }
    }

    // A listener permits opening the mic. Confirm the reconnect only after
    // Android started recording for this exact capture.
    @Synchronized
    fun micReady(capture: AudioFrames.Capture) {
        if (stopped || capture !== frames.capture) return
        lastMicFrame = now()
        if (state.reconnect == Reconnect.RECONNECTING) {
            update(state.copy(reconnect = Reconnect.NONE))
        }
    }

    // The server expects the literal text "ping", not a WebSocket control frame.
    @Synchronized
    fun tick() {
        if (stopped) return
        // Even silence produces frames while recording. A wedged microphone
        // or a full send queue can coexist with incoming heartbeats.
        val sent = lastMicFrame
        if (now() - lastReceived > TIMEOUT_MS || (sent >= 0 && now() - sent > TIMEOUT_MS)) {
            return fail(Failure.TIMEOUT)
        }
        if (waitingForOwner) return start()
        if (state.reconnect == Reconnect.RECONNECTING && now() - started >= 55_000) return fail(Failure.TIMEOUT)
        if (opened && socket?.send("ping") != true) return fail(Failure.NETWORK)
        if (assistantId != null && pending == null && now() - lastCheck >= 5_000) checkAssistant()
        recovery?.let {
            if (it.due(now(), state.muted)) restartVoice(force = false)
        }
        updateVoice(state)
    }

    @Synchronized
    override fun onOpen(webSocket: WebSocket, response: Response) {
        if (stopped) return
        opened = webSocket.send("""{"type":"start","includeExisting":false,"voiceControl":true}""")
        if (!opened) fail(Failure.NETWORK)
    }

    @Synchronized
    override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
        if (stopped || bytes.size != FRAME_BYTES) return
        lastReceived = now()
        if (state.routes.playing > 0) frames.capture?.silence?.playback(lastReceived, bytes)
        frames.receive(bytes)
    }

    @Synchronized
    override fun onMessage(webSocket: WebSocket, text: String) {
        if (stopped) return
        if (text.length > MAX_JSON_BYTES) return fail(Failure.INVALID)
        lastReceived = now()
        try {
            val message = JSONObject(text)
            when (message.getString("type")) {
                "ready" -> if (!state.ready) {
                    voiceControl = (message.opt("voiceControl") as? String)?.takeIf { it.length in 1..128 }
                    update(state.copy(ready = true, assistantPending = true))
                }
                "state" -> {
                    if (!state.ready) return fail(Failure.INVALID)
                    listeners = message.streams("listening")
                    players = message.streams("playing")
                    receivedRoutes = true
                    val routes = Routes(
                        listening = listeners.size,
                        playing = players.size,
                        paused = message.optString("warning").isNotEmpty(),
                    )
                    updateVoice(state.copy(routes = routes))
                }
                "heartbeat" -> Unit
                else -> fail(Failure.INVALID)
            }
        } catch (_: JSONException) {
            fail(Failure.INVALID)
        }
    }

    // The host omits empty routes. Don't use arbitrary non-empty JSON arrays
    // as permission to open a microphone.
    private fun JSONObject.streams(key: String): Set<String> {
        if (!has(key)) return emptySet()
        val ids = getJSONArray(key)
        return buildSet {
            for (i in 0 until ids.length()) {
                val id = ids.opt(i) as? String
                if (id.isNullOrBlank()) throw JSONException("Invalid route")
                add(id)
            }
        }
    }

    @Synchronized
    override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
        fail(when (code) {
            1008 -> Failure.BUSY
            1011 -> Failure.UNAVAILABLE
            else -> Failure.NETWORK
        })
    }

    @Synchronized
    override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
        fail(Failure.NETWORK)
    }

    @Synchronized
    override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
        fail(error(response?.code, t))
    }

    private fun update(next: Sharing) {
        // The listener's identity can change without changing route counts.
        val allowCapture = next.reconnect == Reconnect.NONE ||
            (next.reconnect == Reconnect.RECONNECTING && assistantId in listeners)
        frames.route(next.routes, next.muted || !allowCapture, ::send)
        if (frames.capture == null) lastMicFrame = -1
        if (state == next) return
        if (next.voice == VoiceStatus.RESTARTING) frames.capture?.silence?.reset()
        state = next
        // The assistant heard us, so a later drop can ask for voice again.
        if (next.reconnect == Reconnect.NONE && assistantId in listeners) voiceRequested = false
        changed(next)
    }

    private fun fail(reason: Failure) {
        if (stopped) return
        stop()
        failed(reason)
    }

    // Match the web assistant's order. Attach silently if already running.
    // Once attached, never relaunch on an exit, including while retrying.
    private fun checkAssistant(canLaunch: Boolean = assistantId == null && resume == null) {
        lastCheck = now()
        http(server.request("/api/sessions?scope=assistant").build()) { _, body ->
            val sessions = JSONArray(body)
            val running = (0 until sessions.length()).map { sessions.getJSONObject(it) }
                .firstOrNull { it.optBoolean("assistant") && it.optString("status") == "running" }
            when {
                running != null && !running.optBoolean("stopRequested") -> attach(running)
                running == null && canLaunch -> launchAssistant()
                else -> fail(if (assistantId == null && resume == null) Failure.ASSISTANT else Failure.EXITED)
            }
        }
    }

    private fun launchAssistant() {
        voiceRequested = true
        val body = """{"scope":"assistant","kind":"agent","headless":true}"""
        http(server.post("/api/sessions", body).build()) { code, result ->
            // Another screen may have raced us. A 409 can also be a configuration error.
            if (code == 409) checkAssistant(canLaunch = false) else attach(JSONObject(result))
        }
    }

    private fun attach(session: JSONObject) {
        val id = session.getString("id")
        if (!session.getBoolean("assistant") || session.getString("status") != "running" ||
            (assistantId != null && assistantId != id)
        ) return fail(Failure.EXITED)
        if (assistantId != null) {
            // A working assistant can be silent while preparing a reply. The
            // regular health checks will tell us when it's idle again. Speech,
            // unmute or a new capture during this request invalidates expiry.
            val timer = frames.capture?.silence
            if (timer != null && timer.due(lastCheck) && session.optString("agentStatus") != "working") {
                update(state.copy(muted = true))
                timer.cue() // its own double beep, not the manual cue
            }
            return
        }
        assistantId = id
        if (voiceControl != null) recovery = VoiceRecovery()
        lastCheck = now()
        listenerDeadline = lastCheck + 20_000
        updateVoice(state.copy(
            assistantPending = false,
            checkTerminal = session.optString("prompt_delivery") in listOf("not_ready", "uncertain"),
        ))
    }

    // Neither 'ready', a submitted prompt nor another agent listening means
    // the assistant can hear us. The session lookup and first state can race.
    private fun updateVoice(next: Sharing) {
        val id = assistantId ?: return update(next)
        val listening = id in listeners
        recovery?.routes(now(), listening, id in players, next.routes.paused)
        val current = next.copy(voice = recovery?.status ?: VoiceStatus.UNAVAILABLE)
        if (current.routes.paused) return update(current)
        if (listening) {
            listenerDeadline = null
            // A muted call has no recorder to wait for.
            val confirmed = current.reconnect == Reconnect.DISCONNECTED ||
                (current.reconnect == Reconnect.RECONNECTING && current.muted)
            return update(if (confirmed) {
                current.copy(reconnect = Reconnect.NONE)
            } else current)
        }
        if (current.voice == VoiceStatus.RESTARTING) return update(current)
        // A reply can temporarily own just the playback stream. Don't turn
        // a normal mute press into a restart mid-reply, or wait indefinitely
        // on a stuck player.
        val deadline = listenerDeadline ?: (now() + if (id in players) 10_000 else 0)
        listenerDeadline = deadline
        val missing = now() >= deadline || current.checkTerminal ||
            current.voice == VoiceStatus.CHECK_TERMINAL || current.voice == VoiceStatus.NOT_CONFIGURED
        if (current.reconnect == Reconnect.RECONNECTING) {
            if (missing) return fail(Failure.VOICE)
            update(current)
            // A new assistant already received its startup prompt. Only a
            // running assistant with a confirmed missing listener needs one.
            if (!voiceRequested && receivedRoutes && current.voice == VoiceStatus.READY) {
                voiceRequested = true
                restartVoice()
            }
            return
        }
        update(if (missing) current.copy(reconnect = Reconnect.DISCONNECTED) else current)
    }

    // This action has its own one-shot request. A refusal or a lost response
    // must not disrupt playback, assistant health checks or microphone mute.
    @Synchronized
    fun restartVoice(force: Boolean = true) {
        val voice = recovery ?: return
        if (stopped || voiceCall != null || state.routes.paused || voice.status == VoiceStatus.RESTARTING) return
        val body = JSONObject().put("session_id", assistantId).put("connection", voiceControl)
            .put("force", force).toString()
        val call = client.newCall(server.post("/api/assistant/voice/restart", body).build())
        call.timeout().timeout(12, TimeUnit.SECONDS)
        voiceCall = call
        voice.begin(now(), force)
        update(state.copy(voice = voice.status, checkTerminal = false))
        call.enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) = finish("uncertain")

            override fun onResponse(call: Call, response: Response) {
                val delivery = response.use {
                    if (!it.isSuccessful) null else runCatching {
                        JSONObject(it.peekBody(1024).string()).getString("prompt_delivery")
                    }.getOrNull()
                }
                finish(delivery ?: "uncertain")
            }

            private fun finish(delivery: String) {
                synchronized(this@AudioConnection) {
                    if (stopped) return
                    voiceCall = null
                    voice.result(now(), force, delivery)
                    updateVoice(state)
                }
            }
        })
    }

    private fun http(request: Request, result: (Int, String) -> Unit) {
        val call = client.newCall(request)
        pending = call
        call.enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) {
                synchronized(this@AudioConnection) { fail(error(null, e)) }
            }

            override fun onResponse(call: Call, response: Response) {
                val conflict = request.method == "POST" && response.code == 409
                if (!response.isSuccessful && !conflict) {
                    response.close()
                    return synchronized(this@AudioConnection) { fail(error(response.code)) }
                }
                val body = try {
                    response.use {
                        val source = it.body?.source()
                        if (source != null && source.request(MAX_JSON_BYTES + 1L)) null
                        else source?.readUtf8().orEmpty()
                    }
                } catch (_: IOException) {
                    return synchronized(this@AudioConnection) { fail(Failure.NETWORK) }
                }
                synchronized(this@AudioConnection) {
                    if (stopped) return
                    pending = null
                    if (body == null) return fail(Failure.INVALID)
                    try {
                        result(response.code, body)
                    } catch (_: JSONException) {
                        fail(Failure.INVALID)
                    }
                }
            }
        })
    }

    private fun error(code: Int?, cause: Throwable? = null) = when {
        // Losing the network mid-stream or mid-handshake is also reported as
        // an SSLException. Only a rejected certificate is final by then.
        cause is SSLException -> if ((opened || reconnecting) && !cause.untrusted()) Failure.NETWORK else Failure.CERTIFICATE
        code == 401 || code == 403 || code in 300..399 -> Failure.ACCESS
        code == 503 -> Failure.UNAVAILABLE
        code == 502 || code == 504 -> Failure.NETWORK // the proxy cannot reach Kamacu
        code != null && state.ready -> Failure.ASSISTANT
        else -> Failure.NETWORK
    }

    private fun Throwable.untrusted() = this is SSLPeerUnverifiedException ||
        generateSequence(this) { it.cause }.any { it is CertificateException }

    companion object {
        const val HEARTBEAT_MS = 2_000L
        private const val TIMEOUT_MS = 9_000L
        private const val MAX_JSON_BYTES = 256 * 1024
    }
}
