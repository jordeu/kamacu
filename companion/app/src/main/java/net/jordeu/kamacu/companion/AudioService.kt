package net.jordeu.kamacu.companion

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.net.ConnectivityManager
import android.net.Network
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.os.PowerManager
import android.os.SystemClock
import androidx.lifecycle.LiveData
import androidx.lifecycle.MutableLiveData
import java.util.UUID

data class CallState(val id: String = "", val sharing: Sharing? = null, val failure: Failure? = null)

// The activity only renders state. The started service owns all resources,
// including while Android destroys and recreates that activity.
class AudioService : Service() {
    private val main = Handler(Looper.getMainLooper())
    private val notifications by lazy { getSystemService(NotificationManager::class.java) }
    private val connectivity by lazy { getSystemService(ConnectivityManager::class.java) }
    private var network: ConnectivityManager.NetworkCallback? = null
    private lateinit var server: Server
    private lateinit var frames: AudioFrames
    private var connection: AudioConnection? = null
    private var phone: PhoneAudio? = null
    private var speakerReady = false
    private var headset: HeadsetButton? = null
    private var wakeLock: PowerManager.WakeLock? = null
    private var renewed = 0L
    private var id = ""

    override fun onBind(intent: Intent) = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when {
            intent?.action == CONNECT -> if (id.isEmpty()) connect()
            id.isEmpty() -> stopSelfResult(startId)
            intent?.data?.schemeSpecificPart == id -> when (intent.action) {
                MUTE -> connection?.mute(true)
                UNMUTE -> connection?.mute(false)
                RESTART_VOICE -> connection?.restartVoice()
                RECONNECT -> reconnect()
                DISCONNECT -> disconnect()
            }
        }
        return START_NOT_STICKY
    }

    private fun connect() {
        id = UUID.randomUUID().toString()
        frames = AudioFrames()
        val initial = Sharing()
        state.value = CallState(id, initial)
        try {
            notifications.createNotificationChannel(
                NotificationChannel(CHANNEL, getString(R.string.audio_channel), NotificationManager.IMPORTANCE_DEFAULT).apply {
                    // Low-importance channels can be hidden on the lock screen.
                    setSound(null, null)
                    enableVibration(false)
                    setShowBadge(false)
                }
            )
            startForeground(NOTIFICATION, notification(initial))
        } catch (_: RuntimeException) {
            disconnect(Failure.START)
            return
        }
        server = runCatching { Settings(this).server() }.getOrNull() ?: return disconnect(Failure.SETTINGS)
        wakeLock = getSystemService(PowerManager::class.java)
            .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "Kamacu:AudioService")
            .apply {
                setReferenceCounted(false)
                acquire(WAKE_TIMEOUT)
            }
        renewed = SystemClock.elapsedRealtime()
        startAttempt(reconnecting = false)
        InboxAlerts.call(this, frames)
        main.postDelayed(heartbeat, AudioConnection.HEARTBEAT_MS)
    }

    private fun startAttempt(reconnecting: Boolean) {
        val attempt = id
        val link = AudioConnection(server, SystemClock::elapsedRealtime, { sharing ->
            main.post { if (id == attempt && connection != null) render(sharing) }
        }, { failure ->
            main.post { if (id == attempt && connection != null) lost(failure) }
        }, frames = frames, reconnecting = reconnecting)
        connection = link
        // A short outage can end before the next heartbeat timeout. Never
        // restart on network availability. USB loopback needs no network.
        if (!server.loopback) {
            val callback = object : ConnectivityManager.NetworkCallback() {
                override fun onLost(network: Network) {
                    if (connection === link) lost(Failure.NETWORK)
                }
            }
            connectivity.registerDefaultNetworkCallback(callback, main)
            network = callback
        }
        link.start()
    }

    private fun detach() {
        network?.let { connectivity.unregisterNetworkCallback(it) }
        network = null
        connection?.stop()
        connection = null
    }

    private fun lost(failure: Failure) {
        // Only a call that already owns the selected media button stays up.
        if (headset == null) return disconnect(failure)
        detach()
        val failed = state.value?.sharing?.reconnect == Reconnect.RECONNECTING
        publish(Sharing(reconnect = if (failed) Reconnect.FAILED else Reconnect.DISCONNECTED), failure)
    }

    private fun button() {
        when (state.value?.sharing?.buttonAction) {
            ButtonAction.TOGGLE_MUTE -> connection?.toggleMute()
            ButtonAction.RECONNECT -> reconnect()
            else -> Unit
        }
    }

    private fun reconnect() {
        if (state.value?.sharing?.buttonAction != ButtonAction.RECONNECT) return
        detach()
        id = UUID.randomUUID().toString()
        publish(Sharing(reconnect = Reconnect.RECONNECTING))
        if (!server.loopback && connectivity.activeNetwork == null) return lost(Failure.NETWORK)
        startAttempt(reconnecting = true)
    }

    private val heartbeat = object : Runnable {
        override fun run() {
            connection?.tick()
            val now = SystemClock.elapsedRealtime()
            if (now - renewed >= WAKE_TIMEOUT / 2) {
                wakeLock?.acquire(WAKE_TIMEOUT)
                renewed = now
            }
            main.postDelayed(this, AudioConnection.HEARTBEAT_MS)
        }
    }

    private fun phoneReady() {
        phone?.prepareRecorder()
        connection?.phoneReady()
    }

    private fun render(sharing: Sharing) {
        if (sharing.ready && phone == null) {
            // Playback belongs to the user-started call, not to a particular
            // socket. Keep it alive for cues and Android's media key routing.
            val audio = frames
            phone = PhoneAudio(this, audio, {
                main.post {
                    if (frames === audio && phone != null) {
                        speakerReady = true
                        phoneReady()
                    }
                }
            }, { capture ->
                main.post { connection?.micReady(capture) }
            }, { failure ->
                main.post {
                    if (frames === audio && phone != null) {
                        if (failure == Failure.MICROPHONE) lost(failure) else disconnect(failure)
                    }
                }
            })
            try {
                phone?.start()
                val button = Settings(this).button
                if (button != ButtonMapping.OFF) headset = HeadsetButton(this, button, ::button)
            } catch (_: RuntimeException) {
                disconnect(Failure.AUDIO_FOCUS)
                return
            }
        }
        if (speakerReady && sharing.assistantPending) phoneReady()
        publish(sharing)
    }

    private fun publish(sharing: Sharing, failure: Failure? = null) {
        val previous = state.value?.sharing?.reconnect
        if (sharing.reconnect != previous) frames.cue(when (sharing.reconnect) {
            Reconnect.DISCONNECTED -> Cue.DISCONNECTED
            Reconnect.RECONNECTING -> Cue.RECONNECTING
            Reconnect.FAILED -> Cue.FAILED
            Reconnect.NONE -> Cue.RECONNECTED
        })
        state.value = CallState(id, sharing, failure)
        // Android can discard a rapid burst of notification updates, leaving
        // the lock screen stuck on Reconnecting. Show the latest snapshot.
        if (!main.hasCallbacks(refreshNotification)) main.postDelayed(refreshNotification, 250)
    }

    private val refreshNotification = Runnable {
        val sharing = state.value?.sharing ?: return@Runnable
        if (notifications.areNotificationsEnabled()) {
            notifications.notify(NOTIFICATION, notification(sharing))
        }
    }

    private fun disconnect(failure: Failure? = null) {
        id = ""
        main.removeCallbacks(heartbeat)
        main.removeCallbacks(refreshNotification)
        detach()
        frames.close()
        headset?.release()
        headset = null
        phone?.stop()
        phone = null
        speakerReady = false
        wakeLock?.let { if (it.isHeld) it.release() }
        wakeLock = null
        InboxAlerts.call(this, null)
        state.value = CallState(failure = failure)
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    override fun onDestroy() {
        if (id.isNotEmpty()) disconnect()
        super.onDestroy()
    }

    private fun notification(sharing: Sharing): Notification {
        fun action(command: String, label: Int) = Notification.Action.Builder(
            null, getString(label),
            PendingIntent.getService(this, 0, control(this, id, command), PendingIntent.FLAG_IMMUTABLE)
        ).build()
        return Notification.Builder(this, CHANNEL)
            .setSmallIcon(sharing.micIcon)
            .setContentTitle(getString(sharing.micTitle))
            .setContentText(statusText(sharing))
            .setCategory(Notification.CATEGORY_SERVICE)
            .setOnlyAlertOnce(true)
            .setOngoing(true)
            .setShowWhen(false)
            .setVisibility(Notification.VISIBILITY_PUBLIC)
            .setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE)
            .setContentIntent(PendingIntent.getActivity(
                this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE
            ))
            .apply {
                when (sharing.buttonAction) {
                    ButtonAction.TOGGLE_MUTE ->
                        addAction(if (sharing.muted) action(UNMUTE, R.string.unmute) else action(MUTE, R.string.mute))
                    ButtonAction.RECONNECT -> addAction(action(RECONNECT, R.string.reconnect))
                    ButtonAction.IGNORE -> Unit
                }
            }
            .addAction(action(DISCONNECT, R.string.disconnect))
            .build()
    }

    companion object {
        const val CONNECT = "connect"
        const val RECONNECT = "reconnect"
        const val DISCONNECT = "disconnect"
        const val MUTE = "mute"
        const val UNMUTE = "unmute"
        const val RESTART_VOICE = "restart_voice"
        const val CHANNEL = "assistant_audio"
        private const val NOTIFICATION = 1
        private const val WAKE_TIMEOUT = 10 * 60_000L
        private val state = MutableLiveData(CallState())
        val calls: LiveData<CallState> = state

        // Stale notifications cannot unmute or disconnect a later call.
        fun control(context: Context, id: String, command: String) =
            Intent(context, AudioService::class.java).setAction(command).setData(Uri.fromParts("call", id, null))
    }
}

