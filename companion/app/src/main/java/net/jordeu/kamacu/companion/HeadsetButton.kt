package net.jordeu.kamacu.companion

import android.content.Context
import android.content.Intent
import android.media.session.MediaSession
import android.media.session.PlaybackState
import android.view.KeyEvent

enum class ButtonMapping(val label: Int, val actions: Long) {
    PLAY_PAUSE(R.string.play_pause, PlaybackState.ACTION_PLAY_PAUSE or PlaybackState.ACTION_PLAY or PlaybackState.ACTION_PAUSE),
    NEXT(R.string.next_track, PlaybackState.ACTION_SKIP_TO_NEXT),
    PREVIOUS(R.string.previous_track, PlaybackState.ACTION_SKIP_TO_PREVIOUS),
    OFF(R.string.button_off, 0);

    fun matches(code: Int) = when (this) {
        PLAY_PAUSE -> code == KeyEvent.KEYCODE_HEADSETHOOK || code == KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE ||
            code == KeyEvent.KEYCODE_MEDIA_PLAY || code == KeyEvent.KEYCODE_MEDIA_PAUSE
        NEXT -> code == KeyEvent.KEYCODE_MEDIA_NEXT
        PREVIOUS -> code == KeyEvent.KEYCODE_MEDIA_PREVIOUS
        OFF -> false
    }
}

internal enum class ButtonAction { TOGGLE_MUTE, RECONNECT, IGNORE }

internal val Sharing.buttonAction get() = when (reconnect) {
    Reconnect.NONE -> ButtonAction.TOGGLE_MUTE
    Reconnect.RECONNECTING -> ButtonAction.IGNORE
    Reconnect.DISCONNECTED, Reconnect.FAILED ->
        if (voice == VoiceStatus.RESTARTING || routes.paused) ButtonAction.IGNORE else ButtonAction.RECONNECT
}

// Keep the session across accidental drops. Explicit Disconnect releases it,
// with no receiver that can resurrect a call.
class HeadsetButton(
    context: Context,
    private val mapping: ButtonMapping,
    private val press: () -> Unit,
) : MediaSession.Callback() {
    private val media = MediaSession(context, "Kamacu").apply {
        setCallback(this@HeadsetButton)
        setPlaybackState(
            PlaybackState.Builder()
                .setActions(mapping.actions)
                .setState(PlaybackState.STATE_PLAYING, PlaybackState.PLAYBACK_POSITION_UNKNOWN, 1f)
                .build()
        )
        isActive = true
    }

    override fun onMediaButtonEvent(intent: Intent): Boolean {
        @Suppress("DEPRECATION")
        val key = intent.getParcelableExtra<KeyEvent>(Intent.EXTRA_KEY_EVENT) ?: return false
        if (intent.action != Intent.ACTION_MEDIA_BUTTON || !mapping.matches(key.keyCode)) return false
        if (media.isActive && key.action == KeyEvent.ACTION_DOWN && key.repeatCount == 0 && !key.isCanceled) press()
        return true // consume key-up and long-press repeats, too
    }

    fun release() {
        media.isActive = false
        media.release()
    }
}
