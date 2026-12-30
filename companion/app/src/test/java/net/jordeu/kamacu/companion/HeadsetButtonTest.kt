package net.jordeu.kamacu.companion

import android.view.KeyEvent
import org.junit.Assert.*
import org.junit.Test

class HeadsetButtonTest {
    @Test fun buttonTogglesOnlyDuringNormalSharingAndRetriesAfterFailure() {
        for (muted in listOf(false, true)) {
            val live = Sharing(ready = true, muted = muted, routes = Routes(listening = 1))
            assertEquals(ButtonAction.TOGGLE_MUTE, live.buttonAction)
            for (loss in listOf(Reconnect.DISCONNECTED, Reconnect.FAILED)) {
                assertEquals(ButtonAction.RECONNECT, live.copy(reconnect = loss).buttonAction)
            }
            assertEquals(ButtonAction.IGNORE, live.copy(reconnect = Reconnect.RECONNECTING).buttonAction)
        }
    }

    @Test fun aPressCannotInterruptAnExistingVoiceRestartOrBypassAPausedRoute() {
        val lost = Sharing(ready = true, reconnect = Reconnect.DISCONNECTED)
        assertEquals(ButtonAction.IGNORE, lost.copy(voice = VoiceStatus.RESTARTING).buttonAction)
        assertEquals(ButtonAction.IGNORE, lost.copy(routes = Routes(paused = true)).buttonAction)
    }

    @Test fun mappingLimitsWhichKeysCanControlTheCall() {
        val keys = mapOf(
            KeyEvent.KEYCODE_HEADSETHOOK to ButtonMapping.PLAY_PAUSE,
            KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE to ButtonMapping.PLAY_PAUSE,
            KeyEvent.KEYCODE_MEDIA_PLAY to ButtonMapping.PLAY_PAUSE,
            KeyEvent.KEYCODE_MEDIA_PAUSE to ButtonMapping.PLAY_PAUSE,
            KeyEvent.KEYCODE_MEDIA_NEXT to ButtonMapping.NEXT,
            KeyEvent.KEYCODE_MEDIA_PREVIOUS to ButtonMapping.PREVIOUS,
        )
        for (mapping in ButtonMapping.entries) {
            for ((code, expected) in keys) assertEquals(mapping == expected, mapping.matches(code))
            assertFalse(mapping.matches(KeyEvent.KEYCODE_VOLUME_UP))
        }
    }

    @Test fun aQuickCallAudioRecoveryIsOnePress() {
        var now = 0L
        val hangup = HangupPress { now }
        assertFalse(hangup.connected()) // call start
        repeat(3) {
            now += 10_000
            assertTrue(hangup.disconnected())
            assertFalse(hangup.disconnected()) // no endless reselection
            now += 600
            assertTrue(hangup.connected())
            assertFalse(hangup.connected())
        }
    }

    @Test fun aLostHeadsetOrNewRouteIsNotAPress() {
        var now = 0L
        val hangup = HangupPress { now }
        hangup.disconnected() // never connected
        assertFalse(hangup.connected())
        hangup.disconnected()
        now += HangupPress.RECOVERY_MS + 1
        assertFalse(hangup.connected())
        hangup.disconnected()
        hangup.reset() // wired headset plugged in
        assertFalse(hangup.connected())
    }
}