val Sharing.micIcon get() = if (muted || reconnect != Reconnect.NONE) R.drawable.ic_mic_off else R.drawable.ic_mic

val Sharing.micTitle get() = when {
    reconnect == Reconnect.RECONNECTING -> R.string.reconnecting
    reconnect == Reconnect.FAILED -> R.string.reconnect_failed
    reconnect == Reconnect.DISCONNECTED -> R.string.call_interrupted
    muted -> R.string.mic_muted
    routes.listening == 0 || routes.paused -> R.string.mic_ready
    else -> R.string.mic_on
}

fun Context.statusText(sharing: Sharing): String = when {
    sharing.routes.paused -> getString(R.string.paused)
    sharing.voice == VoiceStatus.RESTARTING -> getString(R.string.restarting_voice)
    sharing.voice == VoiceStatus.CHECK_TERMINAL -> getString(R.string.voice_check)
    sharing.voice == VoiceStatus.NOT_CONFIGURED -> getString(R.string.voice_configure)
    sharing.reconnect == Reconnect.RECONNECTING -> getString(R.string.waiting_for_voice)
    sharing.buttonAction == ButtonAction.RECONNECT -> getString(R.string.reconnect_detail)
    !sharing.ready -> getString(R.string.connecting)
    sharing.muted -> getString(R.string.muted_detail)
    sharing.routes.listening > 0 || sharing.routes.playing > 0 ->
        getString(R.string.routes, sharing.routes.listening, sharing.routes.playing)
    sharing.assistantPending -> getString(R.string.starting_assistant)
    sharing.checkTerminal -> getString(R.string.check_terminal)
    else -> getString(R.string.waiting_for_voice)
}
