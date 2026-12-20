package net.jordeu.kamacu.companion

import org.junit.Assert.*
import org.junit.Test

class VoiceRecoveryTest {
    private val voice = VoiceRecovery()
    private fun route(now: Long, listening: Boolean = false, playing: Boolean = false, paused: Boolean = false) =
        voice.routes(now, listening, playing, paused)

    @Test fun startupSilenceAndPlaybackNeverCountAsALostCall() {
        route(0)
        assertFalse(voice.due(120_000, false))
        route(130_000, listening = true)
        assertFalse(voice.due(500_000, false))
        route(510_000, playing = true)
        assertFalse(voice.due(600_000, false))
        route(601_000)
        route(609_000, listening = true)
        assertFalse(voice.due(700_000, false))
    }

    @Test fun warningsAndMuteDeferRestartAndFlappingRoutesAreRateLimited() {
        route(0, listening = true)
        route(100, paused = true)
        assertFalse(voice.due(11_000, false))
        route(12_000)
        assertFalse(voice.due(21_999, false))
        assertFalse(voice.due(22_000, true))
        assertTrue(voice.due(22_000, false))
        voice.begin(22_000, false)
        route(23_000, listening = true)
        voice.result(24_000, false, "submitted")
        assertEquals(VoiceStatus.READY, voice.status)
        route(25_000)
        assertFalse(voice.due(35_000, false))
        assertTrue(voice.due(82_000, false))
    }

    @Test fun uncertainOrUnconfirmedDeliveryIsNeverRepeated() {
        for (result in listOf("submitted", "uncertain", "not_configured")) {
            route(0, listening = true)
            route(100)
            voice.begin(10_100, false)
            voice.result(12_000, false, result)
            route(12_000)
            assertFalse(voice.due(70_000, false))
            assertFalse(voice.due(700_000, false))
            assertEquals(if (result == "not_configured") VoiceStatus.NOT_CONFIGURED else VoiceStatus.CHECK_TERMINAL, voice.status)
        }
    }

    @Test fun onlyExplicitlyRefusedAutomaticRequestsGetBoundedRetries() {
        route(0, listening = true)
        route(100)
        for (now in listOf(11_000L, 22_000L, 33_000L)) {
            assertTrue(voice.due(now, false))
            voice.begin(now, false)
            voice.result(now + 100, false, "not_ready")
            route(now + 100)
            assertFalse(voice.due(now + 200, false))
        }
        assertFalse(voice.due(600_000, false))
        assertEquals(VoiceStatus.CHECK_TERMINAL, voice.status)
    }
}
