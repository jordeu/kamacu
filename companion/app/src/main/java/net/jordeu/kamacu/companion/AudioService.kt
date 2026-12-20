package net.jordeu.kamacu.companion

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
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
    private var connection: AudioConnection? = null
    private var phone: PhoneAudio? = null
    private var headset: HeadsetButton? = null
    private var wakeLock: PowerManager.WakeLock? = null
    private var renewed = 0L
    private var id = ""

    override fun onBind(intent: Intent) = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when {
            intent?.action == CONNECT -> if (connection == null) connect()
            connection == null -> stopSelfResult(startId)
            intent?.data?.schemeSpecificPart == id -> when (intent.action) {
                MUTE -> connection?.mute(true)
                UNMUTE -> connection?.mute(false)
                RESTART_VOICE -> connection?.restartVoice()
                DISCONNECT -> disconnect()
            }
        }
        return START_NOT_STICKY
    }

    private fun connect() {
        val session = UUID.randomUUID().toString()
        id = session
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
        val settings = Settings(this)
        val server = runCatching { settings.server() }.getOrNull()
        if (server == null) return disconnect(Failure.SETTINGS)

        val failed: (Failure) -> Unit = { failure ->
            main.post { if (id == session) disconnect(failure) }
        }
        val link = AudioConnection(server, SystemClock::elapsedRealtime, { sharing ->
            main.post { if (id == session) render(sharing, failed) }
        }, failed)
        connection = link
        wakeLock = getSystemService(PowerManager::class.java)
            .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "Kamacu:AudioService")
            .apply {
                setReferenceCounted(false)
                acquire(WAKE_TIMEOUT)
            }
        renewed = SystemClock.elapsedRealtime()
        link.start()
        InboxAlerts.call(this, link.frames)
        main.postDelayed(heartbeat, AudioConnection.HEARTBEAT_MS)
    }

    private val heartbeat = object : Runnable {
        override fun run() {
            val link = connection ?: return
            link.tick()
            val now = SystemClock.elapsedRealtime()
            if (now - renewed >= WAKE_TIMEOUT / 2) {
                wakeLock?.acquire(WAKE_TIMEOUT)
                renewed = now
            }
            main.postDelayed(this, AudioConnection.HEARTBEAT_MS)
        }
    }

    private fun render(sharing: Sharing, failed: (Failure) -> Unit) {
        val link = connection ?: return
        if (sharing.ready && phone == null) {
            phone = PhoneAudio(this, link.frames, link::phoneReady, failed)
            try {
                phone?.start()
                val button = Settings(this).button
                if (button != ButtonMapping.OFF) headset = HeadsetButton(this, button, link::toggleMute)
            } catch (_: RuntimeException) {
                disconnect(Failure.AUDIO_FOCUS)
                return
            }
        }
        state.value = CallState(id, sharing)
        if (notifications.areNotificationsEnabled()) {
            notifications.notify(NOTIFICATION, notification(sharing))
        }
    }

    private fun disconnect(failure: Failure? = null) {
        id = ""
        main.removeCallbacks(heartbeat)
        connection?.stop()
        connection = null
        headset?.release()
        headset = null
        phone?.stop()
        phone = null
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
            .setSmallIcon(if (sharing.muted) R.drawable.ic_mic_off else R.drawable.ic_mic)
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
            .addAction(if (sharing.muted) action(UNMUTE, R.string.unmute) else action(MUTE, R.string.mute))
            .addAction(action(DISCONNECT, R.string.disconnect))
            .build()
    }

    companion object {
        const val CONNECT = "connect"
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

val Sharing.micTitle get() = when {
    muted -> R.string.mic_muted
    routes.listening == 0 || routes.paused -> R.string.mic_ready
    else -> R.string.mic_on
}

fun Context.statusText(sharing: Sharing): String = when {
    !sharing.ready -> getString(R.string.connecting)
    sharing.routes.paused -> getString(R.string.paused)
    sharing.voice == VoiceStatus.RESTARTING -> getString(R.string.restarting_voice)
    sharing.voice == VoiceStatus.CHECK_TERMINAL -> getString(R.string.voice_check)
    sharing.voice == VoiceStatus.NOT_CONFIGURED -> getString(R.string.voice_configure)
    sharing.muted -> getString(R.string.muted_detail)
    sharing.routes.listening > 0 || sharing.routes.playing > 0 ->
        getString(R.string.routes, sharing.routes.listening, sharing.routes.playing)
    sharing.assistantPending -> getString(R.string.starting_assistant)
    sharing.checkTerminal -> getString(R.string.check_terminal)
    else -> getString(R.string.waiting_for_voice)
}
