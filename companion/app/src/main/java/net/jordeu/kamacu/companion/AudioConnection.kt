package net.jordeu.kamacu.companion

import okhttp3.Call
import okhttp3.Callback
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
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLException

data class Sharing(
    val ready: Boolean = false,
    val muted: Boolean = false,
    val routes: Routes = Routes(),
    val assistantPending: Boolean = false,
    val checkTerminal: Boolean = false,
    val voice: VoiceStatus = VoiceStatus.UNAVAILABLE,
)

enum class Failure {
    NETWORK, CERTIFICATE, ACCESS, BUSY, UNAVAILABLE, INVALID, TIMEOUT, ASSISTANT, EXITED,
    MICROPHONE, SPEAKER, AUDIO_FOCUS, SETTINGS, START,
}

// One instance per explicit Connect. Callbacks post snapshots to the service's
// main thread. Cancel, mute, HTTP and WebSocket events are serialized here.
class AudioConnection(
    private val server: Server,
    private val now: () -> Long,
    private val changed: (Sharing) -> Unit,
    private val failed: (Failure) -> Unit,
    private val client: OkHttpClient = Server.client,
) : WebSocketListener() {
    private var stopped = false
    private var opened = false
    private var pending: Call? = null
    private var lastReceived = now()
    private var state = Sharing()
    private var assistantId: String? = null
    private var lastCheck = 0L
    private var voiceControl: String? = null
    private var recovery: VoiceRecovery? = null
    private var voiceCall: Call? = null
    private var listeners = emptySet<String>()
    private var players = emptySet<String>()

    @Volatile private var socket: WebSocket? = null
    val frames = AudioFrames { frame ->
        val ws = socket
        if (ws != null && ws.queueSize() < 3 * FRAME_BYTES) ws.send(frame.toByteString())
    }

    @Synchronized
    fun start() {
        if (stopped || pending != null || socket != null) return
        http(server.request("/api/audio").build()) { _, body ->
            val capabilities = JSONObject(body)
            when {
                !capabilities.getBoolean("available") -> fail(Failure.UNAVAILABLE)
                capabilities.getBoolean("busy") -> fail(Failure.BUSY)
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
        frames.close()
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
        if (!stopped) update(state.copy(muted = muted))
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

    // The server expects the literal text "ping", not a WebSocket control frame.
    @Synchronized
    fun tick() {
        if (stopped) return
        if (now() - lastReceived > 9_000) return fail(Failure.TIMEOUT)
        if (opened && socket?.send("ping") != true) return fail(Failure.NETWORK)
        if (assistantId != null && pending == null && now() - lastCheck >= 5_000) checkAssistant()
        recovery?.let {
            if (it.due(now(), state.muted)) restartVoice(force = false)
            update(state.copy(voice = it.status))
        }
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
                    val routes = Routes(
                        listening = listeners.size,
                        playing = players.size,
                        paused = message.optString("warning").isNotEmpty(),
                    )
                    update(state.copy(routes = routes, voice = observeVoice(routes)))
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
    override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
        fail(error(response?.code, t))
    }

    private fun update(next: Sharing) {
        if (state == next) return
        if (next.voice == VoiceStatus.RESTARTING) frames.capture?.silence?.reset()
        state = next
        frames.route(next.routes, next.muted)
        changed(next)
    }

    private fun fail(reason: Failure) {
        if (stopped) return
        stop()
        failed(reason)
    }

    // Match the web assistant's order. Attach silently if already running.
    // Once attached, never relaunch on an exit.
    private fun checkAssistant(canLaunch: Boolean = assistantId == null) {
        lastCheck = now()
        http(server.request("/api/sessions?scope=assistant").build()) { _, body ->
            val sessions = JSONArray(body)
            val running = (0 until sessions.length()).map { sessions.getJSONObject(it) }
                .firstOrNull { it.optBoolean("assistant") && it.optString("status") == "running" }
            when {
                running != null && !running.optBoolean("stopRequested") -> attach(running)
                running == null && canLaunch -> launchAssistant()
                else -> fail(if (assistantId == null) Failure.ASSISTANT else Failure.EXITED)
            }
        }
    }

    private fun launchAssistant() {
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
                mute(true)
                timer.cue()
            }
            return
        }
        assistantId = id
        if (voiceControl != null) recovery = VoiceRecovery()
        lastCheck = now()
        update(state.copy(
            assistantPending = false,
            checkTerminal = session.optString("prompt_delivery") in listOf("not_ready", "uncertain"),
            voice = observeVoice(state.routes),
        ))
    }

    private fun observeVoice(routes: Routes): VoiceStatus {
        val voice = recovery ?: return VoiceStatus.UNAVAILABLE
        val id = assistantId ?: return VoiceStatus.UNAVAILABLE
        voice.routes(now(), id in listeners, id in players, routes.paused)
        return voice.status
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
                    update(state.copy(voice = observeVoice(state.routes)))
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
        cause is SSLException -> Failure.CERTIFICATE
        code == 401 || code == 403 || code in 300..399 -> Failure.ACCESS
        code == 503 -> Failure.UNAVAILABLE
        code != null && state.ready -> Failure.ASSISTANT
        else -> Failure.NETWORK
    }

    companion object {
        const val HEARTBEAT_MS = 2_000L
        private const val MAX_JSON_BYTES = 256 * 1024
    }
}
