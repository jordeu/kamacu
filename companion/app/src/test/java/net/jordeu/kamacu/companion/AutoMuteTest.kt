package net.jordeu.kamacu.companion

import okio.ByteString.Companion.toByteString
import org.junit.Assert.*
import org.junit.Test
import java.nio.ByteBuffer
import java.nio.ByteOrder
import kotlin.math.PI
import kotlin.math.sin
import kotlin.random.Random

class AutoMuteTest {
    private val quiet = ShortArray(FRAME_BYTES / 2)
    private val timer = AutoMuteSettings(enabled = true).timer()!!

    private fun pcm(sample: (Int) -> Int) = ShortArray(FRAME_BYTES / 2) { sample(it).toShort() }
    private fun ShortArray.wire() = ByteBuffer.allocate(FRAME_BYTES).order(ByteOrder.LITTLE_ENDIAN)
        .apply { asShortBuffer().put(this@wire) }.array().toByteString()

    private val voiced = pcm {
        val phase = 2 * PI * 150 * it / SAMPLE_RATE
        (2100 * sin(phase) + 1450 * sin(3 * phase)).toInt()
    }

    @Test fun offByDefaultAndCustomTimeoutUsesElapsedTime() {
        assertNull(AutoMuteSettings().timer())
        assertEquals(20, AutoMuteSettings().seconds)
        val custom = AutoMuteSettings(enabled = true, seconds = 43).timer()!!
        assertFalse(custom.due(120_000))
        custom.microphone(120_000, quiet)
        assertFalse(custom.due(162_999))
        assertTrue(custom.due(163_000))
        custom.reset()
        custom.playback(200_000, voiced.wire())
        assertFalse(custom.due(300_000))
        custom.microphone(300_000, quiet)
        assertFalse(custom.due(342_999))
        assertTrue(custom.due(343_000))
    }

    @Test fun cuePlaysTwoEqualBeepsOnceAndPreservesConcurrentPlayback() {
        val cue = MuteCue()
        assertNull(cue.mixInto(null))
        cue.start()
        val first = List(4) { cue.mixInto(null)!! }
        assertTrue(first.all { frame -> frame.size == FRAME_BYTES && frame.any { it != 0.toByte() } })
        repeat(3) { assertNull(cue.mixInto(null)) }
        for (frame in first) assertArrayEquals(frame, cue.mixInto(null))
        assertNull(cue.mixInto(null))

        cue.start()
        repeat(11) {
            val reply = pcm { Short.MAX_VALUE.toInt() }.wire().toByteArray()
            val output = cue.mixInto(reply)!!
            assertSame(reply, output)
            val samples = ByteBuffer.wrap(output).order(ByteOrder.LITTLE_ENDIAN).asShortBuffer()
            while (samples.hasRemaining()) assertTrue(samples.get() > 20_000)
        }
        assertNull(cue.mixInto(null))
    }

    @Test fun openStreamsWithBackgroundHissAndIsolatedNoiseStillMute() {
        val random = Random(21)
        val dither = pcm { random.nextInt(-2, 3) }.wire()
        for (i in 0..1000) {
            val background = when (i) {
                800 -> voiced // one loud 20 ms spike
                999 -> pcm { if (it == 480) Short.MIN_VALUE.toInt() else 0 }
                else -> pcm { random.nextInt(-1700, 1701) }
            }
            timer.microphone(i * 20L, background)
            timer.playback(i * 20L, dither)
        }
        assertFalse(timer.due(19_999))
        assertTrue(timer.due(20_000))
    }

    @Test fun speechStartingOnTheDeadlineAndQuietAssistantAudioEachBuyAFullInterval() {
        timer.microphone(0, quiet)
        timer.microphone(20_000, voiced)
        assertFalse(timer.due(20_000))
        timer.microphone(20_020, voiced)
        timer.microphone(20_040, quiet)
        assertFalse(timer.due(40_019))
        assertTrue(timer.due(40_020))
        timer.playback(40_021, pcm { -32 }.wire())
        timer.playback(48_000, quiet.wire())
        assertFalse(timer.due(60_020))
        assertTrue(timer.due(60_021))
    }

    @Test fun eachDeadlineNeedsOneFreshAssistantCheck() {
        timer.microphone(0, quiet)
        assertFalse(timer.needsCheck(19_999, lastCheck = 18_000))
        assertTrue(timer.needsCheck(20_000, lastCheck = 18_000))
        assertFalse(timer.needsCheck(20_020, lastCheck = 20_000))
        timer.playback(20_100, voiced.wire())
        assertFalse(timer.due(20_000))
        assertTrue(timer.needsCheck(40_100, lastCheck = 40_099))
        timer.reset()
        assertFalse(timer.needsCheck(60_000, lastCheck = 40_100))
    }

    @Test fun steadyHumDoesNotKeepTheMicOpenButSpeechOverItResetsTheTimer() {
        val hum = pcm { (1100 * sin(2 * PI * 100 * it / SAMPLE_RATE)).toInt() }
        repeat(1100) { timer.microphone(20L * it, hum) }
        assertTrue(timer.due(22_000))
        timer.microphone(22_000, voiced)
        timer.microphone(22_020, voiced)
        timer.microphone(22_040, hum)
        assertFalse(timer.due(42_019))
        assertTrue(timer.due(42_020))
    }
}
